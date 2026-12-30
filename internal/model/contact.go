package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// Contact represents a row in the contacts table.
type Contact struct {
	ID            int64  `db:"id"`
	UserID        int32  `db:"user_id"`
	ContactUserID int32  `db:"contact_user_id"`
	Alias         string `db:"alias"`
	CreatedAt     int64  `db:"created_at"` // Unix ms
}

// FriendRequest represents a row in the friend_requests table.
// Status values: use sharedv1.FriendRequestStatus enum.
type FriendRequest struct {
	ID         int64                        `db:"id"`
	FromUserID int32                        `db:"from_user_id"`
	ToUserID   int32                        `db:"to_user_id"`
	Message    string                       `db:"message"`
	Status     sharedv1.FriendRequestStatus `db:"status"`
	CreatedAt  int64                        `db:"created_at"` // Unix ms
	HandledAt  int64                        `db:"handled_at"` // Unix ms; 0 = not handled
}

// BlockedUser represents a row in the blocked_users table.
type BlockedUser struct {
	ID            int64 `db:"id"`
	UserID        int32 `db:"user_id"`
	BlockedUserID int32 `db:"blocked_user_id"`
	BlockedAt     int64 `db:"blocked_at"` // Unix ms
}

// SearchResultItem represents a single row from the unified user/agent
// search query.
type SearchResultItem struct {
	UserID      int32                `db:"user_id"`
	Username    string               `db:"username"`
	Nickname    string               `db:"nickname"`
	AvatarURL   string               `db:"avatar_url"`
	Signature   string               `db:"signature"`
	AccountType sharedv1.AccountType `db:"account_type"`
}

// ToUserInfo converts a SearchResultItem to the shared proto UserInfo.
func (s *SearchResultItem) ToUserInfo() *sharedv1.UserInfo {
	return &sharedv1.UserInfo{
		UserId:      s.UserID,
		Username:    s.Username,
		Nickname:    s.Nickname,
		AvatarUrl:   s.AvatarURL,
		AccountType: s.AccountType,
		Signature:   s.Signature,
	}
}

// ToContactItem converts a Contact to the shared proto ContactItem.
// The caller provides the resolved User for the contact; if nil the
// UserInfo field is left empty.
func (c *Contact) ToContactItem(u *User) *sharedv1.ContactItem {
	item := &sharedv1.ContactItem{
		CreatedAt: c.CreatedAt,
	}
	if u != nil {
		item.User = u.ToUserInfo()
	}
	if c.Alias != "" {
		item.Alias = &c.Alias
	}
	return item
}
