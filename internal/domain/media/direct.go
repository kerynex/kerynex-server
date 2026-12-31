package media

import (
	"context"
	"time"

	"github.com/google/uuid"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
)

func (s *Service) PrepareUpload(ctx context.Context, uid int32, m *apiv1.PrepareUploadRequest) (*apiv1.PrepareUploadResponse, error) {
	key, err := validateUpload(m.Purpose, m.ContentType, m.Size)
	if err != nil {
		return nil, err
	}
	if err := s.budget(ctx, uid, "upload", m.Size); err != nil {
		return nil, err
	}
	id := uuid.Must(uuid.NewV7()).String()
	var target *apiv1.PrepareUploadResponse
	if s.oss != nil {
		target, err = s.signOSS(ctx, id, m)
	} else {
		target, err = s.signS3(ctx, id, m)
	}
	if err != nil {
		return nil, err
	}
	if err := s.files.track(ctx, s.storeID(), id, key+id, uid, m.Size, s.limits); err != nil {
		return nil, err
	}
	now := time.Now()
	sess := &uploadSession{SessionID: id, Store: s.storeID(), UploaderID: uid, Purpose: int32(m.Purpose), FileName: m.FileName, ContentType: m.ContentType, Size: m.Size, CreatedAt: now.UnixMilli()}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return nil, err
	}
	return target, nil
}
