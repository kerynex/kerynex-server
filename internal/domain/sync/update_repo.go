package sync

import (
	"context"
	"fmt"
	"math"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/storage"
	"google.golang.org/protobuf/proto"
)

type UpdateRepo struct {
	storage.Updates
}

func NewUpdateRepo(updates storage.Updates) *UpdateRepo {
	return &UpdateRepo{Updates: updates}
}

// Append publishes a sequence number only when the corresponding row is durable.
// If another writer wins, retry from its new head without overwriting its payload.
func (r *UpdateRepo) Append(ctx context.Context, userID int32, update *sharedv1.SnUpdate) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := r.GetCurrentSN(ctx, userID)
		if err != nil {
			return err
		}
		if current == math.MaxInt32 {
			return fmt.Errorf("update sequence exhausted")
		}
		update.Sn = current + 1
		body, err := proto.Marshal(update)
		if err != nil {
			return err
		}
		inserted, err := r.InsertUpdate(ctx, userID, update.Sn, body)
		if err != nil || inserted {
			return err
		}
	}
}
