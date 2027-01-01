package message

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
)

func (h Safety) RequestHelpCode(ctx context.Context, r *connect.Request[api.RequestHelpCodeRequest]) (*connect.Response[api.RequestHelpCodeResponse], error) {
	challenge, ttl, err := h.Auth.RequestHelpCode(ctx, r.Msg.Email, r.Msg.Purpose)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.RequestHelpCodeResponse{Challenge: challenge, ExpiresIn: ttl}), nil
}

func (h Safety) DeleteByEmail(ctx context.Context, r *connect.Request[api.DeleteByEmailRequest]) (*connect.Response[api.DeleteByEmailResponse], error) {
	if err := h.Auth.DeleteByEmail(ctx, r.Msg.Challenge, r.Msg.Code); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.DeleteByEmailResponse{}), nil
}

func (h Safety) SubmitHelp(ctx context.Context, r *connect.Request[api.SubmitHelpRequest]) (*connect.Response[api.SubmitHelpResponse], error) {
	uid, email, err := h.Auth.VerifyHelp(ctx, r.Msg.Challenge, r.Msg.Code)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(token))
	var id int64
	tx, err := h.Messages.repo.pg.Begin(ctx)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if uid > 0 {
		var active bool
		if err = tx.QueryRow(ctx, "SELECT NOT retired AND COALESCE(email=$2,false) FROM users WHERE id=$1 FOR UPDATE", uid, email).Scan(&active); err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if !active {
			uid = 0
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO safety_cases(reporter,reason,detail,receipt_hash,restriction_case_id)
 VALUES(NULLIF($1::integer,0),'web_support',$2,$3,(SELECT case_id FROM sending_restrictions WHERE user_id=$1)) RETURNING id`, uid, r.Msg.Detail, sum[:]).Scan(&id)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.SubmitHelpResponse{CaseId: id, Receipt: token}), nil
}

func (h Safety) ReadHelp(ctx context.Context, r *connect.Request[api.ReadHelpRequest]) (*connect.Response[api.ReadHelpResponse], error) {
	sum := sha256.Sum256([]byte(r.Msg.Receipt))
	response := new(api.ReadHelpResponse)
	err := h.Messages.repo.pg.QueryRow(ctx, `SELECT id,status,response FROM safety_cases WHERE receipt_hash=$1 AND (closed_at IS NULL OR closed_at>now()-interval '30 days')
 UNION ALL
 SELECT 0,status,'' FROM deletion_progress WHERE receipt_hash=$1 AND (expires_at IS NULL OR expires_at>now())`, sum[:]).Scan(&response.CaseId, &response.Status, &response.Response)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("receipt unavailable"))
	}
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(response), nil
}
