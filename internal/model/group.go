package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// Group represents a row in the groups table.
type Group struct {
	ID          int32                `db:"id"`
	Name        string               `db:"name"`
	AvatarURL   string               `db:"avatar_url"`
	Description string               `db:"description"`
	OwnerID     int32                `db:"owner_id"`
	Status      sharedv1.GroupStatus `db:"status"`
	CreatedAt   int64                `db:"created_at"` // Unix ms
	UpdatedAt   int64                `db:"updated_at"` // Unix ms
}

// GroupMember represents a row in the group_members table.
// MemberType uses sharedv1.AccountType (USER=1, AGENT=2) to distinguish
// human members from agent members, reusing the same enum.
type GroupMember struct {
	ID         int64                `db:"id"`
	GroupID    int32                `db:"group_id"`
	UserID     int32                `db:"user_id"`
	MemberType sharedv1.AccountType `db:"member_type"`
	Role       sharedv1.MemberRole  `db:"role"`
	JoinedAt   int64                `db:"joined_at"` // Unix ms
}

// BuildMemberInfoList converts a slice of GroupMember into proto MemberInfo.
func BuildMemberInfoList(members []*GroupMember) []*sharedv1.MemberInfo {
	out := make([]*sharedv1.MemberInfo, 0, len(members))
	for _, m := range members {
		out = append(out, m.ToMemberInfo())
	}
	return out
}

// ToMemberInfo converts a GroupMember to the shared proto MemberInfo.
func (m *GroupMember) ToMemberInfo() *sharedv1.MemberInfo {
	return &sharedv1.MemberInfo{
		UserId:   m.UserID,
		Role:     m.Role,
		JoinedAt: m.JoinedAt,
	}
}

// ToGroupInfo converts a Group to the shared proto GroupInfo.
func (g *Group) ToGroupInfo() *sharedv1.GroupInfo {
	return &sharedv1.GroupInfo{
		GroupId:     g.ID,
		Name:        g.Name,
		AvatarUrl:   g.AvatarURL,
		Description: g.Description,
		CreatedAt:   g.CreatedAt,
		OwnerId:     g.OwnerID,
		Status:      g.Status,
	}
}
