package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

type policyValidator TokenType

func (v policyValidator) Validate(_ context.Context, token string) (Identity, error) {
	if strings.HasSuffix(token, "rejected") {
		return Identity{}, kxerr.ErrInvalidToken
	}
	return Identity{TokenType: TokenType(v)}, nil
}

// Keep the expected access policy independent of the annotations consumed by
// the interceptor. New RPCs must have an explicit policy before they pass.
func TestPublicRPCPolicy(t *testing.T) {
	groups := []struct{ service, policy, methods string }{
		{"Auth", "public", "RequestVerifyCode VerifyCode LoginPassword RefreshToken ResetPasswordRequest ResetPasswordVerify ResetPasswordConfirm GetClientConfig"},
		{"Auth", "user", "Logout LogoutAll SetupPassword ChangePassword"},
		{"Agent", "agent", "UpdateAgentSelfConfig"},
		{"Agent", "user", "GetMiniAppLaunchData CreateAgent ListMyAgents GetMyAgent SetAgentConfig DeleteMyAgent RegenerateAgentToken RegenerateAgentSecretKey SetAgentMiniApp"},
		{"Agent", "both", "ListFeaturedAgents GetAgentInfo"},
		{"User", "user", "ListDevices RemoveDevice SetUsername"},
		{"User", "both", "GetProfile UpdateProfile ResolveUsername BatchGetUserInfo"},
		{"Contact", "user", "SendFriendRequest AcceptFriendRequest RejectFriendRequest AddContact"},
		{"Contact", "both", "ListPendingRequests ListContacts DeleteContact UpdateContactAlias SearchUsers BlockUser UnblockUser ListBlocked"},
		{"Conversation", "both", "GetConversation ListConversations UpdateConversationAction MarkAsRead"},
		{"Group", "user", "CreateGroup DissolveGroup UpdateGroupName UpdateGroupAvatar UpdateGroupDescription InviteMembers RemoveMember SetGroupAdmin GroupInvite JoinByInvite"},
		{"Group", "both", "LeaveGroup GetGroupInfo ListGroups"},
		{"Media", "both", "PrepareUpload CompleteUpload GetDownloadURL"},
		{"Message", "agent", "PushStreamDelta EndStream ErrorStream AnswerCardAction"},
		{"Message", "both", "SetMessageReaction RemoveMessageReaction ListMessageReactors SendMessage EditMessage DeleteMessages DeleteHistory RecallMessage GetMessage GetMessageHistory GetThreadHistory SubmitCardAction"},
		{"Push", "user", "RegisterToken UnregisterToken"},
		{"Help", "public", "RequestHelpCode SubmitHelp ReadHelp DeleteByEmail"},
		{"Activity", "user", "SetTyping ConfirmActivity GetReceipts ActivitySettings"},
		{"Workspace", "user", "FindSources ListRevisions ListMemories SetMemory ForwardMessages SetMessageMark ChatState InboxSettings GetPresence ChangeFollowUp ListFollowUps PublishFollowUp"},
		{"Workspace", "agent", "ReadTaskMemory"},
		{"Task", "user", "CreateTask"},
		{"Task", "both", "GetTask ListTasks UpdateTask"},
		{"Safety", "user", "RequestAccountDeletion DeleteAccount ReportMessage ContactSupport ListCases GrantAgentAccess RevokeAgentAccess ListAgentGrants"},
		{"Sync", "user", "GetDifference GetCurrentState"},
	}
	expected := make(map[string]string)
	for _, g := range groups {
		for _, method := range strings.Fields(g.methods) {
			path := "/api.v1." + g.service + "Service/" + method
			require.NotContains(t, expected, path)
			expected[path] = g.policy
		}
	}
	var paths []string
	protoregistry.GlobalFiles.RangeFilesByPackage("api.v1", func(file protoreflect.FileDescriptor) bool {
		for i := range file.Services().Len() {
			service := file.Services().Get(i)
			for j := range service.Methods().Len() {
				paths = append(paths, "/"+string(service.FullName())+"/"+string(service.Methods().Get(j).Name()))
			}
		}
		return true
	})
	auth := NewUnifiedAuthInterceptor(policyValidator(TokenTypeUser), policyValidator(TokenTypeAgent))
	for _, path := range paths {
		require.Contains(t, expected, path)
		policy := expected[path]
		delete(expected, path)
		t.Run(strings.TrimPrefix(path, "/api.v1."), func(t *testing.T) {
			checkRPCPolicy(t, auth, path, policy)
		})
	}
	require.Empty(t, expected)
}

// Use an in-memory Connect handler to isolate middleware from business logic.
// Public methods do not inherit a caller identity from the request header.
func checkRPCPolicy(t *testing.T, auth connect.UnaryInterceptorFunc, path, policy string) {
	t.Helper()
	for _, tc := range []struct {
		name, header string
		kind         TokenType
	}{
		{"anonymous", "", 0},
		{"unknown", "Bearer unknown", 0},
		{"rejected-user", "Bearer " + userTokenPrefix + "rejected", 0},
		{"rejected-agent", "Bearer " + agentTokenPrefix + "rejected", 0},
		{"user", "Bearer " + userTokenPrefix + "accepted", TokenTypeUser},
		{"agent", "Bearer " + agentTokenPrefix + "accepted", TokenTypeAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := http.StatusOK
			switch {
			case policy == "public":
			case tc.kind == 0:
				want = http.StatusUnauthorized
			case policy != "both" && tc.name != policy:
				want = http.StatusForbidden
			}
			called := false
			handler := connect.NewUnaryHandler(path, func(ctx context.Context, _ *connect.Request[apiv1.GetClientConfigRequest]) (*connect.Response[apiv1.GetClientConfigResponse], error) {
				called = true
				id, present := FromContext(ctx)
				require.Equal(t, policy != "public", present)
				if present {
					require.Equal(t, tc.kind, id.TokenType)
				}
				return connect.NewResponse(&apiv1.GetClientConfigResponse{}), nil
			}, connect.WithInterceptors(auth))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			require.Equal(t, want, response.Code)
			require.Equal(t, want == http.StatusOK, called)
		})
	}
}

func TestBuildSkipAuthSet_Isolation(t *testing.T) {
	skip := buildSkipAuthSet([]string{"nonexistent.v1"})
	if skip["/api.v1.AuthService/GetClientConfig"] {
		t.Error("unrelated package skip set should not contain api.v1 procedures")
	}
}
