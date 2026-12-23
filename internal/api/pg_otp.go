package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (p *PGRepo) CreateEmailOTP(ctx context.Context, id, userID, email, codeHash, purpose string, expiresAt time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM email_otps WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL`,
		userID, purpose); err != nil {
		return fmt.Errorf("supersede prior otp: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO email_otps (id, user_id, email, code_hash, purpose, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		id, userID, email, codeHash, purpose, expiresAt); err != nil {
		return fmt.Errorf("insert otp: %w", err)
	}
	return tx.Commit()
}

func (p *PGRepo) AddLoginEmailOTP(ctx context.Context, id, userID, email, codeHash, purpose string, now, expiresAt time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM email_otps
		 WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL
		   AND id NOT IN (
		       SELECT id FROM email_otps
		       WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > $3
		       ORDER BY created_at DESC, id DESC LIMIT $4)`,
		userID, purpose, now, otpLiveLoginCodes-1); err != nil {
		return fmt.Errorf("trim live login codes: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO email_otps (id, user_id, email, code_hash, purpose, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		id, userID, email, codeHash, purpose, expiresAt); err != nil {
		return fmt.Errorf("insert otp: %w", err)
	}
	return tx.Commit()
}

func (p *PGRepo) VerifyEmailOTP(ctx context.Context, userID, purpose, codeHash string, now time.Time) (string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var (
		id         string
		email      string
		storedHash string
		attempts   int
		expiresAt  time.Time
	)
	switch err := tx.QueryRowContext(ctx,
		`SELECT id, email, code_hash, attempts, expires_at FROM email_otps
		 WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL
		 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`,
		userID, purpose).Scan(&id, &email, &storedHash, &attempts, &expiresAt); {
	case errors.Is(err, sql.ErrNoRows):
		return "", ErrOTPInvalid
	case err != nil:
		return "", err
	}

	if !expiresAt.After(now) {
		return "", ErrOTPInvalid
	}
	if until, err := otpLockedUntil(ctx, tx, userID, purpose, now, true); err != nil {
		return "", err
	} else if !until.IsZero() {
		return "", &OTPAccountLockedError{Until: until}
	}
	if attempts >= otpMaxAttempts {
		return "", ErrOTPLocked
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(codeHash)) != 1 {
		return "", chargeOTPMismatch(ctx, tx, userID, purpose, purpose, now)
	}

	// users_verified_email_unique catches the cross-user race that passes this check.
	var taken bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users
		 WHERE lower(email) = lower($1) AND email_verified = true AND id <> $2)`,
		email, userID).Scan(&taken); err != nil {
		return "", fmt.Errorf("check verified-email uniqueness: %w", err)
	}
	if taken {
		return "", ErrEmailTaken
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE email_otps SET consumed_at = $2 WHERE id = $1`, id, now); err != nil {
		return "", fmt.Errorf("consume otp: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET email = $2, email_verified = true WHERE id = $1`, userID, email); err != nil {
		// The unique index rejected a concurrent verify; the rollback keeps the code live.
		if isUniqueViolation(err) {
			return "", ErrEmailTaken
		}
		return "", fmt.Errorf("mark email verified: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return email, nil
}

func (p *PGRepo) SetUserEmail(ctx context.Context, userID, email string) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE users SET email = $2, email_verified = false WHERE id = $1`, userID, email)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ConsumeLoginEmailOTP locks all live codes, charges mismatches to every eligible code and the account, and consumes all on a match.
func (p *PGRepo) ConsumeLoginEmailOTP(ctx context.Context, userID, purpose, deviceID, codeHash string, now time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx,
		`SELECT code_hash, attempts FROM email_otps
		 WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > $3
		 FOR UPDATE`,
		userID, purpose, now)
	if err != nil {
		return err
	}
	var live, open int
	matched := false
	for rows.Next() {
		var (
			storedHash string
			attempts   int
		)
		if err := rows.Scan(&storedHash, &attempts); err != nil {
			rows.Close()
			return err
		}
		live++
		// Strangers can spend a code's attempts, so a known browser answers only to its own budget.
		if deviceID != "" || attempts < otpMaxAttempts {
			open++
			if subtle.ConstantTimeCompare([]byte(storedHash), []byte(codeHash)) == 1 {
				matched = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if live == 0 {
		return ErrOTPInvalid
	}
	budget := otpBudgetKey(purpose, deviceID)
	if until, err := otpLockedUntil(ctx, tx, userID, budget, now, true); err != nil {
		return err
	} else if !until.IsZero() {
		return &OTPAccountLockedError{Until: until}
	}
	if open == 0 {
		return ErrOTPLocked
	}
	if !matched {
		return chargeOTPMismatch(ctx, tx, userID, purpose, budget, now)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE email_otps SET consumed_at = $3
		 WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL`,
		userID, purpose, now); err != nil {
		return fmt.Errorf("consume otp: %w", err)
	}
	return tx.Commit()
}

func (p *PGRepo) OTPLockedUntil(ctx context.Context, userID, purpose, deviceID string, now time.Time) (time.Time, error) {
	return otpLockedUntil(ctx, p.db, userID, otpBudgetKey(purpose, deviceID), now, false)
}

func otpBudgetKey(purpose, deviceID string) string {
	if deviceID == "" {
		return purpose
	}
	return purpose + ":dev:" + deviceID
}

// otpLockedUntil optionally locks the budget row so checking and charging serialize.
func otpLockedUntil(ctx context.Context, q rowQuerier, userID, budget string, now time.Time, forUpdate bool) (time.Time, error) {
	query := `SELECT window_start, failures FROM otp_failure_windows WHERE user_id = $1 AND purpose = $2`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	var (
		start    time.Time
		failures int
	)
	switch err := q.QueryRowContext(ctx, query, userID, budget).Scan(&start, &failures); {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("read otp failure budget: %w", err)
	}
	return otpLockEnd(start, failures, now), nil
}

func otpLockEnd(windowStart time.Time, failures int, now time.Time) time.Time {
	end := windowStart.Add(otpFailureWindow)
	if failures < otpFailureBudget || !end.After(now) {
		return time.Time{}
	}
	return end
}

// chargeOTPMismatch requires the compared codes locked FOR UPDATE and commits the failed attempt before returning its refusal.
func chargeOTPMismatch(ctx context.Context, tx *sql.Tx, userID, purpose, budget string, now time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE email_otps SET attempts = attempts + 1
		 WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL
		   AND expires_at > $3 AND attempts < $4`,
		userID, purpose, now, otpMaxAttempts); err != nil {
		return fmt.Errorf("record otp attempt: %w", err)
	}
	var (
		start    time.Time
		failures int
	)
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO otp_failure_windows (user_id, purpose, window_start, failures)
		 VALUES ($1, $2, $3, 1)
		 ON CONFLICT (user_id, purpose) DO UPDATE SET
		   failures = CASE WHEN otp_failure_windows.window_start + $4 * interval '1 second' <= $3
		                   THEN 1 ELSE otp_failure_windows.failures + 1 END,
		   window_start = CASE WHEN otp_failure_windows.window_start + $4 * interval '1 second' <= $3
		                   THEN $3 ELSE otp_failure_windows.window_start END
		 RETURNING window_start, failures`,
		userID, budget, now, int64(otpFailureWindow/time.Second)).Scan(&start, &failures); err != nil {
		return fmt.Errorf("charge otp failure budget: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if failures == otpFailureBudget {
		return &OTPAccountLockedError{Until: start.Add(otpFailureWindow), JustLocked: true}
	}
	return ErrOTPInvalid
}
