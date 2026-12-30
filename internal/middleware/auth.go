package middleware

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/runtime/protoimpl"
)

// PackageAPI lists the proto package prefixes for the unified api/v1 namespace.
var PackageAPI = []string{"api.v1"}

// Token prefixes used to dispatch authentication.
const (
	userTokenPrefix  = "kxs_"
	agentTokenPrefix = "kxa_"
)

// NewUnifiedAuthInterceptor creates a single Connect RPC interceptor
// that dispatches authentication by token prefix:
//   - kxs_ → userValidator (session tokens)
//   - kxa_ → agentValidator (agent tokens, with client IP injection)
//
// Access control annotations (agent_only, user_only) are enforced
// after successful authentication. skip_auth takes precedence over
// all other checks.
func NewUnifiedAuthInterceptor(userValidator, agentValidator Validator) connect.UnaryInterceptorFunc {
	skipAuth := buildSkipAuthSet(PackageAPI)
	agentOnly := buildBoolExtSet(PackageAPI, sharedv1.E_AgentOnly)
	userOnly := buildBoolExtSet(PackageAPI, sharedv1.E_UserOnly)

	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			proc := req.Spec().Procedure

			if skipAuth[proc] {
				ip := extractClientIP(nil, req.Peer().Addr)
				if net.ParseIP(ip).IsLoopback() {
					if fwd := net.ParseIP(extractClientIP(req.Header(), req.Peer().Addr)); fwd != nil {
						ip = fwd.String()
					}
				}
				ctx = WithClientIP(ctx, ip)
				return next(ctx, req)
			}

			token := extractBearer(req.Header().Get("Authorization"))
			if token == "" {
				return nil, kxerr.ToConnect(kxerr.ErrInvalidToken)
			}

			var (
				id  Identity
				err error
			)
			switch {
			case strings.HasPrefix(token, userTokenPrefix):
				id, err = userValidator.Validate(ctx, token)
			case strings.HasPrefix(token, agentTokenPrefix):
				ctx = WithClientIP(ctx, extractClientIP(req.Header(), req.Peer().Addr))
				id, err = agentValidator.Validate(ctx, token)
			default:
				return nil, kxerr.ToConnect(kxerr.ErrInvalidToken)
			}
			if err != nil {
				return nil, kxerr.ToConnect(err)
			}

			if agentOnly[proc] && id.TokenType != TokenTypeAgent {
				return nil, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("agent-only RPC"))
			}
			if userOnly[proc] && id.TokenType != TokenTypeUser {
				return nil, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("user-only RPC"))
			}

			return next(WithIdentity(ctx, id, token), req)
		}
	}
}

func extractBearer(header string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

func buildSkipAuthSet(packages []string) map[string]bool {
	skip := make(map[string]bool)

	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		services := fd.Services()
		for i := range services.Len() {
			sd := services.Get(i)
			if !matchesAny(string(sd.FullName()), packages) {
				continue
			}
			methods := sd.Methods()
			for j := range methods.Len() {
				md := methods.Get(j)
				opts := md.Options()
				if opts == nil {
					continue
				}
				if !proto.HasExtension(opts, sharedv1.E_SkipAuth) {
					continue
				}
				if proto.GetExtension(opts, sharedv1.E_SkipAuth).(bool) {
					proc := fmt.Sprintf("/%s/%s", sd.FullName(), md.Name())
					skip[proc] = true
				}
			}
		}
		return true
	})

	return skip
}

func matchesAny(fullName string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(fullName, p) {
			return true
		}
	}
	return false
}

// buildBoolExtSet scans the proto registry for methods in the given
// packages that have the specified bool extension set to true.
func buildBoolExtSet(packages []string, ext *protoimpl.ExtensionInfo) map[string]bool {
	result := make(map[string]bool)

	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		services := fd.Services()
		for i := range services.Len() {
			sd := services.Get(i)
			if !matchesAny(string(sd.FullName()), packages) {
				continue
			}
			methods := sd.Methods()
			for j := range methods.Len() {
				md := methods.Get(j)
				opts := md.Options()
				if opts == nil {
					continue
				}
				if !proto.HasExtension(opts, ext) {
					continue
				}
				if proto.GetExtension(opts, ext).(bool) {
					proc := fmt.Sprintf("/%s/%s", sd.FullName(), md.Name())
					result[proc] = true
				}
			}
		}
		return true
	})

	return result
}

// extractClientIP returns the client IP from request headers.
// Takes the last entry in X-Forwarded-For (the one appended by the
// nearest trusted proxy, e.g. AWS ALB), falls back to X-Real-Ip,
// then to the direct peer address.
func extractClientIP(h http.Header, peerAddr string) string {
	if xff := h.Get("X-Forwarded-For"); xff != "" {
		// Take the last IP — the one appended by the load balancer.
		if i := strings.LastIndexByte(xff, ','); i >= 0 {
			return strings.TrimSpace(xff[i+1:])
		}
		return strings.TrimSpace(xff)
	}
	if xri := h.Get("X-Real-Ip"); xri != "" {
		return strings.TrimSpace(xri)
	}
	// Fallback to direct peer address (strip port).
	if peerAddr != "" {
		host, _, err := net.SplitHostPort(peerAddr)
		if err == nil {
			return host
		}
		return peerAddr
	}
	return ""
}
