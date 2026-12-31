package auth

import (
	"context"
	"strconv"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

const supportPrefix = "support{codes}:"
const webDeletePrefix = "weberase{codes}:"

type mailPurpose struct{}

func deletionMail(ctx context.Context) context.Context {
	return context.WithValue(ctx, mailPurpose{}, true)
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
		ctx = deletionMail(ctx)
	}
	return s.sendVerifyCode(ctx, kind, email, func(code string) (string, func(), error) {
		token, e := store.createCodeSession(ctx, prefix, email, map[string]any{"code": code, "identity": email, "identity_type": purpose, "user_id": uid, "attempts": 0})
		return token, func() { store.deleteCodeSession(ctx, prefix+token, email) }, e
	})
}

func (s *Service) verifyHelp(ctx context.Context, prefix, token, code string) (int32, string, error) {
	store, ok := s.sessions.(*RedisSessionStore)
	if !ok {
		return 0, "", kxerr.ErrVerifyCodeInvalid
	}
	fields, err := store.validateCode(ctx, prefix+token, code)
	if err != nil {
		return 0, "", err
	}
	id, err := strconv.ParseInt(fields["user_id"], 10, 32)
	if err != nil {
		return 0, "", kxerr.ErrVerifyCodeInvalid
	}
	return int32(id), fields["identity"], nil
}

func (s *Service) VerifyHelp(ctx context.Context, token, code string) (int32, error) {
	id, _, err := s.verifyHelp(ctx, supportPrefix, token, code)
	return id, err
}

func (s *Service) DeleteByEmail(ctx context.Context, token, code string) error {
	id, email, err := s.verifyHelp(ctx, webDeletePrefix, token, code)
	if err != nil {
		return err
	}
	if id == 0 {
		return nil
	}
	return s.applyChange(ctx, middleware.Identity{UserID: id}, user.SessionChange{Kind: user.VerifiedEmailRetirement, VerifiedEmail: email})
}
