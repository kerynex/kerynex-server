package message

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/session"
	nats "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/redis/go-redis/v9"
)

// Aggregate by session in Redis. The identity, key and server clock never come
// from the composer. Stop tombstones outlive the indicator to reject retries.
var typingLease = redis.NewScript(`
local seq=redis.call('get',KEYS[2])
if seq and (#seq>#ARGV[2] or (#seq==#ARGV[2] and seq>=ARGV[2])) then return {} end
local clock=redis.call('time')
local now=clock[1]*1000+math.floor(clock[2]/1000)
redis.call('set',KEYS[2],ARGV[2],'PX',30000)
redis.call('zremrangebyscore',KEYS[1],'-inf',now)
if ARGV[3]=='1' then
 redis.call('zadd',KEYS[1],now+6000,ARGV[1])
 redis.call('pexpire',KEYS[1],6000)
else
 redis.call('zrem',KEYS[1],ARGV[1])
end
local newest=redis.call('zrevrange',KEYS[1],0,0,'WITHSCORES')
local rev=math.max(now*1000,tonumber(redis.call('get',KEYS[3]) or 0)+1)
redis.call('set',KEYS[3],string.format('%.0f',rev),'PX',30000)
return {rev,tonumber(newest[2] or 0)}
`)
var typingBudget = redis.NewScript(`
for i,k in ipairs(KEYS) do
 local n=redis.call('incr',k)
 if n==1 then redis.call('expire',k,6) end
 if n>tonumber(ARGV[i]) then return 0 end
end
return 1
`)

func (h Activity) SetTyping(ctx context.Context, r *connect.Request[api.SetTypingRequest]) (*connect.Response[api.SetTypingResponse], error) {
	id := middleware.MustFromContext(ctx)
	repo := h.Messages.repo
	q := r.Msg
	uid, conv, root := id.UserID, q.ConversationId, q.ThreadRootId
	out := connect.NewResponse(&api.SetTypingResponse{})
	prefix := fmt.Sprintf("typing:{%d}:", uid)
	scope := fmt.Sprintf("%s%d:%d", prefix, conv, root)
	ok, err := typingBudget.Run(ctx, repo.rdb, []string{prefix + "all", fmt.Sprintf("%s%d", prefix, conv)}, 24, 8).Int()
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if ok == 0 {
		return nil, connect.NewError(connect.CodeResourceExhausted, fmt.Errorf("typing throttled"))
	}
	peer, err := repo.activityPeer(ctx, conv, uid)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if err = repo.checkSending(ctx, uid); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	var enabled bool
	var name string
	err = repo.pg.QueryRow(ctx, "SELECT share_typing,coalesce(nullif(nickname,''),username) FROM users WHERE id=$1", uid).Scan(&enabled, &name)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if !enabled {
		return out, nil
	}
	if root > 0 {
		m, err := repo.visibleMessage(ctx, uid, conv, root)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if m == nil || m.ReplyTo != nil || m.Body.GetRecalled() != nil {
			return nil, kxerr.ToConnect(kxerr.ErrMessageNotFound)
		}
	}
	v, err := typingLease.Run(ctx, repo.rdb, []string{scope, scope + ":s:" + id.SessionID, scope + ":rev"}, id.SessionID, q.Sequence, q.Active).Int64Slice()
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if len(v) == 2 {
		e := &shared.TypingEvent{ConversationId: conv, ThreadRootId: root, UserId: uid, Name: name, Revision: v[0], ExpiresAt: v[1]}
		h.push(ctx, uid, conv, peer, root, &shared.NonSnUpdate{Update: &shared.NonSnUpdate_Typing{Typing: e}})
	}
	return out, nil
}

// One membership/device query and one pipelined presence check. No durable
// update or offline push is created, including when the gateway is unavailable.
func (h Activity) push(ctx context.Context, uid int32, conv int64, peer int32, root int64, event *shared.NonSnUpdate) {
	repo := h.Messages.repo
	rows, err := repo.pg.Query(ctx, `SELECT u.id,d.device_id,d.session_id FROM users u JOIN device_sessions d ON d.user_id=u.id
 WHERE u.account_type=1 AND u.id<>$2 AND NOT u.retired AND (u.id=$3 OR EXISTS
 (SELECT 1 FROM group_members g WHERE g.group_id=$1::bigint AND g.user_id=u.id)) AND `+unblocked, conv, uid, peer)
	if err != nil {
		return
	}
	defer rows.Close()
	type target struct {
		user   int32
		device string
		online *redis.IntCmd
	}
	var targets []target
	p := repo.rdb.Pipeline()
	for rows.Next() {
		var t target
		var sid string
		if rows.Scan(&t.user, &t.device, &sid) != nil {
			return
		}
		t.online = p.Exists(ctx, session.OnlineKey(t.user, t.device, sid))
		targets = append(targets, t)
	}
	if rows.Err() != nil {
		return
	}
	if _, err := p.Exec(ctx); err != nil {
		return
	}
	visible := map[int32]bool{}
	for _, t := range targets {
		if t.online.Val() != 1 {
			continue
		}
		if root != 0 {
			if _, ok := visible[t.user]; !ok {
				m, e := repo.visibleMessage(ctx, t.user, conv, root)
				visible[t.user] = e == nil && m != nil && m.Body.GetRecalled() == nil
			}
			if !visible[t.user] {
				continue
			}
		}
		if e := event.GetTyping(); e != nil && e.ExpiresAt != 0 && e.ExpiresAt <= time.Now().UnixMilli() {
			return
		}
		_ = h.Messages.pub.PublishOnlinePush(ctx, t.user, t.device, &nats.OnlinePushEvent{UserId: t.user, DeviceId: t.device, Payload: &nats.OnlinePushEvent_NonSnUpdate{NonSnUpdate: event}})
	}
}
