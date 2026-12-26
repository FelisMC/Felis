package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/randid"
	corev1 "k8s.io/api/core/v1"
)

// Upload sessions reserve their full size on staging disk until landing ends.

// fileSessionView includes ordered part digests so a resumed upload can verify the local file has not changed.
type fileSessionView struct {
	ID           string         `json:"id"`
	Path         string         `json:"path"`
	Size         int64          `json:"size"`
	Received     int64          `json:"received"`
	PartMaxBytes int64          `json:"part_max_bytes"`
	Parts        []filePartView `json:"parts"`
}

type filePartView struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func sessionView(s fileedit.Session) fileSessionView {
	parts := make([]filePartView, 0, len(s.Parts))
	for _, p := range s.Parts {
		parts = append(parts, filePartView{Size: p.Size, SHA256: p.SHA256})
	}
	return fileSessionView{
		ID: s.ID, Path: s.Path, Size: s.Size, Received: s.Received,
		PartMaxBytes: fileedit.PartBytes, Parts: parts,
	}
}

func namesFit(path string) bool {
	for _, name := range strings.Split(path, "/") {
		if fileedit.NameLen(name) > fileedit.NameMax {
			return false
		}
	}
	return true
}

func errNameTooLong() *apiError {
	return newError(http.StatusBadRequest, "bad_path", "a name in the path is longer than %d bytes", fileedit.NameMax)
}

type beginFileUploadRequest struct {
	Size *int64 `json:"size"`
}

// Later parts reuse the session's scope, so only admission checks server state.
func (a *API) handleBeginFileUpload(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	user, ok := a.requireFileStage(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	// Reject unusable paths before staging; the Job rechecks containment when landing the file.
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		writeError(w, r, newError(http.StatusBadRequest, "bad_path",
			"the path must name a file inside the world folder"))
		return
	}
	if !namesFit(path) {
		writeError(w, r, errNameTooLong())
		return
	}
	var body beginFileUploadRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Size == nil || *body.Size < 0 {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"size must be the file's length in bytes"))
		return
	}
	s, err := a.FileStage.Begin(user, name, path, *body.Size)
	if err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, sessionView(s))
}

func (a *API) handleFileUploadStatus(w http.ResponseWriter, r *http.Request) {
	name, user, ok := a.authorizeFileSession(w, r)
	if !ok {
		return
	}
	s, err := a.FileStage.Status(user, name, r.PathValue("id"))
	if err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sessionView(s))
}

// handleFileUploadPart requires the current offset; interrupted or digest-mismatched parts leave the session unchanged.
func (a *API) handleFileUploadPart(w http.ResponseWriter, r *http.Request) {
	name, user, ok := a.authorizeFileSession(w, r)
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"offset must be the byte position the part starts at"))
		return
	}
	if r.ContentLength < 0 {
		writeError(w, r, newError(http.StatusLengthRequired, "length_required",
			"a part needs a Content-Length"))
		return
	}
	want, ok := contentDigest(w, r)
	if !ok {
		return
	}
	s, err := a.FileStage.Append(user, name, r.PathValue("id"), offset, r.Body, r.ContentLength, want)
	if err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sessionView(s))
}

func (a *API) handleDropFileUpload(w http.ResponseWriter, r *http.Request) {
	name, user, ok := a.authorizeFileSession(w, r)
	if !ok {
		return
	}
	if err := a.FileStage.Drop(user, name, r.PathValue("id")); err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type startFileOpRequest struct {
	Overwrite bool `json:"overwrite"`
}

func hasRunningUploadOp(ops []fileedit.OpState, path string) bool {
	for _, op := range ops {
		if op.Op == fileedit.OpUpload && op.State == fileedit.OpRunning && op.Path == path {
			return true
		}
	}
	return false
}

// uploadOpID ties an operation to its upload session, so a repeated commit finds the operation the first one started.
func uploadOpID(session, attempt string) string {
	sum := sha256.Sum256([]byte(session + ":" + attempt))
	return hex.EncodeToString(sum[:6]) + attempt
}

// startedUpload returns the index of the session's operation that is running or has landed the file, or -1.
func startedUpload(ops []fileedit.OpState, session string) int {
	return slices.IndexFunc(ops, func(op fileedit.OpState) bool {
		return op.State != fileedit.OpFailed && len(op.ID) == 16 && op.ID == uploadOpID(session, op.ID[12:])
	})
}

// Claim the session before checking running Jobs or rotating its fetch token.
func (a *API) handleCommitFileUpload(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	user, ok := a.requireFileStage(w, r)
	if !ok {
		return
	}
	var body startFileOpRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	id := r.PathValue("id")
	s, err := a.FileStage.Status(user, name, id)
	// Seal rechecks under the staging lock in case another part arrives after this check.
	if err == nil && s.Received != s.Size {
		err = fmt.Errorf("%w: %d of %d bytes are here", fileedit.ErrUploadIncomplete, s.Received, s.Size)
	}
	if err != nil && !errors.Is(err, fileedit.ErrNotStaged) {
		writeFileSessionError(w, r, err)
		return
	}
	if _, busy := a.fileCommits.LoadOrStore(id, struct{}{}); busy {
		writeFileSessionError(w, r, fileedit.ErrUploadBusy)
		return
	}
	defer a.fileCommits.Delete(id)
	ops, opsErr := a.fileJobOps(r.Context(), name)
	if opsErr != nil {
		writeFileEditError(w, r, opsErr)
		return
	}
	if i := startedUpload(ops, id); i >= 0 {
		writeJSON(w, http.StatusAccepted, map[string]any{"op": opView(ops[i])})
		return
	}
	if err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()
	ops, err = a.fileJobOps(r.Context(), name)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	if hasRunningUploadOp(ops, s.Path) {
		writeFileSessionError(w, r, fileedit.ErrUploadBusy)
		return
	}
	staged, err := a.FileStage.Seal(user, name, id)
	if err != nil {
		writeFileSessionError(w, r, err)
		return
	}
	op, err := a.Files.StartUpload(r.Context(), name, s.Path, fileedit.UploadSource{
		OpID:   uploadOpID(id, randid.Hex(2)),
		URL:    a.InternalBaseURL + "/api/v1/internal/file-uploads/" + id,
		Token:  staged.Token,
		Size:   staged.Size,
		SHA256: staged.SHA256,
	}, body.Overwrite)
	a.auditFileChange(r, err, "file.upload", name, s.Path, map[string]any{
		"state": "started", "size_bytes": staged.Size, "sha256": staged.SHA256, "overwrite": body.Overwrite,
	})
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"op": opView(op)})
}

// handleUnzipFile leaves existing files unchanged without overwrite; the Job validates archive entries.
func (a *API) handleUnzipFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	if !extractableArchive(path) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_path", "only .zip, .tar, .tar.gz and .tgz files can be extracted"))
		return
	}
	var body startFileOpRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()
	op, err := a.Files.StartUnzip(r.Context(), name, path, body.Overwrite)
	a.auditFileChange(r, err, "file.unzip", name, path, map[string]any{"state": "started", "overwrite": body.Overwrite})
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"op": opView(op)})
}

// fileJobOps keeps an operation that found no room, because its Job is gone at the next reading.
func (a *API) fileJobOps(ctx context.Context, server string) ([]fileedit.OpState, error) {
	ops, err := a.Files.Ops(ctx, server)
	for _, op := range ops {
		if op.Reason != corev1.PodReasonUnschedulable && op.Reason != string(corev1.NodeDiskPressure) {
			continue
		}
		if op.Finished.IsZero() {
			op.Finished = a.now()
		}
		a.fileDownloads.add(server, fileDownload{OpState: op})
	}
	return ops, err
}

// SettleFileOps reads unfinished operations while nobody watches them, which ends those whose pod finds no room.
func (a *API) SettleFileOps(ctx context.Context) error {
	servers, err := a.FileOpJobs.FileOpActivity(ctx)
	for server, activity := range servers {
		if !activity.Unfinished {
			continue
		}
		_, opsErr := a.fileJobOps(ctx, server)
		err = errors.Join(err, opsErr)
	}
	return err
}

// FileChanges returns when each server's files last changed in a way that can free or take much space, a time ahead while such a change may still go on.
func (a *API) FileChanges(ctx context.Context) (map[string]time.Time, error) {
	servers, err := a.FileOpJobs.FileOpActivity(ctx)
	if err != nil {
		return nil, err
	}
	changes := map[string]time.Time{}
	for server, activity := range servers {
		changes[server] = activity.Ended
	}
	a.fileChanges.Range(func(server, at any) bool {
		if at.(time.Time).After(changes[server.(string)]) {
			changes[server.(string)] = at.(time.Time)
		}
		return true
	})
	return changes, nil
}

// handleListFileOps has no stopped-server gate so completed operations remain visible after startup.
func (a *API) handleListFileOps(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeServerFiles(w, r)
	if !ok {
		return
	}
	if a.Files == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable",
			"the file editor is not configured"))
		return
	}
	// Listing downloads before Jobs keeps an operation visible while its landing Job takes it over.
	downloads := a.fileDownloads.list(name, a.now())
	jobs, err := a.fileJobOps(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ops": fileOpViews(jobs, downloads)})
}

// handleCancelFileOp ends a download that is still arriving or an operation whose Job has not started.
func (a *API) handleCancelFileOp(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeServerFiles(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if a.fileDownloads.cancel(name, id) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if a.FileOpJobs == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable",
			"the file editor is not configured"))
		return
	}
	op, err := a.FileOpJobs.CancelFileOp(r.Context(), name, id)
	if errors.Is(err, ErrNotFound) {
		writeFileSessionError(w, r, fileedit.ErrNotStaged)
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	op.State, op.Finished = fileedit.OpFailed, a.now()
	op.Result = &fileedit.Result{Code: "file_op_cancelled", Error: "the operation was cancelled before it started"}
	a.fileDownloads.add(name, fileDownload{OpState: op})
	w.WriteHeader(http.StatusNoContent)
}

type fileOpView struct {
	ID    string `json:"id"`
	Op    string `json:"op"`
	Path  string `json:"path"`
	State string `json:"state"`
	// Receiving marks a running download from a URL that has no landing Job yet and so blocks no other file operation.
	Receiving  bool         `json:"receiving,omitempty"`
	StartedAt  time.Time    `json:"started_at"`
	FinishedAt *time.Time   `json:"finished_at,omitempty"`
	Done       int64        `json:"done"`
	Total      int64        `json:"total"`
	Files      int          `json:"files,omitempty"`
	Bytes      int64        `json:"bytes,omitempty"`
	Skipped    int          `json:"skipped,omitempty"`
	Withheld   int          `json:"withheld,omitempty"`
	Error      *fileOpError `json:"error,omitempty"`
}

type fileOpError struct {
	Code          string   `json:"code"`
	Message       string   `json:"message"`
	Entry         string   `json:"entry,omitempty"`
	RecoveryPaths []string `json:"recovery_paths,omitempty"`
	Conflicts     []string `json:"conflicts,omitempty"`
	ConflictCount int      `json:"conflict_count,omitempty"`
	Need          int64    `json:"need,omitempty"`
	Avail         int64    `json:"avail,omitempty"`
}

func opView(op fileedit.OpState) fileOpView {
	v := fileOpView{
		ID: op.ID, Op: op.Op, Path: op.Path, State: op.State, StartedAt: op.Started,
		Done: op.Done, Total: op.Total,
	}
	if !op.Finished.IsZero() {
		v.FinishedAt = &op.Finished
	}
	if op.Result != nil && op.Result.Code == "" {
		v.Files, v.Bytes = op.Result.Files, op.Result.Bytes
		v.Skipped, v.Withheld = op.Result.Skipped, op.Result.Withheld
	}
	if op.State == fileedit.OpFailed {
		v.Error = opError(op)
	}
	return v
}

// opError exposes only the Job's reason when no result was printed; raw logs may contain private world data.
func opError(op fileedit.OpState) *fileOpError {
	res := op.Result
	if res == nil {
		msg := "the file operation stopped before it could report how it went (%s); run it again"
		switch op.Reason {
		case corev1.PodReasonUnschedulable:
			return &fileOpError{Code: errFilesNoRoom.code, Message: errFilesNoRoom.msg}
		case string(corev1.NodeDiskPressure):
			return &fileOpError{Code: errNodeDiskFull.code, Message: errNodeDiskFull.msg}
		case "DeadlineExceeded":
			msg = "the file operation ran out of time (%s); run it again"
		case fileedit.ReasonOOMKilled:
			msg = "the file operation ran out of memory (%s); an archive of this many files has to be split into smaller ones"
		}
		return &fileOpError{Code: "job_failed", Message: fmt.Sprintf(msg, op.Reason)}
	}
	code := res.Code
	switch res.Code {
	case fileedit.CodeExists:
		code = "file_exists"
	case fileedit.CodeNoSpace:
		code = "volume_full"
	case fileedit.CodeConflict:
		code = "file_changed"
	}
	return &fileOpError{
		Code: code, Message: res.Error, Entry: res.Entry,
		RecoveryPaths: res.RecoveryPaths,
		Conflicts:     res.Conflicts, ConflictCount: res.ConflictCount, Need: res.Need, Avail: res.Avail,
	}
}

func (a *API) requireFileStage(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := principalFromContext(r.Context())
	if p == nil || p.UserID == "" {
		writeError(w, r, errForbidden)
		return "", false
	}
	if a.FileStage == nil || a.InternalBaseURL == "" {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable",
			"uploads are not configured"))
		return "", false
	}
	return p.UserID, true
}

// authorizeServerFiles omits the stopped-server and world-volume checks.
func (a *API) authorizeServerFiles(w http.ResponseWriter, r *http.Request) (string, bool) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return "", false
	}
	p := principalFromContext(r.Context())
	if !loginFileAccessAllowed(r, rec.Name, p) {
		writeError(w, r, errLoginOwner)
		return "", false
	}
	*r = *r.WithContext(withAuthorizedServer(r.Context(), rec))
	return rec.Name, true
}

func loginFileAccessAllowed(r *http.Request, name string, p *Principal) bool {
	if name != naming.SystemLoginServer || p.IsOwner() {
		return true
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if strings.HasSuffix(r.URL.Path, "/files/download") {
		return true
	}
	return liveExperienceFile(r, name)
}

// authorizeFileSession requires server access and the same account that began the session.
func (a *API) authorizeFileSession(w http.ResponseWriter, r *http.Request) (name, user string, ok bool) {
	name, ok = a.authorizeServerFiles(w, r)
	if !ok {
		return "", "", false
	}
	user, ok = a.requireFileStage(w, r)
	return name, user, ok
}

func writeFileSessionError(w http.ResponseWriter, r *http.Request, err error) {
	writeError(w, r, fileSessionError(err))
}

func fileSessionError(err error) error {
	var offset *fileedit.OffsetError
	switch {
	case errors.Is(err, fileedit.ErrNotStaged):
		return newError(http.StatusNotFound, "upload_not_found",
			"no such upload; it was cancelled, landed, or left idle too long, so start it again")
	case errors.Is(err, fileedit.ErrStageFull):
		return newError(http.StatusInsufficientStorage, "upload_staging_full",
			"felis has no room to take this upload right now; try again later or ask an admin")
	case errors.Is(err, fileedit.ErrTooManySessions):
		return newError(http.StatusTooManyRequests, "too_many_uploads",
			"you have %d uploads in progress; finish or cancel one first", fileedit.MaxSessionsPerUser)
	case errors.Is(err, fileedit.ErrUserStageQuota):
		return newError(http.StatusTooManyRequests, "upload_quota_exceeded",
			"your account's upload staging budget is full; finish or cancel an existing upload first")
	case errors.Is(err, fileedit.ErrUploadTooLarge):
		return newError(http.StatusRequestEntityTooLarge, "upload_too_large",
			"the upload exceeds the maximum allowed size for a single file")
	case errors.Is(err, fileedit.ErrUploadBusy):
		return newError(http.StatusConflict, "upload_busy",
			"another request is still writing this upload; read where it stands and continue from there")
	case errors.As(err, &offset):
		return newError(http.StatusConflict, "upload_offset_mismatch",
			"the upload holds %d bytes; send the part that starts there", offset.Received)
	case errors.Is(err, fileedit.ErrPartTooLarge):
		return newError(http.StatusRequestEntityTooLarge, "part_too_large",
			"the part is larger than part_max_bytes, or runs past the size the upload began with")
	case errors.Is(err, fileedit.ErrDigestMismatch):
		return errDigestMismatch()
	case errors.Is(err, fileedit.ErrShortUpload):
		return newError(http.StatusBadRequest, "upload_incomplete",
			"the part ended before its Content-Length; read where the upload stands and send it again")
	case errors.Is(err, fileedit.ErrUploadIncomplete):
		return newError(http.StatusConflict, "upload_incomplete",
			"the upload has not finished arriving; read where it stands and send the rest")
	}
	return err
}
