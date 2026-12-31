package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"felis.lolicon.best/internal/naming"
)

const scheduleColumns = `s.id, s.server_name, COALESCE(s.owner_id, ''), s.label, s.steps,
	s.every_minutes, s.minute_of_day, s.weekdays, s.timezone, s.run_once_at, s.max_runs, s.run_count,
	s.warn_minutes, s.enabled, s.next_run_at, s.warned_for, s.run_state, s.run_step, s.run_resume, s.run_step_at,
	s.last_run_at, s.last_result, s.last_detail, s.created_by, s.created_at, s.updated_at`

// scheduleFinal is true once a run claimed or finished the schedule's last allowed run.
const scheduleFinal = `(run_once_at IS NOT NULL OR (max_runs > 0 AND run_count >= max_runs))`

// scheduleWaiting is true while a run waits and nothing it began is unfinished.
const scheduleWaiting = `run_state IN ('queued', 'delaying', 'restart_notice')`

// scheduleFailureDue asks for a mail when a streak of failed runs begins, at most once a day for a schedule that fails now and then.
const scheduleFailureDue = `CASE WHEN failure_notice = '' AND (failure_mailed_at IS NULL OR failure_mailed_at < now() - interval '24 hours')
	THEN 'due' ELSE failure_notice END`

type rowScanner interface{ Scan(dest ...any) error }

func scanSchedule(row rowScanner, extra ...any) (*Schedule, error) {
	var s Schedule
	var steps []byte
	var once, next, warned, step, last sql.NullTime
	dest := []any{&s.ID, &s.Server, &s.OwnerID, &s.Label, &steps,
		&s.EveryMinutes, &s.MinuteOfDay, &s.Weekdays, &s.Timezone, &once, &s.MaxRuns, &s.RunCount,
		&s.WarnMinutes, &s.Enabled, &next, &warned, &s.RunState, &s.RunStep, &s.RunResume, &step,
		&last, &s.LastResult, &s.LastDetail, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(steps, &s.Steps); err != nil {
		return nil, fmt.Errorf("schedule %d steps: %w", s.ID, err)
	}
	for i, st := range s.Steps {
		s.Steps[i] = platformStep(st)
	}
	if s.EveryMinutes > 0 && s.EveryMinutes < minPowerEveryMinutes && s.powers() {
		s.EveryMinutes = minPowerEveryMinutes
	}
	s.RunOnceAt, s.NextRunAt, s.WarnedFor = nullTimePtr(once), nullTimePtr(next), nullTimePtr(warned)
	s.RunStepAt, s.LastRunAt = nullTimePtr(step), nullTimePtr(last)
	return &s, nil
}

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func (p *PGRepo) ListSchedules(ctx context.Context, server string) ([]Schedule, error) {
	return querySchedules(ctx, p.db, `s.server_name = $1 ORDER BY s.id`, server)
}

func querySchedules(ctx context.Context, q querier, where string, args ...any) ([]Schedule, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+scheduleColumns+` FROM server_schedules s WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (p *PGRepo) GetSchedule(ctx context.Context, server string, id int64) (*Schedule, error) {
	s, err := scanSchedule(p.db.QueryRowContext(ctx,
		`SELECT `+scheduleColumns+` FROM server_schedules s WHERE s.id = $1 AND s.server_name = $2`, id, server))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return s, err
}

// CreateSchedule locks the server row so concurrent creates cannot exceed the per-server limit.
func (p *PGRepo) CreateSchedule(ctx context.Context, s *Schedule, limit int) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var one int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`, s.Server).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM server_schedules WHERE server_name = $1`, s.Server).Scan(&n); err != nil {
		return err
	}
	if n >= limit {
		return ErrScheduleLimit
	}
	steps, err := json.Marshal(s.Steps)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO server_schedules (server_name, owner_id, label, steps, every_minutes,
		   minute_of_day, weekdays, timezone, run_once_at, max_runs, warn_minutes, enabled, next_run_at, created_by, author_id)
		 VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15, ''))
		 RETURNING id, created_at, updated_at`,
		s.Server, s.OwnerID, s.Label, steps, s.EveryMinutes,
		s.MinuteOfDay, s.Weekdays, s.Timezone, s.RunOnceAt, s.MaxRuns, s.WarnMinutes, s.Enabled, s.NextRunAt, s.CreatedBy,
		s.AuthorID,
	).Scan(&s.ID, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PGRepo) scheduleMissing(ctx context.Context, server string, id int64) error {
	var state string
	err := p.db.QueryRowContext(ctx,
		`SELECT run_state FROM server_schedules WHERE id = $1 AND server_name = $2`, id, server).Scan(&state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case state != "":
		return ErrScheduleRunning
	}
	return ErrScheduleChanged
}

// UpdateSchedule applies only while s.UpdatedAt still matches, starts a fresh run budget when it re-enables a disabled schedule and drops a request to save it again.
func (p *PGRepo) UpdateSchedule(ctx context.Context, s *Schedule) error {
	steps, err := json.Marshal(s.Steps)
	if err != nil {
		return err
	}
	err = p.db.QueryRowContext(ctx,
		`UPDATE server_schedules SET owner_id = NULLIF($3, ''), label = $4, steps = $5,
		   every_minutes = $6, minute_of_day = $7, weekdays = $8, timezone = $9, run_once_at = $10,
		   max_runs = $11, warn_minutes = $12, enabled = $13, next_run_at = $14, warned_for = NULL,
		   run_count = CASE WHEN $13 AND NOT enabled THEN 0 ELSE run_count END,
		   author_id = NULLIF($15, ''), updated_at = now(), failure_notice = '', failure_mailed_at = NULL,
		   run_state = CASE WHEN run_resume THEN 'returning' ELSE '' END, run_step = 0,
		   run_step_at = CASE WHEN run_resume THEN now() END,
		   last_result = CASE WHEN run_state = '' THEN last_result ELSE 'skipped' END,
		   last_detail = CASE WHEN run_state <> '' THEN $17::text
		     WHEN starts_with(last_detail, $18::text) OR starts_with(last_detail, $19::text) THEN '' ELSE last_detail END
		 WHERE id = $1 AND server_name = $2 AND updated_at = $16
		   AND (run_state = '' OR (enabled AND NOT $13 AND `+scheduleWaiting+`))
		 RETURNING updated_at, run_state, run_step, run_resume, last_result, last_detail`,
		s.ID, s.Server, s.OwnerID, s.Label, steps,
		s.EveryMinutes, s.MinuteOfDay, s.Weekdays, s.Timezone, s.RunOnceAt,
		s.MaxRuns, s.WarnMinutes, s.Enabled, s.NextRunAt, s.AuthorID, s.UpdatedAt, switchedOffDetail,
		staleScheduleDetail, authorGoneScheduleDetail,
	).Scan(&s.UpdatedAt, &s.RunState, &s.RunStep, &s.RunResume, &s.LastResult, &s.LastDetail)
	if errors.Is(err, sql.ErrNoRows) {
		return p.scheduleMissing(ctx, s.Server, s.ID)
	}
	return err
}

func (p *PGRepo) DeleteSchedule(ctx context.Context, server string, id int64) error {
	res, err := p.db.ExecContext(ctx,
		`DELETE FROM server_schedules WHERE id = $1 AND server_name = $2
		   AND (run_state = '' OR (`+scheduleWaiting+` AND NOT run_resume))`, id, server)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return p.scheduleMissing(ctx, server, id)
	}
	return nil
}

func (p *PGRepo) DueSchedules(ctx context.Context, horizon time.Time) ([]DueSchedule, error) {
	return schedulesWithAccess(ctx, p.db, `s.run_state <> '' OR (s.enabled AND s.next_run_at <= $1)`, horizon)
}

func (p *PGRepo) RepeatingAfter(ctx context.Context, now time.Time) ([]Schedule, error) {
	return querySchedules(ctx, p.db,
		`s.run_state = '' AND s.enabled AND s.run_once_at IS NULL
		 AND (s.next_run_at > $1 OR (s.next_run_at IS NULL AND NOT `+scheduleFinal+`)) ORDER BY s.id`, now)
}

func (p *PGRepo) RescheduleRun(ctx context.Context, id int64, from *time.Time, to time.Time) (bool, error) {
	return p.execApplied(ctx,
		`UPDATE server_schedules SET next_run_at = $3, warned_for = NULL
		 WHERE id = $1 AND run_state = '' AND enabled AND next_run_at IS NOT DISTINCT FROM $2::timestamptz`, id, from, to)
}

// RestoreMissedOnce takes an updated_at after a time still to come as the mark of the wrong clock.
func (p *PGRepo) RestoreMissedOnce(ctx context.Context, now time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE server_schedules SET enabled = true, next_run_at = run_once_at, warned_for = NULL,
		   last_run_at = NULL, last_result = '', last_detail = '', failure_notice = '', updated_at = now()
		 WHERE run_state = '' AND NOT enabled AND last_result = 'missed'
		   AND run_once_at > $1 AND updated_at > run_once_at`, now)
	return err
}

func (p *PGRepo) ScheduleToRun(ctx context.Context, server string, id int64) (*DueSchedule, error) {
	found, err := schedulesWithAccess(ctx, p.db, `s.server_name = $1 AND s.id = $2`, server, id)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	return &found[0], nil
}

func (p *PGRepo) OtherRunsWorking(ctx context.Context, server string, id int64) ([]Schedule, error) {
	return querySchedules(ctx, p.db,
		`s.server_name = $1 AND s.id <> $2 AND s.run_state NOT IN ('', 'queued', 'delaying')`, server, id)
}

func (p *PGRepo) DownForBackup(ctx context.Context) ([]string, error) {
	runs, err := querySchedules(ctx, p.db,
		`s.run_state IN ('taking_down', 'stopping', 'backup_stopping', 'backup_waiting') ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	var servers []string
	for i := range runs {
		if s := &runs[i]; backsUpWhileDown(s) {
			servers = append(servers, s.Server)
		}
	}
	return servers, nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// schedulesWithAccess reads the live servers' schedules matching where, runs in progress first.
func schedulesWithAccess(ctx context.Context, q querier, where string, args ...any) ([]DueSchedule, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+scheduleColumns+`, COALESCE(v.owner_id, ''), v.protected, v.program, COALESCE(s.author_id, ''),
		   COALESCE(u.role::text, ''), COALESCE(u.disabled OR u.deleted_at IS NOT NULL, false), COALESCE(c.role, '')
		 FROM server_schedules s JOIN servers v ON v.name = s.server_name
		 LEFT JOIN users u ON u.id = s.author_id
		 LEFT JOIN server_collaborators c ON c.server_name = s.server_name AND c.user_id = s.author_id
		 WHERE v.deleted_at IS NULL AND (`+where+`)
		 ORDER BY s.run_state = '', s.next_run_at, s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueSchedule
	for rows.Next() {
		var owner, author, authorRole, collabRole string
		var protected, program, authorBarred bool
		s, err := scanSchedule(rows, &owner, &protected, &program, &author, &authorRole, &authorBarred, &collabRole)
		if err != nil {
			return nil, err
		}
		s.AuthorID = author
		mayManage := !authorBarred && serverAccessAllowed(serverAccessInput{
			UserID:       author,
			PlatformRole: authorRole,
			ServerOwner:  owner,
			Protected:    protected,
			CollabRole:   collabRole,
			System:       naming.IsSystemServer(s.Server),
			Program:      program,
			Action:       ActionManage,
		})
		out = append(out, DueSchedule{Schedule: *s, ServerOwner: owner, AuthorLostAccess: author != "" && !mayManage})
	}
	return out, rows.Err()
}

func (p *PGRepo) execApplied(ctx context.Context, query string, args ...any) (bool, error) {
	res, err := p.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (p *PGRepo) ClaimScheduleRun(ctx context.Context, id int64, due, next *time.Time, now time.Time) (bool, error) {
	const claim = `UPDATE server_schedules SET run_state = 'claimed', run_step = 0, run_resume = false,
		   run_step_at = $2, last_run_at = $2, last_result = '', last_detail = '', run_count = run_count + 1,
		   next_run_at = CASE WHEN run_once_at IS NOT NULL OR (max_runs > 0 AND run_count + 1 >= max_runs)
		     THEN NULL ELSE `
	if due == nil {
		return p.execApplied(ctx, claim+`next_run_at END
		 WHERE id = $1 AND run_state = ''`, id, now)
	}
	return p.execApplied(ctx, claim+`$4::timestamptz END, warned_for = NULL
		 WHERE id = $1 AND run_state = '' AND enabled AND next_run_at = $3`, id, now, *due, next)
}

func (p *PGRepo) AdvanceScheduleRun(ctx context.Context, id int64, from, to RunPos, resume bool, result, detail string, now time.Time) (bool, error) {
	return p.execApplied(ctx,
		`UPDATE server_schedules SET run_step = $4, run_state = $5, run_resume = $6, run_step_at = $9,
		   last_result = CASE WHEN $7::text = '' THEN last_result ELSE $7::text END,
		   last_detail = CASE WHEN $8::text = '' THEN last_detail ELSE $8::text END
		 WHERE id = $1 AND run_step = $2 AND run_state = $3`,
		id, from.Step, from.Phase, to.Step, to.Phase, resume, result, detail, now)
}

const finishScheduleRun = `UPDATE server_schedules SET run_state = '', run_step = 0, run_resume = false, run_step_at = NULL,
	   last_result = $4, last_detail = $5,
	   failure_notice = CASE $4::text WHEN 'ok' THEN '' WHEN 'failed' THEN ` + scheduleFailureDue + ` ELSE failure_notice END,
	   updated_at = CASE WHEN enabled AND ` + scheduleFinal + ` THEN now() ELSE updated_at END,
	   enabled = enabled AND NOT ` + scheduleFinal + `,
	   next_run_at = CASE WHEN ` + scheduleFinal + ` THEN NULL
	     WHEN enabled AND next_run_at < $7 THEN $6::timestamptz ELSE next_run_at END
	 WHERE id = $1 AND run_step = $2 AND run_state = $3::text AND $3::text <> ''`

func (p *PGRepo) FinishScheduleRun(ctx context.Context, id int64, from RunPos, result, detail string, next *time.Time, now time.Time) (bool, error) {
	return p.execApplied(ctx, finishScheduleRun, id, from.Step, from.Phase, result, detail, next, now)
}

func (p *PGRepo) CallOffRestarts(ctx context.Context, server, detail string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	runs, err := querySchedules(ctx, tx, `s.server_name = $1 AND s.run_state <> '' ORDER BY s.id FOR UPDATE`, server)
	if err != nil {
		return err
	}
	now := time.Now()
	for i := range runs {
		s := &runs[i]
		if !s.RunResume && !startsAgain(s) {
			continue
		}
		result, why := ScheduleSkipped, detail
		if s.LastResult != "" {
			result, why = s.LastResult, joinDetail(s.LastDetail, stayedStoppedDetail+detail)
		}
		if _, err := tx.ExecContext(ctx, finishScheduleRun, s.ID, s.RunStep, s.RunState, result, why, s.upcoming(now), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *PGRepo) MissScheduleRun(ctx context.Context, id int64, due time.Time, next *time.Time, detail string) (bool, error) {
	return p.execApplied(ctx,
		`UPDATE server_schedules SET next_run_at = $3, enabled = $3::timestamptz IS NOT NULL, warned_for = NULL,
		   last_run_at = $2, last_result = 'missed', last_detail = $4, failure_notice = `+scheduleFailureDue+`,
		   updated_at = CASE WHEN $3::timestamptz IS NULL THEN now() ELSE updated_at END
		 WHERE id = $1 AND run_state = '' AND enabled AND next_run_at = $2`, id, due, next, detail)
}

func (p *PGRepo) WarnScheduleRun(ctx context.Context, id int64, due time.Time) (bool, error) {
	return p.execApplied(ctx,
		`UPDATE server_schedules SET warned_for = $2
		 WHERE id = $1 AND run_state = '' AND enabled AND next_run_at = $2
		   AND warned_for IS DISTINCT FROM $2`, id, due)
}

func (p *PGRepo) DisableSchedule(ctx context.Context, id int64, detail string) (bool, error) {
	return p.execApplied(ctx,
		`UPDATE server_schedules SET enabled = false, next_run_at = NULL, warned_for = NULL,
		   last_result = 'skipped', last_detail = $2, updated_at = now()
		 WHERE id = $1 AND run_state = '' AND enabled`, id, detail)
}

func (p *PGRepo) UnmailedFailures(ctx context.Context) ([]Schedule, error) {
	return querySchedules(ctx, p.db,
		`s.failure_notice = 'due' AND s.run_state = '' AND EXISTS (SELECT 1 FROM servers v
		   WHERE v.name = s.server_name AND v.deleted_at IS NULL AND v.owner_id IS NOT DISTINCT FROM s.owner_id) ORDER BY s.id`)
}

func (p *PGRepo) SettleFailures(ctx context.Context, ids []int64, mailed bool) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE server_schedules SET failure_notice = CASE WHEN $2 THEN 'sent' ELSE '' END,
		   failure_mailed_at = CASE WHEN $2 THEN now() ELSE failure_mailed_at END
		 WHERE id = ANY($1::bigint[]) AND failure_notice = 'due'`, ids, mailed)
	return err
}

// switchOffSchedules ends their runs too; one that took its server down stays in returning until the server is started again.
const switchOffSchedules = `UPDATE server_schedules
	SET enabled = false, next_run_at = NULL, warned_for = NULL,
	    run_state = CASE WHEN run_resume THEN 'returning' ELSE '' END,
	    run_step = CASE WHEN run_resume THEN run_step ELSE 0 END,
	    run_step_at = CASE WHEN run_resume THEN now() END,
	    last_result = 'skipped', last_detail = $2, updated_at = now()
	WHERE (enabled OR run_state NOT IN ('', 'returning')) AND `

func disableServerSchedulesTx(ctx context.Context, tx *sql.Tx, server string) error {
	_, err := tx.ExecContext(ctx, switchOffSchedules+`server_name = $1`, server, staleScheduleDetail)
	return err
}

func disableAuthoredSchedulesTx(ctx context.Context, tx *sql.Tx, userID string) error {
	_, err := tx.ExecContext(ctx, switchOffSchedules+`author_id = $1`, userID, authorGoneScheduleDetail)
	return err
}

// disableStrandedSchedulesTx stops the schedules userID last saved on servers the account can no longer manage.
func disableStrandedSchedulesTx(ctx context.Context, tx *sql.Tx, userID string) error {
	authored, err := schedulesWithAccess(ctx, tx, `s.author_id = $1 AND (s.enabled OR s.run_state <> '')`, userID)
	if err != nil {
		return err
	}
	for _, s := range authored {
		if !s.AuthorLostAccess {
			continue
		}
		if _, err := tx.ExecContext(ctx, switchOffSchedules+`id = $1`, s.ID, authorGoneScheduleDetail); err != nil {
			return err
		}
	}
	return nil
}
