// Package model defines database entity types for all PostgreSQL and
// ScyllaDB tables. These are plain data structures with no business
// logic. Field names and types mirror the schema definitions in
// backend/schema/.
//
// Enum fields use the generated proto types from sharedv1 directly,
// making proto the single source of truth. Only backend-internal
// constants with no proto counterpart are defined in this package.
package model

import (
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// User represents a row in the users table.
// Users and Agents share the same ID space; AccountType distinguishes them.
type User struct {
	ID                int32                `db:"id"`
	Username          string               `db:"username"`
	Phone             string               `db:"phone"`         // User only; empty for Agent
	Email             string               `db:"email"`         // User only; empty for Agent
	PasswordHash      string               `db:"password_hash"` // User only; optional
	Nickname          string               `db:"nickname"`
	AvatarURL         string               `db:"avatar_url"`
	Signature         string               `db:"signature"`
	UsernameChangedAt int64                `db:"username_changed_at"` // 0 = never customized
	AccountType       sharedv1.AccountType `db:"account_type"`
	CreatedAt         int64                `db:"created_at"` // Unix ms
	UpdatedAt         int64                `db:"updated_at"` // Unix ms
}

// ToUserInfo converts a User to the shared proto UserInfo (public view).
func (u *User) ToUserInfo() *sharedv1.UserInfo {
	return &sharedv1.UserInfo{
		UserId:      u.ID,
		Username:    u.Username,
		Nickname:    u.Nickname,
		AvatarUrl:   u.AvatarURL,
		AccountType: u.AccountType,
		Signature:   u.Signature,
	}
}

// ToProto converts a User to the api proto User (self view).
func (u *User) ToProto() *apiv1.User {
	pu := &apiv1.User{
		UserId:            u.ID,
		Username:          u.Username,
		Nickname:          u.Nickname,
		AvatarUrl:         u.AvatarURL,
		Signature:         u.Signature,
		HasPassword:       u.PasswordHash != "",
		CreatedAt:         u.CreatedAt,
		CanChangeUsername: u.UsernameChangedAt == 0,
	}
	if u.Phone != "" {
		pu.Phone = &u.Phone
	}
	if u.Email != "" {
		pu.Email = &u.Email
	}
	return pu
}

// UserMap builds a map from user ID to User for batch lookups.
func UserMap(users []*User) map[int32]*User {
	m := make(map[int32]*User, len(users))
	for _, u := range users {
		m[u.ID] = u
	}
	return m
}
