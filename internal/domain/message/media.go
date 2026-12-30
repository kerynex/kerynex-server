package message

import (
	"context"
	"slices"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
)

func attachmentIDs(b *sharedv1.MessageBody) []string {
	var id, thumb string
	switch {
	case b.GetFile() != nil:
		id = b.GetFile().FileId
	case b.GetImage() != nil:
		id, thumb = b.GetImage().FileId, b.GetImage().ThumbnailFileId
	case b.GetAudio() != nil:
		id = b.GetAudio().FileId
	case b.GetVideo() != nil:
		id, thumb = b.GetVideo().FileId, b.GetVideo().ThumbnailFileId
	default:
		return nil
	}
	if thumb != "" && thumb != id {
		return []string{id, thumb}
	}
	return []string{id}
}

func (r *Repository) checkFiles(ctx context.Context, uid int32, ids []string) error {
	var n int
	err := r.pg.QueryRow(ctx, "SELECT count(*) FROM files WHERE uploader_id=$1 AND purpose=$2 AND file_id=ANY($3)", uid, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, ids).Scan(&n)
	if err != nil {
		return err
	}
	if n != len(ids) {
		return kxerr.ErrFileNotFound
	}
	return nil
}

func (r *Repository) linkFiles(ctx context.Context, uid int32, conv, id int64, ids []string) error {
	res, err := r.pg.Exec(ctx, `WITH owned AS (
 SELECT file_id FROM files WHERE uploader_id=$1 AND purpose=$2 AND file_id=ANY($3) FOR KEY SHARE)
 INSERT INTO media_links SELECT file_id,$4,$5 FROM owned WHERE (SELECT count(*) FROM owned)=$6`, uid, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, ids, conv, id, len(ids))
	if err != nil {
		return err
	}
	if res.RowsAffected() != int64(len(ids)) {
		return kxerr.ErrFileNotFound
	}
	return nil
}

// A link is an index, never a capability. Recheck membership, deletion
// watermarks, recall state and the stored message on each signature request.
func (r *Repository) CanDownload(ctx context.Context, uid int32, file string) (bool, error) {
	rows, err := r.pg.Query(ctx, `SELECT l.conversation_id,l.message_id FROM media_links l
 LEFT JOIN message_reaction_state s USING (conversation_id,message_id)
 WHERE l.file_id=$1 AND NOT coalesce(s.closed,false) ORDER BY l.conversation_id,l.message_id DESC`, file)
	if err != nil {
		return false, err
	}
	var links [][2]int64
	for rows.Next() {
		var pair [2]int64
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			rows.Close()
			return false, err
		}
		links = append(links, pair)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, link := range links {
		conv, id := link[0], link[1]
		a, b := model.ConversationUserIDs(conv)
		if a == 0 {
			var member bool
			if err := r.pg.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1 AND user_id=$2)", conv, uid).Scan(&member); err != nil {
				return false, err
			}
			if !member {
				continue
			}
		} else if uid != a && uid != b {
			continue
		}
		ok, err := r.CanRead(ctx, conv, uid)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		msg, err := r.visibleMessage(ctx, uid, conv, id)
		if err != nil {
			return false, err
		}
		if msg != nil && msg.MessageId == id && msg.GetBody().GetType() != sharedv1.MessageType_MESSAGE_TYPE_RECALLED && slices.Contains(attachmentIDs(msg.Body), file) {
			return true, nil
		}
	}
	return false, nil
}
