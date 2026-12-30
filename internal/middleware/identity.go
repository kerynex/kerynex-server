package middleware

import "context"

type ctxKey int

const (
	ctxKeyIdentity ctxKey = iota
	ctxKeyRawToken
	ctxKeyClientIP
)

// TokenType identifies the authentication method used.
type TokenType int8

const (
	TokenTypeUser  TokenType = 1
	TokenTypeAgent TokenType = 2
	TokenTypeAdmin TokenType = 3
)

// Identity holds the authenticated caller's information, injected
// into the request context by the auth interceptor.
type Identity struct {
	SessionID string
	UserID    int32
	DeviceID  string
	TokenType TokenType
}

// Validator authenticates a token and returns the caller identity.
type Validator interface {
	Validate(ctx context.Context, token string) (Identity, error)
}

// WithIdentity stores the identity and raw token in the context.
func WithIdentity(ctx context.Context, id Identity, rawToken string) context.Context {
	ctx = context.WithValue(ctx, ctxKeyIdentity, id)
	ctx = context.WithValue(ctx, ctxKeyRawToken, rawToken)
	return ctx
}

// RawTokenFromContext extracts the raw bearer token from the context.
func RawTokenFromContext(ctx context.Context) string {
	s, _ := ctx.Value(ctxKeyRawToken).(string)
	return s
}

// FromContext extracts the identity from the context.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKeyIdentity).(Identity)
	return id, ok
}

// MustFromContext extracts the identity or panics.
func MustFromContext(ctx context.Context) Identity {
	id, ok := FromContext(ctx)
	if !ok {
		panic("middleware: identity not in context")
	}
	return id
}

// WithClientIP stores the client IP address in the context.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ctxKeyClientIP, ip)
}

// ClientIPFromContext extracts the client IP from the context.
func ClientIPFromContext(ctx context.Context) string {
	s, _ := ctx.Value(ctxKeyClientIP).(string)
	return s
}
