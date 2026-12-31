package middleware

import (
	"testing"

	"buf.build/go/protovalidate"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestHistoryCursors(t *testing.T) {
	for _, v := range []int64{-1, 0, 1, 200, 201} {
		history := &apiv1.GetMessageHistoryRequest{ConversationId: 1, AfterMessageId: &v}
		thread := &apiv1.GetThreadHistoryRequest{ConversationId: 1, ThreadRootId: 2, Cursor: &apiv1.GetThreadHistoryRequest_AfterMessageId{AfterMessageId: v}}
		require.Equal(t, v >= 0, protovalidate.Validate(history) == nil)
		require.Equal(t, v >= 0, protovalidate.Validate(thread) == nil)
		history.AfterMessageId = nil
		history.BeforeMessageId = &v
		thread.Cursor = &apiv1.GetThreadHistoryRequest_BeforeMessageId{BeforeMessageId: v}
		require.Equal(t, v > 0, protovalidate.Validate(history) == nil)
		require.Equal(t, v > 0, protovalidate.Validate(thread) == nil)
		thread.Cursor = nil
		thread.Limit = int32(v)
		require.Equal(t, v >= 0 && v <= 200, protovalidate.Validate(thread) == nil)
	}
	require.Error(t, protovalidate.Validate(&apiv1.GetMessageHistoryRequest{
		ConversationId: 1, AfterMessageId: proto.Int64(1), BeforeMessageId: proto.Int64(5),
	}))
}
