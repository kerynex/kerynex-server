package message

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/adaptivecard/validate"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
)

const editRecallWindow = 24 * time.Hour

// Service implements message business logic.
type Service struct {
	repo      *Repository
	pub       *infra.Publisher
	callbacks CallbackStore
	agents    AgentConfigLookup
	users     UserLookup
	reactions config.ReactionConfig
}

// AgentConfigLookup provides agent delivery config for callback query routing.
type AgentConfigLookup interface {
	GetWebhookConfig(ctx context.Context, agentUserID int32) (webhookURL, secretKey string, err error)
	GetDeliveryMode(ctx context.Context, agentUserID int32) (sharedv1.AgentDeliveryMode, error)
}

// UserLookup resolves user info for event enrichment.
type UserLookup interface {
	FindUserInfoByID(ctx context.Context, userID int32) (*sharedv1.UserInfo, error)
}

// NewService creates a new message service.
func NewService(repo *Repository, pub *infra.Publisher, callbacks CallbackStore, agents AgentConfigLookup, users UserLookup) *Service {
	return &Service{repo: repo, pub: pub, callbacks: callbacks, agents: agents, users: users, reactions: (config.ClientConfig{}).ReactionSettings()}
}

// SetReactionConfig applies the same configuration exposed by GetClientConfig.
func (s *Service) SetReactionConfig(cfg config.ReactionConfig) { s.reactions = cfg }

// authorizeContent limits writes to client-authored message types. Check both
// the discriminator and its payload so edits cannot introduce server events.
func authorizeContent(body *sharedv1.MessageBody, allowStream bool) error {
	switch body.GetType() {
	case sharedv1.MessageType_MESSAGE_TYPE_UNSPECIFIED, sharedv1.MessageType_MESSAGE_TYPE_GROUP, sharedv1.MessageType_MESSAGE_TYPE_RECALLED:
		return kxerr.ErrInvalidMessageType
	case sharedv1.MessageType_MESSAGE_TYPE_TEXT:
		if body.GetText() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_MARKDOWN:
		if body.GetMarkdown() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_IMAGE:
		if body.GetImage() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_FILE:
		if body.GetFile() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_AUDIO:
		if body.GetAudio() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_VIDEO:
		if body.GetVideo() != nil {
			return nil
		}
	case sharedv1.MessageType_MESSAGE_TYPE_STREAM:
		if stream := body.GetStream(); allowStream && stream != nil {
			// An empty stream submitted through SendMessage starts a new stream.
			if stream.Phase == sharedv1.StreamPhase_STREAM_PHASE_UNSPECIFIED {
				stream.Phase = sharedv1.StreamPhase_STREAM_PHASE_START
			}
			if stream.Phase == sharedv1.StreamPhase_STREAM_PHASE_START {
				return nil
			}
		}
	case sharedv1.MessageType_MESSAGE_TYPE_CARD:
		if card := body.GetCard(); card != nil {
			if err := validate.ValidateJSON(card.CardJson); err != nil {
				return kxerr.ErrInvalidCardContent
			}
			return nil
		}
	}
	return kxerr.ErrInvalidMessageType
}

func (c sendClaim) receipt() *apiv1.SendMessageResponse {
	res := &apiv1.SendMessageResponse{MessageId: c.messageID, CreatedAt: c.createdAt}
	if c.rootID > 0 {
		res.ThreadRootId = &c.rootID
	}
	return res
}

func (s *Service) SendMessage(ctx context.Context, userID int32, req *SendMessageParams) (*apiv1.SendMessageResponse, error) {
	if err := s.repo.checkSending(ctx, userID); err != nil {
		return nil, err
	}
	if err := authorizeContent(req.Body, req.AgentSend); err != nil {
		return nil, err
	}

	// Membership check.
	ok, err := s.repo.CanSend(ctx, req.ConversationID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, kxerr.ErrNotConversationMember
	}

	ids := attachmentIDs(req.Body)
	if len(ids) > 0 {
		if err := s.repo.checkFiles(ctx, userID, ids); err != nil {
			return nil, err
		}
	}
	claim, err := s.repo.claimSend(ctx, userID, req.ConversationID, req.ClientMessageID)
	if err != nil {
		return nil, err
	}
	if claim.messageID > 0 {
		return claim.receipt(), nil
	}
	defer func() {
		if err := s.repo.finishSend(ctx, claim); err != nil {
			kxlog.Warn("finalize send reservation", zap.Error(err))
		}
	}()
	var parent *sharedv1.ReplyContext
	if req.ReplyToMessageID != nil {
		target, err := s.repo.visibleMessage(ctx, userID, req.ConversationID, *req.ReplyToMessageID)
		if err != nil {
			return nil, err
		}
		if target == nil {
			return nil, kxerr.ErrMessageNotFound
		}
		if target.Body.GetType() == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
			return nil, kxerr.ErrMessageAlreadyRecalled
		}
		parent = &sharedv1.ReplyContext{MessageId: target.MessageId}
		claim.rootID = target.GetThreadRootId()
		if claim.rootID == 0 {
			if target.ReplyTo != nil {
				return nil, fmt.Errorf("reply has no thread root: migration incomplete")
			}
			claim.rootID = target.MessageId
		}
	}
	msgID, now := req.reservedID, req.reservedAt
	if msgID == 0 {
		msgID, err = s.repo.AllocateMessageID(ctx, req.ConversationID)
		if err != nil {
			return nil, err
		}
		now = time.Now().UnixMilli()
	}
	env := &sharedv1.MessageEnvelope{
		MessageId:       msgID,
		ConversationId:  req.ConversationID,
		SenderId:        userID,
		CreatedAt:       now,
		Body:            req.Body,
		ReplyTo:         parent,
		Metadata:        map[string]string{},
		ClientMessageId: req.ClientMessageID,
	}

	if parent != nil {
		env.ThreadRootId = &claim.rootID
	}
	if len(ids) > 0 {
		if err := s.repo.linkFiles(ctx, userID, req.ConversationID, msgID, ids); err != nil {
			return nil, err
		}
	}
	// Publish to NATS for Sync to persist and fan out.
	event := &natsv1.MessageEvent{
		ConversationId: req.ConversationID,
		Envelope:       env,
	}

	kxlog.Debug("server: publishing message",
		zap.Int32("sender_id", userID),
		zap.Int64("conversation_id", req.ConversationID),
		zap.Int64("message_id", msgID),
		infra.ProtoType("event", event),
	)

	publish := s.pub.PublishMessage
	if req.reservedID != 0 {
		publish = s.pub.PublishReservedReply
	}
	if err := publish(ctx, req.ConversationID, event); err != nil {
		return nil, fmt.Errorf("publish message event: %w", err)
	}

	claim.messageID, claim.createdAt = msgID, now
	return claim.receipt(), nil
}

// SendMessageParams holds the parameters for SendMessage.
type SendMessageParams struct {
	// Only the durable follow-up queue may supply an existing reservation.
	reservedID, reservedAt int64
	ClientMessageID        int64
	ConversationID         int64
	Body                   *sharedv1.MessageBody
	ReplyToMessageID       *int64
	AgentSend              bool
}

func (s *Service) EditMessage(ctx context.Context, userID int32, conversationID, messageID int64, newBody *sharedv1.MessageBody) (int64, error) {
	msg, err := s.repo.GetMessage(ctx, conversationID, messageID)
	if err != nil {
		return 0, err
	}
	if msg == nil {
		return 0, kxerr.ErrMessageNotFound
	}
	if msg.SenderId != userID {
		return 0, kxerr.ErrNotMessageSender
	}
	if msg.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
		return 0, kxerr.ErrMessageAlreadyRecalled
	}
	if msg.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP {
		return 0, kxerr.ErrInvalidMessageType
	}
	if time.Now().UnixMilli()-msg.CreatedAt > editRecallWindow.Milliseconds() {
		return 0, kxerr.ErrRecallTimeout
	}
	// The durable recall can precede its projection into the message store.
	var recalled bool
	if err := s.repo.pg.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM message_reaction_state
 WHERE conversation_id=$1 AND message_id=$2 AND closed)`, conversationID, messageID).Scan(&recalled); err != nil {
		return 0, err
	}
	if recalled {
		return 0, kxerr.ErrMessageAlreadyRecalled
	}
	if newBody.Type != msg.Body.Type || !slices.Equal(attachmentIDs(newBody), attachmentIDs(msg.Body)) {
		return 0, kxerr.ErrMessageTypeMismatch
	}

	// Streams change through their dedicated operations.
	if err := authorizeContent(newBody, false); err != nil {
		return 0, err
	}

	now := time.Now().UnixMilli()
	if err := s.repo.checkSending(ctx, userID); err != nil {
		return 0, err
	}
	if _, err = s.repo.pg.Exec(ctx, "DELETE FROM agent_grants WHERE conversation_id=$1 AND message_id=$2", conversationID, messageID); err != nil {
		return 0, err
	}
	msg.Body = newBody
	msg.UpdatedAt = &now
	msg.Edited = true

	event := &natsv1.MessageEvent{
		ConversationId: conversationID,
		Envelope:       msg,
	}
	if err := s.pub.PublishMessage(ctx, conversationID, event); err != nil {
		return 0, fmt.Errorf("publish edit event: %w", err)
	}
	return now, nil
}

func (s *Service) RecallMessage(ctx context.Context, userID int32, conversationID, messageID int64) error {
	msg, err := s.repo.GetMessage(ctx, conversationID, messageID)
	if err != nil {
		return err
	}
	if msg == nil {
		return kxerr.ErrMessageNotFound
	}
	if msg.SenderId != userID {
		return kxerr.ErrNotMessageSender
	}
	if msg.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
		return kxerr.ErrMessageAlreadyRecalled
	}
	if msg.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP {
		return kxerr.ErrInvalidMessageType
	}
	if time.Now().UnixMilli()-msg.CreatedAt > editRecallWindow.Milliseconds() {
		return kxerr.ErrRecallTimeout
	}

	now := time.Now().UnixMilli()
	msg.Body = &sharedv1.MessageBody{
		Type: sharedv1.MessageType_MESSAGE_TYPE_RECALLED,
		Content: &sharedv1.MessageBody_Recalled{
			Recalled: &sharedv1.RecalledContent{},
		},
	}
	msg.UpdatedAt = &now

	event := &natsv1.MessageEvent{
		ConversationId: conversationID,
		Envelope:       msg,
	}
	rows, err := s.repo.pg.Query(ctx, "DELETE FROM agent_grants WHERE conversation_id=$1 AND message_id=$2 RETURNING agent_id,expires_at>now()", conversationID, messageID)
	if err != nil {
		return err
	}
	var agents []int32
	for rows.Next() {
		var target int32
		var active bool
		if err := rows.Scan(&target, &active); err != nil {
			rows.Close()
			return err
		}
		if active {
			agents = append(agents, target)
		}
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	if err = s.queueRecall(ctx, event); err != nil {
		return err
	}
	for _, target := range agents {
		tombstone := &sharedv1.MessageEnvelope{ConversationId: conversationID, MessageId: messageID, SenderId: userID, CreatedAt: msg.CreatedAt, UpdatedAt: &now, Body: msg.Body}
		_ = s.pub.PublishUpdate(ctx, target, &natsv1.UpdateEvent{UserId: target, Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: tombstone}}})
	}
	return nil
}

func (s *Service) DeleteMessages(ctx context.Context, userID int32, conversationID int64, messageIDs []int64) (int32, error) {
	ok, err := s.repo.CanRead(ctx, conversationID, userID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, kxerr.ErrNotConversationMember
	}

	if _, err = s.repo.pg.Exec(ctx, "DELETE FROM agent_grants WHERE owner_id=$1 AND conversation_id=$2 AND message_id=ANY($3)", userID, conversationID, messageIDs); err != nil {
		return 0, err
	}
	count, err := s.repo.DeleteUserMessages(ctx, userID, conversationID, messageIDs)
	if err != nil {
		return 0, err
	}

	// Publish MessageDeletedEvent for multi-device sync.
	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{
			Update: &sharedv1.SnUpdate_MessageDeleted{
				MessageDeleted: &sharedv1.MessageDeletedEvent{
					ConversationId: conversationID,
					MessageIds:     messageIDs,
				},
			},
		},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish MessageDeletedEvent", zap.Error(err))
	}

	return count, nil
}

func (s *Service) DeleteHistory(ctx context.Context, userID int32, conversationID, upToMessageID int64) error {
	ok, err := s.repo.CanRead(ctx, conversationID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return kxerr.ErrNotConversationMember
	}

	if _, err = s.repo.pg.Exec(ctx, "DELETE FROM agent_grants WHERE owner_id=$1 AND conversation_id=$2 AND message_id<=$3", userID, conversationID, upToMessageID); err != nil {
		return err
	}
	if err := s.repo.DeleteUserHistory(ctx, userID, conversationID, upToMessageID); err != nil {
		return err
	}

	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{
			Update: &sharedv1.SnUpdate_MessageDeleted{
				MessageDeleted: &sharedv1.MessageDeletedEvent{
					ConversationId: conversationID,
					UpToMessageId:  upToMessageID,
				},
			},
		},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish MessageDeletedEvent", zap.Error(err))
	}

	return nil
}

func (s *Service) GetMessage(ctx context.Context, userID int32, conversationID, messageID int64) (*sharedv1.MessageEnvelope, error) {
	ok, err := s.repo.CanRead(ctx, conversationID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, kxerr.ErrNotConversationMember
	}

	msg, err := s.repo.visibleMessage(ctx, userID, conversationID, messageID)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, kxerr.ErrMessageNotFound
	}

	// Stream message DELTA phase lazy check.
	if sc := msg.Body.GetStream(); sc != nil && sc.Phase == sharedv1.StreamPhase_STREAM_PHASE_DELTA {
		bufKey := fmt.Sprintf("stream_buf:%d:%d", conversationID, messageID)
		accumulated, redisErr := s.repo.rdb.Get(ctx, bufKey).Result()
		if redisErr != nil {
			// Buffer gone — stream died without END/ERROR. Mark as ERROR.
			sc.Phase = sharedv1.StreamPhase_STREAM_PHASE_ERROR
			sc.ErrorMessage = "stream interrupted"
		} else {
			sc.AccumulatedText = accumulated
		}
	}

	if err := s.hydrateMessages(ctx, userID, conversationID, []*sharedv1.MessageEnvelope{msg}); err != nil {
		return nil, err
	}
	return msg, nil
}

func (s *Service) GetMessageHistory(ctx context.Context, userID int32, conversationID int64, beforeID, afterID *int64, limit int) ([]*sharedv1.MessageEnvelope, bool, error) {
	ok, err := s.repo.CanRead(ctx, conversationID, userID)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, kxerr.ErrNotConversationMember
	}

	if limit <= 0 {
		limit = 50
	}
	messages, err := s.repo.GetMessageHistory(ctx, userID, conversationID, beforeID, afterID, limit)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(messages) > limit
	if hasMore {
		messages = messages[:limit]
	}
	if err := s.hydrateMessages(ctx, userID, conversationID, messages); err != nil {
		return nil, false, err
	}
	return messages, hasMore, nil
}

func (s *Service) SubmitCardAction(ctx context.Context, userID int32, conversationID, messageID int64, actionData, verb string) (string, error) {
	ok, err := s.repo.CanRead(ctx, conversationID, userID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", kxerr.ErrNotConversationMember
	}

	msg, err := s.repo.GetMessage(ctx, conversationID, messageID)
	if err != nil {
		return "", err
	}
	if msg == nil {
		return "", kxerr.ErrMessageNotFound
	}
	if msg.Body.Type != sharedv1.MessageType_MESSAGE_TYPE_CARD {
		return "", kxerr.ErrNotCardMessage
	}

	agentUserID := msg.SenderId
	deliveryMode, err := s.agents.GetDeliveryMode(ctx, agentUserID)
	if err != nil {
		return "", fmt.Errorf("get delivery mode: %w", err)
	}

	actionID, err := generateCallbackID()
	if err != nil {
		return "", err
	}

	if err := s.callbacks.SaveCallback(ctx, conversationID, messageID, actionID, userID); err != nil {
		return "", fmt.Errorf("save card action context: %w", err)
	}

	// Construct NonSnUpdate with CardActionPayload.
	nonSnUpdate := &sharedv1.NonSnUpdate{
		Update: &sharedv1.NonSnUpdate_CardAction{
			CardAction: &sharedv1.CardActionPayload{
				ActionId:       actionID,
				SenderId:       userID,
				ConversationId: conversationID,
				MessageId:      messageID,
				ActionData:     actionData,
				Verb:           verb,
			},
		},
	}

	var relatedUsers []*sharedv1.UserInfo
	if ui, err := s.users.FindUserInfoByID(ctx, userID); err == nil && ui != nil {
		relatedUsers = []*sharedv1.UserInfo{ui}
	}

	if deliveryMode == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET {
		// WebSocket agent: publish OnlinePushEvent to push.online.{agent_uid}.default.
		event := &natsv1.OnlinePushEvent{
			DeviceId:     "default",
			UserId:       agentUserID,
			RelatedUsers: relatedUsers,
			Payload:      &natsv1.OnlinePushEvent_NonSnUpdate{NonSnUpdate: nonSnUpdate},
		}
		if err := s.pub.PublishOnlinePush(ctx, agentUserID, "default", event); err != nil {
			s.callbacks.DeleteCallback(ctx, conversationID, messageID, actionID) //nolint:errcheck
			return "", fmt.Errorf("publish card action (ws): %w", err)
		}
	} else {
		// Webhook agent: publish AgentPushEvent to push.agent.{agent_uid}.
		webhookURL, secretKey, err := s.agents.GetWebhookConfig(ctx, agentUserID)
		if err != nil {
			s.callbacks.DeleteCallback(ctx, conversationID, messageID, actionID) //nolint:errcheck
			return "", fmt.Errorf("get webhook config: %w", err)
		}
		if webhookURL == "" {
			s.callbacks.DeleteCallback(ctx, conversationID, messageID, actionID) //nolint:errcheck
			return "", kxerr.ErrWebhookNotConfigured
		}
		event := &natsv1.AgentPushEvent{
			AgentUserId:  agentUserID,
			WebhookUrl:   webhookURL,
			SecretKey:    secretKey,
			Update:       &natsv1.AgentPushEvent_NonSnUpdate{NonSnUpdate: nonSnUpdate},
			RelatedUsers: relatedUsers,
		}
		if err := s.pub.PublishAgentPush(ctx, agentUserID, event); err != nil {
			s.callbacks.DeleteCallback(ctx, conversationID, messageID, actionID) //nolint:errcheck
			return "", fmt.Errorf("publish card action: %w", err)
		}
	}

	return actionID, nil
}

func (s *Service) AnswerCardAction(ctx context.Context, agentUserID int32, conversationID, messageID int64, actionID string, text *string, showAlert bool) error {
	userID, err := s.callbacks.GetCallback(ctx, conversationID, messageID, actionID)
	if err != nil {
		return kxerr.ErrCardActionExpired
	}

	s.callbacks.DeleteCallback(ctx, conversationID, messageID, actionID) //nolint:errcheck

	if text == nil || *text == "" {
		return nil
	}

	devices, err := s.repo.ListOnlineDevices(ctx, userID)
	if err != nil {
		return fmt.Errorf("list online devices: %w", err)
	}

	answer := &sharedv1.NonSnUpdate{
		Update: &sharedv1.NonSnUpdate_CardActionAnswer{
			CardActionAnswer: &sharedv1.CardActionAnswer{
				ActionId:       actionID,
				ConversationId: conversationID,
				MessageId:      messageID,
				AgentUserId:    agentUserID,
				Text:           *text,
				ShowAlert:      showAlert,
			},
		},
	}
	for _, deviceID := range devices {
		pushEvent := &natsv1.OnlinePushEvent{
			DeviceId: deviceID,
			UserId:   userID,
			Payload:  &natsv1.OnlinePushEvent_NonSnUpdate{NonSnUpdate: answer},
		}
		if err := s.pub.PublishOnlinePush(ctx, userID, deviceID, pushEvent); err != nil {
			kxlog.Warn("publish card action answer", zap.String("device_id", deviceID), zap.Error(err))
		}
	}
	return nil
}

func contentPreview(body *sharedv1.MessageBody) string {
	if body == nil {
		return ""
	}
	var text string
	switch c := body.Content.(type) {
	case *sharedv1.MessageBody_Text:
		text = c.Text.Text
	case *sharedv1.MessageBody_Markdown:
		text = c.Markdown.RawMarkdown
	case *sharedv1.MessageBody_Stream:
		text = c.Stream.AccumulatedText
	case *sharedv1.MessageBody_Image:
		return "[image]"
	case *sharedv1.MessageBody_Audio:
		return "[audio]"
	case *sharedv1.MessageBody_Video:
		return "[video]"
	case *sharedv1.MessageBody_File:
		text = c.File.Filename
	case *sharedv1.MessageBody_Card:
		ft := c.Card.FallbackText
		if ft == "" {
			return "[Card]"
		}
		r := []rune(ft)
		if len(r) > 100 {
			return string(r[:100])
		}
		return ft
	case *sharedv1.MessageBody_Recalled:
		return "[recalled]"
	default:
		return ""
	}
	r := []rune(text)
	if len(r) > 100 {
		return string(r[:100])
	}
	return text
}

func generateCallbackID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate callback id: %w", err)
	}
	return hex.EncodeToString(b), nil
}
