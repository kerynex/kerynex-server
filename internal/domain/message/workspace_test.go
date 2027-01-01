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
