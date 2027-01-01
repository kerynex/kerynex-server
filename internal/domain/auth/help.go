package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strconv"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

const supportPrefix = "support{codes}:"
const webDeletePrefix = "weberase{codes}:"

type deletionReceiptKey struct{}

// Only the verification channel receives the receipt. The unauthenticated
// challenge requester must not learn it, even after a successful deletion.
func withDeletionReceipt(ctx context.Context) (context.Context, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, deletionReceiptKey{}, base64.RawURLEncoding.EncodeToString(raw[:])), nil
}

// The verified address can request help even without an account. Always take
// the same delivery path. Capture the account ID now to prevent stale requests
// from deleting a later registration with the same mailbox.
func (s *Service) RequestHelpCode(ctx context.Context, email, purpose string) (string, int32, error) {
	kind := api.IdentityType_IDENTITY_TYPE_EMAIL
	if err := ValidateIdentity(kind, email); err != nil {
		return "", 0, err
	}
	store, ok := s.sessions.(*RedisSessionStore)
	if !ok {
		return "", 0, kxerr.ErrVerifyCodeSendFailed
	}
	u, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		return "", 0, err
	}
	var uid int32
	if u != nil {
		uid = u.ID
	}
	prefix := supportPrefix
	if purpose == "delete" {
		prefix = webDeletePrefix
		ctx, err = withDeletionReceipt(ctx)
		if err != nil {
			return "", 0, err
		}
	}
	return s.sendVerifyCode(ctx, kind, email, func(code string) (string, func(), error) {
		token, e := store.createCodeSession(ctx, prefix, email, map[string]any{"code": code, "identity": email, "identity_type": purpose, "user_id": uid, "attempts": 0})
		return token, func() { store.deleteCodeSession(ctx, prefix+token, email) }, e
	})
}

func (s *Service) verifyHelp(ctx context.Context, prefix, token, code string) (int32, map[string]string, error) {
	store, ok := s.sessions.(*RedisSessionStore)
	if !ok {
		return 0, nil, kxerr.ErrVerifyCodeInvalid
	}
	fields, err := store.validateCode(ctx, prefix+token, code)
	if err != nil {
		return 0, nil, err
	}
	id, err := strconv.ParseInt(fields["user_id"], 10, 32)
	if err != nil {
		return 0, nil, kxerr.ErrVerifyCodeInvalid
	}
	return int32(id), fields, nil
}

func (s *Service) VerifyHelp(ctx context.Context, token, code string) (int32, string, error) {
	id, fields, err := s.verifyHelp(ctx, supportPrefix, token, code)
	return id, fields["identity"], err
}

func (s *Service) DeleteByEmail(ctx context.Context, token, code string) error {
	id, fields, err := s.verifyHelp(ctx, webDeletePrefix, token, code)
	if err != nil {
		return err
	}
	return s.applyChange(ctx, middleware.Identity{UserID: id}, user.SessionChange{Kind: user.VerifiedEmailRetirement, VerifiedEmail: fields["identity"], ReceiptHash: []byte(fields["receipt_hash"])})
}
