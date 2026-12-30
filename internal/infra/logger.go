package infra

import (
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// ProtoType records a schema name only. Message fields may contain user data
// even when the schema does not mark them as credentials.
func ProtoType(key string, msg proto.Message) zap.Field {
	if msg == nil {
		return zap.Skip()
	}
	return zap.String(key+"_type", string(msg.ProtoReflect().Descriptor().FullName()))
}
