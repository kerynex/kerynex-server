package middleware

import (
	"context"
	"errors"
	"runtime"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// NewRecoverInterceptor creates a Connect RPC unary interceptor that
// recovers from panics in downstream handlers. The panic is logged
// with a stack trace and converted to CodeInternal.
func NewRecoverInterceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (resp connect.AnyResponse, retErr error) {
			defer func() {
				if r := recover(); r != nil {
					stack := make([]byte, 4096)
					n := runtime.Stack(stack, false)
					kxlog.Error("panic recovered in connect handler",
						zap.String("procedure", req.Spec().Procedure),
						zap.Any("panic", r),
						zap.ByteString("stack", stack[:n]),
					)
					retErr = connect.NewError(connect.CodeInternal, errors.New("internal error"))
				}
			}()
			resp, err := next(ctx, req)
			if err != nil {
				code := connect.CodeOf(err)
				if code == connect.CodeInternal || code == connect.CodeUnknown {
					// Only return a declared business error, never its wrapping database or transport error.
					var business *kxerr.Error
					if errors.As(err, &business) {
						return nil, kxerr.ToConnect(business)
					}
					return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
				}
			}
			return resp, err
		}
	}
}

// NewGRPCRecoverInterceptor returns a gRPC unary server interceptor
// that recovers from panics. The panic is logged with a stack trace
// and converted to codes.Internal.
func NewGRPCRecoverInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, retErr error) {
		defer func() {
			if r := recover(); r != nil {
				stack := make([]byte, 4096)
				n := runtime.Stack(stack, false)
				kxlog.Error("panic recovered in grpc handler",
					zap.String("method", info.FullMethod),
					zap.Any("panic", r),
					zap.ByteString("stack", stack[:n]),
				)
				retErr = status.Errorf(codes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}
