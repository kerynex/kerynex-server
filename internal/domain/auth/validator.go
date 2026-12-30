package auth

import (
	"context"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/session"
)

type TokenValidator struct{ Store session.Store }

var _ middleware.Validator = (*TokenValidator)(nil)

func (v *TokenValidator) Validate(ctx context.Context, token string) (middleware.Identity, error) {
	return v.Store.Lookup(ctx, HashToken(token))
}
