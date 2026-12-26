// Package submit requires staff approval before building user modpacks through the normal isolated, scan-gated build pipeline.
package submit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/randid"
)

type Status string

const (
	StatusPendingReview Status = "pending_review"
	StatusApproved      Status = "approved"
	StatusRejected      Status = "rejected"
)

var (
	ErrInvalid            = errors.New("submit: invalid request")
	ErrNotFound           = errors.New("submit: submission not found")
	ErrAlreadyReviewed    = errors.New("submit: submission already reviewed")
	ErrQuotaExceeded      = errors.New("submit: quota exceeded")
	ErrUploadsUnavailable = errors.New("submit: context upload transport not configured")
	// ErrContextChanged refuses approval after a re-upload changed the reviewed digest.
	ErrContextChanged = errors.New("submit: the build context changed since it was reviewed")
	ErrBlobNotFound   = errors.New("submit: context blob not found")
	// ErrStoreUnavailable means the same request can be sent again.
	ErrStoreUnavailable = errors.New("submit: the uploads store did not answer")
	// ErrBuildNotStarted comes with the approved submission, whose build an administrator has to start.
	ErrBuildNotStarted = errors.New("submit: approved, but the build could not be started")
)

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

var errContextTooLarge = fmt.Errorf("%w: build context exceeds the maximum allowed size", ErrInvalid)

var errStorageQuota = fmt.Errorf("%w: the upload exceeds your remaining storage allowance", ErrQuotaExceeded)

var ErrUploadsFull = errors.New("the uploads store is full")

const (
	maxDisplayName           = 200
	maxRejectReason          = 1000
	defaultMaxContextBytes   = 1 << 30
	defaultMaxPendingPerUser = 5
	// Per-user storage counts unapproved contexts; approved contexts count only toward the shared store budget.
	defaultMaxStoredBytesPerUser = 2 << 30
	// The total-byte cap also protects node disks where local-path PVC capacity is not enforced.
	defaultMaxStoredBytesTotal = 4 << 30
	// completeTimeout lets the largest default context reach a bucket at about 3 Mbit/s.
	completeTimeout = time.Hour
	handOffTimeout  = time.Minute
	recordTimeout   = 10 * time.Second
	// approvalRetention keeps approvals from long ago from publishing an image unexpectedly.
	approvalRetention = 24 * time.Hour
	// removedRetention outlasts an upload that was finishing while its submission was removed.
	removedRetention = 2 * completeTimeout
)

// RejectedContextRetention expires rejected blobs while preserving rows; approved contexts remain available for registry rebuilds.
const RejectedContextRetention = 7 * 24 * time.Hour

// RoomChecker returns ErrUploadsFull when need more bytes would use up the reserved filesystem headroom.
type RoomChecker interface {
	CheckRoom(need int64) error
}

// Submission accepts only DisplayName from the user; context, image, build and reviewer fields are platform-controlled.
type Submission struct {
	ID           string     `json:"id"`
	SubmittedBy  string     `json:"submitted_by"`
	DisplayName  string     `json:"display_name"`
	ContextRef   string     `json:"context_ref"`
	Status       Status     `json:"status"`
	ImageRef     string     `json:"image_ref,omitempty"`
	BuildID      string     `json:"build_id,omitempty"`
	ReviewedBy   string     `json:"reviewed_by,omitempty"`
	RejectReason string     `json:"reject_reason,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ReviewedAt   *time.Time `json:"reviewed_at,omitempty"`

	// ContextSHA256 is empty before upload; approval and fetching must bind to its recorded digest.
	ContextSHA256     string     `json:"context_sha256,omitempty"`
	ContextUploadedAt *time.Time `json:"context_uploaded_at,omitempty"`
	// ReviewedSHA256 is the listing reviewer's latest downloaded digest, filled only when ListOpts.Reviewer is set.
	ReviewedSHA256 string `json:"reviewed_sha256,omitempty"`
	// SubmitterName and SubmitterState are filled only when ListOpts.Reviewer is set.
	SubmitterName  string         `json:"submitter_name,omitempty"`
	SubmitterState SubmitterState `json:"submitter_state,omitempty"`
}

type SubmitterState string

const (
	SubmitterActive   SubmitterState = "active"
	SubmitterDisabled SubmitterState = "disabled"
	SubmitterDeleted  SubmitterState = "deleted"
)

type Submitter struct {
	Name  string
	State SubmitterState
}

// Reviewer keys context downloads by account ID and shows Name as reviewed_by.
type Reviewer struct {
	ID   string
	Name string
}

// ListOpts.SubmittedBy empty selects all users; Status is exact and Query is case-insensitive across ID, submitter and label.
type ListOpts struct {
	SubmittedBy string
	Status      Status
	Query       string
	Limit       int
	Offset      int
	Reviewer    string
}

// Page.Counts ignores Status and Query filters while Total reflects them; both remain scoped to SubmittedBy.
type Page struct {
	Submissions []Submission
	Total       int
	Counts      map[Status]int
}

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

type Store interface {
	// CreateSubmission atomically checks maxPending and inserts, returning the previous count or ErrQuotaExceeded.
	CreateSubmission(ctx context.Context, s *Submission, maxPending int) (int, error)
	GetSubmission(ctx context.Context, id string) (*Submission, error)
	// ListSubmissions is a full scan for budgets and retention; user-facing lists must use PageSubmissions.
	ListSubmissions(ctx context.Context) ([]Submission, error)
	PageSubmissions(ctx context.Context, opts ListOpts) (Page, error)
	// ApproveSubmission compare-and-sets pending status and context digest; only the winner may start a build.
	ApproveSubmission(ctx context.Context, id, reviewedBy, imageRef, digest string, at time.Time) (won bool, err error)
	// SetContextDigest returns false if the row stopped being pending.
	SetContextDigest(ctx context.Context, id, digest string, at time.Time) (bool, error)
	// ClearContextDigest returns false if the row stopped being pending.
	ClearContextDigest(ctx context.Context, id string) (bool, error)
	RecordReviewDownload(ctx context.Context, id, reviewerID, digest string, at time.Time) error
	// LatestReviewDownloads maps each listed submission the reviewer downloaded to the digest downloaded last.
	LatestReviewDownloads(ctx context.Context, reviewerID string, ids []string) (map[string]string, error)
	// Submitters maps each known user ID to its account.
	Submitters(ctx context.Context, userIDs []string) (map[string]Submitter, error)
	// RejectSubmission atomically records the verdict and reports whether this call won.
	RejectSubmission(ctx context.Context, id, reviewedBy, reason string, at time.Time) (won bool, err error)
	// LinkBuild runs after Submit; a missing build ID can still mean a build is running if linkage failed.
	LinkBuild(ctx context.Context, id, buildID string) error
	// ApprovedWithoutBuild lists the submissions approved in the given time that never got a build.
	ApprovedWithoutBuild(ctx context.Context, from, to time.Time) ([]Submission, error)
	// DeleteSubmission also records the ID for RemovedSubmissions.
	DeleteSubmission(ctx context.Context, id string) (bool, error)
	// DeletePendingSubmission is DeleteSubmission that atomically checks submitter and pending status, so review cannot lose its build context.
	DeletePendingSubmission(ctx context.Context, id, submittedBy string) (bool, error)
	// RemovedSubmissions lists the deleted submissions until ForgetRemoved.
	RemovedSubmissions(ctx context.Context) ([]RemovedSubmission, error)
	ForgetRemoved(ctx context.Context, id string) error
}

type RemovedSubmission struct {
	ID string
	At time.Time
}

type Builds interface {
	Submit(ctx context.Context, req build.Request) (*build.Build, error)
}

// Blobs keys are submission IDs, never caller paths; Put must atomically replace a complete context.
type Blobs interface {
	Put(ctx context.Context, id string, r io.Reader) (int64, error)
	Exists(ctx context.Context, id string) (bool, error)
	// Size must read actual blob bytes rather than cached database sizes; ok=false means absent.
	Size(ctx context.Context, id string) (int64, bool, error)
	// Delete is idempotent and runs after row removal so cleanup cannot invalidate a live submission.
	Delete(ctx context.Context, id string) error
	Open(ctx context.Context, id string) (io.ReadCloser, error)
}

// Manager caches blob sizes; use it by pointer.
type Manager struct {
	Store  Store
	Builds Builds

	// Registry must match build.Config.RegistryURL to prevent prevalidation from passing a target that Submit rejects.
	Registry     string
	ContextStore string
	// ContextBaseURL serves blobs over the internal API because build Jobs cannot mount the uploads PVC or carry store credentials.
	ContextBaseURL string
	// Blobs must back ContextStore; nil disables uploads with ErrUploadsUnavailable.
	Blobs                 Blobs
	MaxContextBytes       int64
	MaxPendingPerUser     int
	MaxStoredBytesPerUser int64
	MaxStoredBytesTotal   int64
	// Parts=nil disables chunked uploads while retaining single-request uploads.
	Parts        *PartStore
	PartMaxBytes int64

	Now func() time.Time

	// sizes caches blob sizes to avoid scanning the store before every upload part.
	sizesMu sync.Mutex
	sizes   map[string]knownSize

	// commits counts the uploads per submission that are replacing the stored context.
	commitsMu sync.Mutex
	commits   map[string]int
}

type knownSize struct {
	n  int64
	at time.Time
}

// blobSizeTTL bounds cross-replica cache staleness; final UploadContext checks always read fresh store sizes.
const blobSizeTTL = time.Minute

func (m *Manager) ContextLimit() int64 { return m.maxContextBytes() }

func (m *Manager) maxContextBytes() int64 {
	if m.MaxContextBytes > 0 {
		return m.MaxContextBytes
	}
	return defaultMaxContextBytes
}

func (m *Manager) partMaxBytes() int64 {
	if m.PartMaxBytes > 0 {
		return m.PartMaxBytes
	}
	return DefaultPartMaxBytes
}

func (m *Manager) maxPendingPerUser() int {
	if m.MaxPendingPerUser > 0 {
		return m.MaxPendingPerUser
	}
	return defaultMaxPendingPerUser
}

func (m *Manager) maxStoredBytesPerUser() int64 {
	if m.MaxStoredBytesPerUser > 0 {
		return m.MaxStoredBytesPerUser
	}
	return defaultMaxStoredBytesPerUser
}

func (m *Manager) maxStoredBytesTotal() int64 {
	if m.MaxStoredBytesTotal > 0 {
		return m.MaxStoredBytesTotal
	}
	return defaultMaxStoredBytesTotal
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) deriveImageRef(id string) string {
	return fmt.Sprintf("%s/user-uploads/%s:latest", strings.TrimRight(m.Registry, "/"), id)
}

func (m *Manager) deriveContextRef(id string) string {
	if m.ContextBaseURL != "" {
		return fmt.Sprintf("%s/api/v1/internal/submissions/%s/context", strings.TrimRight(m.ContextBaseURL, "/"), id)
	}
	return fmt.Sprintf("%s/%s/%s", strings.TrimRight(m.ContextStore, "/"), id, contextBlobName)
}

// OpenContext reads the row before the blob; callers verify the returned digest to detect racing re-uploads.
func (m *Manager) OpenContext(ctx context.Context, id string) (io.ReadCloser, string, error) {
	if m.Blobs == nil {
		return nil, "", ErrUploadsUnavailable
	}
	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, "", err
	}
	rc, err := m.Blobs.Open(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return rc, sub.ContextSHA256, nil
}

// auditDockerfile records provenance only; the build executes the Dockerfile inside the uploaded context.
func auditDockerfile(id, contextRef string) string {
	return fmt.Sprintf(
		"# felis user-modpack submission %s\n"+
			"# The executed Dockerfile is provided by the uploaded build context:\n"+
			"#   %s\n"+
			"# Built in the isolated felis-build sandbox and gated by a Trivy scan.\n",
		id, contextRef)
}

type CreateRequest struct {
	DisplayName string
	SubmittedBy string
}

func (m *Manager) Create(ctx context.Context, req CreateRequest) (*Submission, error) {
	name, err := naming.CleanLabel(req.DisplayName, maxDisplayName)
	if err != nil {
		return nil, invalidf("%s", strings.TrimPrefix(err.Error(), "naming: "))
	}
	if name == "" {
		return nil, invalidf("display name is required")
	}
	if strings.TrimSpace(req.SubmittedBy) == "" {
		return nil, invalidf("submitter identity is required")
	}

	id := "sub-" + randid.Hex(8)
	s := &Submission{
		ID:          id,
		SubmittedBy: req.SubmittedBy,
		DisplayName: name,
		ContextRef:  m.deriveContextRef(id),
		Status:      StatusPendingReview,
		CreatedAt:   m.now(),
	}
	if pending, err := m.Store.CreateSubmission(ctx, s, m.maxPendingPerUser()); errors.Is(err, ErrQuotaExceeded) {
		return nil, fmt.Errorf("%w: %d submissions are already awaiting review (limit %d)",
			ErrQuotaExceeded, pending, m.maxPendingPerUser())
	} else if err != nil {
		return nil, err
	}
	return s, nil
}

// UploadContext permits only owned pending submissions and atomically stores a capped, fully checked archive plus its approval digest; size is -1 when unknown.
func (m *Manager) UploadContext(ctx context.Context, id, submittedBy string, r io.Reader, size int64) (*Submission, error) {
	if strings.TrimSpace(submittedBy) == "" {
		return nil, invalidf("submitter identity is required")
	}
	if m.Blobs == nil {
		return nil, ErrUploadsUnavailable
	}
	sub, err := m.ownPending(ctx, id, submittedBy)
	if err != nil {
		return nil, err
	}

	br := bufio.NewReader(r)
	if magic, err := br.Peek(2); err != nil || magic[0] != 0x1f || magic[1] != 0x8b {
		return nil, invalidf("build context must be a gzip-compressed tarball (.tar.gz)")
	}

	limit, over, err := m.uploadLimit(ctx, submittedBy, id, true)
	if err != nil {
		return nil, err
	}
	need := limit
	if size >= 0 {
		need = min(limit, size)
	}
	if rc, ok := m.Blobs.(RoomChecker); ok {
		if err := rc.CheckRoom(need); err != nil {
			return nil, err
		}
	}
	endCommit := func() {}
	defer func() { endCommit() }()
	h := sha256.New()
	archive := newContextCheck(io.TeeReader(&cappedReader{r: br, left: limit, over: over}, h))
	defer archive.Close()
	n, err := m.Blobs.Put(ctx, id, &pendingReader{
		r: archive,
		check: func() error {
			end := m.beginCommit(id)
			if err := m.beginReplace(ctx, id, submittedBy); err != nil {
				end()
				return err
			}
			endCommit = end
			return nil
		},
	})
	if err != nil {
		m.forgetSize(id)
		return nil, err
	}
	m.noteSize(id, n)
	digest := hex.EncodeToString(h.Sum(nil))
	uploadedAt := m.now()
	// The archive is replaced already, so its digest is recorded even after the client has disconnected.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	won, err := m.Store.SetContextDigest(recordCtx, id, digest, uploadedAt)
	if err != nil {
		return nil, err
	}
	if !won {
		if _, err := m.Store.GetSubmission(recordCtx, id); errors.Is(err, ErrNotFound) {
			// A concurrent delete may finish cleanup before this upload lands; remove the orphaned blob here.
			m.removeContext(ctx, id)
			return nil, ErrNotFound
		}
		return nil, ErrAlreadyReviewed
	}
	sub.ContextSHA256 = digest
	sub.ContextUploadedAt = &uploadedAt
	return sub, nil
}

// pendingReader fails the final read once the submission has left review, so stores roll back instead of replacing an approved archive.
type pendingReader struct {
	r       io.Reader
	check   func() error
	checked bool
}

func (p *pendingReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if p.checked || !errors.Is(err, io.EOF) {
		return n, err
	}
	if cerr := p.check(); cerr != nil {
		return n, cerr
	}
	p.checked = true
	return n, err
}

// beginReplace takes back the recorded digest, so an archive whose own digest is never recorded cannot be approved under the old one.
func (m *Manager) beginReplace(ctx context.Context, id, submittedBy string) error {
	sub, err := m.ownPending(ctx, id, submittedBy)
	if err != nil || sub.ContextSHA256 == "" {
		return err
	}
	won, err := m.Store.ClearContextDigest(ctx, id)
	if err == nil && !won {
		return ErrAlreadyReviewed
	}
	return err
}

func (m *Manager) replacing(id string) bool {
	m.commitsMu.Lock()
	defer m.commitsMu.Unlock()
	return m.commits[id] > 0
}

// beginCommit makes approve refuse id until the returned function runs.
func (m *Manager) beginCommit(id string) (end func()) {
	m.commitsMu.Lock()
	defer m.commitsMu.Unlock()
	if m.commits == nil {
		m.commits = map[string]int{}
	}
	m.commits[id]++
	return func() {
		m.commitsMu.Lock()
		defer m.commitsMu.Unlock()
		m.commits[id]--
		if m.commits[id] == 0 {
			delete(m.commits, id)
		}
	}
}

// approve holds commitsMu through the compare-and-set, so an upload that begins its commit afterwards sees the verdict.
func (m *Manager) approve(ctx context.Context, id, reviewedBy, imageRef, digest string, at time.Time) (bool, error) {
	m.commitsMu.Lock()
	defer m.commitsMu.Unlock()
	if m.commits[id] > 0 {
		return false, ErrContextChanged
	}
	return m.Store.ApproveSubmission(ctx, id, reviewedBy, imageRef, digest, at)
}

// ownPending hides other users' IDs as ErrNotFound and rejects reviewed submissions.
func (m *Manager) ownPending(ctx context.Context, id, submittedBy string) (*Submission, error) {
	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.SubmittedBy != submittedBy {
		return nil, ErrNotFound
	}
	if sub.Status != StatusPendingReview {
		return nil, ErrAlreadyReviewed
	}
	return sub, nil
}

// uploadLimit is read-then-write and can overshoot under concurrent uploads; each blob stays capped and final completion checks fresh sizes.
func (m *Manager) uploadLimit(ctx context.Context, submittedBy, id string, fresh bool) (int64, error, error) {
	used, total, err := m.storedBytes(ctx, submittedBy, id, fresh)
	if err != nil {
		return 0, nil, err
	}
	remaining, budgetErr := m.maxStoredBytesPerUser()-used, errStorageQuota
	if left := m.maxStoredBytesTotal() - total; left < remaining {
		remaining, budgetErr = left, fmt.Errorf("%w: every user's uploads together reached the %d-byte limit", ErrUploadsFull, m.maxStoredBytesTotal())
	}
	if remaining <= 0 {
		return 0, nil, budgetErr
	}
	limit, over := m.maxContextBytes(), errContextTooLarge
	if remaining < limit {
		limit, over = remaining, budgetErr
	}
	return limit, over, nil
}

type UploadProgress struct {
	Received        int64 `json:"received"`
	PartMaxBytes    int64 `json:"part_max_bytes"`
	MaxContextBytes int64 `json:"max_context_bytes"`
	// Stored means the submission has a complete context; staged bytes are a later upload.
	Stored bool `json:"stored"`
}

func (m *Manager) progress(sub *Submission, received int64) UploadProgress {
	return UploadProgress{
		Received:        received,
		PartMaxBytes:    m.partMaxBytes(),
		MaxContextBytes: m.maxContextBytes(),
		Stored:          sub.ContextSHA256 != "",
	}
}

func (m *Manager) chunked(ctx context.Context, id, submittedBy string) (*Submission, error) {
	if strings.TrimSpace(submittedBy) == "" {
		return nil, invalidf("submitter identity is required")
	}
	if m.Blobs == nil || m.Parts == nil {
		return nil, ErrUploadsUnavailable
	}
	return m.ownPending(ctx, id, submittedBy)
}

func (m *Manager) UploadStatus(ctx context.Context, id, submittedBy string) (UploadProgress, error) {
	sub, err := m.chunked(ctx, id, submittedBy)
	if err != nil {
		return UploadProgress{}, err
	}
	n, _, err := m.Parts.Size(id)
	if err != nil {
		return UploadProgress{}, err
	}
	if n == 0 {
		// A completion between the two reads has recorded its context before the staged bytes went.
		if sub, err = m.ownPending(ctx, id, submittedBy); err != nil {
			return UploadProgress{}, err
		}
	}
	return m.progress(sub, n), nil
}

// UploadPart resets at offset 0 or requires the current length; parts stay staged until CompleteUpload and share whole-context budgets.
func (m *Manager) UploadPart(ctx context.Context, id, submittedBy string, offset int64, r io.Reader) (UploadProgress, error) {
	sub, err := m.chunked(ctx, id, submittedBy)
	if err != nil {
		return UploadProgress{}, err
	}
	if offset < 0 {
		return UploadProgress{}, invalidf("offset must not be negative")
	}
	br := bufio.NewReader(r)
	if offset == 0 {
		if magic, err := br.Peek(2); err != nil || magic[0] != 0x1f || magic[1] != 0x8b {
			return UploadProgress{}, invalidf("build context must be a gzip-compressed tarball (.tar.gz)")
		}
	}
	limit, over, err := m.uploadLimit(ctx, submittedBy, id, false)
	if err != nil {
		return UploadProgress{}, err
	}
	left, partOver := m.partMaxBytes(), error(ErrPartTooLarge)
	if room := limit - offset; room <= left {
		left, partOver = max(room, 0), over
	}
	if err := m.Parts.CheckRoom(left); err != nil {
		return UploadProgress{}, err
	}
	n, err := m.Parts.Append(id, offset, &cappedReader{r: br, left: left, over: partOver})
	if err != nil {
		return UploadProgress{}, err
	}
	return m.progress(sub, n), nil
}

// CompleteUpload outlives the request and keeps the staged bytes after a failure, so the client can ask again.
func (m *Manager) CompleteUpload(ctx context.Context, id, submittedBy string) (*Submission, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completeTimeout)
	defer cancel()
	if _, err := m.chunked(ctx, id, submittedBy); err != nil {
		return nil, err
	}
	release, err := m.Parts.hold(id)
	if err != nil {
		return nil, err
	}
	defer release()
	size, _, err := m.Parts.Size(id)
	if err != nil {
		return nil, err
	}
	f, err := m.Parts.open(id)
	if err != nil {
		return nil, err
	}
	sub, err := m.UploadContext(ctx, id, submittedBy, f, size)
	f.Close()
	if err != nil {
		return nil, err
	}
	if err := m.Parts.Delete(id); err != nil {
		log.Printf("submit: %v", err)
	}
	return sub, nil
}

func (m *Manager) ReapStaleParts(olderThan time.Duration) (int, error) {
	if m.Parts == nil {
		return 0, nil
	}
	return m.Parts.Reap(m.now().Add(-olderThan))
}

func (m *Manager) ReapStaleCopies(olderThan time.Duration) (int, error) {
	local, ok := m.Blobs.(*LocalContextStore)
	if !ok {
		return 0, nil
	}
	return local.reapCopies(m.now().Add(-olderThan))
}

// storedBytes excludes the replaced ID, counts staged parts, and charges approved contexts only to total storage.
func (m *Manager) storedBytes(ctx context.Context, submittedBy, excludeID string, fresh bool) (user, total int64, err error) {
	subs, err := m.Store.ListSubmissions(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, s := range subs {
		if s.ID == excludeID {
			continue
		}
		n, err := m.blobSize(ctx, s.ID, fresh)
		if err != nil {
			return 0, 0, err
		}
		if m.Parts != nil {
			staged, _, err := m.Parts.Size(s.ID)
			if err != nil {
				return 0, 0, fmt.Errorf("%w: size of the staged upload of %s: %w", ErrStoreUnavailable, s.ID, err)
			}
			n += staged
		}
		total += n
		if s.SubmittedBy == submittedBy && s.Status != StatusApproved {
			user += n
		}
	}
	return user, total, nil
}

func (m *Manager) blobSize(ctx context.Context, id string, fresh bool) (int64, error) {
	now := m.now()
	if !fresh {
		m.sizesMu.Lock()
		k, ok := m.sizes[id]
		m.sizesMu.Unlock()
		if ok && now.Sub(k.at) < blobSizeTTL {
			return k.n, nil
		}
	}
	n, _, err := m.Blobs.Size(ctx, id)
	if errors.Is(err, context.Canceled) {
		return 0, err
	}
	if err != nil {
		return 0, fmt.Errorf("%w: size of the context of %s: %w", ErrStoreUnavailable, id, err)
	}
	m.noteSizeAt(id, n, now)
	return n, nil
}

func (m *Manager) noteSize(id string, n int64) { m.noteSizeAt(id, n, m.now()) }

func (m *Manager) noteSizeAt(id string, n int64, at time.Time) {
	m.sizesMu.Lock()
	defer m.sizesMu.Unlock()
	if m.sizes == nil {
		m.sizes = map[string]knownSize{}
	}
	m.sizes[id] = knownSize{n: n, at: at}
}

func (m *Manager) forgetSize(id string) {
	m.sizesMu.Lock()
	defer m.sizesMu.Unlock()
	delete(m.sizes, id)
}

// ReapRejected keeps rows and continues after deletion failures, reporting the first error.
func (m *Manager) ReapRejected(ctx context.Context, olderThan time.Duration) (int, error) {
	if m.Blobs == nil {
		return 0, nil
	}
	subs, err := m.Store.ListSubmissions(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := m.now().Add(-olderThan)
	var reaped int
	var firstErr error
	for _, s := range subs {
		if s.Status != StatusRejected || s.ReviewedAt == nil || s.ReviewedAt.After(cutoff) {
			continue
		}
		_, ok, err := m.Blobs.Size(ctx, s.ID)
		if err == nil && ok {
			if err = m.Blobs.Delete(ctx, s.ID); err == nil {
				m.noteSize(s.ID, 0)
				reaped++
			}
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("submit: reap the context of rejected submission %s: %w", s.ID, err)
		}
	}
	return reaped, firstErr
}

// ReapRemoved deletes what withdrawn and deleted submissions left in the store and continues after failures, reporting the first error.
func (m *Manager) ReapRemoved(ctx context.Context) error {
	if m.Blobs == nil {
		return nil
	}
	removed, err := m.Store.RemovedSubmissions(ctx)
	if err != nil {
		return err
	}
	settled := m.now().Add(-removedRetention)
	var firstErr error
	for _, r := range removed {
		err := m.deleteBlob(ctx, r.ID)
		if err == nil && r.At.Before(settled) {
			err = m.Store.ForgetRemoved(ctx, r.ID)
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("submit: clean up removed submission %s: %w", r.ID, err)
		}
	}
	return firstErr
}

// cappedReader probes one byte beyond the limit to distinguish exact-size acceptance from overflow.
type cappedReader struct {
	r    io.Reader
	left int64
	over error
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var probe [1]byte
		n, err := c.r.Read(probe[:])
		if n > 0 {
			return 0, c.over
		}
		if err == nil {
			return 0, io.EOF
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

func (m *Manager) RecordReviewDownload(ctx context.Context, id, reviewerID, digest string) error {
	if strings.TrimSpace(reviewerID) == "" {
		return invalidf("reviewer identity is required")
	}
	digest = strings.ToLower(strings.TrimSpace(digest))
	if !build.IsSHA256Hex(digest) {
		return invalidf("digest must be a 64-character sha256")
	}
	return m.Store.RecordReviewDownload(ctx, id, reviewerID, digest, m.now())
}

// Approve validates before CAS and starts a build only for the winner; approval never bypasses the scan gate.
func (m *Manager) Approve(ctx context.Context, id string, reviewer Reviewer, expectedDigest string) (*Submission, error) {
	if strings.TrimSpace(reviewer.ID) == "" || strings.TrimSpace(reviewer.Name) == "" {
		return nil, invalidf("reviewer identity is required")
	}
	if m.Blobs == nil {
		return nil, ErrUploadsUnavailable
	}
	expectedDigest = strings.ToLower(strings.TrimSpace(expectedDigest))
	if !build.IsSHA256Hex(expectedDigest) {
		return nil, invalidf("expected_digest must be the sha256 of the context you reviewed (64 hex characters)")
	}

	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.Status != StatusPendingReview {
		return nil, ErrAlreadyReviewed
	}

	if m.replacing(id) {
		return nil, ErrContextChanged
	}

	// Check blob presence before committing approval so missing contexts remain pending.
	ok, err := m.Blobs.Exists(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalidf("no build context has been uploaded for this submission")
	}
	if sub.ContextSHA256 == "" {
		return nil, invalidf("no digest is recorded for this context; the submitter must upload it again")
	}
	if sub.ContextSHA256 != expectedDigest {
		return nil, ErrContextChanged
	}

	sub.ImageRef, sub.ReviewedBy = m.deriveImageRef(id), reviewer.Name
	// Prevalidate with the Builder's registry before CAS to avoid stranding approved rows on deterministic config errors.
	if err := build.Validate(approvedBuild(sub), build.Config{RegistryURL: m.Registry, ContextOrigin: m.ContextBaseURL}); err != nil {
		return nil, err
	}

	// The verdict and the start of its build go together, even when the client has disconnected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handOffTimeout)
	defer cancel()
	now := m.now()
	won, err := m.approve(ctx, id, sub.ReviewedBy, sub.ImageRef, sub.ContextSHA256, now)
	if err != nil {
		return nil, err
	}
	if !won {
		if cur, err := m.Store.GetSubmission(ctx, id); err == nil && cur.Status == StatusPendingReview {
			return nil, ErrContextChanged
		}
		return nil, ErrAlreadyReviewed
	}

	sub.Status = StatusApproved
	sub.ReviewedAt = &now
	return sub, m.startBuild(ctx, sub)
}

// approvedBuild is pinned to the reviewed digest so an already-streaming re-upload cannot substitute unseen bytes.
func approvedBuild(sub *Submission) build.Request {
	return build.Request{
		ImageRef:      sub.ImageRef,
		Dockerfile:    auditDockerfile(sub.ID, sub.ContextRef),
		ContextRef:    sub.ContextRef,
		ContextDigest: sub.ContextSHA256,
		RequestedBy:   sub.ReviewedBy,
	}
}

func (m *Manager) startBuild(ctx context.Context, sub *Submission) error {
	bld, err := m.Builds.Submit(ctx, approvedBuild(sub))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBuildNotStarted, err)
	}
	sub.BuildID = bld.ID
	// Lists find the build by its context, so a missing link changes nothing for them.
	if err := m.Store.LinkBuild(ctx, sub.ID, bld.ID); err != nil {
		log.Printf("submit: build %s of submission %s is not linked to it: %v", bld.ID, sub.ID, err)
	}
	return nil
}

// StartApproved starts the builds of recent approvals whose process ended between the verdict and the build.
func (m *Manager) StartApproved(ctx context.Context) error {
	now := m.now()
	subs, err := m.Store.ApprovedWithoutBuild(ctx, now.Add(-approvalRetention), now.Add(-2*handOffTimeout))
	if err != nil {
		return err
	}
	var errs []error
	for i := range subs {
		if err := m.startBuild(ctx, &subs[i]); err != nil {
			errs = append(errs, fmt.Errorf("submission %s: %w", subs[i].ID, err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) Reject(ctx context.Context, id, reviewedBy, reason string) (*Submission, error) {
	if strings.TrimSpace(reviewedBy) == "" {
		return nil, invalidf("reviewer identity is required")
	}
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "":
		return nil, invalidf("a reject reason is required")
	case utf8.RuneCountInString(reason) > maxRejectReason:
		return nil, invalidf("reject reason exceeds %d characters", maxRejectReason)
	}

	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.Status != StatusPendingReview {
		return nil, ErrAlreadyReviewed
	}

	now := m.now()
	won, err := m.Store.RejectSubmission(ctx, id, reviewedBy, reason, now)
	if err != nil {
		return nil, err
	}
	if !won {
		return nil, ErrAlreadyReviewed
	}

	reviewedAt := now
	sub.Status = StatusRejected
	sub.ReviewedBy = reviewedBy
	sub.RejectReason = reason
	sub.ReviewedAt = &reviewedAt
	return sub, nil
}

// Withdraw atomically checks ownership and pending status before deleting the row and context.
func (m *Manager) Withdraw(ctx context.Context, id, submittedBy string) (*Submission, error) {
	if strings.TrimSpace(submittedBy) == "" {
		return nil, invalidf("submitter identity is required")
	}
	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.SubmittedBy != submittedBy {
		return nil, ErrNotFound
	}
	if sub.Status != StatusPendingReview {
		return nil, ErrAlreadyReviewed
	}
	won, err := m.Store.DeletePendingSubmission(ctx, id, submittedBy)
	if err != nil {
		return nil, err
	}
	if !won {
		// A lost review or delete race must not reap a context now owned by the winning outcome.
		return nil, ErrAlreadyReviewed
	}
	m.removeContext(ctx, id)
	return sub, nil
}

func (m *Manager) Delete(ctx context.Context, id string) (*Submission, error) {
	sub, err := m.Store.GetSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	deleted, err := m.Store.DeleteSubmission(ctx, id)
	if err != nil {
		return nil, err
	}
	if !deleted {
		return nil, ErrNotFound
	}
	m.removeContext(ctx, id)
	return sub, nil
}

// removeContext runs after row removal, and ReapRemoved repeats a deletion that fails here.
func (m *Manager) removeContext(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := m.deleteBlob(ctx, id); err != nil {
		log.Printf("submit: the hourly cleanup deletes what removed submission %s left: %v", id, err)
	}
}

func (m *Manager) deleteBlob(ctx context.Context, id string) error {
	if m.Parts != nil {
		if err := m.Parts.Delete(id); err != nil {
			return err
		}
	}
	if m.Blobs == nil {
		return nil
	}
	defer m.forgetSize(id)
	return m.Blobs.Delete(ctx, id)
}

func (m *Manager) List(ctx context.Context, opts ListOpts) (Page, error) {
	opts.SubmittedBy = ""
	return m.page(ctx, opts)
}

// ListBy scopes by submittedBy regardless of opts.
func (m *Manager) ListBy(ctx context.Context, submittedBy string, opts ListOpts) (Page, error) {
	if strings.TrimSpace(submittedBy) == "" {
		return Page{}, invalidf("submitter identity is required")
	}
	opts.SubmittedBy, opts.Reviewer = submittedBy, ""
	return m.page(ctx, opts)
}

func (m *Manager) page(ctx context.Context, opts ListOpts) (Page, error) {
	switch opts.Status {
	case "", StatusPendingReview, StatusApproved, StatusRejected:
	default:
		return Page{}, invalidf("unknown status %q", opts.Status)
	}
	opts.Query = strings.TrimSpace(opts.Query)
	if opts.Limit <= 0 {
		opts.Limit = DefaultListLimit
	}
	opts.Limit = min(opts.Limit, MaxListLimit)
	opts.Offset = max(opts.Offset, 0)
	page, err := m.Store.PageSubmissions(ctx, opts)
	if err != nil || opts.Reviewer == "" || len(page.Submissions) == 0 {
		return page, err
	}
	ids := make([]string, len(page.Submissions))
	submitters := make([]string, len(page.Submissions))
	for i, s := range page.Submissions {
		ids[i], submitters[i] = s.ID, s.SubmittedBy
	}
	latest, err := m.Store.LatestReviewDownloads(ctx, opts.Reviewer, ids)
	if err != nil {
		return Page{}, err
	}
	accounts, err := m.Store.Submitters(ctx, submitters)
	if err != nil {
		return Page{}, err
	}
	for i := range page.Submissions {
		s := &page.Submissions[i]
		s.ReviewedSHA256 = latest[s.ID]
		s.SubmitterName, s.SubmitterState = accounts[s.SubmittedBy].Name, accounts[s.SubmittedBy].State
	}
	return page, nil
}

var _ Builds = (*build.Builder)(nil)
