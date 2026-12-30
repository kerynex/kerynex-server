package media

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	sessionPrefix = "upload_session:"
	sessionTTL    = 15 * time.Minute
	maxFileSize   = 100 * 1024 * 1024 // 100 MB
)

// uploadSession holds the state of a direct upload session.
type uploadSession struct {
	SessionID   string
	Store       string
	Purpose     int32
	UploaderID  int32
	FileName    string
	ContentType string
	Size        int64
	CreatedAt   int64
}

// SessionStore manages direct upload sessions in Redis.
type SessionStore struct {
	rdb redis.UniversalClient
}

// NewSessionStore creates a new upload session store.
func NewSessionStore(rdb redis.UniversalClient) *SessionStore {
	return &SessionStore{rdb: rdb}
}

func sessionKey(sessionID string) string {
	return sessionPrefix + sessionID
}

// Create stores a new upload session in Redis.
func (s *SessionStore) Create(ctx context.Context, sess *uploadSession) error {
	key := sessionKey(sess.SessionID)
	fields := map[string]any{
		"uploader_id":  sess.UploaderID,
		"store":        sess.Store,
		"file_name":    sess.FileName,
		"content_type": sess.ContentType,
		"size":         sess.Size,
		"purpose":      sess.Purpose,
		"created_at":   sess.CreatedAt,
	}
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, sessionTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// Find loads an upload session from Redis. Returns nil if not found.
func (s *SessionStore) Find(ctx context.Context, sessionID string) (*uploadSession, error) {
	vals, err := s.rdb.HGetAll(ctx, sessionKey(sessionID)).Result()
	if err != nil {
		return nil, fmt.Errorf("redis hgetall upload session: %w", err)
	}
	if len(vals) == 0 {
		return nil, nil
	}
	return deserializeSession(sessionID, vals), nil
}

// Delete removes a completed session.
func (s *SessionStore) Delete(ctx context.Context, sess *uploadSession) error {
	return s.rdb.Del(ctx, sessionKey(sess.SessionID)).Err()
}

func deserializeSession(sessionID string, vals map[string]string) *uploadSession {
	sess := &uploadSession{SessionID: sessionID}
	if v, ok := vals["uploader_id"]; ok {
		id, _ := strconv.ParseInt(v, 10, 32)
		sess.UploaderID = int32(id)
	}
	sess.FileName = vals["file_name"]
	sess.ContentType = vals["content_type"]
	if v, ok := vals["size"]; ok {
		sess.Size, _ = strconv.ParseInt(v, 10, 64)
	}

	sess.Store = vals["store"]
	purpose, _ := strconv.ParseInt(vals["purpose"], 10, 32)
	sess.Purpose = int32(purpose)
	if v, ok := vals["created_at"]; ok {
		sess.CreatedAt, _ = strconv.ParseInt(v, 10, 64)
	}
	return sess
}
