package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (r *PGRepo) StageTOTP(ctx context.Context, userID string, secretEnc []byte, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO user_totp (user_id, secret_enc, pending, last_used_step, created_at, confirmed_at)
		VALUES ($1, $2, true, -1, $3, NULL)
		ON CONFLICT (user_id) DO UPDATE
		  SET secret_enc = CASE WHEN user_totp.pending THEN EXCLUDED.secret_enc ELSE user_totp.secret_enc END,
		      created_at = CASE WHEN user_totp.pending THEN EXCLUDED.created_at ELSE user_totp.created_at END,
		      next_secret_enc = CASE WHEN user_totp.pending THEN NULL ELSE EXCLUDED.secret_enc END,
		      next_created_at = CASE WHEN user_totp.pending THEN NULL ELSE EXCLUDED.created_at END
	`, userID, secretEnc, now)
	return err
}

func (r *PGRepo) GetTOTP(ctx context.Context, userID string) (TOTPRecord, error) {
	var rec TOTPRecord
	var confirmed, next sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT t.user_id, t.secret_enc, t.pending, t.last_used_step, t.created_at, t.confirmed_at,
		       t.next_secret_enc, t.next_created_at
		  FROM user_totp t
		  JOIN users u ON u.id = t.user_id
		 WHERE t.user_id = $1 AND u.disabled = false AND u.deleted_at IS NULL
	`, userID).Scan(&rec.UserID, &rec.SecretEnc, &rec.Pending, &rec.LastUsedStep, &rec.CreatedAt, &confirmed,
		&rec.NextSecretEnc, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return TOTPRecord{}, ErrNotFound
	}
	if err != nil {
		return TOTPRecord{}, err
	}
	if confirmed.Valid {
		t := confirmed.Time
		rec.ConfirmedAt = &t
	}
	rec.NextCreatedAt = next.Time
	return rec, nil
}

func (r *PGRepo) ConfirmTOTP(ctx context.Context, userID string, secretEnc []byte, step int64, now time.Time, keep *KeptAccess) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockAccountTx(ctx, tx, userID); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE user_totp
		   SET secret_enc = $2,
		       pending = false,
		       last_used_step = $3,
		       confirmed_at = $4,
		       next_secret_enc = NULL,
		       next_created_at = NULL
		 WHERE user_id = $1 AND CASE WHEN pending THEN secret_enc ELSE next_secret_enc END = $2
	`, userID, secretEnc, step, now)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrNotFound
	}
	if keep == nil {
		return 0, tx.Commit()
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, *keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

func (r *PGRepo) ConsumeTOTPStep(ctx context.Context, userID string, secretEnc []byte, step int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE user_totp
		   SET last_used_step = $3
		 WHERE user_id = $1 AND secret_enc = $2 AND pending = false AND last_used_step < $3
	`, userID, secretEnc, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (r *PGRepo) DeleteTOTP(ctx context.Context, userID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = $1`, userID)
	return err
}

func (r *PGRepo) RemoveOwnTOTP(ctx context.Context, userID string, on SignInSupport, keep KeptAccess) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	left, err := lockSignInMethodsTx(ctx, tx, userID, on)
	if err != nil {
		return 0, err
	}
	left.totp = false
	if !left.signsIn() {
		return 0, ErrLastLoginMethod
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = $1`, userID); err != nil {
		return 0, err
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

func (r *PGRepo) ListAllTOTPRecords(ctx context.Context) ([]TOTPRecord, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT user_id, secret_enc, pending, last_used_step, created_at, confirmed_at FROM user_totp`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TOTPRecord
	for rows.Next() {
		var rec TOTPRecord
		var confirmed sql.NullTime
		if err := rows.Scan(&rec.UserID, &rec.SecretEnc, &rec.Pending, &rec.LastUsedStep, &rec.CreatedAt, &confirmed); err != nil {
			return nil, err
		}
		if confirmed.Valid {
			t := confirmed.Time
			rec.ConfirmedAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *PGRepo) UpdateTOTPSecretEnc(ctx context.Context, userID string, secretEnc []byte) error {
	_, err := r.db.ExecContext(ctx, `UPDATE user_totp SET secret_enc = $2 WHERE user_id = $1`, userID, secretEnc)
	return err
}

func (r *PGRepo) GetOwnerPasswordHash(ctx context.Context, userID string) (string, error) {
	var hash sql.NullString
	err := r.db.QueryRowContext(ctx, `
		SELECT owner_password_hash
		  FROM users
		 WHERE id = $1 AND role = 'owner' AND disabled = false AND deleted_at IS NULL
	`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return hash.String, nil
}

// SetOwnerPasswordFallback sets the Owner's password hash, or clears it when hash is empty, and the global JSONB flag in one transaction.
func (r *PGRepo) SetOwnerPasswordFallback(ctx context.Context, userID, hash string, keep KeptAccess) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockOwnerPasswordTx(ctx, tx); err != nil {
		return 0, err
	}
	var replaces bool
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(owner_password_hash, '') <> '' FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&replaces)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if err := storeOwnerPasswordTx(ctx, tx, userID, hash); err != nil {
		return 0, err
	}
	if !replaces {
		return 0, tx.Commit()
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

func (r *PGRepo) DisableOwnerPassword(ctx context.Context, userID string, on SignInSupport, keep KeptAccess) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockOwnerPasswordTx(ctx, tx); err != nil {
		return 0, err
	}
	left, err := lockSignInMethodsTx(ctx, tx, userID, on)
	if err != nil {
		return 0, err
	}
	left.password = false
	if !left.signsIn() {
		return 0, ErrLastLoginMethod
	}
	if err := storeOwnerPasswordTx(ctx, tx, userID, ""); err != nil {
		return 0, err
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

// lockOwnerPasswordTx must run before any users row is locked, the order every owner password change follows.
func lockOwnerPasswordTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('owner_password_fallback'))`)
	return err
}

func storeOwnerPasswordTx(ctx context.Context, tx *sql.Tx, userID, hash string) error {
	var setHash any
	if hash != "" {
		setHash = hash
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE users
		   SET owner_password_hash = $2
		 WHERE id = $1 AND role = 'owner' AND deleted_at IS NULL
	`, userID, setHash)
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
	return writeOwnerPasswordFallbackFlag(ctx, tx)
}

// writeOwnerPasswordFallbackFlag stores whether any live Owner still holds an emergency password.
func writeOwnerPasswordFallbackFlag(ctx context.Context, tx *sql.Tx) error {
	var enabled bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM users
			WHERE role = 'owner' AND deleted_at IS NULL
			  AND owner_password_hash IS NOT NULL AND owner_password_hash <> ''
		)`).Scan(&enabled); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO platform_settings (key, value) VALUES ($1, $2::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
	`, ownerPasswordFallbackSettingKey, string(encodeOwnerPasswordFallbackSetting(enabled)))
	return err
}

// factorClockTolerance is how far another API replica's clock may run ahead; a window that starts later is left over from a wrong clock.
const factorClockTolerance = 5 * time.Minute

// ReserveFactorAttempt atomically consumes one attempt slot inside a fixed window so concurrent probes cannot overshoot maxAttempts.
func (r *PGRepo) ReserveFactorAttempt(ctx context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (bool, time.Duration, error) {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM auth_factor_attempts WHERE window_start <= $1 OR window_start > $2`,
		now.Add(-factorAttemptRetention), now.Add(factorClockTolerance)); err != nil {
		return false, 0, err
	}
	cutoff := now.Add(-window)
	var windowStart time.Time
	var attempts int
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO auth_factor_attempts (bucket_key, window_start, attempts)
		VALUES ($1, $2, 1)
		ON CONFLICT (bucket_key) DO UPDATE
		  SET window_start = CASE
		                       WHEN auth_factor_attempts.window_start <= $3 THEN $2
		                       ELSE auth_factor_attempts.window_start
		                     END,
		      attempts     = CASE
		                       WHEN auth_factor_attempts.window_start <= $3 THEN 1
		                       WHEN auth_factor_attempts.attempts < $4 THEN auth_factor_attempts.attempts + 1
		                       ELSE $4 + 1
		                     END
		RETURNING window_start, attempts
	`, bucketKey, now, cutoff, maxAttempts).Scan(&windowStart, &attempts)
	if err != nil {
		return false, 0, err
	}
	if attempts <= maxAttempts {
		return true, 0, nil
	}
	return false, max(windowStart.Add(window).Sub(now), time.Second), nil
}

func (r *PGRepo) FactorAttemptWait(ctx context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (time.Duration, error) {
	var windowStart time.Time
	err := r.db.QueryRowContext(ctx, `
		SELECT window_start FROM auth_factor_attempts
		 WHERE bucket_key = $1 AND attempts >= $2 AND window_start > $3 AND window_start <= $4
	`, bucketKey, maxAttempts, now.Add(-window), now.Add(factorClockTolerance)).Scan(&windowStart)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return max(windowStart.Add(window).Sub(now), time.Second), nil
}

func (r *PGRepo) RefundFactorAttempt(ctx context.Context, bucketKey string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE auth_factor_attempts SET attempts = GREATEST(attempts - 1, 0) WHERE bucket_key = $1`,
		bucketKey)
	return err
}

func (r *PGRepo) ClearFactorAttempt(ctx context.Context, bucketKey string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM auth_factor_attempts WHERE bucket_key = $1`, bucketKey)
	return err
}

func (r *PGRepo) ClearFactorAttempts(ctx context.Context, bucketPrefix string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		`DELETE FROM auth_factor_attempts WHERE starts_with(bucket_key, $1) RETURNING bucket_key`, bucketPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cleared []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		cleared = append(cleared, key)
	}
	return cleared, rows.Err()
}

func (r *PGRepo) ClearOTPFailures(ctx context.Context, userID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM otp_failure_windows WHERE user_id = $1`, userID)
	return err
}

// UpsertTrustedDevice records or refreshes the device of a session that has not been revoked, and revokes the oldest active devices past maxActive.
func (r *PGRepo) UpsertTrustedDevice(ctx context.Context, userID, deviceID, sessionHash string, now, expiresAt time.Time, maxActive int) error {
	if maxActive <= 0 {
		return errors.New("maxActive must be positive")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockAccountTx(ctx, tx, userID); err != nil {
		return err
	}
	var signedIn bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash = $1 AND user_id = $2 AND revoked_at IS NULL)`,
		sessionHash, userID).Scan(&signedIn); err != nil {
		return err
	}
	if !signedIn {
		return ErrNotFound
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE trusted_devices
		   SET last_used_at = $3,
		       expires_at = $4
		 WHERE id = $2 AND user_id = $1 AND revoked_at IS NULL AND expires_at > $3
	`, userID, deviceID, now, expiresAt)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM trusted_devices WHERE user_id = $1 AND (revoked_at IS NOT NULL OR expires_at <= $2)`,
		userID, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE trusted_devices
		   SET revoked_at = $3
		 WHERE user_id = $1 AND revoked_at IS NULL
		   AND id NOT IN (
		       SELECT id FROM trusted_devices
		        WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $3
		        ORDER BY last_used_at DESC, id DESC
		        LIMIT $2
		   )
	`, userID, maxActive-1, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO trusted_devices (id, user_id, created_at, last_used_at, expires_at)
		VALUES ($1, $2, $3, $3, $4)
	`, deviceID, userID, now, expiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *PGRepo) IsTrustedDeviceActive(ctx context.Context, userID, deviceID string, now time.Time) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1
			  FROM trusted_devices t
			  JOIN users u ON u.id = t.user_id
			 WHERE t.id = $1 AND t.user_id = $2
			   AND t.revoked_at IS NULL AND t.expires_at > $3
			   AND u.disabled = false AND u.deleted_at IS NULL
		)
	`, deviceID, userID, now).Scan(&ok)
	return ok, err
}
