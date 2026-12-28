package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
)

// FileEditor edits world-volume files; StartUpload and StartUnzip return before their Jobs finish.
type FileEditor interface {
	List(ctx context.Context, server, path string) (fileedit.Listing, error)
	Search(ctx context.Context, server, path, query string) (fileedit.Listing, error)
	Extensions(ctx context.Context, server string) (fileedit.ExtensionList, error)
	ReadPaperGlobal(ctx context.Context, server string) (fileedit.PaperGlobalConfig, error)
	PatchPaperGlobal(ctx context.Context, server string, values map[string]any, expect string) (fileedit.PaperGlobalConfig, error)
	LogTail(ctx context.Context, server, cursor string) (fileedit.LogTailPage, error)
	// Read returns the file hash before redaction.
	Read(ctx context.Context, server, path string) (content []byte, sha256 string, err error)
	// Write rejects a changed expect hash or an existing path with createOnly; it returns lowercase SHA-256 hex.
	Write(ctx context.Context, server, path string, content []byte, expect string, createOnly bool) (sha256 string, err error)
	Mkdir(ctx context.Context, server, path string) error
	Delete(ctx context.Context, server, path string) error
	Rename(ctx context.Context, server, path, to string) error
	// Upload writes exactly src or fails; overwrite=false rejects an existing path.
	Upload(ctx context.Context, server, path string, src fileedit.UploadSource, overwrite bool) error
	StartUpload(ctx context.Context, server, path string, src fileedit.UploadSource, overwrite bool) (fileedit.OpState, error)
	StartUnzip(ctx context.Context, server, path string, overwrite bool) (fileedit.OpState, error)
	StartTransfer(ctx context.Context, server, op string, paths []string, to string, overwrite bool) (fileedit.OpState, error)
	StartZip(ctx context.Context, server string, paths []string, to string, overwrite bool) (fileedit.OpState, error)
	Ops(ctx context.Context, server string) ([]fileedit.OpState, error)
}

func (a *API) handleInternalFileBrowser(w http.ResponseWriter, r *http.Request) {
	if a.FileBrowser == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable", "file browser is not configured"))
		return
	}
	a.FileBrowser.ServeHTTP(w, r)
}

const (
	fileContentSlots   = 6 // about 30 MiB each while content of the largest size is decoded
	fileContentPerUser = 2
	fileContentWait    = 10 * time.Second
)

var (
	fileContentSem    = make(chan struct{}, fileContentSlots)
	fileContentByUser sync.Map // account → chan struct{}
)

// writeFileRequest distinguishes omitted content from an explicit empty file; content is base64-encoded bytes.
type writeFileRequest struct {
	Content       *[]byte `json:"content"`
	ContentSHA256 string  `json:"content_sha256"`
	ExpectSHA256  string  `json:"expect_sha256,omitempty"`
	CreateOnly    bool    `json:"create_only,omitempty"`
}

// handleListFiles delegates path containment to os.Root inside the Job at file-open time.
func (a *API) handleListFiles(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := queryPath(w, r)
	if !ok {
		return
	}

	ls, err := a.Files.List(r.Context(), name, path)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	if ls.Entries == nil {
		ls.Entries = []fileedit.Entry{} // encode empty directories as []
	}
	// Unavailable free space is null; zero means the volume is full.
	var free any = ls.Free
	if ls.Free < 0 {
		free = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": path, "entries": ls.Entries, "truncated": ls.Truncated, "free_bytes": free,
	})
}

// handleReadFile rejects oversized files rather than returning a partial read that a later save could truncate.
func (a *API) handleReadFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}

	content, sum, err := a.Files.Read(r.Context(), name, path)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	if content == nil {
		content = []byte{} // encode empty files as an empty base64 string
	}
	// content_sha256 covers transmitted bytes; sha256 covers the file before redaction.
	got := sha256.Sum256(content)
	writeJSON(w, http.StatusOK, map[string]any{
		"path": path, "content": content, "sha256": sum, "content_sha256": hex.EncodeToString(got[:]),
	})
}

func (a *API) handleWriteFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}

	var body writeFileRequest
	if err := decodeFileContent(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	// DisallowUnknownFields rejects unknown fields, but does not require content to be present.
	if body.Content == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"the content field is required"))
		return
	}
	if len(*body.Content) > fileedit.MaxWriteBytes {
		writeError(w, r, newError(http.StatusRequestEntityTooLarge, "too_large",
			"file content is %d bytes; the editor writes at most %d",
			len(*body.Content), fileedit.MaxWriteBytes))
		return
	}
	// The hash is passed in Job arguments, so accept only canonical lowercase SHA-256 hex.
	if body.ExpectSHA256 != "" && !sha256Hex.MatchString(body.ExpectSHA256) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"expect_sha256 must be the 64-digit lowercase hex sha256 a read returned"))
		return
	}
	if body.CreateOnly && body.ExpectSHA256 != "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"create_only and expect_sha256 cannot be combined"))
		return
	}
	switch sum := sha256.Sum256(*body.Content); {
	case body.ContentSHA256 == "":
		writeError(w, r, newError(http.StatusBadRequest, "digest_required",
			"send the SHA-256 of the content as content_sha256"))
		return
	case !sha256Hex.MatchString(body.ContentSHA256):
		writeError(w, r, newError(http.StatusBadRequest, "bad_digest",
			"content_sha256 must be the 64-digit lowercase hex SHA-256 of the content"))
		return
	case hex.EncodeToString(sum[:]) != body.ContentSHA256:
		writeError(w, r, newError(http.StatusBadRequest, "digest_mismatch",
			"the content that arrived does not hash to content_sha256, so it was changed on the way; send it again"))
		return
	}

	// Writes hold the world-volume lock; overlapping reads rely on the expected hash to prevent stale saves.
	kind := maintenance.KindFileWrite
	if liveExperienceFile(r, name) {
		kind = maintenance.KindConfigWrite
	}
	release, ok := a.acquireFileWorld(w, r, name, kind, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()

	sum, err := a.Files.Write(r.Context(), name, path, *body.Content, body.ExpectSHA256, body.CreateOnly)
	a.auditFileChange(r, err, "file.write", name, path, nil)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "status": "written", "sha256": sum})
}

// requirePath writes a 400 response when returning false.
func requirePath(w http.ResponseWriter, r *http.Request) (string, bool) {
	path, ok := queryPath(w, r)
	if !ok {
		return "", false
	}
	if path == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"the ?path= query parameter is required"))
		return "", false
	}
	return path, true
}

// queryPath accepts an empty path and writes a 400 response when returning false.
func queryPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	path := r.URL.Query().Get("path")
	if err := checkPathText(path); err != nil {
		writeError(w, r, err)
		return "", false
	}
	return path, true
}

func checkPathText(path string) error {
	if !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return newError(http.StatusBadRequest, "bad_path", "the path contains text that is not valid UTF-8 or holds a NUL character")
	}
	return nil
}

func userContentSlots(user string) chan struct{} {
	slots, _ := fileContentByUser.LoadOrStore(user, make(chan struct{}, fileContentPerUser))
	return slots.(chan struct{})
}

// decodeFileContent takes the account's own slot first, so one account's slow bodies cannot hold every shared slot.
func decodeFileContent(w http.ResponseWriter, r *http.Request, body *writeFileRequest) error {
	freeUser, ok := acquireSlot(r.Context(), userContentSlots(streamKey(principalFromContext(r.Context()))), fileContentWait)
	if !ok {
		return fileEditError(fileedit.ErrTooManyJobs)
	}
	defer freeUser()
	freeSlot, ok := acquireSlot(r.Context(), fileContentSem, fileContentWait)
	if !ok {
		return fileEditError(fileedit.ErrTooManyJobs)
	}
	defer freeSlot()
	return decodeJSONLimit(w, r, body, (fileedit.MaxWriteBytes+2)/3*4+4096)
}

func (a *API) handleMkdir(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()

	err := a.Files.Mkdir(r.Context(), name, path)
	a.auditFileChange(r, err, "file.mkdir", name, path, nil)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "status": "created"})
}

// handleDeleteFile removes symlinks without following them and refuses the world root.
func (a *API) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()

	err := a.Files.Delete(r.Context(), name, path)
	a.auditFileChange(r, err, "file.delete", name, path, nil)
	a.noteFileChange(name, err)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "status": "deleted"})
}

type renameFileRequest struct {
	To string `json:"to"`
}

// handleRenameFile protects secret-bearing paths because renaming them could bypass read redaction.
func (a *API) handleRenameFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	var body renameFileRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.To == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "the to field is required"))
		return
	}
	if err := checkPathText(body.To); err != nil {
		writeError(w, r, err)
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()

	err := a.Files.Rename(r.Context(), name, path, body.To)
	a.auditFileChange(r, err, "file.rename", name, path, map[string]any{"to": body.To})
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "to": body.To, "status": "renamed"})
}

// handleUploadFile stages and verifies the declared length and digest before locking the world volume.
func (a *API) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	path, ok := requirePath(w, r)
	if !ok {
		return
	}
	if !namesFit(path) {
		writeError(w, r, errNameTooLong())
		return
	}
	user, ok := a.requireFileStage(w, r)
	if !ok {
		return
	}
	if r.ContentLength < 0 {
		writeError(w, r, newError(http.StatusLengthRequired, "length_required",
			"an upload needs a Content-Length"))
		return
	}
	if r.ContentLength > fileedit.MaxUploadBytes {
		writeError(w, r, newError(http.StatusRequestEntityTooLarge, "too_large",
			"the file is %d bytes; one request carries at most %d, so send it as an upload session (POST files/uploads)",
			r.ContentLength, fileedit.MaxUploadBytes))
		return
	}
	want, ok := contentDigest(w, r)
	if !ok {
		return
	}
	overwrite := r.URL.Query().Get("overwrite") == "true"

	staged, drop, err := a.FileStage.Put(user, r.Body, r.ContentLength, want)
	switch {
	case errors.Is(err, fileedit.ErrDigestMismatch):
		writeError(w, r, errDigestMismatch())
		return
	case errors.Is(err, fileedit.ErrUserStageQuota):
		writeFileSessionError(w, r, err)
		return
	case errors.Is(err, fileedit.ErrStageFull):
		writeError(w, r, newError(http.StatusInsufficientStorage, "upload_staging_full",
			"felis has no room to take this upload right now; try again later or ask an admin"))
		return
	case errors.Is(err, fileedit.ErrShortUpload):
		writeError(w, r, newError(http.StatusBadRequest, "upload_incomplete",
			"the upload ended before all %d bytes arrived", r.ContentLength))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	defer drop()

	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, "wait for the server to stop or finish starting before editing its files")
	if !ok {
		return
	}
	defer release()

	err = a.Files.Upload(r.Context(), name, path, fileedit.UploadSource{
		URL:    a.InternalBaseURL + "/api/v1/internal/file-uploads/" + staged.ID,
		Token:  staged.Token,
		Size:   staged.Size,
		SHA256: staged.SHA256,
	}, overwrite)
	a.auditFileChange(r, err, "file.upload", name, path, map[string]any{
		"size_bytes": staged.Size, "sha256": staged.SHA256, "overwrite": overwrite,
	})
	a.noteFileChange(name, err)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": path, "status": "uploaded", "sha256": staged.SHA256, "size": staged.Size,
	})
}

// handleInternalFileUpload uses a single-use upload token; unknown IDs and invalid or spent tokens all return 404.
func (a *API) handleInternalFileUpload(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if a.FileStage == nil || !ok {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "no such upload"))
		return
	}
	f, size, err := a.FileStage.Open(r.PathValue("id"), token)
	if errors.Is(err, fileedit.ErrNotStaged) {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "no such upload"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// handleInternalFileUploadLanded deletes staged bytes only after success, allowing failed Jobs to retry without reuploading.
func (a *API) handleInternalFileUploadLanded(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if a.FileStage == nil || !ok || a.FileStage.Landed(r.PathValue("id"), token) != nil {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "no such upload"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// contentDigest requires a SHA-256 Content-Digest and writes the error response when returning false.
func contentDigest(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	sum, err := parseContentDigest(r.Header.Values("Content-Digest"))
	switch {
	case errors.Is(err, errNoContentDigest):
		writeError(w, r, newError(http.StatusBadRequest, "digest_required",
			"send the SHA-256 of the body as Content-Digest: sha-256=:<base64>:"))
		return nil, false
	case err != nil:
		writeError(w, r, newError(http.StatusBadRequest, "bad_digest",
			"Content-Digest must carry sha-256=:<base64 of the 32-byte SHA-256>:"))
		return nil, false
	}
	return sum, true
}

var (
	errNoContentDigest  = errors.New("no sha-256 Content-Digest")
	errBadContentDigest = errors.New("a malformed sha-256 Content-Digest")
)

// parseContentDigest reads RFC 9530 sha-256=:<base64>:, ignoring other algorithms.
func parseContentDigest(values []string) ([]byte, error) {
	var found []byte
	for _, v := range values {
		for _, member := range strings.Split(v, ",") {
			key, value, _ := strings.Cut(member, "=")
			if !strings.EqualFold(strings.TrimSpace(key), "sha-256") {
				continue
			}
			value, _, _ = strings.Cut(value, ";")
			value = strings.TrimSpace(value)
			inner, pre := strings.CutPrefix(value, ":")
			inner, post := strings.CutSuffix(inner, ":")
			sum, err := base64.StdEncoding.DecodeString(inner)
			if !pre || !post || err != nil || len(sum) != sha256.Size {
				return nil, errBadContentDigest
			}
			found = sum
		}
	}
	if found == nil {
		return nil, errNoContentDigest
	}
	return found, nil
}

func errDigestMismatch() error {
	return newError(http.StatusBadRequest, "digest_mismatch",
		"the bytes that arrived do not match their Content-Digest, so they were changed on the way; send them again")
}

// auditFile uses <server>:<path> as the target and extra as the optional payload.
func (a *API) auditFile(r *http.Request, action, server, path string, extra map[string]any) {
	a.auditDetail(r, action, server+":"+path, extra)
}

// auditFileChange records a change that was made or whose outcome is unknown; a refused one changed nothing.
func (a *API) auditFileChange(r *http.Request, err error, action, server, path string, extra map[string]any) {
	switch {
	case err == nil:
		a.auditFile(r, action, server, path, extra)
	case fileOutcomeUnknown(err):
		detail := map[string]any{}
		maps.Copy(detail, extra)
		detail["state"] = "unknown"
		a.auditFile(r, action, server, path, detail)
	}
}

// fileOutcomeUnknown tells errors that leave open whether the Job changed files from refusals that name their reason.
func fileOutcomeUnknown(err error) bool {
	switch {
	case errors.Is(err, placement.ErrNodeLost), errors.Is(err, placement.ErrNotAdmitted):
		return false
	case errors.Is(err, fileedit.ErrInterrupted), errors.Is(err, fileedit.ErrReadDamaged), errors.Is(err, context.DeadlineExceeded):
		return true
	}
	var refused *apiError
	return !errors.As(fileEditError(err), &refused)
}

// fileJobLimit is how long a deletion or small upload counts as going on after its caller stopped waiting.
const fileJobLimit = 2 * time.Minute

// noteFileChange tells the disk scan when a deletion or small upload ended, or will have ended when its outcome is unknown.
func (a *API) noteFileChange(server string, err error) {
	switch {
	case err == nil:
		a.fileChanges.Store(server, a.now())
	case fileOutcomeUnknown(err):
		a.fileChanges.Store(server, a.now().Add(fileJobLimit))
	}
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// File ops need a running or fully stopped server not held by maintenance.
func (a *API) authorizeFileOp(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := a.authorizeServerFiles(w, r)
	if !ok {
		return "", false
	}

	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return "", false
	}
	if info.hibernated() {
		writeError(w, r, newError(http.StatusConflict, "hibernated",
			"wake or stop the server before working with its files"))
		return "", false
	}
	if !serverIsRunning(*info) && !fullyStopped(*info) && !liveExperienceFile(r, name) {
		writeError(w, r, newError(http.StatusConflict, "server_transitioning",
			"wait for the server to finish starting or stopping before working with its files"))
		return "", false
	}
	if !a.openWorldFiles(w, r, name) {
		return "", false
	}
	return name, true
}

// fullyStopped excludes a stopped server that is still starting or shutting down.
func fullyStopped(info ServerInfo) bool {
	return !info.Ready && info.DesiredState == string(v1alpha1.DesiredStopped) &&
		info.Phase != string(v1alpha1.PhaseStarting) && info.Phase != string(v1alpha1.PhaseStopping)
}

// openWorldFiles creates the PVC before first start or after archival; the StatefulSet adopts it on start.
func (a *API) openWorldFiles(w http.ResponseWriter, r *http.Request, name string) bool {
	if err := a.Cluster.CheckFileAccess(r.Context(), name); err != nil {
		writeLookupError(w, r, maintenanceError(err, ""))
		return false
	}
	if a.Files == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable",
			"the file editor is not configured"))
		return false
	}
	exists, err := a.Cluster.WorldVolumeExists(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if exists {
		return true
	}
	if err := a.Cluster.EnsureWorldVolume(r.Context(), name); err != nil {
		writeLookupError(w, r, err)
		return false
	}
	return true
}

// Startup-only system-plugin settings stay editable during transitions.
func liveExperienceFile(r *http.Request, name string) bool {
	return naming.IsSystemServer(name) && strings.HasSuffix(r.URL.Path, "/file") &&
		(r.Method == http.MethodGet || r.Method == http.MethodPut) &&
		r.URL.Query().Get("path") == naming.ExperienceConfigFile
}

var errFilesNoRoom = newError(http.StatusServiceUnavailable, "files_no_room",
	"the server's node has no room to run the file operation now; retry once a backup or another file operation has finished")

var errNodeDiskFull = newError(http.StatusServiceUnavailable, "node_disk_full",
	"the disk of the server's node is full, or was until a few minutes ago, so the node starts no file operation; free space on that disk and retry about five minutes later").retryAfter(time.Minute)

func writeFileEditError(w http.ResponseWriter, r *http.Request, err error) {
	writeError(w, r, fileEditError(err))
}

// fileEditError returns unrecognized executor errors unchanged, because writeError hides their text.
func fileEditError(err error) error {
	switch {
	case errors.Is(err, fileedit.ErrNotFound), errors.Is(err, ErrNotFound):
		return newError(http.StatusNotFound, "not_found", "%s", err.Error())
	case errors.Is(err, ErrMaintenanceInProgress):
		return maintenanceError(err, "")
	case errors.Is(err, fileedit.ErrBadPath):
		return newError(http.StatusBadRequest, "bad_path", "%s", err.Error())
	case errors.Is(err, fileedit.ErrProtected):
		return newError(http.StatusBadRequest, "path_protected", "%s", err.Error())
	case errors.Is(err, fileedit.ErrTooLarge):
		return newError(http.StatusRequestEntityTooLarge, "too_large", "%s", err.Error())
	case errors.Is(err, fileedit.ErrConflict):
		return newError(http.StatusConflict, "file_changed", "%s", err.Error())
	case errors.Is(err, fileedit.ErrStageFull):
		return newError(http.StatusInsufficientStorage, "upload_staging_full", "there is no room to stage the file content")
	case errors.Is(err, fileedit.ErrNoSpace):
		return newError(http.StatusInsufficientStorage, "volume_full", "%s", err.Error())
	case errors.Is(err, fileedit.ErrExists):
		return newError(http.StatusConflict, "file_exists", "%s", err.Error())
	case errors.Is(err, fileedit.ErrDigestMismatch):
		return newError(http.StatusBadRequest, "digest_mismatch", "%s", err.Error())
	case errors.Is(err, fileedit.ErrReadDamaged):
		return newError(http.StatusBadGateway, "read_damaged",
			"the file's bytes changed on their way from the file Job; read it again")
	case errors.Is(err, fileedit.ErrTooManyJobs):
		return newError(http.StatusTooManyRequests, "too_many_file_ops",
			"too many file operations are running; wait for an existing operation to finish")
	case errors.Is(err, placement.ErrDiskFull):
		return errNodeDiskFull
	case errors.Is(err, fileedit.ErrNoRoom):
		return errFilesNoRoom
	case errors.Is(err, fileedit.ErrInterrupted):
		log.Printf("api: %v", err)
		return newError(http.StatusServiceUnavailable, "files_interrupted",
			"the file operation ended before it finished; reload the folder and retry")
	case errors.Is(err, context.DeadlineExceeded):
		return newError(http.StatusGatewayTimeout, "files_timeout",
			"the file operation did not finish in time; it may still be running; check the result before retrying")
	}
	return err
}
