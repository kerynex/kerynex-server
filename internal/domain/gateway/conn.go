// Package gateway implements the Gateway WebSocket server.
// Both user and agent connections are handled by a unified Handler
// and Conn pair. Token prefix dispatch (kxs_ vs kxa_) determines
// the authentication path. Agent connections use device_id "default"
// and skip session-key checks on heartbeat.
package gateway

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/storage"
	"sync"
	"time"

	"github.com/coder/websocket"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	authTimeout  = 30 * time.Second
	heartbeatTTL = 90 * time.Second

	kickWait = 500 * time.Millisecond
)

// Conn represents an authenticated WebSocket connection for both
// users and agents. When isAgent is true, the connection uses
// device_id "default", skips session-key checks on heartbeat,
// and enforces single-connection semantics via kick.
type Conn struct {
	grants                      *pgxpool.Pool
	ws                          *websocket.Conn
	userID                      int32
	deviceID                    string
	isAgent                     bool // true for agent connections
	session                     SessionLookup
	tokenHash, sessionID, owner string
	rdb                         redis.UniversalClient
	js                          nats.JetStreamContext
	pub                         *infra.Publisher
	sub                         *nats.Subscription
	cancel                      context.CancelFunc
	mu                          sync.Mutex
}

// newConn wraps a WebSocket connection after authentication.
// Agents have no user session.
func newConn(ws *websocket.Conn, userID int32, deviceID, tokenHash, sessionID string, session SessionLookup, isAgent bool, rdb redis.UniversalClient, js nats.JetStreamContext, pub *infra.Publisher) *Conn {
	return &Conn{
		ws:       ws,
		userID:   userID,
		deviceID: deviceID,
		isAgent:  isAgent,
		session:  session, sessionID: sessionID, tokenHash: tokenHash, owner: uuid.NewString(),
		rdb: rdb,
		js:  js,
		pub: pub,
	}
}

// start registers the connection in Redis, subscribes to NATS, and
// begins reading client frames. For agents, enforces single-connection
// semantics by kicking any existing connection first.
func (c *Conn) start(ctx context.Context) {
	ctx, c.cancel = context.WithCancel(ctx)
	defer c.cancel()

	connKey := c.onlineKey()

	// Agent single-connection enforcement: kick existing connection.
	if c.isAgent {
		if existing, _ := c.rdb.Get(ctx, connKey).Result(); existing != "" {
			kickEvent := &natsv1.OnlinePushEvent{
				DeviceId: c.deviceID,
				UserId:   c.userID,
				Payload:  &natsv1.OnlinePushEvent_Kick{Kick: &natsv1.OnlinePushEvent_KickPayload{}},
			}
			if err := c.pub.PublishOnlinePush(ctx, c.userID, c.deviceID, kickEvent); err != nil {
				kxlog.Warn("publish agent kick", zap.Int32("user_id", c.userID), zap.Error(err))
			}
			time.Sleep(kickWait)
		}
	}

	// Subscribe to push.online.{user_id}.{device_id} BEFORE registering
	// in Redis. This avoids a race where Sync sees the device as online
	// (Redis key exists) but the NATS subscription is not yet active,
	// causing messages to be dropped under InterestPolicy retention.
	subject := infra.OnlineSubject(c.userID, c.deviceID)
	// Use DeliverNew to only receive messages published after this
	// subscription is created. The ONLINE_PUSH stream uses LimitsPolicy
	// (messages retained for 60s), so without DeliverNew a new consumer
	// would replay stale messages — including self-published Kick events
	// that cause an immediate CONNECTION_REPLACED loop.
	sub, err := c.js.Subscribe(subject, c.handlePush, nats.ManualAck(), nats.DeliverNew())
	if err != nil {
		kxlog.Error("subscribe push.online", zap.Int32("user_id", c.userID), zap.String("device_id", c.deviceID), zap.Error(err))
		c.close(ctx)
		return
	}
	c.sub = sub

	// Register in Redis after NATS subscription is active.
	if !c.authorized(ctx) || c.rdb.Set(ctx, connKey, c.owner, heartbeatTTL).Err() != nil {
		c.close(ctx)
		return
	}

	kxlog.Info("ws connected",
		zap.Int32("user_id", c.userID),
		zap.String("device_id", c.deviceID),
		zap.Bool("is_agent", c.isAgent),
	)

	// Read loop.
	go c.readLoop(ctx)

	<-ctx.Done()
	c.close(ctx)
}

func (c *Conn) readLoop(ctx context.Context) {
	defer c.cancel()
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			kxlog.Info("ws disconnected",
				zap.Int32("user_id", c.userID),
				zap.String("device_id", c.deviceID),
				zap.Error(err),
			)
			return
		}

		var frame apiv1.ClientFrame
		if err := proto.Unmarshal(data, &frame); err != nil {
			c.sendError(ctx, kxerr.ErrInvalidFrame, "invalid frame", false)
			continue
		}

		kxlog.Debug("ws recv client frame",
			zap.Int32("user_id", c.userID),
			zap.String("device_id", c.deviceID),
			infra.ProtoType("frame", &frame),
		)

		switch frame.Type {
		case apiv1.ClientFrameType_CLIENT_FRAME_TYPE_HEARTBEAT_PING:
			c.handleHeartbeat(ctx, frame.RequestId)
		default:
			c.sendError(ctx, kxerr.ErrInvalidFrame, "unexpected frame type", false)
		}
	}
}

func (c *Conn) handleHeartbeat(ctx context.Context, requestID int64) {
	if !c.authorized(ctx) {
		c.sendError(ctx, kxerr.ErrInvalidToken, "session expired", true)
		c.cancel()
		return
	}
	if !c.renewLease(ctx) {
		c.cancel()
		return
	}
	resp := &apiv1.ServerFrame{
		RequestId: requestID,
		Type:      apiv1.ServerFrameType_SERVER_FRAME_TYPE_HEARTBEAT_PONG,
		Payload: &apiv1.ServerFrame_HeartbeatPong{
			HeartbeatPong: &apiv1.HeartbeatPong{ServerTime: time.Now().UnixMilli()},
		},
	}
	_ = c.send(ctx, resp)
}

func (c *Conn) handlePush(msg *nats.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var event natsv1.OnlinePushEvent
	if err := proto.Unmarshal(msg.Data, &event); err != nil {
		kxlog.Warn("ws push unmarshal failed", zap.Int32("user_id", c.userID), zap.Error(err))
		_ = msg.Ack()
		return
	}

	kxlog.Debug("conn received push",
		zap.Int32("user_id", c.userID),
		zap.String("device_id", c.deviceID),
	)

	if kick := event.GetKick(); kick != nil {
		if c.matchesKick(kick.SessionId) {
			c.sendError(ctx, kxerr.ErrConnectionReplaced, "session revoked", true)
			c.cancel()
		}
		_ = msg.Ack()
		return
	}
	if !c.authorized(ctx) {
		_ = msg.Ack()
		c.cancel()
		return
	}
	if c.isAgent {
		envelope := event.GetSnUpdate().GetMessageEnvelope()
		if envelope == nil {
			envelope = event.GetNonSnUpdate().GetMessageEnvelope()
		}
		ok, err := storage.AgentVisible(ctx, c.grants, c.userID, envelope)
		if err != nil {
			_ = msg.Nak()
			return
		}
		if !ok {
			_ = msg.Ack()
			return
		}
	}
	switch p := event.Payload.(type) {
	case *natsv1.OnlinePushEvent_SnUpdate:
		frame := &apiv1.ServerFrame{
			Type: apiv1.ServerFrameType_SERVER_FRAME_TYPE_UPDATE,
			Payload: &apiv1.ServerFrame_Update{
				Update: &apiv1.Update{
					Users:  event.RelatedUsers,
					Groups: event.RelatedGroups,
					Update: &apiv1.Update_SnUpdate{SnUpdate: p.SnUpdate},
				},
			},
		}
		if err := c.send(ctx, frame); err != nil {
			if fallbackErr := c.publishOfflineFallback(ctx, &event, p.SnUpdate); fallbackErr != nil {
				kxlog.Error("publish offline fallback",
					zap.Int32("user_id", c.userID),
					zap.String("device_id", c.deviceID),
					zap.Error(fallbackErr),
				)
			}
			c.cancel()
		}

	case *natsv1.OnlinePushEvent_NonSnUpdate:
		// All NonSnUpdate (including CardActionAnswer) goes through
		// SERVER_FRAME_TYPE_UPDATE uniformly — no special-casing.
		frame := &apiv1.ServerFrame{
			Type: apiv1.ServerFrameType_SERVER_FRAME_TYPE_UPDATE,
			Payload: &apiv1.ServerFrame_Update{
				Update: &apiv1.Update{
					Users:  event.RelatedUsers,
					Groups: event.RelatedGroups,
					Update: &apiv1.Update_NonSnUpdate{NonSnUpdate: p.NonSnUpdate},
				},
			},
		}
		_ = c.send(ctx, frame)

	}

	_ = msg.Ack()
}

func (c *Conn) publishOfflineFallback(ctx context.Context, event *natsv1.OnlinePushEvent, update *sharedv1.SnUpdate) error {
	if event.PushToken == nil || event.PushToken.Token == "" ||
		event.PushToken.Platform != sharedv1.PushPlatform_PUSH_PLATFORM_FCM {
		return nil
	}
	return c.pub.PublishOfflinePush(ctx, event.UserId, event.DeviceId, &natsv1.OfflinePushEvent{
		DeviceId:               event.DeviceId,
		RecipientId:            event.UserId,
		PushToken:              event.PushToken,
		Update:                 update,
		RelatedUsers:           event.RelatedUsers,
		RelatedGroups:          event.RelatedGroups,
		NotificationSuppressed: event.NotificationSuppressed,
	})
}

func (c *Conn) send(ctx context.Context, frame *apiv1.ServerFrame) error {
	data, err := proto.Marshal(frame)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ws.Write(ctx, websocket.MessageBinary, data); err != nil {
		kxlog.Warn("ws write failed",
			zap.Int32("user_id", c.userID),
			zap.String("device_id", c.deviceID),
			infra.ProtoType("frame", frame),
			zap.Error(err),
		)
		return err
	}
	kxlog.Debug("ws send server frame",
		zap.Int32("user_id", c.userID),
		zap.String("device_id", c.deviceID),
		infra.ProtoType("frame", frame),
	)
	return nil
}

func (c *Conn) sendError(ctx context.Context, xerrErr *kxerr.Error, message string, fatal bool) {
	frame := &apiv1.ServerFrame{
		Type: apiv1.ServerFrameType_SERVER_FRAME_TYPE_ERROR,
		Payload: &apiv1.ServerFrame_Error{
			Error: &apiv1.GatewayErrorFrame{
				Error: &sharedv1.ErrorDetail{
					ErrorCode: xerrErr.Code,
					ErrorName: xerrErr.Name,
					Metadata:  map[string]string{"message": message},
				},
				Fatal: fatal,
			},
		},
	}
	_ = c.send(ctx, frame)
}

func (c *Conn) close(ctx context.Context) {
	kxlog.Info("ws closing",
		zap.Int32("user_id", c.userID),
		zap.String("device_id", c.deviceID),
		zap.Bool("is_agent", c.isAgent),
	)
	if c.sub != nil {
		_ = c.sub.Unsubscribe()
	}
	c.releaseLease(ctx)
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}
