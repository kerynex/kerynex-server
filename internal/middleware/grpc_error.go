package middleware

import (
	"context"
	"errors"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// connectToGRPC maps Connect RPC codes to gRPC codes.
var connectToGRPC = map[int]codes.Code{
	0:  codes.OK,
	1:  codes.Canceled,
	2:  codes.Unknown,
	3:  codes.InvalidArgument,
	4:  codes.DeadlineExceeded,
	5:  codes.NotFound,
	6:  codes.AlreadyExists,
	7:  codes.PermissionDenied,
	8:  codes.ResourceExhausted,
	9:  codes.FailedPrecondition,
	10: codes.Aborted,
	11: codes.OutOfRange,
	12: codes.Unimplemented,
	13: codes.Internal,
	14: codes.Unavailable,
	15: codes.DataLoss,
	16: codes.Unauthenticated,
}

// NewGRPCErrorInterceptor returns a gRPC unary server interceptor that
// converts *kxerr.Error to proper gRPC status errors. Non-xerr errors
// are wrapped as codes.Internal.
func NewGRPCErrorInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if err == nil {
			return resp, nil
		}
		if xe, ok2 := errors.AsType[*kxerr.Error](err); ok2 {
			code, ok := connectToGRPC[int(xe.ConnectCode)]
			if !ok {
				code = codes.Internal
			}
			return nil, status.Error(code, xe.Name)
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
}
