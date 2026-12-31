package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/storage"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// UpdateConsumer consumes UpdateEvent from the UPDATES stream,
// assigns sn, persists to user_updates, and routes pushes to
// online/offline/agent channels.

const (
	updateMaxDeliver = 10
	updateAckWait    = 60 * time.Second
)

type UpdateConsumer struct {
	updates *UpdateRepo
	devices *DeviceRepo
	agents  AgentConfigLookup
	users   UserInfoLookup
	groups  GroupInfoLookup
	pub     *infra.Publisher
	sub     *nats.Subscription
}

// AgentConfigLookup provides agent delivery configuration for push routing.
type AgentConfigLookup interface {
	GetAgentConfig(ctx context.Context, agentUserID int32) (*AgentConfig, error)
}

// AgentConfig contains delivery routing configuration for an agent.
type AgentConfig struct {
	DeliveryMode sharedv1.AgentDeliveryMode
	WebhookURL   string
	SecretKey    string
}

// NewUpdateConsumer creates a new UPDATES stream consumer.
func NewUpdateConsumer(
	updates *UpdateRepo,
	devices *DeviceRepo,
	agents AgentConfigLookup,
	users UserInfoLookup,
	groups GroupInfoLookup,
	pub *infra.Publisher,
) *UpdateConsumer {
	return &UpdateConsumer{
		updates: updates,
		devices: devices,
		agents:  agents,
		users:   users,
		groups:  groups,
		pub:     pub,
	}
}

// Start subscribes to the UPDATES stream with a durable consumer group.
func (c *UpdateConsumer) Start(js nats.JetStreamContext) error {
	window, err := deliveryWindow(js, "UPDATES", "sync-updates")
	if err != nil {
		return err
	}
	sub, err := js.QueueSubscribe(
		"update.>",
		"sync-updates",
		c.handle,
		nats.Durable("sync-updates"),
		nats.ManualAck(),
		nats.MaxAckPending(window),
		nats.MaxDeliver(updateMaxDeliver),
		nats.AckWait(updateAckWait),
	)
	if err != nil {
		return fmt.Errorf("subscribe update.>: %w", err)
	}
	c.sub = sub
	return nil
}

// Stop unsubscribes from the UPDATES stream.
func (c *UpdateConsumer) Stop() error {
	if c.sub != nil {
		return c.sub.Drain()
	}
	return nil
}

func (c *UpdateConsumer) handle(msg *nats.Msg) {
	ctx := context.Background()

	meta, _ := msg.Metadata()
	var numDelivered uint64
	if meta != nil {
		numDelivered = meta.NumDelivered
	}

	if numDelivered >= updateMaxDeliver {
		kxlog.Error("update consumer: max delivery reached, discarding",
			zap.Uint64("num_delivered", numDelivered),
		)
		_ = msg.Ack()
		return
	}

	var event natsv1.UpdateEvent
	if err := proto.Unmarshal(msg.Data, &event); err != nil {
		kxlog.Error("update consumer: unmarshal failed", zap.Error(err))
		_ = msg.Ack()
		return
	}

	kxlog.Info("update consumer: received",
		zap.Int32("user_id", event.UserId),
		zap.Uint64("num_delivered", numDelivered),
		infra.ProtoType("event", &event),
	)

	if err := c.processUpdate(ctx, &event); err != nil {
		kxlog.Error("process UpdateEvent",
			zap.Int32("user_id", event.UserId),
			zap.Error(err),
		)
		_ = msg.Nak()
		return
	}

	_ = msg.Ack()
}

func (c *UpdateConsumer) processUpdate(ctx context.Context, event *natsv1.UpdateEvent) error {
	if event.Update == nil {
		return fmt.Errorf("nil update")
	}

	userID := event.UserId

	sender := storage.UpdateAuthor(event.Update)
	var retired, erased bool
	if err := c.devices.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND retired),EXISTS(SELECT 1 FROM users WHERE id=$2 AND retired)", userID, sender).Scan(&retired, &erased); err != nil {
		return err
	}
	if retired {
		return nil
	}
	if erased {
		storage.ScrubUpdate(event.Update, sender)
	}
	// Membership may have changed while the event was queued for delivery.
	if id := payloadGroup(event.Update); id > 0 {
		active, err := storage.ActiveGroupMember(ctx, c.devices.pool, id, userID)
		if err != nil {
			return fmt.Errorf("check queued group update: %w", err)
		}
		if !active {
			return nil
		}
	}

	if err := c.updates.Append(ctx, userID, event.Update); err != nil {
		return fmt.Errorf("append update: %w", err)
	}

	// 2. Route push based on user type and device status.
	return c.routePush(ctx, userID, event.Update)
}

func (c *UpdateConsumer) routePush(ctx context.Context, userID int32, update *sharedv1.SnUpdate) error {
	// Check if target is an Agent.
	cfg, err := c.agents.GetAgentConfig(ctx, userID)
	if err != nil {
		return fmt.Errorf("get agent config: %w", err)
	}
	if cfg != nil {
		switch cfg.DeliveryMode {
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET:
			return c.pushToAgentOnline(ctx, userID, update)
		default:
			if cfg.WebhookURL != "" {
				return c.pushToAgent(ctx, userID, cfg.WebhookURL, cfg.SecretKey, update)
			}
			kxlog.Warn("agent webhook URL not configured, skipping push",
				zap.Int32("agent_user_id", userID),
			)
			return nil
		}
	}

	// Target is a regular user — route by device.
	devices, err := c.devices.ListDevicesWithStatus(ctx, userID)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}

	kxlog.Debug("update consumer: route push",
		zap.Int32("user_id", userID),
		zap.Int("device_count", len(devices)),
	)

	// Resolve related entities for client-side rendering.
	relatedUsers, relatedGroups := c.resolveEntities(ctx, update)
	notificationSuppressed, err := c.notificationSuppressed(ctx, userID, update)
	if err != nil {
		return err
	}

	var routeErrors []error
	for _, d := range devices {
		kxlog.Debug("update consumer: device status",
			zap.Int32("user_id", userID),
			zap.String("device_id", d.DeviceID),
			zap.Bool("online", d.IsOnline),
			zap.Bool("has_push_token", d.PushToken != ""),
		)
		var pushToken *sharedv1.PushTokenInfo
		if d.PushToken != "" && d.PushPlatform != sharedv1.PushPlatform_PUSH_PLATFORM_UNSPECIFIED {
			pushToken = &sharedv1.PushTokenInfo{
				Token:    d.PushToken,
				Platform: d.PushPlatform,
			}
		}
		if d.IsOnline {
			event := &natsv1.OnlinePushEvent{
				DeviceId:               d.DeviceID,
				UserId:                 userID,
				PushToken:              pushToken,
				RelatedUsers:           relatedUsers,
				RelatedGroups:          relatedGroups,
				NotificationSuppressed: notificationSuppressed,
				Payload:                &natsv1.OnlinePushEvent_SnUpdate{SnUpdate: update},
			}
			kxlog.Debug("update consumer: publishing online push",
				zap.Int32("user_id", userID),
				zap.String("device_id", d.DeviceID),
			)
			if err := c.pub.PublishOnlinePush(ctx, userID, d.DeviceID, event); err != nil {
				routeErrors = append(routeErrors, err)
				kxlog.Error("publish online push",
					zap.String("device_id", d.DeviceID),
					zap.Error(err),
				)
			}
			continue
		}

		if pushToken == nil || pushToken.Platform != sharedv1.PushPlatform_PUSH_PLATFORM_FCM {
			continue
		}
		event := &natsv1.OfflinePushEvent{
			DeviceId:               d.DeviceID,
			RecipientId:            userID,
			PushToken:              pushToken,
			Update:                 update,
			RelatedUsers:           relatedUsers,
			RelatedGroups:          relatedGroups,
			NotificationSuppressed: notificationSuppressed,
		}
		if err := c.pub.PublishOfflinePush(ctx, userID, d.DeviceID, event); err != nil {
			routeErrors = append(routeErrors, err)
			kxlog.Error("publish offline push",
				zap.String("device_id", d.DeviceID),
				zap.Error(err),
			)
		}
	}

	return errors.Join(routeErrors...)
}

// notificationSuppressed determines whether an offline event should only wake
// the client for synchronization. Only new, non-muted messages from another
// sender and newly received friend requests produce visible notifications.
func (c *UpdateConsumer) notificationSuppressed(ctx context.Context, userID int32, update *sharedv1.SnUpdate) (bool, error) {
	switch u := update.GetUpdate().(type) {
	case *sharedv1.SnUpdate_MessageEnvelope:
		env := u.MessageEnvelope
		if env == nil || env.Body == nil || env.SenderId == userID || env.Edited {
			return true, nil
		}
		switch env.Body.Type {
		case sharedv1.MessageType_MESSAGE_TYPE_RECALLED,
			sharedv1.MessageType_MESSAGE_TYPE_GROUP:
			return true, nil
		case sharedv1.MessageType_MESSAGE_TYPE_STREAM:
			stream := env.Body.GetStream()
			if stream == nil || stream.Phase != sharedv1.StreamPhase_STREAM_PHASE_END {
				return true, nil
			}
		default:
		}
		muted, err := c.devices.IsConversationMuted(ctx, userID, env.ConversationId)
		if err != nil {
			return false, err
		}
		if muted && model.MentionsUser(env.Body, userID) {
			return false, nil
		}
		return muted, nil
	case *sharedv1.SnUpdate_MessageReactionsChanged:
		event := u.MessageReactionsChanged
		if !event.GetPresent() || event.GetActorId() == userID || event.GetMessageSenderId() != userID {
			return true, nil
		}
		return c.devices.IsConversationMuted(ctx, userID, event.GetState().GetConversationId())
	case *sharedv1.SnUpdate_FriendRequestReceived:
		return false, nil
	default:
		return true, nil
	}
}

func mentionsAll(body *sharedv1.MessageBody) bool {
	if body == nil {
		return false
	}
	var entities []*sharedv1.MessageEntity
	switch content := body.Content.(type) {
	case *sharedv1.MessageBody_Text:
		entities = content.Text.GetEntities()
	case *sharedv1.MessageBody_Markdown:
		entities = content.Markdown.GetEntities()
	}
	for _, entity := range entities {
		if mention := entity.GetMention(); mention != nil && mention.IsAll {
			return true
		}
	}
	return false
}

func (c *UpdateConsumer) pushToAgent(ctx context.Context, agentUserID int32, webhookURL, secretKey string, update *sharedv1.SnUpdate) error {
	// Resolve related entities for client-side rendering.
	relatedUsers, relatedGroups := c.resolveEntities(ctx, update)

	event := &natsv1.AgentPushEvent{
		AgentUserId:   agentUserID,
		WebhookUrl:    webhookURL,
		SecretKey:     secretKey,
		DeliveryMode:  sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK,
		Update:        &natsv1.AgentPushEvent_SnUpdate{SnUpdate: update},
		RelatedUsers:  relatedUsers,
		RelatedGroups: relatedGroups,
	}
	return c.pub.PublishAgentPush(ctx, agentUserID, event)
}

func (c *UpdateConsumer) pushToAgentOnline(ctx context.Context, agentUserID int32, update *sharedv1.SnUpdate) error {
	// Resolve related entities for client-side rendering.
	relatedUsers, relatedGroups := c.resolveEntities(ctx, update)

	// Agent WebSocket uses the same ONLINE_PUSH stream as regular users,
	// with device_id "default".
	event := &natsv1.OnlinePushEvent{
		DeviceId:      "default",
		UserId:        agentUserID,
		RelatedUsers:  relatedUsers,
		RelatedGroups: relatedGroups,
		Payload:       &natsv1.OnlinePushEvent_SnUpdate{SnUpdate: update},
	}
	return c.pub.PublishOnlinePush(ctx, agentUserID, "default", event)
}

// resolveEntities extracts related user/group IDs from an SnUpdate,
// deduplicates them, and batch-fetches their info for client-side
// rendering.
func (c *UpdateConsumer) resolveEntities(ctx context.Context, update *sharedv1.SnUpdate) ([]*sharedv1.UserInfo, []*sharedv1.GroupInfo) {
	userSet := make(map[int32]struct{})
	groupSet := make(map[int32]struct{})

	addUser := func(id int32) {
		if id != 0 {
			userSet[id] = struct{}{}
		}
	}
	addGroup := func(id int32) {
		if id != 0 {
			groupSet[id] = struct{}{}
		}
	}

	switch u := update.GetUpdate().(type) {
	case *sharedv1.SnUpdate_MessageEnvelope:
		env := u.MessageEnvelope
		addUser(env.SenderId)
		if model.ConversationType(env.ConversationId) == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
			addGroup(int32(env.ConversationId)) //nolint:gosec
		}
		if env.ReplyTo != nil {
			addUser(env.ReplyTo.SenderId)
		}
		extractMentionUserIDs(env.Body, addUser)
		// Extract user IDs and group ID from GroupContent events.
		if gc := env.Body.GetGroup(); gc != nil {
			addGroup(gc.GroupId)
			addMemberInfo := func(mi *sharedv1.MemberInfo) {
				if mi != nil {
					addUser(mi.UserId)
				}
			}
			switch e := gc.Event.(type) {
			case *sharedv1.GroupContent_MemberJoined:
				for _, mi := range e.MemberJoined.Members {
					addMemberInfo(mi)
				}
				addMemberInfo(e.MemberJoined.Inviter)
			case *sharedv1.GroupContent_MemberLeft:
				addMemberInfo(e.MemberLeft.Member)
			case *sharedv1.GroupContent_MemberRemoved:
				addMemberInfo(e.MemberRemoved.Member)
				addMemberInfo(e.MemberRemoved.Operator)
			case *sharedv1.GroupContent_GroupInfoChanged:
				addMemberInfo(e.GroupInfoChanged.Operator)
			}
		}

	case *sharedv1.SnUpdate_MessageReactionsChanged:
		addUser(u.MessageReactionsChanged.GetActorId())
		addUser(u.MessageReactionsChanged.GetMessageSenderId())
		convID := u.MessageReactionsChanged.GetState().GetConversationId()
		if model.ConversationType(convID) == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
			addGroup(int32(convID)) //nolint:gosec // Group conversation IDs originate from int32 group IDs.
		}
	case *sharedv1.SnUpdate_FriendRequestReceived:
		r := u.FriendRequestReceived.GetRequest()
		addUser(r.GetFromUserId())
		addUser(r.GetToUserId())
	case *sharedv1.SnUpdate_FriendRequestAccepted:
		r := u.FriendRequestAccepted.GetRequest()
		addUser(r.GetFromUserId())
		addUser(r.GetToUserId())
	case *sharedv1.SnUpdate_FriendRequestRejected:
		addUser(u.FriendRequestRejected.RejectorId)
	case *sharedv1.SnUpdate_FriendRequestSent:
		addUser(u.FriendRequestSent.TargetUserId)
	case *sharedv1.SnUpdate_ContactAdded:
		addUser(u.ContactAdded.PeerUserId)
	case *sharedv1.SnUpdate_ContactDeleted:
		addUser(u.ContactDeleted.PeerUserId)
	case *sharedv1.SnUpdate_ContactAliasUpdated:
		addUser(u.ContactAliasUpdated.ContactUserId)
	case *sharedv1.SnUpdate_UserBlockToggled:
		addUser(u.UserBlockToggled.TargetUserId)
	case *sharedv1.SnUpdate_UserProfileUpdated:
		addUser(u.UserProfileUpdated.UserId)
	case *sharedv1.SnUpdate_UsernameChanged:
		addUser(u.UsernameChanged.UserId)
	case *sharedv1.SnUpdate_AgentStatusChanged:
		addUser(u.AgentStatusChanged.AgentUserId)
	case *sharedv1.SnUpdate_RemovedFromGroup:
		addUser(u.RemovedFromGroup.OperatorId)
		addGroup(u.RemovedFromGroup.GroupId)
	case *sharedv1.SnUpdate_GroupDissolved:
		addUser(u.GroupDissolved.OperatorId)
		addGroup(u.GroupDissolved.GroupId)

	// Self-operation sync events — no related entities needed.
	case *sharedv1.SnUpdate_ConversationAction:
	case *sharedv1.SnUpdate_ReadReceipt:
	case *sharedv1.SnUpdate_MessageDeleted:
	}

	userIDs := make([]int32, 0, len(userSet))
	for id := range userSet {
		userIDs = append(userIDs, id)
	}
	groupIDs := make([]int32, 0, len(groupSet))
	for id := range groupSet {
		groupIDs = append(groupIDs, id)
	}

	users, err := c.users.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("resolve related users", zap.Error(err))
	}
	groups, err := c.groups.GetGroupsByIDs(ctx, groupIDs)
	if err != nil {
		kxlog.Warn("resolve related groups", zap.Error(err))
	}
	return users, groups
}

// extractMentionUserIDs extracts @mention user IDs from message body
// entities (text and markdown).
func extractMentionUserIDs(body *sharedv1.MessageBody, addUser func(int32)) {
	if body == nil {
		return
	}
	var entities []*sharedv1.MessageEntity
	switch c := body.Content.(type) {
	case *sharedv1.MessageBody_Text:
		if c.Text != nil {
			entities = c.Text.Entities
		}
	case *sharedv1.MessageBody_Markdown:
		if c.Markdown != nil {
			entities = c.Markdown.Entities
		}
	}
	for _, e := range entities {
		if m := e.GetMention(); m != nil && !m.IsAll {
			addUser(m.UserId)
		}
	}
}
