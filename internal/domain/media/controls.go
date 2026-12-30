package media

import (
	"context"
	"fmt"
	"mime"
	"strings"
	"time"

	"github.com/google/uuid"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

func validateUpload(p sharedv1.MediaPurpose, typ string, n int64) (string, error) {
	allowed, ok := allowedMIME[p]
	if !ok {
		return "", kxerr.ErrInvalidPurpose
	}
	if n <= 0 || n > maxFileSize {
		return "", kxerr.ErrFileTooLarge
	}
	base, _, err := mime.ParseMediaType(typ)
	if err != nil || !strings.Contains(base, "/") || strings.ContainsAny(typ, "\r\n") {
		return "", kxerr.ErrUnsupportedFileType
	}
	if allowed == nil {
		return privatePrefix, nil
	}
	if !allowed[typ] {
		return "", kxerr.ErrUnsupportedFileType
	}
	if n > maxAvatarSize {
		return "", kxerr.ErrFileTooLarge
	}
	return publicPrefix, nil
}

// Reserve declared bytes before issuing any upload authorization.
func (s *Service) budget(ctx context.Context, uid int32, kind string, n int64) error {
	limit := map[string]int{"upload": 30, "part": 240, "sign": 120}[kind]
	prefix := fmt.Sprintf("media:{%d}:", uid)
	ok, err := s.sessions.rdb.Eval(ctx, `
 local count=redis.call('incr',KEYS[1])
 if count==1 then redis.call('expire',KEYS[1],60) end
 if count>tonumber(ARGV[1]) then return 0 end
 local n=tonumber(ARGV[2])
 if n>0 then
  if tonumber(redis.call('get',KEYS[2]) or '0')+n>tonumber(ARGV[3]) then return 0 end
  if redis.call('incrby',KEYS[2],n)==n then redis.call('expire',KEYS[2],86400) end
 end
 return 1`, []string{prefix + kind, prefix + "bytes"}, limit, n, 1<<30).Int()
	if err != nil {
		return err
	}
	if ok == 0 {
		return kxerr.ErrMediaRateLimited
	}
	return nil
}

func (s *SessionStore) lock(ctx context.Context, id string) (func(), error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, kxerr.ErrUploadSessionNotFound
	}
	key, nonce := "upload_lock:"+id, uuid.NewString()
	ok, err := s.rdb.SetNX(ctx, key, nonce, 2*time.Minute).Result()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, kxerr.ErrMediaRateLimited
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s.rdb.Eval(ctx, `if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('del',KEYS[1]) end return 0`, []string{key}, nonce)
	}, nil
}
