package message

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	cardActionKeyPrefix = "card_action:"
	callbackTTL         = 5 * time.Minute
)

// CallbackStore manages callback query context in Redis.
type CallbackStore interface {
	SaveCallback(ctx context.Context, conversationID, messageID int64, id string, userID int32) error
	GetCallback(ctx context.Context, conversationID, messageID int64, id string) (userID int32, err error)
	DeleteCallback(ctx context.Context, conversationID, messageID int64, id string) error
}

// RedisCallbackStore implements CallbackStore using Redis hashes.
type RedisCallbackStore struct {
	rdb redis.UniversalClient
}

var _ CallbackStore = (*RedisCallbackStore)(nil)

// NewRedisCallbackStore creates a new Redis callback store.
func NewRedisCallbackStore(rdb redis.UniversalClient) *RedisCallbackStore {
	return &RedisCallbackStore{rdb: rdb}
}

func callbackKey(conversationID, messageID int64, id string) string {
	return cardActionKeyPrefix + strconv.FormatInt(conversationID, 10) + ":" + strconv.FormatInt(messageID, 10) + ":" + id
}

func (s *RedisCallbackStore) SaveCallback(ctx context.Context, conversationID, messageID int64, id string, userID int32) error {
	key := callbackKey(conversationID, messageID, id)
	return s.rdb.Set(ctx, key, strconv.FormatInt(int64(userID), 10), callbackTTL).Err()
}

func (s *RedisCallbackStore) GetCallback(ctx context.Context, conversationID, messageID int64, id string) (int32, error) {
	key := callbackKey(conversationID, messageID, id)
	val, err := s.rdb.Get(ctx, key).Result()
	if err != nil {
		return 0, fmt.Errorf("get callback: %w", err)
	}
	uid, _ := strconv.ParseInt(val, 10, 32)
	return int32(uid), nil //nolint:gosec
}

func (s *RedisCallbackStore) DeleteCallback(ctx context.Context, conversationID, messageID int64, id string) error {
	return s.rdb.Del(ctx, callbackKey(conversationID, messageID, id)).Err()
}
