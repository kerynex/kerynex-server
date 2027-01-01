package message

import (
	"testing"

	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/stretchr/testify/require"
)

func TestTaskDraftLimit(t *testing.T) {
	const retry = api.TaskAction_TASK_ACTION_RETRY
	const propose = api.TaskAction_TASK_ACTION_PROPOSE
	task := &api.TaskSnapshot{State: taskFailed, Version: 254, Run: 1}
	require.True(t, exceedsDraftLimit(task, retry))
	task.Version = 253
	for _, action := range []api.TaskAction{
		retry, api.TaskAction_TASK_ACTION_START, propose,
		api.TaskAction_TASK_ACTION_APPROVE, api.TaskAction_TASK_ACTION_PUBLISH,
	} {
		require.False(t, exceedsDraftLimit(task, action))
		q := &api.UpdateTaskRequest{Action: action}
		if action == propose {
			q.Proposal = &api.TaskProposal{Content: "Last draft", Target: "sandbox/actions", TtlSeconds: 60}
		}
		require.True(t, transition(task, q, 90000, 1000))
		task.Version++
		if task.State == taskPending || task.State == taskApproved {
			require.True(t, exceedsDraftLimit(task, propose))
			require.False(t, exceedsDraftLimit(task, api.TaskAction_TASK_ACTION_CANCEL))
		}
	}
	require.Equal(t, taskSucceeded, task.State)
	require.Equal(t, int32(2), task.Run)
	require.False(t, exceedsDraftLimit(task, propose))
}
