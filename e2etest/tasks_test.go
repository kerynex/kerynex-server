//go:build e2e

package e2etest

import (
	"fmt"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

func TestTaskApproval(t *testing.T) {
	ctx := t.Context()
	uid, owner := env.RegisterUser(t)
	a, err := env.Agent.CreateAgent(ctx, WithAuth(owner, &api.CreateAgentRequest{Username: fmt.Sprintf("draft_%d", uid), Name: "Action Bot", Signature: "Test"}))
	require.NoError(t, err)
	aid, bot := a.Msg.Profile.User.UserId, a.Msg.Token
	mode := shared.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(owner, &api.SetAgentConfigRequest{AgentUserId: aid, DeliveryMode: &mode}))
	require.NoError(t, err)
	first, other := env.RegisterUser(t)
	second, _ := env.RegisterUser(t)
	g, err := env.Group.CreateGroup(ctx, WithAuth(owner, &api.CreateGroupRequest{Name: "Source Lab", MemberIds: []int32{first, second}}))
	require.NoError(t, err)
	conv := int64(g.Msg.Group.GroupId)
	_, err = env.Group.InviteMembers(ctx, WithAuth(owner, &api.InviteMembersRequest{GroupId: int32(conv), MemberIds: []int32{aid}}))
	require.NoError(t, err)
	sent, err := env.Message.SendMessage(ctx, WithAuth(owner, &api.SendMessageRequest{ConversationId: conv, ClientMessageId: 42, Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "Review release checklist"}}}}))
	require.NoError(t, err)
	mid := sent.Msg.MessageId
	var grant int64
	require.Eventually(t, func() bool {
		v, e := env.Safety.GrantAgentAccess(ctx, WithAuth(owner, &api.GrantAgentAccessRequest{ConversationId: conv, MessageId: mid, AgentId: aid, TtlSeconds: 3600}))
		if e == nil {
			grant = v.Msg.Grant.GrantId
		}
		return e == nil
	}, 5*time.Second, 100*time.Millisecond)
	follow := &api.ChangeFollowUpRequest{Action: "create", RequestId: uuid.NewString(), ConversationId: conv, MessageId: mid}
	saved, err := env.Workspace.ChangeFollowUp(ctx, WithAuth(owner, follow))
	require.NoError(t, err)
	follow.Version = saved.Msg.Version
	follow.Action, follow.RequestId, follow.GrantId = "delegate", uuid.NewString(), grant
	_, err = env.Workspace.ChangeFollowUp(ctx, WithAuth(other, follow))
	require.Error(t, err)
	for range 2 {
		linked, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(owner, follow))
		require.NoError(t, e)
		require.False(t, linked.Msg.Conflict)
	}
	items, err := env.Workspace.ListFollowUps(ctx, WithAuth(owner, &api.ListFollowUpsRequest{}))
	require.NoError(t, err)
	require.Len(t, items.Msg.Items, 1)
	require.Equal(t, grant, items.Msg.Items[0].TaskId)
	_, err = env.Workspace.ListFollowUps(ctx, WithAuth(bot, &api.ListFollowUpsRequest{}))
	require.Error(t, err)
	create, err := env.Tasks.CreateTask(ctx, WithAuth(owner, &api.CreateTaskRequest{GrantId: grant}))
	require.NoError(t, err)
	task := create.Msg.Task
	again, err := env.Tasks.CreateTask(ctx, WithAuth(owner, &api.CreateTaskRequest{GrantId: grant}))
	require.NoError(t, err)
	require.Equal(t, task.Version, again.Msg.Task.Version)
	list, err := env.Tasks.ListTasks(ctx, WithAuth(bot, &api.ListTasksRequest{ActiveOnly: true}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Tasks, 1)
	_, err = env.Tasks.GetTask(ctx, WithAuth(other, &api.GetTaskRequest{TaskId: grant}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	command := func(action api.TaskAction) *api.UpdateTaskRequest {
		return &api.UpdateTaskRequest{TaskId: grant, Run: task.Run, Version: task.Version, Action: action}
	}
	apply := func(token string, q *api.UpdateTaskRequest, ok bool) {
		t.Helper()
		res, e := env.Tasks.UpdateTask(ctx, WithAuth(token, q))
		require.NoError(t, e)
		require.Equal(t, ok, res.Msg.Applied)
		task = res.Msg.Task
	}
	fail := command(api.TaskAction_TASK_ACTION_FAIL)
	fail.Failure = "temporary"
	apply(bot, fail, true)
	apply(owner, command(api.TaskAction_TASK_ACTION_RETRY), true)
	require.Equal(t, int32(2), task.Run)
	old, err := env.Tasks.GetTask(ctx, WithAuth(owner, &api.GetTaskRequest{TaskId: grant, Run: 1, AfterVersion: 1}))
	require.NoError(t, err)
	require.Len(t, old.Msg.Events, 1)
	require.Equal(t, "temporary", old.Msg.Task.Failure)
	apply(bot, command(api.TaskAction_TASK_ACTION_START), true)
	propose := func(content string) {
		q := command(api.TaskAction_TASK_ACTION_PROPOSE)
		q.Proposal = &api.TaskProposal{Content: content, Target: "sandbox/actions", TtlSeconds: 60}
		apply(bot, q, true)
	}
	propose("first")
	approve := command(api.TaskAction_TASK_ACTION_APPROVE)
	for _, token := range []string{bot, other} {
		_, err = env.Tasks.UpdateTask(ctx, WithAuth(token, approve))
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	}
	apply(owner, approve, true)
	stale := command(api.TaskAction_TASK_ACTION_PUBLISH)
	propose("second")
	versions, err := env.Workspace.ListRevisions(ctx, WithAuth(owner, &api.ListRevisionsRequest{TaskId: grant}))
	require.NoError(t, err)
	require.Len(t, versions.Msg.Revisions, 2)
	require.Equal(t, "first", versions.Msg.Revisions[1].Removed)
	require.Equal(t, "second", versions.Msg.Revisions[1].Added)
	_, err = env.Workspace.ListRevisions(ctx, WithAuth(other, &api.ListRevisionsRequest{TaskId: grant}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	require.Eventually(t, func() bool {
		hits, err := env.Workspace.FindSources(ctx, WithAuth(other, &api.FindSourcesRequest{Query: "RELEASE", SenderId: uid, ConversationId: conv, ThreadRootId: mid}))
		return err == nil && len(hits.Msg.Hits) == 1 && hits.Msg.Hits[0].MessageId == mid
	}, 5*time.Second, 100*time.Millisecond)
	save := func(version int64, text string, applied bool) {
		updated, e := env.Workspace.SetMemory(ctx, WithAuth(owner, &api.SetMemoryRequest{ConversationId: conv, AgentId: aid, Version: version, Text: text}))
		require.NoError(t, e)
		require.Equal(t, applied, updated.Msg.Applied)
	}
	read := func(expected string) {
		got, e := env.Workspace.ReadTaskMemory(ctx, WithAuth(bot, &api.ReadTaskMemoryRequest{TaskId: grant}))
		require.NoError(t, e)
		require.Equal(t, expected, got.Msg.Text)
	}
	version := func() int64 {
		saved, e := env.Workspace.ListMemories(ctx, WithAuth(owner, &api.ListMemoriesRequest{}))
		require.NoError(t, e)
		require.Len(t, saved.Msg.Memories, 1)
		return saved.Msg.Memories[0].Version
	}
	read("")
	save(0, "Concise", true)
	read("Concise")
	v := version()
	save(v, "Detailed", true)
	save(v, "Stale", false)
	read("Detailed")
	private, err := env.Workspace.ListMemories(ctx, WithAuth(other, &api.ListMemoriesRequest{}))
	require.NoError(t, err)
	require.Empty(t, private.Msg.Memories)
	save(version(), "", true)
	save(v, "Resurrect", false)
	read("")
	apply(bot, stale, false)
	apply(owner, approve, false)
	apply(bot, command(api.TaskAction_TASK_ACTION_PUBLISH), false)
	race := func(tokens [2]string, actions [2]api.TaskAction) {
		type answer struct {
			result *connect.Response[api.UpdateTaskResponse]
			err    error
		}
		results := make(chan answer, 2)
		for i, token := range tokens {
			q := command(actions[i])
			go func() { r, e := env.Tasks.UpdateTask(ctx, WithAuth(token, q)); results <- answer{r, e} }()
		}
		one, two := <-results, <-results
		require.NoError(t, one.err)
		require.NoError(t, two.err)
		require.NotEqual(t, one.result.Msg.Applied, two.result.Msg.Applied)
		require.Equal(t, one.result.Msg.Task.Version, two.result.Msg.Task.Version)
		require.Equal(t, one.result.Msg.Task.State, two.result.Msg.Task.State)
		task = one.result.Msg.Task
	}
	race([2]string{owner, owner}, [2]api.TaskAction{api.TaskAction_TASK_ACTION_APPROVE, api.TaskAction_TASK_ACTION_APPROVE})
	race([2]string{owner, bot}, [2]api.TaskAction{api.TaskAction_TASK_ACTION_CANCEL, api.TaskAction_TASK_ACTION_PUBLISH})
	require.Contains(t, []api.TaskState{api.TaskState_TASK_STATE_SUCCEEDED, api.TaskState_TASK_STATE_CANCELLED}, task.State)
	apply(bot, command(api.TaskAction_TASK_ACTION_PUBLISH), false)
	require.Equal(t, task.State == api.TaskState_TASK_STATE_SUCCEEDED, task.ResultId != "")

	// Inspect the target independently of the task state in the isolated suite.
	checkDelivery := func(want int, receipt string) {
		t.Helper()
		dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES")
		if dsn == "" {
			return
		}
		conn, err := pgx.Connect(ctx, dsn)
		require.NoError(t, err)
		defer func() { _ = conn.Close(ctx) }()
		var count int
		var result string
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*),coalesce(max(result_id),'') FROM sandbox_posts WHERE task_id=$1", grant).Scan(&count, &result))
		require.Equal(t, want, count)
		require.Equal(t, receipt, result)
	}
	// Exercise each terminal path even if cancellation wins the race above.
	_, err = env.Workspace.ReadTaskMemory(ctx, WithAuth(bot, &api.ReadTaskMemoryRequest{TaskId: grant}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	for index, terminal := range []api.TaskState{api.TaskState_TASK_STATE_SUCCEEDED, api.TaskState_TASK_STATE_SUCCEEDED, api.TaskState_TASK_STATE_CANCELLED, api.TaskState_TASK_STATE_REJECTED, api.TaskState_TASK_STATE_EXPIRED, api.TaskState_TASK_STATE_REVOKED} {
		g, err := env.Safety.GrantAgentAccess(ctx, WithAuth(owner, &api.GrantAgentAccessRequest{
			ConversationId: conv, MessageId: mid, AgentId: aid, TtlSeconds: 3600,
		}))
		require.NoError(t, err)
		grant = g.Msg.Grant.GrantId
		current, err := env.Workspace.ListFollowUps(ctx, WithAuth(owner, &api.ListFollowUpsRequest{}))
		require.NoError(t, err)
		require.Len(t, current.Msg.Items, 1)
		update := func(action string, v, linked int64) int64 {
			change, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(owner, &api.ChangeFollowUpRequest{ConversationId: conv, MessageId: mid, Action: action, Version: v, GrantId: linked, RequestId: uuid.NewString()}))
			require.NoError(t, e)
			require.False(t, change.Msg.Conflict)
			return change.Msg.Version
		}
		update("delete", current.Msg.Items[0].Version, 0)
		linked := update("delegate", update("create", 0, 0), grant)
		created, err := env.Tasks.CreateTask(ctx, WithAuth(owner, &api.CreateTaskRequest{GrantId: grant}))
		require.NoError(t, err)
		task = created.Msg.Task
		read("")
		apply(bot, command(api.TaskAction_TASK_ACTION_START), true)
		draft := command(api.TaskAction_TASK_ACTION_PROPOSE)
		draft.Proposal = &api.TaskProposal{Content: "confirm", Target: "sandbox/actions", TtlSeconds: 60}
		if terminal == api.TaskState_TASK_STATE_EXPIRED {
			draft.Proposal.TtlSeconds = 1
		}
		apply(bot, draft, true)
		switch terminal {
		case api.TaskState_TASK_STATE_SUCCEEDED:
			apply(owner, command(api.TaskAction_TASK_ACTION_APPROVE), true)
			oldPublish := command(api.TaskAction_TASK_ACTION_PUBLISH)
			race([2]string{bot, bot}, [2]api.TaskAction{api.TaskAction_TASK_ACTION_PUBLISH, api.TaskAction_TASK_ACTION_PUBLISH})
			apply(bot, oldPublish, false)
			require.NotEmpty(t, task.ResultId)
		case api.TaskState_TASK_STATE_CANCELLED:
			apply(owner, command(api.TaskAction_TASK_ACTION_CANCEL), true)
			apply(bot, command(api.TaskAction_TASK_ACTION_PUBLISH), false)
		case api.TaskState_TASK_STATE_REJECTED:
			apply(owner, command(api.TaskAction_TASK_ACTION_REJECT), true)
			apply(bot, command(api.TaskAction_TASK_ACTION_PUBLISH), false)
		case api.TaskState_TASK_STATE_EXPIRED:
			time.Sleep(1100 * time.Millisecond)
			apply(owner, command(api.TaskAction_TASK_ACTION_APPROVE), false)
		case api.TaskState_TASK_STATE_REVOKED:
			apply(owner, command(api.TaskAction_TASK_ACTION_APPROVE), true)
			_, err = env.Group.RemoveMember(ctx, WithAuth(owner, &api.RemoveMemberRequest{GroupId: int32(conv), TargetId: aid}))
			require.NoError(t, err)
			_, err = env.Tasks.UpdateTask(ctx, WithAuth(bot, command(api.TaskAction_TASK_ACTION_PUBLISH)))
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		}
		got, err := env.Tasks.GetTask(ctx, WithAuth(owner, &api.GetTaskRequest{TaskId: grant}))
		require.NoError(t, err)
		require.Equal(t, terminal, got.Msg.Task.State)
		send := &api.PublishFollowUpRequest{ConversationId: conv, MessageId: mid, Version: linked, TaskId: grant, TaskVersion: got.Msg.Task.Version, Confirm: true}
		_, err = env.Workspace.PublishFollowUp(ctx, WithAuth(other, send))
		require.Error(t, err)
		// In the second success case the API crashed after committing its
		// reservation and before sending anything. Recovery must use that ID.
		var recovered int64
		if dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES"); index == 1 && dsn != "" {
			db, e := pgx.Connect(ctx, dsn)
			require.NoError(t, e)
			defer func() { _ = db.Close(ctx) }()
			require.NoError(t, db.QueryRow(ctx, `WITH seq AS (
 UPDATE message_sequences SET last_id=last_id+1 WHERE conversation_id=$1 RETURNING last_id)
 INSERT INTO follow_up_posts (task_id,source_id,follow_version,task_version,reserved_id,client_id,created_at,retry_at)
 SELECT $2,$3,$4,$5,last_id,888888,floor(extract(epoch from now())*1000)::bigint,now() FROM seq
 RETURNING reserved_id`, conv, grant, mid, linked, got.Msg.Task.Version).Scan(&recovered))
			require.Eventually(t, func() bool {
				row, e := env.Workspace.ListFollowUps(ctx, WithAuth(owner, &api.ListFollowUpsRequest{}))
				return e == nil && len(row.Msg.Items) == 1 && row.Msg.Items[0].PublishedMessageId == recovered
			}, 12*time.Second, 250*time.Millisecond)
		}
		res, err := env.Workspace.PublishFollowUp(ctx, WithAuth(owner, send))
		if terminal == api.TaskState_TASK_STATE_SUCCEEDED {
			require.NoError(t, err)
			require.Positive(t, res.Msg.MessageId)
			if recovered > 0 {
				require.Equal(t, recovered, res.Msg.MessageId)
			}
			retry, err := env.Workspace.PublishFollowUp(ctx, WithAuth(owner, send))
			require.NoError(t, err)
			require.Equal(t, res.Msg.MessageId, retry.Msg.MessageId)
			require.Eventually(t, func() bool {
				message, e := env.Message.GetMessage(ctx, WithAuth(other, &api.GetMessageRequest{ConversationId: conv, MessageId: res.Msg.MessageId}))
				return e == nil && message.Msg.Message.GetThreadRootId() == mid && message.Msg.Message.Body.GetText().GetText() == "confirm"
			}, 5*time.Second, 100*time.Millisecond)
			// Simulate loss of the API receipt after durable delivery.
			if dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES"); dsn != "" {
				db, e := pgx.Connect(ctx, dsn)
				require.NoError(t, e)
				defer func() { _ = db.Close(ctx) }()
				_, e = db.Exec(ctx, "UPDATE follow_up_posts SET message_id=0,retry_at=now()+interval '1 hour' WHERE task_id=$1", grant)
				require.NoError(t, e)
				pending, e := env.Workspace.PublishFollowUp(ctx, WithAuth(owner, send))
				require.NoError(t, e)
				require.Zero(t, pending.Msg.MessageId)
				view := func() *api.FollowUp {
					page, e := env.Workspace.ListFollowUps(ctx, WithAuth(owner, &api.ListFollowUpsRequest{}))
					if e != nil || len(page.Msg.Items) != 1 {
						return nil
					}
					return page.Msg.Items[0]
				}
				require.True(t, view().GetPublicationPending())
				_, e = db.Exec(ctx, "UPDATE follow_up_posts SET retry_at=now() WHERE task_id=$1", grant)
				require.NoError(t, e)
				require.Eventually(t, func() bool {
					row := view()
					return !row.GetPublicationPending() && row.GetPublishedMessageId() == res.Msg.MessageId
				}, 12*time.Second, 300*time.Millisecond)
				page, e := env.Message.GetThreadHistory(ctx, WithAuth(other, &api.GetThreadHistoryRequest{ConversationId: conv, ThreadRootId: mid}))
				require.NoError(t, e)
				require.Len(t, page.Msg.Replies, index+1)
			}
		} else {
			require.Error(t, err)
		}
		if terminal == api.TaskState_TASK_STATE_SUCCEEDED {
			checkDelivery(1, got.Msg.Task.ResultId)
		} else {
			require.Empty(t, got.Msg.Task.ResultId)
			checkDelivery(0, "")
		}
		history, err := env.Tasks.ListTasks(ctx, WithAuth(owner, &api.ListTasksRequest{ConversationId: conv}))
		require.NoError(t, err)
		require.NotEmpty(t, history.Msg.Tasks)
		require.Equal(t, terminal, history.Msg.Tasks[0].State)
	}
}
