package message

import (
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWorkspaceFilters(t *testing.T) {
	old, add := replacement("🦜 文稿 1", "🦜 文档 1")
	require.Equal(t, "稿", old)
	require.Equal(t, "档", add)
	m := &shared.MessageEnvelope{SenderId: 1, MessageId: 42, Body: &shared.MessageBody{Content: &shared.MessageBody_File{File: &shared.FileContent{Filename: "File.pdf"}}}}
	q := &api.FindSourcesRequest{Query: "PDF", FilesOnly: true, UnreadOnly: true}
	require.Equal(t, "File.pdf", sourceHit(q, m, 3, 2).Excerpt)
	require.Nil(t, sourceHit(q, m, 42, 2))
	require.Nil(t, sourceHit(q, m, 3, 1))
	m.Body = &shared.MessageBody{Content: &shared.MessageBody_Recalled{Recalled: &shared.RecalledContent{}}}
	require.Nil(t, sourceHit(q, m, 3, 2))
}

func TestChatFilters(t *testing.T) {
	require.True(t, keywordHit("OPS deploy", "  ,ops，测试"))
	require.False(t, keywordHit("news", " ,，\n"))
	text := &shared.TextContent{Text: "@42 status"}
	m := &shared.MessageEnvelope{SenderId: 1, MessageId: 7, CreatedAt: 12, Body: &shared.MessageBody{Content: &shared.MessageBody_Text{Text: text}}}
	q := &api.FindSourcesRequest{View: "mentions"}
	require.Nil(t, sourceHit(q, m, 0, 42))
	text.Entities = []*shared.MessageEntity{{Type: shared.MessageEntityType_MESSAGE_ENTITY_TYPE_MENTION, Data: &shared.MessageEntity_Mention{Mention: &shared.MentionEntity{UserId: 42}}}}
	require.NotNil(t, sourceHit(q, m, 7, 42))
	require.Nil(t, sourceHit(q, m, 7, 41))
	require.Nil(t, sourceHit(q, m, 7, 1))
	m.Body.Content = &shared.MessageBody_Image{Image: &shared.ImageContent{}}
	for _, view := range []string{"media", "image", "later", "saved", "pin"} {
		q.View = view
		require.Equal(t, "[image]", sourceHit(q, m, 0, 42).Excerpt)
		q.FilesOnly = true
		require.Nil(t, sourceHit(q, m, 0, 42))
		q.FilesOnly = false
	}
	_, err := forwardText(m)
	require.Error(t, err)
}
