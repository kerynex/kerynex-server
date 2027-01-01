package auth

import (
	"context"
	"strconv"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// Separate namespaces prevent login or password-reset challenges from deleting accounts.
const deletionPrefix = "retire{codes}:"

func (s *Service) RequestDeletion(ctx context.Context, id middleware.Identity) (string, int32, error) {
	u, err := s.users.FindByID(ctx, id.UserID)
	if err != nil {
		return "", 0, err
	}
	if u == nil {
		return "", 0, kxerr.ErrUserNotFound
	}
	kind, addr := api.IdentityType_IDENTITY_TYPE_EMAIL, u.Email
	if addr == "" {
		kind, addr = api.IdentityType_IDENTITY_TYPE_PHONE, u.Phone
	}
	if err := ValidateIdentity(kind, addr); err != nil {
		return "", 0, err
	}
	store, ok := s.sessions.(*RedisSessionStore)
	if !ok {
		return "", 0, kxerr.ErrVerifyCodeSendFailed
	}
	ctx, err = withDeletionReceipt(ctx)
	if err != nil {
		return "", 0, err
	}
	return s.sendVerifyCode(ctx, kind, addr, func(code string) (string, func(), error) {
		token, err := store.createCodeSession(ctx, deletionPrefix, addr, map[string]any{"code": code, "identity": addr, "identity_type": id.SessionID, "user_id": id.UserID, "attempts": 0})
		return token, func() { store.deleteCodeSession(ctx, deletionPrefix+token, addr) }, err
	})
}

func (s *Service) DeleteAccount(ctx context.Context, id middleware.Identity, token, code string) error {
	store, ok := s.sessions.(*RedisSessionStore)
	if !ok {
		return kxerr.ErrVerifyCodeInvalid
	}
	fields, err := store.validateCode(ctx, deletionPrefix+token, code)
	if err != nil {
		return err
	}
	if fields["user_id"] != strconv.Itoa(int(id.UserID)) || fields["identity_type"] != id.SessionID {
		return kxerr.ErrVerifyCodeInvalid
	}
	return s.applyChange(ctx, id, user.SessionChange{Kind: user.RetireAccount, ReceiptHash: []byte(fields["receipt_hash"])})
}
