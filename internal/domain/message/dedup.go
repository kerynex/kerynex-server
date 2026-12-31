package message

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// A sender may retry the same request while another sender independently
// uses the same client ID. Only a confirmed publish can be replayed.
type sendClaim struct {
	key, owner                   string
	messageID, createdAt, rootID int64
}

func (r *Repository) claimSend(ctx context.Context, senderID int32, convID, clientID int64) (sendClaim, error) {
	var nonce [16]byte
	rand.Read(nonce[:])
	claim := sendClaim{
		key:   fmt.Sprintf("dedup:%d:%d:%d", convID, senderID, clientID),
		owner: "pending:" + hex.EncodeToString(nonce[:]),
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for wait := 10 * time.Millisecond; ; wait = min(wait*2, 150*time.Millisecond) {
		// SET NX GET atomically returns the prior value, or nil for the winner.
		value, err := r.rdb.SetArgs(ctx, claim.key, claim.owner, redis.SetArgs{Mode: "NX", Get: true, TTL: time.Minute}).Result()
		if errors.Is(err, redis.Nil) || (err == nil && value == claim.owner) {
			return claim, nil
		}
		if err != nil {
			return sendClaim{}, fmt.Errorf("reserve client message: %w", err)
		}
		if !strings.HasPrefix(value, "pending:") {
			id, created, ok := strings.Cut(value, ":")
			created, root, hasRoot := strings.Cut(created, ":")
			if hasRoot {
				n, err := strconv.ParseInt(root, 10, 64)
				if err != nil || n <= 0 {
					return sendClaim{}, errors.New("invalid cached thread root")
				}
				claim.rootID = n
			}
			var idErr, timeErr error
			claim.messageID, idErr = strconv.ParseInt(id, 10, 64)
			claim.createdAt, timeErr = strconv.ParseInt(created, 10, 64)
			if !ok || idErr != nil || timeErr != nil || claim.messageID <= 0 || claim.createdAt <= 0 {
				return sendClaim{}, errors.New("invalid cached send receipt")
			}
			return claim, nil
		}
		select {
		case <-ctx.Done():
			return sendClaim{}, ctx.Err()
		case <-time.After(wait):
		}
	}
}

var finalizeSend = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[2] == "" then return redis.call("DEL", KEYS[1]) end
redis.call("SET", KEYS[1], ARGV[2], "EX", 300)
return 1
`)

// Release failed attempts without touching a newer claim. A client disconnect
// after the broker's acknowledgement must not prevent storing the receipt.
func (r *Repository) finishSend(ctx context.Context, claim sendClaim) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	receipt := ""
	if claim.messageID > 0 {
		receipt = fmt.Sprintf("%d:%d", claim.messageID, claim.createdAt)
		if claim.rootID > 0 {
			receipt += ":" + strconv.FormatInt(claim.rootID, 10)
		}
	}
	n, err := finalizeSend.Run(ctx, r.rdb, []string{claim.key}, claim.owner, receipt).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("send reservation expired")
	}
	return nil
}
