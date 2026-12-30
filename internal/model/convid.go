package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// PrivateConversationID computes the deterministic PRIVATE conversation
// ID from two user IDs:
//
//	int64(max(a,b)) << 32 | int64(min(a,b))
func PrivateConversationID(a, b int32) int64 {
	hi, lo := a, b
	if lo > hi {
		hi, lo = lo, hi
	}
	return int64(hi)<<32 | int64(lo)
}

// ConversationType returns PRIVATE or GROUP based on the conversation ID
// encoding. GROUP IDs have high 32 bits == 0.
func ConversationType(conversationID int64) sharedv1.ConversationType {
	if conversationID>>32 == 0 {
		return sharedv1.ConversationType_CONVERSATION_TYPE_GROUP
	}
	return sharedv1.ConversationType_CONVERSATION_TYPE_PRIVATE
}

// ConversationPeerID extracts the peer user ID from a PRIVATE
// conversation ID given the current user's ID. For GROUP conversations
// it returns the group ID.
func ConversationPeerID(conversationID int64, convType sharedv1.ConversationType, currentUserID int32) int32 {
	if convType == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
		return int32(conversationID) //nolint:gosec
	}
	high := int32(conversationID >> 32)       //nolint:gosec
	low := int32(conversationID & 0xFFFFFFFF) //nolint:gosec
	if high == currentUserID {
		return low
	}
	return high
}

// ConversationUserIDs extracts both user IDs from a PRIVATE conversation
// ID. Returns (0, 0) for GROUP conversations.
func ConversationUserIDs(conversationID int64) (int32, int32) {
	high := int32(conversationID >> 32) //nolint:gosec
	if high == 0 {
		return 0, 0
	}
	low := int32(conversationID & 0xFFFFFFFF) //nolint:gosec
	return high, low
}
