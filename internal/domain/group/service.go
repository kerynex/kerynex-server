package group

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"go.uber.org/zap"
)

// BlockChecker checks bidirectional block status.
type BlockChecker interface {
	IsEitherBlocked(ctx context.Context, userA, userB int32) (bool, error)
}

// AgentChecker provides agent profile lookups needed by the group module.
type AgentChecker interface {
	FindAgentByUserID(ctx context.Context, userID int32) (*model.AgentProfile, error)
}

// MessageIDAllocator allocates the next message_id for a conversation.
type MessageIDAllocator interface {
	AllocateMessageID(ctx context.Context, conversationID int64) (int64, error)
}

// Service implements group business logic.
type Service struct {
	groups     Repository
	users      user.Repository
	blocks     BlockChecker
	agents     AgentChecker
	pub        *infra.Publisher
	msgAlloc   MessageIDAllocator
	maxMembers int32
	maxAgents  int32
	minMembers int32
}

func NewService(groups Repository, users user.Repository, blocks BlockChecker, agents AgentChecker, pub *infra.Publisher, msgAlloc MessageIDAllocator, maxMembers, maxAgents, minMembers int32) *Service {
	return &Service{groups: groups, users: users, blocks: blocks, agents: agents, pub: pub, msgAlloc: msgAlloc, maxMembers: maxMembers, maxAgents: maxAgents, minMembers: minMembers}
}

func (s *Service) CreateGroup(ctx context.Context, ownerID int32, name, avatarURL, description string, memberIDs []int32) (*model.Group, error) {
	now := time.Now().UnixMilli()
	g := &model.Group{
		Name:        name,
		AvatarURL:   avatarURL,
		Description: description,
		OwnerID:     ownerID,
		Status:      sharedv1.GroupStatus_GROUP_STATUS_NORMAL,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	// Validate initial members: existence and block status.
	var validMemberIDs []int32
	if len(memberIDs) > 0 {
		existingUsers, err := s.users.FindByIDs(ctx, memberIDs)
		if err != nil {
			return nil, err
		}
		validUsers := make(map[int32]bool, len(existingUsers))
		for _, u := range existingUsers {
			validUsers[u.ID] = true
		}
		for _, uid := range memberIDs {
			if uid == ownerID || !validUsers[uid] {
				continue
			}
			blocked, err := s.blocks.IsEitherBlocked(ctx, ownerID, uid)
			if err != nil {
				return nil, err
			}
			if blocked {
				continue
			}
			validMemberIDs = append(validMemberIDs, uid)
		}
	}

	members := []*model.GroupMember{{
		UserID:     ownerID,
		MemberType: sharedv1.AccountType_ACCOUNT_TYPE_USER,
		Role:       sharedv1.MemberRole_MEMBER_ROLE_OWNER,
		JoinedAt:   now,
	}}
	for _, uid := range validMemberIDs {
		members = append(members, &model.GroupMember{
			UserID:     uid,
			MemberType: sharedv1.AccountType_ACCOUNT_TYPE_USER,
			Role:       sharedv1.MemberRole_MEMBER_ROLE_MEMBER,
			JoinedAt:   now,
		})
	}
	if len(members) > int(s.maxMembers) {
		return nil, kxerr.ErrGroupMemberLimit
	}
	if len(members) < int(s.minMembers) {
		return nil, kxerr.ErrGroupTooFewMembers.WithMeta("valid_count", fmt.Sprintf("%d", len(members)))
	}

	id, err := s.groups.CreateGroupTx(ctx, g, members)
	if err != nil {
		return nil, err
	}
	g.ID = id

	// Publish a single MemberJoinedEvent containing all initial members.
	pbMembers := model.BuildMemberInfoList(members)
	s.publishGroupContent(ctx, int64(id), &sharedv1.GroupContent{
		GroupId: id,
		Event: &sharedv1.GroupContent_MemberJoined{
			MemberJoined: &sharedv1.MemberJoinedEvent{Members: pbMembers},
		},
	})

	return g, nil
}

func (s *Service) requireGroup(ctx context.Context, groupID int32) (*model.Group, error) {
	g, err := s.groups.FindGroupByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, kxerr.ErrGroupNotFound
	}
	if g.Status == sharedv1.GroupStatus_GROUP_STATUS_DISSOLVED {
		return nil, kxerr.ErrGroupDissolved
	}
	return g, nil
}

func (s *Service) requireOwner(ctx context.Context, groupID, userID int32) (*model.Group, error) {
	g, err := s.requireGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if g.OwnerID != userID {
		return nil, kxerr.ErrNotGroupOwner
	}
	return g, nil
}

func (s *Service) requireMember(ctx context.Context, groupID, userID int32) (*model.Group, error) {
	g, err := s.requireGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	m, err := s.groups.FindMember(ctx, groupID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, kxerr.ErrNotGroupMember
	}
	return g, nil
}

func (s *Service) DissolveGroup(ctx context.Context, groupID, userID int32) error {
	_, err := s.requireOwner(ctx, groupID, userID)
	if err != nil {
		return err
	}

	memberIDs, err := s.groups.ListMemberIDs(ctx, groupID)
	if err != nil {
		return err
	}

	if err := s.groups.UpdateGroupStatus(ctx, groupID, sharedv1.GroupStatus_GROUP_STATUS_DISSOLVED); err != nil {
		return err
	}
	if e := s.groups.RemoveAllMembers(ctx, groupID); e != nil {
		kxlog.Warn("failed to remove members on group dissolve", zap.Int32("group_id", groupID), zap.Error(e))
	}

	for _, mid := range memberIDs {
		update := &natsv1.UpdateEvent{
			UserId: mid,
			Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_GroupDissolved{
				GroupDissolved: &sharedv1.GroupDissolvedEvent{
					OperatorId: userID,
					GroupId:    groupID,
				},
			}},
		}
		if err := s.pub.PublishUpdate(ctx, mid, update); err != nil {
			kxlog.Warn("publish GroupDissolvedEvent", zap.Int32("member_id", mid), zap.Error(err))
		}
	}
	return nil
}

// operatorMemberInfo builds a MemberInfo for the operator (group owner).
func operatorMemberInfo(ownerID int32) *sharedv1.MemberInfo {
	return &sharedv1.MemberInfo{
		UserId: ownerID,
		Role:   sharedv1.MemberRole_MEMBER_ROLE_OWNER,
	}
}

func (s *Service) UpdateGroupName(ctx context.Context, groupID, userID int32, name string) error {
	if _, err := s.requireManager(ctx, groupID, userID); err != nil {
		return err
	}
	if err := s.groups.UpdateGroupName(ctx, groupID, name); err != nil {
		return err
	}
	s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
		GroupId: groupID,
		Event: &sharedv1.GroupContent_GroupInfoChanged{
			GroupInfoChanged: &sharedv1.GroupInfoChangedEvent{Operator: operatorMemberInfo(userID), Field: "name"},
		},
	})
	return nil
}

func (s *Service) UpdateGroupAvatar(ctx context.Context, groupID, userID int32, avatarURL string) error {
	if _, err := s.requireManager(ctx, groupID, userID); err != nil {
		return err
	}
	if err := s.groups.UpdateGroupAvatar(ctx, groupID, avatarURL); err != nil {
		return err
	}
	s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
		GroupId: groupID,
		Event: &sharedv1.GroupContent_GroupInfoChanged{
			GroupInfoChanged: &sharedv1.GroupInfoChangedEvent{Operator: operatorMemberInfo(userID), Field: "avatar"},
		},
	})
	return nil
}

func (s *Service) UpdateGroupDescription(ctx context.Context, groupID, userID int32, description string) error {
	if _, err := s.requireManager(ctx, groupID, userID); err != nil {
		return err
	}
	if err := s.groups.UpdateGroupDescription(ctx, groupID, description); err != nil {
		return err
	}
	s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
		GroupId: groupID,
		Event: &sharedv1.GroupContent_GroupInfoChanged{
			GroupInfoChanged: &sharedv1.GroupInfoChangedEvent{Operator: operatorMemberInfo(userID), Field: "description"},
		},
	})
	return nil
}

func (s *Service) InviteMembers(ctx context.Context, groupID, inviterID int32, memberIDs []int32) error {
	if _, err := s.requireManager(ctx, groupID, inviterID); err != nil {
		return err
	}

	currentCount, err := s.groups.CountMembers(ctx, groupID)
	if err != nil {
		return err
	}
	if int(currentCount)+len(memberIDs) > int(s.maxMembers) {
		return kxerr.ErrGroupMemberLimit
	}

	// Batch validate: user existence and account type.
	existingUsers, err := s.users.FindByIDs(ctx, memberIDs)
	if err != nil {
		return err
	}
	userMap := make(map[int32]*model.User, len(existingUsers))
	for _, u := range existingUsers {
		userMap[u.ID] = u
	}

	now := time.Now().UnixMilli()
	var added []*model.GroupMember
	for _, uid := range memberIDs {
		u := userMap[uid]
		if u == nil {
			continue
		}

		memberType := sharedv1.AccountType(u.AccountType)

		// Agent-specific checks.
		if memberType == sharedv1.AccountType_ACCOUNT_TYPE_AGENT {
			ap, err := s.agents.FindAgentByUserID(ctx, uid)
			if err != nil {
				return err
			}
			if ap == nil || ap.Status != sharedv1.AgentStatus_AGENT_STATUS_ACTIVE {
				continue
			}
			agentCount, err := s.groups.CountAgents(ctx, groupID)
			if err != nil {
				return err
			}
			if agentCount >= s.maxAgents {
				continue
			}
		} else {
			// User-specific: block check.
			blocked, err := s.blocks.IsEitherBlocked(ctx, inviterID, uid)
			if err != nil {
				return err
			}
			if blocked {
				continue
			}
		}

		existing, err := s.groups.FindMember(ctx, groupID, uid)
		if err != nil {
			return err
		}
		if existing != nil {
			continue
		}

		gm := &model.GroupMember{
			GroupID:    groupID,
			UserID:     uid,
			MemberType: memberType,
			Role:       sharedv1.MemberRole_MEMBER_ROLE_MEMBER,
			JoinedAt:   now,
		}
		if err = s.groups.AddMember(ctx, gm, s.maxMembers); err != nil {
			return err
		}
		added = append(added, gm)
	}

	s.publishJoined(ctx, groupID, inviterID, added)
	return nil
}

func (s *Service) publishJoined(ctx context.Context, groupID, inviterID int32, added []*model.GroupMember) {
	if len(added) > 0 {
		// Look up inviter's member record for MemberInfo.
		inviterMember, _ := s.groups.FindMember(ctx, groupID, inviterID)
		var inviterInfo *sharedv1.MemberInfo
		if inviterMember != nil {
			inviterInfo = inviterMember.ToMemberInfo()
		}
		pbMembers := model.BuildMemberInfoList(added)
		s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
			GroupId: groupID,
			Event: &sharedv1.GroupContent_MemberJoined{
				MemberJoined: &sharedv1.MemberJoinedEvent{Members: pbMembers, Inviter: inviterInfo},
			},
		})
	}
}

// Only the request that deletes the membership may publish a departure.
func (s *Service) deleteMembership(ctx context.Context, groupID, userID int32) (*model.GroupMember, error) {
	m, err := s.groups.FindMember(ctx, groupID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, kxerr.ErrNotGroupMember
	}
	removed, err := s.groups.RemoveMember(ctx, m)
	if err != nil {
		return nil, err
	}
	if !removed {
		return nil, kxerr.ErrNotGroupMember
	}
	return m, nil
}

func (s *Service) RemoveMember(ctx context.Context, groupID, ownerID, targetID int32) error {
	if _, err := s.requireOwner(ctx, groupID, ownerID); err != nil {
		return err
	}
	if targetID == ownerID {
		return kxerr.ErrCannotKickOwner
	}
	m, err := s.deleteMembership(ctx, groupID, targetID)
	if err != nil {
		return err
	}

	// GroupContent: MemberRemovedEvent to remaining members.
	s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
		GroupId: groupID,
		Event: &sharedv1.GroupContent_MemberRemoved{
			MemberRemoved: &sharedv1.MemberRemovedEvent{
				Member:   m.ToMemberInfo(),
				Operator: operatorMemberInfo(ownerID),
			},
		},
	})
	s.notifyRemoved(ctx, groupID, targetID, ownerID)
	return nil
}

func (s *Service) notifyRemoved(ctx context.Context, groupID, targetID, ownerID int32) {
	removeUpdate := &natsv1.UpdateEvent{
		UserId: targetID,
		Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_RemovedFromGroup{
			RemovedFromGroup: &sharedv1.RemovedFromGroupEvent{
				GroupId: groupID, OperatorId: ownerID,
			},
		}},
	}
	if err := s.pub.PublishUpdate(ctx, targetID, removeUpdate); err != nil {
		kxlog.Warn("publish RemovedFromGroupEvent", zap.Error(err))
	}
}

func (s *Service) LeaveGroup(ctx context.Context, groupID, userID int32) error {
	g, err := s.requireGroup(ctx, groupID)
	if err != nil {
		return err
	}
	if g.OwnerID == userID {
		return kxerr.ErrOwnerCannotLeave
	}

	m, err := s.deleteMembership(ctx, groupID, userID)
	if err != nil {
		return err
	}

	// Notify the departing account's other devices without sending later group messages.
	s.notifyRemoved(ctx, groupID, userID, userID)

	s.publishGroupContent(ctx, int64(groupID), &sharedv1.GroupContent{
		GroupId: groupID,
		Event: &sharedv1.GroupContent_MemberLeft{
			MemberLeft: &sharedv1.MemberLeftEvent{Member: m.ToMemberInfo()},
		},
	})
	return nil
}

func (s *Service) GetGroupInfo(ctx context.Context, groupID, userID int32) (*model.Group, []*model.GroupMember, error) {
	g, err := s.requireMember(ctx, groupID, userID)
	if err != nil {
		return nil, nil, err
	}
	// Return all members (no pagination — group size is bounded by max_members).
	members, err := s.groups.ListMembers(ctx, groupID, nil, int(s.maxMembers))
	if err != nil {
		return nil, nil, err
	}
	return g, members, nil
}

func (s *Service) ListGroups(ctx context.Context, userID int32, afterID *int32, limit int) ([]*model.Group, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	groupIDs, err := s.groups.ListGroupsByUser(ctx, userID, afterID, limit)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(groupIDs) > limit
	if hasMore {
		groupIDs = groupIDs[:limit]
	}

	groups, err := s.groups.FindGroupsByIDs(ctx, groupIDs)
	if err != nil {
		return nil, false, err
	}
	return groups, hasMore, nil
}

// CountMembers returns the member count for a group.
func (s *Service) CountMembers(ctx context.Context, groupID int32) (int32, error) {
	return s.groups.CountMembers(ctx, groupID)
}

// publishGroupContent publishes a GroupContent event as a MessageEvent
// to msg.{conversation_id}. The message has type=GROUP and sender_id=0.
func (s *Service) publishGroupContent(ctx context.Context, conversationID int64, content *sharedv1.GroupContent) {
	env := &sharedv1.MessageEnvelope{
		ConversationId: conversationID,
		SenderId:       0,
		CreatedAt:      time.Now().UnixMilli(),
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_GROUP,
			Content: &sharedv1.MessageBody_Group{Group: content},
		},
	}
	msgID, err := s.msgAlloc.AllocateMessageID(ctx, conversationID)
	if err != nil {
		kxlog.Warn("allocate group message_id", zap.Error(err))
		return
	}
	env.MessageId = msgID

	event := &natsv1.MessageEvent{ConversationId: conversationID, Envelope: env}
	if err := s.pub.PublishMessage(ctx, conversationID, event); err != nil {
		kxlog.Warn("publish group content", zap.Int64("conversation_id", conversationID), zap.Error(err))
	}
}

// BatchGetGroupInfo returns GroupInfo protos for a batch of group IDs.
// Satisfies conversation.GroupInfoLookup.
func (s *Service) BatchGetGroupInfo(ctx context.Context, ids []int32) ([]*sharedv1.GroupInfo, error) {
	groups, err := s.groups.FindGroupsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	infos := make([]*sharedv1.GroupInfo, 0, len(groups))
	for _, g := range groups {
		infos = append(infos, g.ToGroupInfo())
	}
	return infos, nil
}
