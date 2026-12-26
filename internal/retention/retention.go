// Package retention prunes spent sign-in records and audit rows past their retention period.
package retention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"felis.lolicon.best/internal/watchdog"
)

// Grace retains spent sign-in records for incident correlation.
const Grace = 30 * 24 * time.Hour

// Bound each DELETE to keep statement duration and row-lock lifetime short.
const batch = 5000

// Each sweep binds the cutoff as $1 and row limit as $2.
type sweep struct {
	table string
	where string
}

// Keep redeemed account migrations; prune only abandoned migrations after Grace.
var sweeps = []sweep{
	{"sessions", "expires_at < $1 OR revoked_at < $1"},
	{"email_otps", "expires_at < $1 OR consumed_at < $1"},
	{"webauthn_challenges", "expires_at < $1 OR consumed_at < $1"},
	{"webauthn_discoverable_challenges", "expires_at < $1 OR consumed_at < $1"},
	{"setup_tokens", "expires_at < $1 OR consumed_at < $1"},
	{"op_login_requests", "expires_at < $1 OR consumed_at < $1"},
	{"account_link_codes", "expires_at < $1"},
	{"account_migrations", "state <> 'redeemed' AND updated_at < $1"},
	{"otp_failure_windows", "window_start < $1"},
}

type Policy struct {
	// Audit=0 retains all audit rows.
	Audit time.Duration
}

type Result map[string]int64

func (r Result) Total() int64 {
	var n int64
	for _, v := range r {
		n += v
	}
	return n
}

// Prune stops at the first failing table and returns the deletion counts accumulated so far.
func Prune(ctx context.Context, db *sql.DB, now time.Time, p Policy) (Result, error) {
	res := Result{}
	for _, s := range sweeps {
		n, err := deleteBatched(ctx, db, s.table, s.where, now.Add(-Grace))
		res[s.table] = n
		if err != nil {
			return res, fmt.Errorf("prune %s: %w", s.table, err)
		}
	}
	if p.Audit > 0 {
		n, err := deleteBatched(ctx, db, "audit_logs", "created_at < $1", now.Add(-p.Audit))
		res["audit_logs"] = n
		if err != nil {
			return res, fmt.Errorf("prune audit_logs: %w", err)
		}
	}
	return res, nil
}

func deleteBatched(ctx context.Context, db *sql.DB, table, where string, cutoff time.Time) (int64, error) {
	q := fmt.Sprintf(`DELETE FROM %[1]s WHERE ctid IN (SELECT ctid FROM %[1]s WHERE %[2]s LIMIT $2)`, table, where)
	var total int64
	for {
		r, err := db.ExecContext(ctx, q, cutoff, batch)
		if err != nil {
			return total, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n < batch {
			return total, nil
		}
	}
}

const (
	// absence between two runs means the host was off or its clock changed.
	absence = 48 * time.Hour
	hold    = 24 * time.Hour
)

const lastRunKey = "retention_last_run"

type lastRun struct {
	At time.Time `json:"at"`
	// HeldSince is when a long absence or a changed clock stopped the removal, zero while rows are removed.
	HeldSince time.Time `json:"heldSince,omitzero"`
}

// next holds the removal for a day after an absence or a clock change, and longer while the clock is not synchronized.
func (l lastRun) next(now time.Time, clockUnsynced bool) lastRun {
	switch {
	case now.Before(l.At) || now.Sub(l.At) > absence:
		l.HeldSince = now
	case !clockUnsynced && now.Sub(l.HeldSince) >= hold:
		l.HeldSince = time.Time{}
	}
	l.At = now
	return l
}

// beginRun records the run and reports whether it must remove nothing.
func beginRun(ctx context.Context, db *sql.DB, now time.Time, clockUnsynced bool) (held bool, err error) {
	last, err := readLastRun(ctx, db, now)
	if err != nil {
		return true, err
	}
	last = last.next(now, clockUnsynced)
	raw, err := json.Marshal(last)
	if err != nil {
		return true, err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO platform_settings (key, value) VALUES ($1, $2::jsonb)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, lastRunKey, string(raw))
	return err != nil || !last.HeldSince.IsZero(), err
}

// readLastRun starts from the reaper's last run where this loop has not run yet.
func readLastRun(ctx context.Context, db *sql.DB, now time.Time) (lastRun, error) {
	last := lastRun{At: now}
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT value::text FROM platform_settings WHERE key = $1`, lastRunKey).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &last)
		return last, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return last, err
	}
	err = db.QueryRowContext(ctx, `SELECT COALESCE(hold_as_of, last_run_at) FROM reaper_state`).Scan(&last.At)
	if errors.Is(err, sql.ErrNoRows) {
		return last, nil
	}
	return last, err
}

// Loop reads policy on every run so retention changes need no restart.
func Loop(ctx context.Context, db *sql.DB, policy func(context.Context) Policy, every time.Duration, log *slog.Logger) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		run(ctx, db, policy, log)
		t.Reset(every)
	}
}

func run(ctx context.Context, db *sql.DB, policy func(context.Context) Policy, log *slog.Logger) {
	now := time.Now()
	held, err := beginRun(ctx, db, now, watchdog.ClockUnsynced())
	if err != nil {
		log.Error("retention: nothing is removed in this run", "err", err)
		return
	}
	if held {
		log.Warn("retention: runs stopped for more than two days or the clock changed; for one day, and longer while the clock is not synchronized, no row is removed")
		return
	}
	res, err := Prune(ctx, db, now, policy(ctx))
	if err != nil {
		log.Error("retention: prune failed", "err", err, "deleted", res.Total())
		return
	}
	if res.Total() == 0 {
		return
	}
	args := []any{"deleted", res.Total()}
	for _, s := range sweeps {
		if res[s.table] > 0 {
			args = append(args, s.table, res[s.table])
		}
	}
	if res["audit_logs"] > 0 {
		args = append(args, "audit_logs", res["audit_logs"])
	}
	log.Info("retention: pruned spent rows", args...)
}

type AuditRow struct {
	ID          int64           `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	Actor       string          `json:"actor"`
	ActorUserID string          `json:"actor_user_id,omitempty"`
	Source      string          `json:"source"`
	Action      string          `json:"action"`
	ServerName  string          `json:"server_name,omitempty"`
	RequestID   string          `json:"request_id,omitempty"`
	ClientIP    string          `json:"client_ip,omitempty"`
	UserAgent   string          `json:"user_agent,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// ExportAudit writes JSON lines in [since, until), oldest first; zero bounds are open.
func ExportAudit(ctx context.Context, db *sql.DB, since, until time.Time, w io.Writer) (int, error) {
	const q = `SELECT id, created_at, actor, COALESCE(actor_user_id, ''), source, action,
		COALESCE(server_name, ''), COALESCE(request_id, ''), COALESCE(host(client_ip), ''),
		COALESCE(user_agent, ''), COALESCE(payload::text, '')
		FROM audit_logs
		WHERE ($1::timestamptz IS NULL OR created_at >= $1) AND ($2::timestamptz IS NULL OR created_at < $2)
		ORDER BY created_at, id`
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := liftTimeouts(ctx, tx); err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, q, nullTime(since), nullTime(until))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	enc := json.NewEncoder(w)
	n := 0
	for rows.Next() {
		var (
			r       AuditRow
			payload string
		)
		if err := rows.Scan(&r.ID, &r.CreatedAt, &r.Actor, &r.ActorUserID, &r.Source, &r.Action,
			&r.ServerName, &r.RequestID, &r.ClientIP, &r.UserAgent, &payload); err != nil {
			return n, err
		}
		r.CreatedAt = r.CreatedAt.UTC()
		if payload != "" {
			r.Payload = json.RawMessage(payload)
		}
		if err := enc.Encode(r); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// liftTimeouts leaves the caller's context as the only time limit of tx.
func liftTimeouts(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		`SET LOCAL statement_timeout = 0`,
		`SET LOCAL idle_in_transaction_session_timeout = 0`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}
