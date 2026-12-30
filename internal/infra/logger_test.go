package infra

import (
	"google.golang.org/protobuf/types/known/wrapperspb"
	"testing"
)

func TestProtoTypeOmitsPayload(t *testing.T) {
	f := ProtoType("event", wrapperspb.String("private test content"))
	if f.Key != "event_type" || f.String != "google.protobuf.StringValue" || f.Interface != nil {
		t.Fatal("log metadata must contain only the protobuf type name")
	}
}
