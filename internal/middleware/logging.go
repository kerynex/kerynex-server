package middleware

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// NewLoggingInterceptor logs RPC metadata only. Payloads and error messages
// can contain user content, credentials or internal deployment details.
func NewLoggingInterceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			start := time.Now()
			resp, err := next(ctx, req)
			code := "ok"
			if err != nil {
				code = connect.CodeOf(err).String()
			}
			kxlog.Info("rpc",
				zap.String("procedure", req.Spec().Procedure),
				zap.String("status", code),
				zap.Duration("elapsed", time.Since(start)),
			)
			return resp, err
		}
	}
}

// NewGRPCLoggingInterceptor applies the same metadata-only policy to gRPC.
func NewGRPCLoggingInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		kxlog.Info("grpc",
			zap.String("method", info.FullMethod),
			zap.String("status", status.Code(err).String()),
			zap.Duration("elapsed", time.Since(start)),
		)
		return resp, err
	}
}
