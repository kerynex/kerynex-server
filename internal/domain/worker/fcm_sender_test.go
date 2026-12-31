package worker

import (
	"strings"
	"testing"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/stretchr/testify/require"
)

func TestBuildFCMMessage_TextMessage(t *testing.T) {
	event := &natsv1.OfflinePushEvent{
		RecipientId: 200,
		PushToken: &sharedv1.PushTokenInfo{
			Token:    "fid-1",
			Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM,
		},
		Update: &sharedv1.SnUpdate{
			Sn: 9,
			Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: &sharedv1.MessageEnvelope{
				ConversationId: 42,
				SenderId:       100,
				Body: &sharedv1.MessageBody{
					Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
					Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{
						Text: "hello",
					}},
				},
			}},
		},
		RelatedUsers: []*sharedv1.UserInfo{{UserId: 100, Nickname: "Alice"}},
	}

	message, err := buildFCMMessage(event, "io.github.kerynex.android", 100)
	require.NoError(t, err)
	require.Equal(t, "fid-1", message.Fid)
	require.Equal(t, "high", message.Android.Priority)
	require.Equal(t, "io.github.kerynex.android", message.Android.RestrictedPackageName)
	require.Equal(t, "message", message.Data["type"])
	require.Equal(t, "1", message.Data["content_type"])
	require.NotContains(t, message.Data, "message_type")
	require.Equal(t, "9", message.Data["sn"])
	require.Equal(t, "42", message.Data["conversation_id"])
	require.Equal(t, "Alice", message.Data["sender_name"])
	require.Equal(t, "hello", message.Data["message"])
	require.NotContains(t, message.Data, "thread_root_id")

	env := event.Update.GetMessageEnvelope()
	rootID := int64(9007199254740993)
	env.MessageId = rootID + 1
	env.ThreadRootId = &rootID
	message, err = buildFCMMessage(event, "io.github.kerynex.android", 100)
	require.NoError(t, err)
	require.Equal(t, "message", message.Data["type"])
	require.Equal(t, "9007199254740993", message.Data["thread_root_id"])
	require.Equal(t, "9007199254740994", message.Data["message_id"])

	env.Body = &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_RECALLED}
	for _, suppressed := range []bool{false, true} {
		event.NotificationSuppressed = suppressed
		message, err = buildFCMMessage(event, "io.github.kerynex.android", 100)
		require.NoError(t, err)
		require.Equal(t, "remove_message", message.Data["type"])
		require.Equal(t, "9007199254740993", message.Data["thread_root_id"])
		require.NotContains(t, message.Data, "message")
		require.NotContains(t, message.Data, "sender_name")
	}
}

func TestBuildFCMMessage_SuppressedIsDataOnlySync(t *testing.T) {
	event := &natsv1.OfflinePushEvent{
		NotificationSuppressed: true,
		PushToken: &sharedv1.PushTokenInfo{
			Token:    "fid-1",
			Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM,
		},
		Update: &sharedv1.SnUpdate{Sn: 10},
	}

	message, err := buildFCMMessage(event, "io.github.kerynex.android", 100)
	require.NoError(t, err)
	require.Equal(t, "normal", message.Android.Priority)
	require.Equal(t, "sync", message.Data["type"])
	require.Equal(t, "10", message.Data["sn"])
	require.Equal(t, "0:10", message.Data["event_id"])
}

func TestBuildFCMMessage_FriendRequest(t *testing.T) {
	event := &natsv1.OfflinePushEvent{
		PushToken: &sharedv1.PushTokenInfo{
			Token:    "fid-1",
			Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM,
		},
		Update: &sharedv1.SnUpdate{
			Update: &sharedv1.SnUpdate_FriendRequestReceived{
				FriendRequestReceived: &sharedv1.FriendRequestReceivedEvent{
					Request: &sharedv1.PendingRequestItem{FromUserId: 100, Message: "hi"},
				},
			},
		},
		RelatedUsers: []*sharedv1.UserInfo{{UserId: 100, Username: "alice"}},
	}

	message, err := buildFCMMessage(event, "io.github.kerynex.android", 100)
	require.NoError(t, err)
	require.Equal(t, "friend_request", message.Data["type"])
	require.Equal(t, "alice", message.Data["sender_name"])
	require.Equal(t, "hi", message.Data["message"])
}

func TestTruncateUTF8(t *testing.T) {
	value := strings.Repeat("界", 5)
	require.Equal(t, "界界界…", truncateUTF8(value, 3))
}

func TestBuildFCMMessage_RejectsMissingFID(t *testing.T) {
	_, err := buildFCMMessage(&natsv1.OfflinePushEvent{}, "io.github.kerynex.android", 100)
	require.Error(t, err)
}

func TestBuildFCMMessage_ReactionTargetsOnlyAuthor(t *testing.T) {
	event := &natsv1.OfflinePushEvent{RecipientId: 1, DeviceId: "android", PushToken: &sharedv1.PushTokenInfo{Token: "fid", Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM}, Update: &sharedv1.SnUpdate{Sn: 8, Update: &sharedv1.SnUpdate_MessageReactionsChanged{MessageReactionsChanged: &sharedv1.MessageReactionsChangedEvent{State: &sharedv1.MessageReactions{ConversationId: 42, MessageId: 3, Revision: 2}, ActorId: 2, MessageSenderId: 1, Present: true, Emoji: "👍"}}}}
	message, err := buildFCMMessage(event, "app", 100)
	require.NoError(t, err)
	require.Equal(t, "reaction", message.Data["type"])
	require.Equal(t, "1", message.Data["recipient_id"])
	require.Equal(t, "android", message.Data["device_id"])
	require.Equal(t, "2", message.Data["revision"])
	require.Equal(t, "high", message.Android.Priority)
	event.RecipientId = 3
	message, err = buildFCMMessage(event, "app", 100)
	require.NoError(t, err)
	require.Equal(t, "sync", message.Data["type"])
	require.Equal(t, "normal", message.Android.Priority)
	event.RecipientId = 1
	event.Update.GetMessageReactionsChanged().Present = false
	message, err = buildFCMMessage(event, "app", 100)
	require.NoError(t, err)
	require.Equal(t, "normal", message.Android.Priority)
}

func TestBuildFCMMessage_ReadCleanupIsSilent(t *testing.T) {
	event := &natsv1.OfflinePushEvent{NotificationSuppressed: true, PushToken: &sharedv1.PushTokenInfo{Token: "fid", Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM}, Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_ReadReceipt{ReadReceipt: &sharedv1.ReadReceiptEvent{ConversationId: 42, LastReadMessageId: 10}}}}
	message, err := buildFCMMessage(event, "app", 100)
	require.NoError(t, err)
	require.Equal(t, "read", message.Data["type"])
	require.Equal(t, "10", message.Data["message_id"])
	require.Equal(t, "normal", message.Android.Priority)
}
