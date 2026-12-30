package sync

import (
	"testing"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

func TestMentionsAll(t *testing.T) {
	body := &sharedv1.MessageBody{
		Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{
			Entities: []*sharedv1.MessageEntity{{
				Data: &sharedv1.MessageEntity_Mention{Mention: &sharedv1.MentionEntity{IsAll: true}},
			}},
		}},
	}
	require.True(t, mentionsAll(body))
}

func TestMentionsAll_ReturnsFalseForUserMention(t *testing.T) {
	body := &sharedv1.MessageBody{
		Content: &sharedv1.MessageBody_Markdown{Markdown: &sharedv1.MarkdownContent{
			Entities: []*sharedv1.MessageEntity{{
				Data: &sharedv1.MessageEntity_Mention{Mention: &sharedv1.MentionEntity{UserId: 42}},
			}},
		}},
	}
	require.False(t, mentionsAll(body))
}
