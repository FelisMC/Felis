package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrTOTPAlreadyEnabled = errors.New("totp is already enabled")
	ErrLastAuthFactor     = errors.New("cannot remove the last sign-in factor")
)

// UpsertPendingTOTP stages an unconfirmed TOTP secret without overwriting a confirmed credential.
func (r *PGRepo) UpsertPendingTOTP(ctx context.Context, userID string, secretEnc []byte, now time.Time) error {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO user_totp (user_id, secret_enc, pending, last_used_step, created_at, confirmed_at)
		VALUES ($1, $2, true, -1, $3, NULL)
		ON CONFLICT (user_id) DO UPDATE
		  SET secret_enc = EXCLUDED.secret_enc,
		      pending = true,
		      last_used_step = -1,
		      created_at = EXCLUDED.created_at,
		      confirmed_at = NULL
		  WHERE user_totp.pending = true
	`, userID, secretEnc, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrTOTPAlreadyEnabled
	}
	return nil
}

func (r *PGRepo) GetTOTP(ctx context.Context, userID string) (TOTPRecord, error) {
	var rec TOTPRecord
	var confirmed sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT t.user_id, t.secret_enc, t.pending, t.last_used_step, t.created_at, t.confirmed_at
		  FROM user_totp t
		  JOIN users u ON u.id = t.user_id
		 WHERE t.user_id = $1 AND u.deleted_at IS NULL
	`, userID).Scan(&rec.UserID, &rec.SecretEnc, &rec.Pending, &rec.LastUsedStep, &rec.CreatedAt, &confirmed)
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
	return rec, nil
}

func (r *PGRepo) ConfirmTOTP(ctx context.Context, userID string, step int64, now time.Time) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE user_totp
		   SET pending = false,
		       last_used_step = $2,
		       confirmed_at = $3
		 WHERE user_id = $1 AND pending = true
	`, userID, step, now)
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

// ConsumeTOTPStep atomically advances last_used_step so a 30s code can never be replayed.
func (r *PGRepo) ConsumeTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE user_totp
		   SET last_used_step = $2
		 WHERE user_id = $1 AND pending = false AND last_used_step < $2
	`, userID, step)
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

func (r *PGRepo) GetOwnerPasswordHash(ctx context.Context, userID string) (string, error) {
	var hash sql.NullString
	err := r.db.QueryRowContext(ctx, `
		SELECT owner_password_hash
		  FROM users
		 WHERE id = $1 AND role = 'owner' AND deleted_at IS NULL
	`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return hash.String, nil
}

// SetOwnerPasswordHash restricts password storage strictly to the Owner role at the SQL layer.
func (r *PGRepo) SetOwnerPasswordHash(ctx context.Context, userID, hash string) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE users
		   SET owner_password_hash = NULLIF($2, '')
		 WHERE id = $1 AND role = 'owner' AND deleted_at IS NULL
	`, userID, hash)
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
