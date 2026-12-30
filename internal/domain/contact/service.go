package contact

import (
	"context"
	"time"

	"github.com/kerynex/kerynex-x/kxlog"

	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"go.uber.org/zap"
)

// AgentChecker provides agent profile lookups needed by the contact
// module. Implemented by agent.PGRepo.
type AgentChecker interface {
	FindAgentByUserID(ctx context.Context, userID int32) (*model.AgentProfile, error)
}

// MessageIDAllocator allocates the next message_id for a conversation.
type MessageIDAllocator interface {
	AllocateMessageID(ctx context.Context, conversationID int64) (int64, error)
}

// Service implements contact business logic.
type Service struct {
	contacts Repository
	users    user.Repository
	agents   AgentChecker
	pub      *infra.Publisher
	msgAlloc MessageIDAllocator
}

// NewService creates a new contact service.
func NewService(contacts Repository, users user.Repository, agents AgentChecker, pub *infra.Publisher, msgAlloc MessageIDAllocator) *Service {
	return &Service{contacts: contacts, users: users, agents: agents, pub: pub, msgAlloc: msgAlloc}
}

// ── Friend requests ──

func (s *Service) SendFriendRequest(ctx context.Context, fromUserID, toUserID int32, message string) (int64, error) {
	if fromUserID == toUserID {
		return 0, kxerr.ErrCannotAddSelf
	}

	target, err := s.users.FindByID(ctx, toUserID)
	if err != nil {
		return 0, err
	}
	if target == nil {
		return 0, kxerr.ErrUserNotFound
	}

	if target.AccountType == sharedv1.AccountType_ACCOUNT_TYPE_AGENT {
		return 0, kxerr.ErrUsesAddContact
	}

	blocked, err := s.contacts.IsEitherBlocked(ctx, fromUserID, toUserID)
	if err != nil {
		return 0, err
	}
	if blocked {
		return 0, kxerr.ErrUserBlocked
	}

	existing, err := s.contacts.FindContact(ctx, fromUserID, toUserID)
	if err != nil {
		return 0, err
	}
	if existing != nil {
		return 0, kxerr.ErrAlreadyContacts
	}

	pending, err := s.contacts.FindPendingBetween(ctx, fromUserID, toUserID)
	if err != nil {
		return 0, err
	}
	if pending != nil {
		return 0, kxerr.ErrFriendRequestExists
	}

	id, err := s.contacts.CreateFriendRequest(ctx, fromUserID, toUserID, message)
	if err != nil {
		return 0, err
	}

	now := time.Now().UnixMilli()
	reqItem := &sharedv1.PendingRequestItem{
		RequestId:  id,
		FromUserId: fromUserID,
		ToUserId:   toUserID,
		Message:    message,
		CreatedAt:  now,
	}
	s.publishUpdate(ctx, toUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestReceived{
		FriendRequestReceived: &sharedv1.FriendRequestReceivedEvent{Request: reqItem},
	}})
	s.publishUpdate(ctx, fromUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestSent{
		FriendRequestSent: &sharedv1.FriendRequestSentEvent{RequestId: id, TargetUserId: toUserID},
	}})

	return id, nil
}

func (s *Service) ListPendingRequests(ctx context.Context, userID int32, beforeTime *int64, limit int) ([]*model.FriendRequest, bool, error) {
	if limit <= 0 {
		limit = 20
	}
	reqs, err := s.contacts.ListPendingRequests(ctx, userID, beforeTime, limit)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(reqs) > limit
	if hasMore {
		reqs = reqs[:limit]
	}
	return reqs, hasMore, nil
}

func (s *Service) AcceptFriendRequest(ctx context.Context, userID int32, requestID int64) error {
	req, err := s.requirePendingRequest(ctx, userID, requestID)
	if err != nil {
		return err
	}

	if err = s.contacts.AcceptFriendRequestTx(ctx, requestID, req.FromUserID, req.ToUserID); err != nil {
		return err
	}

	reqItem := &sharedv1.PendingRequestItem{
		RequestId:  requestID,
		FromUserId: req.FromUserID,
		ToUserId:   req.ToUserID,
		Message:    req.Message,
		CreatedAt:  req.CreatedAt,
	}
	acceptedEvent := &sharedv1.FriendRequestAcceptedEvent{Request: reqItem}
	s.publishUpdate(ctx, req.FromUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestAccepted{
		FriendRequestAccepted: acceptedEvent,
	}})
	s.publishUpdate(ctx, req.ToUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestAccepted{
		FriendRequestAccepted: acceptedEvent,
	}})

	// Send a greeting message from the acceptor to create the conversation.
	convID := model.PrivateConversationID(req.FromUserID, req.ToUserID)
	s.sendGreeting(ctx, convID, userID, "We are now friends!")

	return nil
}

func (s *Service) RejectFriendRequest(ctx context.Context, userID int32, requestID int64) error {
	req, err := s.requirePendingRequest(ctx, userID, requestID)
	if err != nil {
		return err
	}

	if err := s.contacts.UpdateFriendRequestStatus(ctx, requestID, sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_REJECTED); err != nil {
		return err
	}

	s.publishUpdate(ctx, req.FromUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestRejected{
		FriendRequestRejected: &sharedv1.FriendRequestRejectedEvent{RequestId: requestID, RejectorId: userID},
	}})
	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_FriendRequestRejected{
		FriendRequestRejected: &sharedv1.FriendRequestRejectedEvent{RequestId: requestID, RejectorId: userID},
	}})

	return nil
}

func (s *Service) requirePendingRequest(ctx context.Context, userID int32, requestID int64) (*model.FriendRequest, error) {
	req, err := s.contacts.FindFriendRequestByID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if req == nil || req.ToUserID != userID {
		return nil, kxerr.ErrFriendRequestNotFound
	}
	if req.Status != sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING {
		return nil, kxerr.ErrFriendRequestHandled
	}
	return req, nil
}

// ── Contacts ──

func (s *Service) AddContact(ctx context.Context, userID, targetUserID int32) error {
	if userID == targetUserID {
		return kxerr.ErrCannotAddSelf
	}

	target, err := s.users.FindByID(ctx, targetUserID)
	if err != nil {
		return err
	}
	if target == nil {
		return kxerr.ErrUserNotFound
	}

	if target.AccountType != sharedv1.AccountType_ACCOUNT_TYPE_AGENT {
		return kxerr.ErrUsesFriendRequest
	}

	existing, err := s.contacts.FindContact(ctx, userID, targetUserID)
	if err != nil {
		return err
	}
	if existing != nil {
		return kxerr.ErrAlreadyContacts
	}

	ap, err := s.agents.FindAgentByUserID(ctx, targetUserID)
	if err != nil {
		return err
	}
	if ap == nil {
		return kxerr.ErrAgentNotFound
	}
	if ap.Status != sharedv1.AgentStatus_AGENT_STATUS_ACTIVE {
		return kxerr.ErrAgentDeleted
	}
	if ap.Visibility == sharedv1.AgentVisibility_AGENT_VISIBILITY_PRIVATE && ap.CreatorUserID != userID {
		return kxerr.ErrAgentPrivate
	}

	created, err := s.contacts.CreateContactPairTx(ctx, userID, targetUserID)
	if err != nil {
		return err
	}
	// Concurrent duplicate won: pair already exists, skip events and greeting.
	if !created {
		return nil
	}

	// Notify the caller so clients can create the local conversation.
	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_ContactAdded{
		ContactAdded: &sharedv1.ContactAddedEvent{PeerUserId: targetUserID},
	}})

	// Deliver CONTACT_ADDED to the agent via the unified sync pipeline.
	s.publishUpdate(ctx, targetUserID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_ContactAdded{
		ContactAdded: &sharedv1.ContactAddedEvent{PeerUserId: userID},
	}})

	// Send a greeting message from the agent to create the conversation.
	convID := model.PrivateConversationID(userID, targetUserID)
	s.sendGreeting(ctx, convID, targetUserID, "Hi! I'm ready to help.")

	return nil
}

func (s *Service) ListContacts(ctx context.Context, userID int32, afterID *int32, limit int) ([]*model.Contact, int32, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	contacts, err := s.contacts.ListContacts(ctx, userID, afterID, limit)
	if err != nil {
		return nil, 0, false, err
	}
	hasMore := len(contacts) > limit
	if hasMore {
		contacts = contacts[:limit]
	}
	total, err := s.contacts.CountContacts(ctx, userID)
	if err != nil {
		return nil, 0, false, err
	}
	return contacts, total, hasMore, nil
}

func (s *Service) DeleteContact(ctx context.Context, userID, contactUserID int32) error {
	existing, err := s.contacts.FindContact(ctx, userID, contactUserID)
	if err != nil {
		return err
	}
	if existing == nil {
		return kxerr.ErrNotContacts
	}

	if err = s.contacts.DeleteContact(ctx, userID, contactUserID); err != nil {
		return err
	}

	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_ContactDeleted{
		ContactDeleted: &sharedv1.ContactDeletedEvent{PeerUserId: contactUserID},
	}})

	return nil
}

func (s *Service) UpdateContactAlias(ctx context.Context, userID, contactUserID int32, alias *string) error {
	existing, err := s.contacts.FindContact(ctx, userID, contactUserID)
	if err != nil {
		return err
	}
	if existing == nil {
		return kxerr.ErrNotContacts
	}
	if err = s.contacts.UpdateAlias(ctx, userID, contactUserID, alias); err != nil {
		return err
	}
	newAlias := ""
	if alias != nil {
		newAlias = *alias
	}
	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_ContactAliasUpdated{
		ContactAliasUpdated: &sharedv1.ContactAliasUpdatedEvent{ContactUserId: contactUserID, NewAlias: newAlias},
	}})
	return nil
}

// ── Search ──

func (s *Service) SearchUsers(ctx context.Context, callerUserID int32, query string, accountType apiv1.SearchAccountType) ([]*model.SearchResultItem, error) {
	return s.contacts.SearchUsers(ctx, callerUserID, query, accountType)
}

// ── Blocklist ──

func (s *Service) BlockUser(ctx context.Context, userID, targetUserID int32) error {
	if userID == targetUserID {
		return kxerr.ErrCannotAddSelf
	}

	target, err := s.users.FindByID(ctx, targetUserID)
	if err != nil {
		return err
	}
	if target == nil {
		return kxerr.ErrUserNotFound
	}

	existing, err := s.contacts.FindBlock(ctx, userID, targetUserID)
	if err != nil {
		return err
	}
	if existing != nil {
		return kxerr.ErrAlreadyBlocked
	}

	// Cancel pending requests and create block atomically.
	// Contact relationships are preserved — blocking and contacts are independent.
	if err = s.contacts.BlockUserTx(ctx, userID, targetUserID); err != nil {
		return err
	}

	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_UserBlockToggled{
		UserBlockToggled: &sharedv1.UserBlockToggledEvent{TargetUserId: targetUserID, IsBlocked: true},
	}})

	return nil
}

func (s *Service) UnblockUser(ctx context.Context, userID, targetUserID int32) error {
	existing, err := s.contacts.FindBlock(ctx, userID, targetUserID)
	if err != nil {
		return err
	}
	if existing == nil {
		return kxerr.ErrNotBlocked
	}

	if err = s.contacts.DeleteBlock(ctx, userID, targetUserID); err != nil {
		return err
	}

	s.publishUpdate(ctx, userID, &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_UserBlockToggled{
		UserBlockToggled: &sharedv1.UserBlockToggledEvent{TargetUserId: targetUserID, IsBlocked: false},
	}})

	return nil
}

func (s *Service) ListBlocked(ctx context.Context, userID int32) ([]*model.BlockedUser, error) {
	return s.contacts.ListBlocked(ctx, userID)
}

// IsContact checks if two users are contacts. Used by other modules.
func (s *Service) IsContact(ctx context.Context, userA, userB int32) (bool, error) {
	c, err := s.contacts.FindContact(ctx, userA, userB)
	if err != nil {
		return false, err
	}
	return c != nil, nil
}

func (s *Service) publishUpdate(ctx context.Context, userID int32, update *sharedv1.SnUpdate) {
	event := &natsv1.UpdateEvent{UserId: userID, Update: update}
	if err := s.pub.PublishUpdate(ctx, userID, event); err != nil {
		kxlog.Warn("publish update event", zap.Int32("user_id", userID), zap.Error(err))
	}
}

// sendGreeting publishes a text message from senderID into the
// conversation. This creates the conversation record via the normal
// message flow (NATS → Sync consumer).
func (s *Service) sendGreeting(ctx context.Context, conversationID int64, senderID int32, text string) {
	msgID, err := s.msgAlloc.AllocateMessageID(ctx, conversationID)
	if err != nil {
		kxlog.Warn("allocate greeting message_id", zap.Error(err))
		return
	}

	env := &sharedv1.MessageEnvelope{
		MessageId:      msgID,
		ConversationId: conversationID,
		SenderId:       senderID,
		CreatedAt:      time.Now().UnixMilli(),
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: text}},
		},
	}
	event := &natsv1.MessageEvent{ConversationId: conversationID, Envelope: env}
	if err := s.pub.PublishMessage(ctx, conversationID, event); err != nil {
		kxlog.Warn("publish greeting message", zap.Int64("conversation_id", conversationID), zap.Error(err))
	}
}
