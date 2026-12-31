package gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-x/kxlog"
	"net"
	"net/http"
	"strings"

	"github.com/coder/websocket"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// Handler handles WebSocket connections for both users and agents.
// Authentication is dispatched by token prefix: kxs_ → SessionLookup
// (user session), kxa_ → AgentTokenLookup (agent token).
type Handler struct {
	Grants         *pgxpool.Pool
	rdb            redis.UniversalClient
	js             nats.JetStreamContext
	pub            *infra.Publisher
	session        SessionLookup
	agentAuth      AgentTokenLookup
	originPatterns []string
}

// NewHandler creates a new unified Gateway WebSocket handler.
func NewHandler(rdb redis.UniversalClient, js nats.JetStreamContext, pub *infra.Publisher, session SessionLookup, agentAuth AgentTokenLookup, originPatterns []string) *Handler {
	return &Handler{rdb: rdb, js: js, pub: pub, session: session, agentAuth: agentAuth, originPatterns: originPatterns}
}

// ServeHTTP upgrades the HTTP connection to WebSocket and handles
// the connection lifecycle for both users and agents.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: h.originPatterns,
	})
	if err != nil {
		return
	}

	ctx := r.Context()

	// Wait for AuthRequest within timeout.
	authCtx, authCancel := context.WithTimeout(ctx, authTimeout)
	defer authCancel()

	userID, deviceID, tokenHash, sessionID, isAgent, ok := h.authenticate(authCtx, ws, r)
	if !ok {
		_ = ws.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}

	if isAgent {
		kxlog.Info("agent authenticated", zap.Int32("agent_user_id", userID))
	} else {
		kxlog.Info("client authenticated",
			zap.Int32("user_id", userID),
			zap.String("device_id", deviceID),
		)
	}

	conn := newConn(ws, userID, deviceID, tokenHash, sessionID, h.session, isAgent, h.rdb, h.js, h.pub)
	conn.grants = h.Grants
	conn.start(ctx)
}

func (h *Handler) authenticate(ctx context.Context, ws *websocket.Conn, r *http.Request) (int32, string, string, string, bool, bool) {
	_, data, err := ws.Read(ctx)
	if err != nil {
		return 0, "", "", "", false, false
	}

	var frame apiv1.ClientFrame
	if err := proto.Unmarshal(data, &frame); err != nil {
		sendAuthResponse(ctx, ws, 0, false, 0, kxerr.ErrInvalidFrame, "invalid frame")
		return 0, "", "", "", false, false
	}

	if frame.Type != apiv1.ClientFrameType_CLIENT_FRAME_TYPE_AUTH_REQUEST {
		sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrInvalidFrame, "expected auth request")
		return 0, "", "", "", false, false
	}

	authReq := frame.GetAuthRequest()
	if authReq == nil || authReq.Token == "" {
		sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrInvalidToken, "missing token")
		return 0, "", "", "", false, false
	}

	token := authReq.Token

	// Dispatch by token prefix.
	if len(token) >= 4 {
		switch token[:4] {
		case "kxs_":
			// User session token.
			tokenHash := hashToken(token)
			id, err := h.session.Lookup(ctx, tokenHash)
			if err != nil {
				sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrInvalidToken, "invalid token")
				return 0, "", "", "", false, false
			}
			sendAuthResponse(ctx, ws, frame.RequestId, true, id.UserID, nil, "")
			return id.UserID, id.DeviceID, tokenHash, id.SessionID, false, true

		case "kxa_":
			// Agent token.
			tokenHash := hashToken(token)
			cfg, err := h.agentAuth.LookupByTokenHash(ctx, tokenHash)
			if err != nil || cfg == nil {
				sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrInvalidToken, "invalid token")
				return 0, "", "", "", false, false
			}
			if cfg.Status != sharedv1.AgentStatus_AGENT_STATUS_ACTIVE {
				sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrAgentDeleted, "agent deleted")
				return 0, "", "", "", false, false
			}
			if cfg.DeliveryMode != sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET {
				sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrDeliveryModeMismatch, "delivery mode is not WEBSOCKET")
				return 0, "", "", "", false, false
			}
			if len(cfg.IPWhitelist) > 0 {
				clientIP := extractClientIP(r)
				if !isIPAllowed(clientIP, cfg.IPWhitelist) {
					sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrIPNotAllowed, "IP not allowed")
					return 0, "", "", "", false, false
				}
			}
			sendAuthResponse(ctx, ws, frame.RequestId, true, cfg.AgentUserID, nil, "")
			return cfg.AgentUserID, "default", "", "", true, true
		}
	}

	// Unknown prefix — reject.
	sendAuthResponse(ctx, ws, frame.RequestId, false, 0, kxerr.ErrInvalidToken, "invalid token prefix")
	return 0, "", "", "", false, false
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", h)
}

// extractClientIP returns the client's IP address from the request,
// preferring X-Forwarded-For when behind a reverse proxy.
func extractClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.SplitN(xff, ",", 2)
		return strings.TrimSpace(parts[0])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// isIPAllowed checks whether clientIP matches any entry in the whitelist.
// Entries can be exact IPs or CIDR ranges.
func isIPAllowed(clientIP string, whitelist []string) bool {
	for _, allowed := range whitelist {
		if clientIP == allowed {
			return true
		}
		_, cidr, err := net.ParseCIDR(allowed)
		if err == nil && cidr.Contains(net.ParseIP(clientIP)) {
			return true
		}
	}
	return false
}

// sendAuthResponse sends the authentication result to the client.
// GatewayAuthResponse now uses ErrorDetail for error information.
func sendAuthResponse(ctx context.Context, ws *websocket.Conn, requestID int64, success bool, userID int32, xerrErr *kxerr.Error, errMsg string) {
	authResp := &apiv1.GatewayAuthResponse{
		Success: success,
		UserId:  userID,
	}
	if xerrErr != nil {
		authResp.Error = &sharedv1.ErrorDetail{
			ErrorCode: xerrErr.Code,
			ErrorName: xerrErr.Name,
			Metadata:  map[string]string{"message": errMsg},
		}
	}
	resp := &apiv1.ServerFrame{
		RequestId: requestID,
		Type:      apiv1.ServerFrameType_SERVER_FRAME_TYPE_AUTH_RESPONSE,
		Payload: &apiv1.ServerFrame_AuthResponse{
			AuthResponse: authResp,
		},
	}
	data, err := proto.Marshal(resp)
	if err != nil {
		return
	}
	_ = ws.Write(ctx, websocket.MessageBinary, data)
}
