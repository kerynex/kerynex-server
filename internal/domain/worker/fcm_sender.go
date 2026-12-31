package worker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"google.golang.org/api/option"
)

const fcmMessageTTL = 24 * time.Hour

// ErrInvalidPushRegistration marks a Firebase Installation ID that should be
// removed from the device session instead of retried.
var ErrInvalidPushRegistration = errors.New("invalid push registration")

type firebaseMessagingClient interface {
	Send(context.Context, *messaging.Message) (string, error)
}

// FCMSender sends data-only FCM messages. Android renders the notification
// locally so user preferences, localization, and deep links stay client-owned.
type FCMSender struct {
	client           firebaseMessagingClient
	packageName      string
	previewMaxLength int
	timeout          time.Duration
}

// NewFCMSender initializes Firebase Admin using inline service account JSON,
// a service account file, or Application Default Credentials in that order.
func NewFCMSender(ctx context.Context, cfg config.FCMConfig) (*FCMSender, error) {
	opts := make([]option.ClientOption, 0, 1)
	if cfg.CredentialsJSON != "" {
		opts = append(opts, option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(cfg.CredentialsJSON)))
	} else if cfg.CredentialsPath != "" {
		opts = append(opts, option.WithAuthCredentialsFile(option.ServiceAccount, cfg.CredentialsPath))
	}
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: cfg.ProjectID}, opts...)
	if err != nil {
		return nil, fmt.Errorf("initialize firebase: %w", err)
	}
	client, err := app.Messaging(ctx)
	if err != nil {
		return nil, fmt.Errorf("initialize firebase messaging: %w", err)
	}
	return &FCMSender{
		client:           client,
		packageName:      cfg.PackageName,
		previewMaxLength: cfg.PreviewMaxLength,
		timeout:          cfg.SendTimeout,
	}, nil
}

// Send delivers an OfflinePushEvent to its Firebase Installation ID.
func (s *FCMSender) Send(ctx context.Context, event *natsv1.OfflinePushEvent) error {
	message, err := buildFCMMessage(event, s.packageName, s.previewMaxLength)
	if err != nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := s.client.Send(sendCtx, message); err != nil {
		if messaging.IsUnregistered(err) {
			return fmt.Errorf("%w: %w", ErrInvalidPushRegistration, err)
		}
		return fmt.Errorf("send FCM message: %w", err)
	}
	return nil
}

func buildFCMMessage(event *natsv1.OfflinePushEvent, packageName string, previewMaxLength int) (*messaging.Message, error) {
	if event == nil || event.PushToken == nil || event.PushToken.Token == "" {
		return nil, fmt.Errorf("missing FCM installation ID")
	}
	if event.PushToken.Platform != sharedv1.PushPlatform_PUSH_PLATFORM_FCM {
		return nil, fmt.Errorf("unsupported push platform %s", event.PushToken.Platform)
	}

	data := map[string]string{
		"type":         "sync",
		"recipient_id": strconv.FormatInt(int64(event.RecipientId), 10),
		"device_id":    event.DeviceId,
	}
	if event.Update != nil {
		data["sn"] = strconv.FormatInt(int64(event.Update.Sn), 10)
		data["event_id"] = fmt.Sprintf("%d:%d", event.RecipientId, event.Update.Sn)
		if env := event.Update.GetMessageEnvelope(); env != nil {
			data["conversation_id"] = strconv.FormatInt(env.ConversationId, 10)
			data["message_id"] = strconv.FormatInt(env.MessageId, 10)
			data["created_at"] = strconv.FormatInt(env.CreatedAt, 10)
			if rootID := env.GetThreadRootId(); rootID > 0 {
				data["thread_root_id"] = strconv.FormatInt(rootID, 10)
			}
			if env.GetBody().GetType() == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
				data["type"] = "remove_message"
			}
		}
		if read := event.Update.GetReadReceipt(); read != nil {
			data["type"] = "read"
			data["conversation_id"] = strconv.FormatInt(read.ConversationId, 10)
			data["message_id"] = strconv.FormatInt(read.LastReadMessageId, 10)
		}
		if deleted := event.Update.GetMessageDeleted(); deleted != nil {
			data["type"] = "delete"
			data["conversation_id"] = strconv.FormatInt(deleted.ConversationId, 10)
			data["message_id"] = strconv.FormatInt(deleted.UpToMessageId, 10)
			ids := make([]string, 0, len(deleted.MessageIds))
			for _, id := range deleted.MessageIds {
				ids = append(ids, strconv.FormatInt(id, 10))
			}
			// Large deletions are reconciled through GetDifference instead of overflowing FCM.
			if joined := strings.Join(ids, ","); len(joined) <= 1800 {
				data["message_ids"] = joined
			}
		}
	}
	priority := "normal"
	if !event.NotificationSuppressed && populateVisibleNotificationData(data, event, previewMaxLength) {
		priority = "high"
	}
	ttl := fcmMessageTTL
	return &messaging.Message{
		Fid:  event.PushToken.Token,
		Data: data,
		Android: &messaging.AndroidConfig{
			Priority:              priority,
			TTL:                   &ttl,
			RestrictedPackageName: packageName,
		},
	}, nil
}

func populateVisibleNotificationData(data map[string]string, event *natsv1.OfflinePushEvent, previewMaxLength int) bool {
	if event.Update == nil {
		return false
	}
	switch update := event.Update.Update.(type) {
	case *sharedv1.SnUpdate_MessageEnvelope:
		env := update.MessageEnvelope
		if env == nil || env.Body == nil || env.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
			return false
		}
		data["type"] = "message"
		data["conversation_id"] = strconv.FormatInt(env.ConversationId, 10)
		data["sender_id"] = strconv.FormatInt(int64(env.SenderId), 10)
		data["sender_name"] = truncateUTF8(userDisplayName(event.RelatedUsers, env.SenderId), 80)
		data["mention"] = strconv.FormatBool(model.MentionsUser(env.Body, event.RecipientId))
		for _, user := range event.RelatedUsers {
			if user.GetUserId() == env.SenderId {
				if len(user.GetAvatarUrl()) <= 1024 {
					data["avatar_url"] = user.GetAvatarUrl()
				}
			}
		}
		// FCM reserves message_type for transport metadata.
		data["content_type"] = strconv.FormatInt(int64(env.Body.Type), 10)
		if preview := messagePreview(env.Body, previewMaxLength); preview != "" {
			data["message"] = preview
		}
		if groupID := groupIDFromConversation(env.ConversationId); groupID != 0 {
			data["group_name"] = truncateUTF8(groupDisplayName(event.RelatedGroups, groupID), 80)
		}
		return true
	case *sharedv1.SnUpdate_MessageReactionsChanged:
		reaction := update.MessageReactionsChanged
		if !reaction.GetPresent() || reaction.GetActorId() == event.RecipientId || reaction.GetMessageSenderId() != event.RecipientId {
			return false
		}
		data["type"] = "reaction"
		data["conversation_id"] = strconv.FormatInt(reaction.GetState().GetConversationId(), 10)
		data["message_id"] = strconv.FormatInt(reaction.GetState().GetMessageId(), 10)
		data["revision"] = strconv.FormatInt(reaction.GetState().GetRevision(), 10)
		data["sender_id"] = strconv.FormatInt(int64(reaction.GetActorId()), 10)
		data["sender_name"] = truncateUTF8(userDisplayName(event.RelatedUsers, reaction.GetActorId()), 80)
		data["emoji"] = reaction.GetEmoji()
		data["created_at"] = strconv.FormatInt(reaction.GetCreatedAt(), 10)
		return true
	case *sharedv1.SnUpdate_FriendRequestReceived:
		request := update.FriendRequestReceived.GetRequest()
		if request == nil {
			return false
		}
		data["type"] = "friend_request"
		data["sender_id"] = strconv.FormatInt(int64(request.FromUserId), 10)
		data["request_id"] = strconv.FormatInt(request.RequestId, 10)
		data["created_at"] = strconv.FormatInt(request.CreatedAt, 10)
		data["sender_name"] = userDisplayName(event.RelatedUsers, request.FromUserId)
		if request.Message != "" {
			data["message"] = truncateUTF8(request.Message, previewMaxLength)
		}
		return true
	default:
		return false
	}
}

func messagePreview(body *sharedv1.MessageBody, maxLength int) string {
	if body == nil {
		return ""
	}
	var preview string
	switch content := body.Content.(type) {
	case *sharedv1.MessageBody_Text:
		preview = content.Text.GetText()
	case *sharedv1.MessageBody_Audio:
		preview = content.Audio.GetTranscript()
	case *sharedv1.MessageBody_File:
		preview = content.File.GetFilename()
	case *sharedv1.MessageBody_Markdown:
		preview = content.Markdown.GetRawMarkdown()
	case *sharedv1.MessageBody_Card:
		preview = content.Card.GetFallbackText()
	case *sharedv1.MessageBody_Stream:
		preview = content.Stream.GetAccumulatedText()
	}
	return truncateUTF8(strings.TrimSpace(preview), maxLength)
}

func truncateUTF8(value string, maxLength int) string {
	if maxLength <= 0 || utf8.RuneCountInString(value) <= maxLength {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxLength]) + "…"
}

func userDisplayName(users []*sharedv1.UserInfo, userID int32) string {
	for _, user := range users {
		if user.GetUserId() != userID {
			continue
		}
		if user.GetNickname() != "" {
			return user.GetNickname()
		}
		if user.GetUsername() != "" {
			return user.GetUsername()
		}
	}
	return "Kerynex"
}

func groupDisplayName(groups []*sharedv1.GroupInfo, groupID int32) string {
	for _, group := range groups {
		if group.GetGroupId() == groupID && group.GetName() != "" {
			return group.GetName()
		}
	}
	return ""
}

func groupIDFromConversation(conversationID int64) int32 {
	if conversationID>>32 != 0 {
		return 0
	}
	return int32(conversationID) //nolint:gosec
}
