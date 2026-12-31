package conversation

import (
	"context"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"go.uber.org/zap"
)

// Service implements conversation business logic.
type Service struct {
	convs Repository
	pub   *infra.Publisher
}

// NewService creates a new conversation service.
func NewService(convs Repository, pub *infra.Publisher) *Service {
	return &Service{convs: convs, pub: pub}
}

func (s *Service) GetUserConversation(ctx context.Context, userID int32, conversationID int64) (*model.UserConversationView, error) {
	c, err := s.convs.FindByID(ctx, conversationID, userID)
	if err != nil {
		return nil, err
	}
	if c != nil {
		return c, nil
	}
	// No user_conversations record — check underlying relationship.
	ok, err := s.convs.CheckAccess(ctx, conversationID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, kxerr.ErrConversationNotFound
	}
	// User has access but conversation hasn't been created yet (no messages).
	// Return a minimal view.
	convType := model.ConversationType(conversationID)
	return &model.UserConversationView{
		ID:     conversationID,
		Type:   int16(convType), //nolint:gosec // ConversationType is 1 or 2, fits int16
		PeerID: model.ConversationPeerID(conversationID, convType, userID),
	}, nil
}

func (s *Service) ListUserConversations(ctx context.Context, userID int32, beforeTime *int64, limit int) ([]*model.UserConversationView, bool, error) {
	if limit <= 0 {
		limit = 20
	}
	convs, err := s.convs.ListByUser(ctx, userID, beforeTime, limit)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(convs) > limit
	if hasMore {
		convs = convs[:limit]
	}
	return convs, hasMore, nil
}

func (s *Service) UpdateAction(ctx context.Context, userID int32, conversationID int64, action sharedv1.ConversationActionType, clearMessages bool) error {
	// Check underlying relationship first (contact / group member).
	ok, err := s.convs.CheckAccess(ctx, conversationID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return kxerr.ErrNotConversationMember
	}

	// Ensure user_conversations record exists (upsert).
	if err := s.convs.EnsureMember(ctx, conversationID, userID); err != nil {
		return err
	}

	// Now fetch the record (guaranteed to exist after EnsureMember).
	c, err := s.convs.FindByID(ctx, conversationID, userID)
	if err != nil {
		return err
	}

	switch action {
	case sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE:
		muted := true
		if err := s.convs.UpdateAction(ctx, conversationID, userID, &muted, nil, nil); err != nil {
			return err
		}
	case sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_UNMUTE:
		muted := false
		if err := s.convs.UpdateAction(ctx, conversationID, userID, &muted, nil, nil); err != nil {
			return err
		}
	case sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_DELETE:
		deleted := true
		var maxDelMsgID *int64
		if clearMessages && c != nil {
			maxDelMsgID = &c.LastMessageID
		}
		if err := s.convs.UpdateAction(ctx, conversationID, userID, nil, &deleted, maxDelMsgID); err != nil {
			return err
		}
	default:
		// proto validate rejects UNSPECIFIED; unreachable at runtime.
	}

	// Publish ConversationActionEvent for multi-device sync.
	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{
			Update: &sharedv1.SnUpdate_ConversationAction{
				ConversationAction: &sharedv1.ConversationActionEvent{
					ConversationId: conversationID,
					Action:         action,
					ClearMessages:  clearMessages,
				},
			},
		},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish ConversationActionEvent", zap.Error(err))
	}

	return nil
}

func (s *Service) MarkAsRead(ctx context.Context, userID int32, conversationID, upToMessageID int64) error {
	position, updated, err := s.convs.UpdateLastRead(ctx, conversationID, userID, upToMessageID)
	if err != nil {
		return err
	}
	if !updated {
		// user_conversations record doesn't exist yet — check underlying relationship.
		ok, err := s.convs.CheckAccess(ctx, conversationID, userID)
		if err != nil {
			return err
		}
		if !ok {
			return kxerr.ErrNotConversationMember
		}
		// Ensure record exists and retry.
		if err := s.convs.EnsureMember(ctx, conversationID, userID); err != nil {
			return err
		}
		position, updated, err = s.convs.UpdateLastRead(ctx, conversationID, userID, upToMessageID)
		if err != nil {
			return err
		}
	}

	if !updated {
		return kxerr.ErrNotConversationMember
	}
	if position == 0 {
		return nil
	}
	// Publish the committed watermark, even on an out-of-order retry.
	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{
			Update: &sharedv1.SnUpdate_ReadReceipt{
				ReadReceipt: &sharedv1.ReadReceiptEvent{
					ConversationId:    conversationID,
					ReaderUserId:      userID,
					LastReadMessageId: position,
					ReadAt:            time.Now().UnixMilli(),
				},
			},
		},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish ReadReceiptEvent", zap.Error(err))
	}

	return nil
}
