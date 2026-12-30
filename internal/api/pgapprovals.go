package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const approvalColumns = `q.id, q.user_id, q.token_id, t.name, t.prefix, COALESCE(g.redirect_uri, ''), (` + apiTokenLive + `),
	q.method, q.route, q.path, q.request_hash, q.body_sealed, q.status, COALESCE(q.result_status, 0), q.result_code,
	q.created_at, q.expires_at, q.decided_at`

const approvalTables = `approval_requests q JOIN api_tokens t ON t.id = q.token_id LEFT JOIN oauth_grants g ON g.token_id = t.id`

func scanApproval(row rowScanner) (*Approval, error) {
	var q Approval
	var redirect string
	var decided sql.NullTime
	if err := row.Scan(&q.ID, &q.UserID, &q.Key.ID, &q.Key.Name, &q.Key.Prefix, &redirect, &q.KeyLive,
		&q.Method, &q.Route, &q.Path, &q.RequestHash, &q.BodySealed, &q.Status, &q.ResultStatus, &q.ResultCode,
		&q.CreatedAt, &q.ExpiresAt, &decided); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	q.Key.App, q.DecidedAt = redirectTarget(redirect), nullTimePtr(decided)
	return &q, nil
}

// CreateApproval locks the key so that its requests are counted one after another and never outlive it.
func (p *PGRepo) CreateApproval(ctx context.Context, q *Approval, limit int, now time.Time) (bool, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM api_tokens t WHERE t.id = $1 AND `+apiTokenLive+` FOR UPDATE`, q.Key.ID, now).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, ErrNotFound
	case err != nil:
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM approval_requests WHERE created_at < $1`, now.Add(-approvalKept)); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE approval_requests SET body_sealed = NULL WHERE expires_at <= $1 AND body_sealed IS NOT NULL`, now); err != nil {
		return false, err
	}
	err = tx.QueryRowContext(ctx,
		`SELECT id, created_at, expires_at FROM approval_requests
		  WHERE token_id = $1 AND request_hash = $2 AND status = 'pending' AND expires_at > $3`, q.Key.ID, q.RequestHash, now).
		Scan(&q.ID, &q.CreatedAt, &q.ExpiresAt)
	switch {
	case err == nil:
		return false, tx.Commit()
	case !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	var waiting int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM approval_requests WHERE token_id = $1 AND status = 'pending' AND expires_at > $2`, q.Key.ID, now).
		Scan(&waiting); err != nil {
		return false, err
	}
	if waiting >= limit {
		return false, ErrApprovalLimit
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO approval_requests (id, user_id, token_id, method, route, path, request_hash, body_sealed, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		q.ID, q.UserID, q.Key.ID, q.Method, q.Route, q.Path, q.RequestHash, q.BodySealed, q.CreatedAt, q.ExpiresAt); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (p *PGRepo) ListApprovals(ctx context.Context, userID, keyID string, limit int, now time.Time) ([]Approval, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT `+approvalColumns+` FROM `+approvalTables+`
		  WHERE q.user_id = $1 AND ($3 = '' OR q.token_id = $3)
		  ORDER BY (q.status = 'pending' AND q.expires_at > $2) DESC, q.created_at DESC, q.id LIMIT $4`, userID, now, keyID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		q, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *q)
	}
	return out, rows.Err()
}

func (p *PGRepo) Approval(ctx context.Context, userID, keyID, id string, now time.Time) (*Approval, error) {
	return scanApproval(p.db.QueryRowContext(ctx,
		`SELECT `+approvalColumns+` FROM `+approvalTables+`
		  WHERE q.id = $1 AND q.user_id = $3 AND ($4 = '' OR q.token_id = $4)`, id, now, userID, keyID))
}

// DecideApproval locks the request and its key, so one decision wins and none comes after the key is revoked.
func (p *PGRepo) DecideApproval(ctx context.Context, userID, id string, to ApprovalStatus, now time.Time) (*Approval, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	q, err := scanApproval(tx.QueryRowContext(ctx,
		`SELECT `+approvalColumns+` FROM `+approvalTables+` WHERE q.id = $1 AND q.user_id = $3 FOR UPDATE OF q, t`, id, now, userID))
	if err != nil {
		return nil, err
	}
	if q.statusAt(now) != ApprovalPending {
		return nil, ErrConflict
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE approval_requests SET status = $2, decided_at = $3, body_sealed = NULL WHERE id = $1`, id, string(to), now); err != nil {
		return nil, err
	}
	q.Status, q.DecidedAt = to, &now
	return q, tx.Commit()
}

func (p *PGRepo) FinishApproval(ctx context.Context, q *Approval) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE approval_requests SET status = $2, result_status = $3, result_code = $4 WHERE id = $1 AND status = 'running'`,
		q.ID, string(q.Status), q.ResultStatus, q.ResultCode)
	return err
}
