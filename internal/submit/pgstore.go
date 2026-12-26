package submit

import (
	"context"
	"database/sql"
	"time"
)

type PGStore struct {
	db *sql.DB
}

func NewPGStore(db *sql.DB) *PGStore { return &PGStore{db: db} }

var _ Store = (*PGStore)(nil)

const submissionColumns = `id, submitted_by, display_name, context_ref, status,
	image_ref, build_id, reviewed_by, reject_reason, created_at, reviewed_at, context_sha256, context_uploaded_at`

// CreateSubmission uses a per-user advisory lock so concurrent replicas cannot exceed the pending-row cap.
func (s *PGStore) CreateSubmission(ctx context.Context, sub *Submission, maxPending int) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('submission:' || $1))`, sub.SubmittedBy); err != nil {
		return 0, err
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM image_submissions
		WHERE submitted_by = $1 AND status = 'pending_review'`, sub.SubmittedBy).Scan(&pending); err != nil {
		return 0, err
	}
	if pending >= maxPending {
		return pending, ErrQuotaExceeded
	}
	const q = `INSERT INTO image_submissions
		(id, submitted_by, display_name, context_ref, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if _, err := tx.ExecContext(ctx, q,
		sub.ID, sub.SubmittedBy, sub.DisplayName, sub.ContextRef, string(sub.Status), sub.CreatedAt); err != nil {
		return pending, err
	}
	return pending, tx.Commit()
}

func (s *PGStore) GetSubmission(ctx context.Context, id string) (*Submission, error) {
	const q = `SELECT ` + submissionColumns + ` FROM image_submissions WHERE id = $1`
	return scanSubmission(s.db.QueryRowContext(ctx, q, id))
}

func (s *PGStore) ListSubmissions(ctx context.Context) ([]Submission, error) {
	const q = `SELECT ` + submissionColumns + ` FROM image_submissions ORDER BY created_at DESC`
	return s.querySubmissions(ctx, q)
}

func (s *PGStore) ApprovedWithoutBuild(ctx context.Context, from, to time.Time) ([]Submission, error) {
	const q = `SELECT ` + submissionColumns + ` FROM image_submissions s
		WHERE status = 'approved' AND build_id IS NULL AND reviewed_at BETWEEN $1 AND $2
		  AND NOT EXISTS (SELECT 1 FROM image_builds b WHERE b.context_ref = s.context_ref)
		ORDER BY reviewed_at`
	return s.querySubmissions(ctx, q, from, to)
}

// PageSubmissions breaks timestamp ties by ID for stable page boundaries.
func (s *PGStore) PageSubmissions(ctx context.Context, opts ListOpts) (Page, error) {
	page := Page{Counts: map[Status]int{}}
	rows, err := s.db.QueryContext(ctx, `SELECT status, count(*) FROM image_submissions
		WHERE $1::text = '' OR submitted_by = $1::text GROUP BY status`, opts.SubmittedBy)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return Page{}, err
		}
		page.Counts[Status(st)] = n
	}
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	const match = ` WHERE ($1::text = '' OR submitted_by = $1::text)
		AND ($2::text = '' OR status::text = $2::text)
		AND ($3::text = '' OR strpos(lower(id), lower($3::text)) > 0
			OR strpos(lower(submitted_by), lower($3::text)) > 0
			OR EXISTS (SELECT 1 FROM users u WHERE u.id = submitted_by AND $1::text = ''
				AND strpos(lower(u.username), lower($3::text)) > 0)
			OR strpos(lower(display_name), lower($3::text)) > 0)`
	args := []any{opts.SubmittedBy, string(opts.Status), opts.Query}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM image_submissions`+match, args...).Scan(&page.Total); err != nil {
		return Page{}, err
	}
	page.Submissions, err = s.querySubmissions(ctx, `SELECT `+submissionColumns+` FROM image_submissions`+match+`
		ORDER BY created_at DESC, id DESC LIMIT $4 OFFSET $5`, append(args, opts.Limit, opts.Offset)...)
	return page, err
}

// cas returns won=false for zero affected rows; each caller keeps its pending-status predicate in the SQL statement.
func (s *PGStore) cas(ctx context.Context, q string, args ...any) (bool, error) {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *PGStore) ApproveSubmission(ctx context.Context, id, reviewedBy, imageRef, digest string, at time.Time) (bool, error) {
	const q = `UPDATE image_submissions
		SET status = 'approved', image_ref = $2, reviewed_by = $3, reviewed_at = $4
		WHERE id = $1 AND status = 'pending_review' AND COALESCE(context_sha256, '') = $5`
	return s.cas(ctx, q, id, imageRef, reviewedBy, at, digest)
}

func (s *PGStore) SetContextDigest(ctx context.Context, id, digest string, at time.Time) (bool, error) {
	const q = `UPDATE image_submissions SET context_sha256 = $2, context_uploaded_at = $3
		WHERE id = $1 AND status = 'pending_review'`
	return s.cas(ctx, q, id, digest, at)
}

func (s *PGStore) ClearContextDigest(ctx context.Context, id string) (bool, error) {
	const q = `UPDATE image_submissions SET context_sha256 = NULL, context_uploaded_at = NULL
		WHERE id = $1 AND status = 'pending_review'`
	return s.cas(ctx, q, id)
}

func (s *PGStore) RecordReviewDownload(ctx context.Context, id, reviewer, digest string, at time.Time) error {
	const q = `INSERT INTO submission_context_downloads (submission_id, reviewer_id, context_sha256, downloaded_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (submission_id, reviewer_id, context_sha256)
		DO UPDATE SET downloaded_at = EXCLUDED.downloaded_at`
	_, err := s.db.ExecContext(ctx, q, id, reviewer, digest, at)
	return err
}

func (s *PGStore) LatestReviewDownloads(ctx context.Context, reviewerID string, ids []string) (map[string]string, error) {
	const q = `SELECT DISTINCT ON (submission_id) submission_id, context_sha256
		FROM submission_context_downloads
		WHERE reviewer_id = $1 AND submission_id = ANY($2::text[])
		ORDER BY submission_id, downloaded_at DESC`
	rows, err := s.db.QueryContext(ctx, q, reviewerID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := map[string]string{}
	for rows.Next() {
		var id, digest string
		if err := rows.Scan(&id, &digest); err != nil {
			return nil, err
		}
		latest[id] = digest
	}
	return latest, rows.Err()
}

func (s *PGStore) Submitters(ctx context.Context, userIDs []string) (map[string]Submitter, error) {
	const q = `SELECT id, username, CASE WHEN deleted_at IS NOT NULL THEN $2::text WHEN disabled THEN $3::text ELSE $4::text END
		FROM users WHERE id = ANY($1::text[])`
	rows, err := s.db.QueryContext(ctx, q, userIDs, SubmitterDeleted, SubmitterDisabled, SubmitterActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := map[string]Submitter{}
	for rows.Next() {
		var id string
		var a Submitter
		if err := rows.Scan(&id, &a.Name, &a.State); err != nil {
			return nil, err
		}
		accounts[id] = a
	}
	return accounts, rows.Err()
}

func (s *PGStore) RejectSubmission(ctx context.Context, id, reviewedBy, reason string, at time.Time) (bool, error) {
	const q = `UPDATE image_submissions
		SET status = 'rejected', reviewed_by = $2, reject_reason = $3, reviewed_at = $4
		WHERE id = $1 AND status = 'pending_review'`
	return s.cas(ctx, q, id, reviewedBy, reason, at)
}

func (s *PGStore) LinkBuild(ctx context.Context, id, buildID string) error {
	const q = `UPDATE image_submissions SET build_id = $2 WHERE id = $1`
	res, err := s.db.ExecContext(ctx, q, id, buildID)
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

const recordRemoved = `INSERT INTO removed_submissions (submission_id) SELECT id FROM gone
	ON CONFLICT (submission_id) DO UPDATE SET removed_at = EXCLUDED.removed_at`

func (s *PGStore) DeleteSubmission(ctx context.Context, id string) (bool, error) {
	const q = `WITH gone AS (DELETE FROM image_submissions WHERE id = $1 RETURNING id) ` + recordRemoved
	return s.cas(ctx, q, id)
}

func (s *PGStore) DeletePendingSubmission(ctx context.Context, id, submittedBy string) (bool, error) {
	const q = `WITH gone AS (DELETE FROM image_submissions
		WHERE id = $1 AND submitted_by = $2 AND status = 'pending_review' RETURNING id) ` + recordRemoved
	return s.cas(ctx, q, id, submittedBy)
}

func (s *PGStore) RemovedSubmissions(ctx context.Context) ([]RemovedSubmission, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT submission_id, removed_at FROM removed_submissions ORDER BY removed_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemovedSubmission
	for rows.Next() {
		var r RemovedSubmission
		if err := rows.Scan(&r.ID, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PGStore) ForgetRemoved(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM removed_submissions WHERE submission_id = $1`, id)
	return err
}

func (s *PGStore) querySubmissions(ctx context.Context, q string, args ...any) ([]Submission, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Submission
	for rows.Next() {
		sub, err := scanSubmissionRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sub)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSubmission(row *sql.Row) (*Submission, error) {
	sub, err := scanSubmissionRows(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return sub, err
}

func scanSubmissionRows(row rowScanner) (*Submission, error) {
	var (
		sub                                         Submission
		status                                      string
		imageRef, buildID, reviewedBy, rejectReason sql.NullString
		reviewedAt, uploadedAt                      sql.NullTime
		digest                                      sql.NullString
	)
	if err := row.Scan(
		&sub.ID, &sub.SubmittedBy, &sub.DisplayName, &sub.ContextRef, &status,
		&imageRef, &buildID, &reviewedBy, &rejectReason, &sub.CreatedAt, &reviewedAt, &digest, &uploadedAt,
	); err != nil {
		return nil, err
	}
	sub.Status = Status(status)
	sub.ImageRef = imageRef.String
	sub.BuildID = buildID.String
	sub.ReviewedBy = reviewedBy.String
	sub.RejectReason = rejectReason.String
	sub.ContextSHA256 = digest.String
	if reviewedAt.Valid {
		t := reviewedAt.Time
		sub.ReviewedAt = &t
	}
	if uploadedAt.Valid {
		t := uploadedAt.Time
		sub.ContextUploadedAt = &t
	}
	return &sub, nil
}
