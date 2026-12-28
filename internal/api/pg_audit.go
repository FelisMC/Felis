package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// auditCopyWindow is how far the database's time of a stored row may lie from the At of the kept entry.
const auditCopyWindow = 2 * auditWriteTimeout

// auditPayloadArg stores a nil payload as SQL NULL, not the text "null".
func auditPayloadArg(payload []byte) any {
	if len(payload) == 0 {
		return nil
	}
	return string(payload)
}

func (p *PGRepo) Audit(ctx context.Context, e AuditEntry) error {
	var at any
	if !e.At.IsZero() {
		at = e.At
	}
	// actor_user_id resolves through users so a purged account lands as NULL instead of failing the foreign key.
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO audit_logs (actor, source, action, server_name, request_id, payload,
		                         actor_user_id, client_ip, user_agent, created_at)
		 VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6,
		         (SELECT id FROM users WHERE id = NULLIF($7, '')), NULLIF($8, '')::inet, NULLIF($9, ''),
		         COALESCE($10::timestamptz, now()))`,
		e.Actor, e.Source, e.Action, e.ServerName, e.RequestID, auditPayloadArg(e.Payload),
		e.ActorUserID, e.ClientIP, e.UserAgent, at)
	return err
}

// AuditOnce finds the stored copy through audit_logs_created_at_idx.
func (p *PGRepo) AuditOnce(ctx context.Context, e AuditEntry) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO audit_logs (actor, source, action, server_name, request_id, payload,
		                         actor_user_id, client_ip, user_agent, created_at)
		 SELECT v.* FROM (VALUES (
		     $1::text, $2::text, $3::text, NULLIF($4::text, ''), NULLIF($5::text, ''), $6::jsonb,
		     (SELECT id FROM users WHERE id = NULLIF($7::text, '')), NULLIF($8::text, '')::inet, NULLIF($9::text, ''),
		     $10::timestamptz))
		   AS v (actor, source, action, server_name, request_id, payload, actor_user_id, client_ip, user_agent, created_at)
		 WHERE NOT EXISTS (
		   SELECT 1 FROM audit_logs l
		   WHERE l.created_at BETWEEN $11::timestamptz AND $12::timestamptz
		     AND (l.actor, l.source, l.action, l.server_name, l.request_id, l.payload, l.actor_user_id, l.client_ip, l.user_agent)
		       IS NOT DISTINCT FROM
		         (v.actor, v.source, v.action, v.server_name, v.request_id, v.payload, v.actor_user_id, v.client_ip, v.user_agent))`,
		e.Actor, e.Source, e.Action, e.ServerName, e.RequestID, auditPayloadArg(e.Payload),
		e.ActorUserID, e.ClientIP, e.UserAgent, e.At, e.At.Add(-auditCopyWindow), e.At.Add(auditCopyWindow))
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
	if len(q.Actions) > 0 {
		patterns := make([]string, len(q.Actions))
		for i, action := range q.Actions {
			patterns[i] = strings.ReplaceAll(likeEscaper.Replace(action), "*", "%") + "%"
		}
		where(`action LIKE ANY (?::text[])`, patterns)
	}
	if q.Server != "" {
		where(`(split_part(server_name, ':', 1) = ? OR server_name = ? OR (action LIKE 'user.%' AND payload->>'username' = ?))`, q.Server)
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
		`SELECT count(*) FROM audit_logs
		 WHERE (action LIKE 'auth.%.failed' OR action IN ('auth.passkey_clone_rejected', 'auth.passkey_uv_rejected'))
		   AND created_at >= $1`, since).Scan(&n)
	return n, err
}
