package model

import (
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMentionsUser(t *testing.T) {
	body := &sharedv1.MessageBody{Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Entities: []*sharedv1.MessageEntity{{Data: &sharedv1.MessageEntity_Mention{Mention: &sharedv1.MentionEntity{UserId: 7}}}}}}}
	require.True(t, MentionsUser(body, 7))
	require.False(t, MentionsUser(body, 8))
	require.False(t, MentionsUser(nil, 7))
	body.GetText().Entities[0].GetMention().IsAll = true
	require.True(t, MentionsUser(body, 8))
}
