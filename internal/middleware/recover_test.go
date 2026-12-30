package middleware

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/stretchr/testify/require"
)

func TestRecoverInterceptorRedactsUnexpectedErrors(t *testing.T) {
	const private = "database diagnostic"
	for _, input := range []error{errors.New(private), kxerr.ToConnect(errors.New(private)), kxerr.ToConnect(fmt.Errorf("%s: %w", private, kxerr.ErrVerifyCodeSendFailed)), kxerr.ToConnect(kxerr.ErrFriendRequestHandled)} {
		call := NewRecoverInterceptor()(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) { return nil, input })
		_, err := call(t.Context(), nil)
		require.Error(t, err)
		require.NotContains(t, err.Error(), private)
		if kxerr.Is(input, kxerr.ErrVerifyCodeSendFailed) {
			require.True(t, kxerr.Is(err, kxerr.ErrVerifyCodeSendFailed))
		} else if kxerr.Is(input, kxerr.ErrFriendRequestHandled) {
			require.True(t, kxerr.Is(err, kxerr.ErrFriendRequestHandled))
		} else {
			require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
		}
	}
}
