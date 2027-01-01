package message

import (
	"context"
	"maps"
	"slices"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

func (s *Service) GetThreadHistory(ctx context.Context, user int32, req *apiv1.GetThreadHistoryRequest) (*apiv1.GetThreadHistoryResponse, error) {
	conv, rootID := req.ConversationId, req.ThreadRootId
	allowed, err := s.repo.CanRead(ctx, conv, user)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, kxerr.ErrNotConversationMember
	}
	root, err := s.repo.visibleMessage(ctx, user, conv, rootID)
	if err != nil {
		return nil, err
	}
	if root != nil && root.ReplyTo != nil {
		return nil, kxerr.ErrMessageNotFound
	}

	var before, after *int64
	switch cursor := req.Cursor.(type) {
	case *apiv1.GetThreadHistoryRequest_BeforeMessageId:
		before = &cursor.BeforeMessageId
	case *apiv1.GetThreadHistoryRequest_AfterMessageId:
		after = &cursor.AfterMessageId
	}
	limit := int(req.Limit)
	if limit == 0 {
		limit = 50
	}
	replies, err := s.repo.history(ctx, user, conv, rootID, before, after, limit)
	if err != nil {
		return nil, err
	}
	if root == nil && len(replies) == 0 {
		// A hidden root and an exhausted page are independent conditions.
		if req.Cursor == nil {
			return nil, kxerr.ErrMessageNotFound
		}
		anyPage, err := s.repo.history(ctx, user, conv, rootID, nil, nil, 1)
		if err != nil {
			return nil, err
		}
		if len(anyPage) == 0 {
			return nil, kxerr.ErrMessageNotFound
		}
	}
	more := len(replies) > limit
	if more {
		replies = replies[:limit]
	}
	visible := replies
	if root != nil {
		visible = append(visible, root)
	}
	if err := s.hydrateMessages(ctx, user, conv, visible); err != nil {
		return nil, err
	}
	return &apiv1.GetThreadHistoryResponse{Root: root, Replies: replies, HasMore: more}, nil
}

// Resolve previews in batches after applying this viewer's history cutoff.
// Shared message records, push events and replay logs carry only parent IDs.
func (s *Service) hydrateMessages(ctx context.Context, user int32, conv int64, messages []*sharedv1.MessageEnvelope) error {
	if err := s.hydrateReactions(ctx, user, conv, messages); err != nil {
		return err
	}
	ids := make(map[int64]struct{})
	for _, m := range messages {
		if m.ReplyTo != nil {
			parent := m.ReplyTo.MessageId
			m.ReplyTo = &sharedv1.ReplyContext{MessageId: parent}
			ids[parent] = struct{}{}
		}
	}
	if asAgent(ctx) || len(ids) == 0 {
		return nil
	}
	var cutoff int64
	if err := s.repo.pg.QueryRow(ctx, `SELECT COALESCE(MAX(max_deleted_message_id),0) FROM user_conversations WHERE user_id=$1 AND conversation_id=$2`, user, conv).Scan(&cutoff); err != nil {
		return err
	}
	maps.DeleteFunc(ids, func(id int64, _ struct{}) bool { return id <= cutoff })
	if len(ids) == 0 {
		return nil
	}
	parents, err := s.repo.VisibleByIDs(ctx, user, conv, slices.Collect(maps.Keys(ids)))
	if err != nil {
		return err
	}
	if err := s.repo.RedactUnavailable(ctx, slices.Collect(maps.Values(parents))); err != nil {
		return err
	}
	senders := make(map[int32]struct{})
	for _, parent := range parents {
		if parent.Body.GetType() != sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
			senders[parent.SenderId] = struct{}{}
		}
	}
	if len(senders) == 0 {
		return nil
	}
	rows, err := s.repo.pg.Query(ctx, "SELECT id,nickname FROM users WHERE id=ANY($1) AND NOT retired", slices.Collect(maps.Keys(senders)))
	if err != nil {
		return err
	}
	defer rows.Close()
	names := make(map[int32]string, len(senders))
	for rows.Next() {
		var id int32
		var nickname string
		if err := rows.Scan(&id, &nickname); err != nil {
			return err
		}
		names[id] = nickname
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range messages {
		rc := m.ReplyTo
		if rc == nil {
			continue
		}
		p := parents[rc.MessageId]
		if p == nil || p.Body.GetType() == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
			continue
		}
		name, ok := names[p.SenderId]
		if !ok {
			continue
		}
		rc.SenderId = p.SenderId
		rc.SenderNickname = name
		rc.ContentPreview = contentPreview(p.Body)
	}
	return nil
}
