package middleware

import (
	"testing"

	"buf.build/go/protovalidate"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/stretchr/testify/require"
)

func TestTaskPayload(t *testing.T) {
	q := &api.UpdateTaskRequest{TaskId: 1, Run: 1, Version: 3, Action: api.TaskAction_TASK_ACTION_APPROVE}
	require.NoError(t, protovalidate.Validate(q))
	q.Proposal = &api.TaskProposal{Content: "draft", Target: "sandbox/actions", TtlSeconds: 300}
	require.Error(t, protovalidate.Validate(q))
	q.Action = api.TaskAction_TASK_ACTION_PUBLISH
	require.Error(t, protovalidate.Validate(q))
	q.Action = api.TaskAction_TASK_ACTION_PROPOSE
	require.NoError(t, protovalidate.Validate(q))
	for _, content := range []string{" ", "\n\t", "\u200B", "hidden\x00suffix", "\u202Eapprove", "text\x1b[2J"} {
		q.Proposal.Content = content
		require.Error(t, protovalidate.Validate(q))
	}
	q.Proposal.Content = "行动项\nCheck\t✓ 👩‍💻"
	require.NoError(t, protovalidate.Validate(q))
	q.Proposal.Target = "other"
	require.Error(t, protovalidate.Validate(q))
	q.Proposal = nil
	require.Error(t, protovalidate.Validate(q))
	q.Action = api.TaskAction_TASK_ACTION_FAIL
	require.Error(t, protovalidate.Validate(q))
	q.Failure = " \t"
	require.Error(t, protovalidate.Validate(q))
	q.Failure = "failed"
	require.NoError(t, protovalidate.Validate(q))
	q.Action = api.TaskAction_TASK_ACTION_CANCEL
	require.Error(t, protovalidate.Validate(q))
}

func TestWorkspaceInputs(t *testing.T) {
	request := &api.FindSourcesRequest{ThreadRootId: 1}
	require.Error(t, protovalidate.Validate(request))
	request.ConversationId = 23
	require.NoError(t, protovalidate.Validate(request))
	memory := &api.SetMemoryRequest{ConversationId: 23, AgentId: 7, Version: 42}
	for _, text := range []string{" ", "a\x00b", "\u202eevil", "\u200B"} {
		memory.Text = text
		require.Error(t, protovalidate.Validate(memory))
	}
	memory.Text = "Short summaries 📝"
	require.NoError(t, protovalidate.Validate(memory))
	memory.Text = ""
	require.NoError(t, protovalidate.Validate(memory))
}
