//go:build e2e

package e2etest

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

func storageHTTP(t *testing.T) *http.Client {
	t.Helper()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if file := os.Getenv("KERYNEX_E2E_STORAGE_CA"); file != "" {
		dir, err := os.OpenRoot(filepath.Dir(file))
		require.NoError(t, err)
		defer func() { _ = dir.Close() }()
		cert, err := dir.ReadFile(filepath.Base(file))
		require.NoError(t, err)
		roots := x509.NewCertPool()
		require.True(t, roots.AppendCertsFromPEM(cert))
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func prepareFile(t *testing.T, token string, purpose sharedv1.MediaPurpose, typ string, length int) *apiv1.PrepareUploadResponse {
	t.Helper()
	target, err := env.Media.PrepareUpload(t.Context(), WithAuth(token, &apiv1.PrepareUploadRequest{FileName: "attachment.bin", ContentType: typ, Purpose: purpose, Size: int64(length)}))
	require.NoError(t, err)
	require.NotEmpty(t, target.Msg.SessionId)
	require.NotEmpty(t, target.Msg.UploadUrl)
	require.Greater(t, target.Msg.ExpiresAt, time.Now().UnixMilli())
	return target.Msg
}

func putFile(t *testing.T, target *apiv1.PrepareUploadResponse, data []byte) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, target.UploadUrl, bytes.NewReader(data))
	if err != nil {
		t.Fatal("invalid signed PUT")
	}
	for k, v := range target.Headers {
		req.Header.Set(k, v)
	}
	resp, err := storageHTTP(t).Do(req)
	if err != nil {
		t.Fatal("storage PUT failed")
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func finishFile(t *testing.T, token string, target *apiv1.PrepareUploadResponse) *sharedv1.MediaFileInfo {
	t.Helper()
	resp, err := env.Media.CompleteUpload(t.Context(), WithAuth(token, &apiv1.CompleteUploadRequest{SessionId: target.SessionId}))
	require.NoError(t, err)
	return resp.Msg.File
}

func TestMedia_Avatar(t *testing.T) {
	_, token := env.RegisterUser(t)
	for _, data := range [][]byte{fakePNG(), []byte("invalid png")} {
		target := prepareFile(t, token, sharedv1.MediaPurpose_MEDIA_PURPOSE_AVATAR, "image/png", len(data))
		require.Equal(t, 200, putFile(t, target, data))
		if len(data) == len(fakePNG()) {
			f := finishFile(t, token, target)
			require.NotEmpty(t, f.PublicUrl)
		} else {
			_, err := env.Media.CompleteUpload(t.Context(), WithAuth(token, &apiv1.CompleteUploadRequest{SessionId: target.SessionId}))
			assertConnectCode(t, err, connect.CodeInvalidArgument)
		}
	}
}

func TestMedia_DirectUpload(t *testing.T) {
	_, token := env.RegisterUser(t)
	_, other := env.RegisterUser(t)
	data := bytes.Repeat([]byte("sample"), 1<<20)
	target := prepareFile(t, token, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, "application/octet-stream", len(data))
	finish := func(who string) error {
		_, err := env.Media.CompleteUpload(t.Context(), WithAuth(who, &apiv1.CompleteUploadRequest{SessionId: target.SessionId}))
		return err
	}
	assertConnectCode(t, finish(token), connect.CodeFailedPrecondition)
	require.GreaterOrEqual(t, putFile(t, target, data[:32]), 400)
	require.Equal(t, 200, putFile(t, target, data))
	assertConnectCode(t, finish(other), connect.CodeNotFound)
	require.GreaterOrEqual(t, putFile(t, target, data), 400)
	f := finishFile(t, token, target)
	require.Empty(t, f.PublicUrl)
	assertConnectCode(t, finish(token), connect.CodeNotFound)
	dl, err := env.Media.GetDownloadURL(t.Context(), WithAuth(token, &apiv1.GetDownloadURLRequest{FileId: f.FileId}))
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, dl.Msg.Url, nil)
	if err != nil {
		t.Fatal("invalid signed download")
	}
	resp, err := storageHTTP(t).Do(req)
	if err != nil {
		t.Fatal("storage GET failed")
	}
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, 200, resp.StatusCode)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.True(t, bytes.Equal(data, got))
}

// fakePNG returns a minimal valid PNG file (1x1 pixel).
func fakePNG() []byte {
	return []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xDE,
		0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41, 0x54,
		0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00, 0x00,
		0x00, 0x02, 0x00, 0x01, 0xE2, 0x21, 0xBC, 0x33,
		0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44,
		0xAE, 0x42, 0x60, 0x82,
	}
}

func TestMedia_PrivateAccess(t *testing.T) {
	ctx := t.Context()
	a, owner := env.RegisterUser(t)
	b, reader := env.RegisterUser(t)
	c, other := env.RegisterUser(t)
	conv := env.MakeFriends(t, owner, reader, a, b)
	purpose := sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE
	target := prepareFile(t, owner, purpose, "text/plain", 3)
	require.Equal(t, 200, putFile(t, target, []byte("abc")))
	id := finishFile(t, owner, target).FileId
	get := func(token string) error {
		_, err := env.Media.GetDownloadURL(ctx, WithAuth(token, &apiv1.GetDownloadURLRequest{FileId: id}))
		return err
	}
	send := func(token string, cid int64) (int64, error) {
		r, err := env.Message.SendMessage(ctx, WithAuth(token, &apiv1.SendMessageRequest{ConversationId: cid, ClientMessageId: time.Now().UnixNano(), Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_FILE, Content: &sharedv1.MessageBody_File{File: &sharedv1.FileContent{FileId: id, Filename: "private.txt", SizeBytes: 3, MimeType: "text/plain"}}}}))
		if err != nil {
			return 0, err
		}
		return r.Msg.MessageId, nil
	}
	assertConnectCode(t, get(reader), connect.CodeNotFound)
	_, err := send(reader, conv)
	assertConnectCode(t, err, connect.CodeNotFound)
	mid, err := send(owner, conv)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return get(reader) == nil }, 5*time.Second, 100*time.Millisecond)
	assertConnectCode(t, get(other), connect.CodeNotFound)
	_, err = env.Message.RecallMessage(ctx, WithAuth(owner, &apiv1.RecallMessageRequest{ConversationId: conv, MessageId: mid}))
	require.NoError(t, err)
	assertConnectCode(t, get(reader), connect.CodeNotFound)
	group, err := env.Group.CreateGroup(ctx, WithAuth(owner, &apiv1.CreateGroupRequest{Name: "File access", MemberIds: []int32{b, c}}))
	require.NoError(t, err)
	gid := group.Msg.Group.GroupId
	groupMID, err := send(owner, int64(gid))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return get(other) == nil }, 5*time.Second, 100*time.Millisecond)
	_, err = env.Group.RemoveMember(ctx, WithAuth(owner, &apiv1.RemoveMemberRequest{GroupId: gid, TargetId: c}))
	require.NoError(t, err)
	assertConnectCode(t, get(other), connect.CodeNotFound)
	require.NoError(t, get(reader))

	_, err = env.Message.DeleteMessages(ctx, WithAuth(reader, &apiv1.DeleteMessagesRequest{ConversationId: int64(gid), MessageIds: []int64{groupMID}}))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return connect.CodeOf(get(reader)) == connect.CodeNotFound }, 5*time.Second, 100*time.Millisecond)
	require.NoError(t, get(owner))
}

func TestSafetyFiles(t *testing.T) {
	ctx := t.Context()
	agent := setupTestAgent(t)
	owner := agent.userToken
	target := prepareFile(t, owner, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, "text/plain", 3)
	require.Equal(t, 200, putFile(t, target, []byte("abc")))
	file := finishFile(t, owner, target).FileId
	send, err := env.Message.SendMessage(ctx, WithAuth(owner, &apiv1.SendMessageRequest{ConversationId: agent.convID, ClientMessageId: time.Now().UnixNano(), Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_FILE, Content: &sharedv1.MessageBody_File{File: &sharedv1.FileContent{FileId: file, Filename: "test.txt", SizeBytes: 3, MimeType: "text/plain"}}}}))
	require.NoError(t, err)
	id := send.Msg.MessageId
	require.Eventually(t, func() bool {
		_, err = env.Message.GetMessage(ctx, WithAuth(owner, &apiv1.GetMessageRequest{ConversationId: agent.convID, MessageId: id}))
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	get := func() (string, error) {
		resp, e := env.Media.GetDownloadURL(ctx, WithAuth(agent.token, &apiv1.GetDownloadURLRequest{FileId: file}))
		if e != nil {
			return "", e
		}
		return resp.Msg.Url, nil
	}
	_, err = get()
	require.Error(t, err)
	grant := &apiv1.GrantAgentAccessRequest{ConversationId: agent.convID, MessageId: id, AgentId: agent.agentUserID, TtlSeconds: 60}
	_, err = env.Safety.GrantAgentAccess(ctx, WithAuth(owner, grant))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	grant.IncludeAttachment = true
	res, err := env.Safety.GrantAgentAccess(ctx, WithAuth(owner, grant))
	require.NoError(t, err)
	link, err := get()
	require.NoError(t, err)
	_, err = env.Safety.RevokeAgentAccess(ctx, WithAuth(owner, &apiv1.RevokeAgentAccessRequest{GrantId: res.Msg.Grant.GrantId}))
	require.NoError(t, err)
	_, err = get()
	require.Error(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		t.Fatal("invalid signed download")
	}
	resp, err := storageHTTP(t).Do(req)
	if err != nil {
		t.Fatal("storage GET failed")
	}
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, 200, resp.StatusCode)
	if dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES"); dsn != "" {
		res, err = env.Safety.GrantAgentAccess(ctx, WithAuth(owner, grant))
		require.NoError(t, err)
		db, e := pgx.Connect(ctx, dsn)
		if e != nil {
			t.Fatal("test database unavailable")
		}
		defer func() { _ = db.Close(ctx) }()
		_, err = db.Exec(ctx, "UPDATE agent_grants SET expires_at=now()-interval '1 second' WHERE id=$1", res.Msg.Grant.GrantId)
		require.NoError(t, err)
		_, err = get()
		require.Error(t, err)
		list, e := env.Safety.ListAgentGrants(ctx, WithAuth(owner, &apiv1.ListAgentGrantsRequest{}))
		require.NoError(t, e)
		require.Empty(t, list.Msg.Grants)
	}
}
