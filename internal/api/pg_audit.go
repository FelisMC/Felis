package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

func (p *PGRepo) Audit(ctx context.Context, e AuditEntry) error {
	// A nil Payload is stored as SQL NULL, not the text "null".
	var payload any
	if len(e.Payload) > 0 {
		payload = string(e.Payload)
	}
	// actor_user_id resolves through users so a purged account lands as NULL instead of failing the foreign key.
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO audit_logs (actor, source, action, server_name, request_id, payload,
		                         actor_user_id, client_ip, user_agent)
		 VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6,
		         (SELECT id FROM users WHERE id = NULLIF($7, '')), NULLIF($8, '')::inet, NULLIF($9, ''))`,
		e.Actor, e.Source, e.Action, e.ServerName, e.RequestID, payload,
		e.ActorUserID, e.ClientIP, e.UserAgent)
	return err
}

// likeEscaper makes text literal inside a LIKE pattern, whose default escape character is the backslash.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (p *PGRepo) ListAudit(ctx context.Context, q AuditQuery) ([]AuditRecord, error) {
	var (
		conds []string
		args  []any
	)
	// Every question mark in cond becomes the placeholder of v.
	where := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if q.Actor != "" {
		where(`actor ILIKE ?`, "%"+likeEscaper.Replace(q.Actor)+"%")
	}
	if q.Action != "" {
		where(`action LIKE ?`, likeEscaper.Replace(q.Action)+"%")
	}
	if q.Server != "" {
		where(`(split_part(server_name, ':', 1) = ? OR server_name = ?)`, q.Server)
	}
	if !q.Since.IsZero() {
		where(`created_at >= ?`, q.Since)
	}
	if !q.Until.IsZero() {
		where(`created_at < ?`, q.Until)
	}
	if q.Keyword != "" {
		where(`(actor ILIKE ? OR action ILIKE ? OR server_name ILIKE ? OR payload::text ILIKE ?)`,
			"%"+likeEscaper.Replace(q.Keyword)+"%")
	}
	if q.BeforeID > 0 {
		where(`id < ?`, q.BeforeID)
	}
	for _, action := range q.Exclude {
		where(`action <> ?`, action)
	}
	query := `SELECT id, created_at, actor, actor_user_id, source, action, server_name, request_id,
		host(client_ip), user_agent, payload::text FROM audit_logs`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	args = append(args, q.Limit)
	query += ` ORDER BY id DESC LIMIT $` + strconv.Itoa(len(args))

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRecord
	for rows.Next() {
		var (
			r       AuditRecord
			payload *string
		)
		if err := rows.Scan(&r.ID, &r.CreatedAt, &r.Actor, &r.ActorUserID, &r.Source, &r.Action,
			&r.ServerName, &r.RequestID, &r.ClientIP, &r.UserAgent, &payload); err != nil {
			return nil, err
		}
		r.CreatedAt = r.CreatedAt.UTC()
		if payload != nil {
			r.Payload = json.RawMessage(*payload)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGRepo) CountAuthFailures(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := p.db.QueryRowContext(ctx,
		`SELECT count(*) FROM audit_logs WHERE action LIKE 'auth.%.failed' AND created_at >= $1`, since).Scan(&n)
	return n, err
}
