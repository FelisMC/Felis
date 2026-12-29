package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	pathpkg "path"
	"strconv"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/worldexport"
)

// Export tickets live in memory; an API restart invalidates them and the associated Jobs fail.

// Exporter is optional; nil yields 503, and Stop deletes abandoned Jobs.
type Exporter interface {
	Start(ctx context.Context, r worldexport.Request) (job string, err error)
	Stop(ctx context.Context, job string) error
}

const (
	exportMaxActive  = 4 // admitted active exports, install-wide
	exportMaxPerUser = 1
	exportPerHour    = 12 // starts per user per hour
	exportCopyBuffer = 32 << 10

	// File downloads have separate limits so small config downloads do not block world exports.
	fileExportMaxActive  = 8
	fileExportMaxPerUser = 4
	fileExportPerHour    = 120
)

type exportClass struct {
	maxActive, perUser, perHour    int
	busyUser, busyActive, busyHour string
}

var (
	worldExports = exportClass{
		maxActive: exportMaxActive, perUser: exportMaxPerUser, perHour: exportPerHour,
		busyUser:   "you already have %d export in progress; download it or let it expire first",
		busyActive: "%d exports are already in progress; retry in a few minutes",
		busyHour:   "you have started %d exports in the last hour; retry later",
	}
	fileExports = exportClass{
		maxActive: fileExportMaxActive, perUser: fileExportMaxPerUser, perHour: fileExportPerHour,
		busyUser:   "you already have %d file downloads in progress; let one finish first",
		busyActive: "%d file downloads are already in progress; retry in a minute",
		busyHour:   "you have started %d file downloads in the last hour; retry later",
	}
)

func (e *exportEntry) class() exportClass {
	if e.files {
		return fileExports
	}
	return worldExports
}

type exportStarts struct {
	userID string
	files  bool
}

var (
	exportClaimTTL   = 90 * time.Second
	exportPendingTTL = 10 * time.Minute
	exportStall      = 2 * time.Minute
	// exportKeepSpent retains finished tickets as 410 before they become unknown.
	exportKeepSpent = 10 * time.Minute
	// The browser must take a download at exportMinRate on average, counting only the time writes wait on it.
	exportGrace   = time.Minute
	exportMinRate = float64(64 << 10) // bytes per second
)

const (
	exportPending   = "pending" // Job has not connected
	exportReady     = "ready"   // upload awaits the browser
	exportStreaming = "streaming"
	exportFailed    = "failed" // Job failed before connecting
	exportSpent     = "spent"  // downloaded or abandoned
)

type exportTicketView struct {
	Ticket   string `json:"ticket"`
	State    string `json:"state"`
	Filename string `json:"filename"`
}

type exportStatusView struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

func errExportExpired() error {
	return newError(http.StatusGone, "export_expired", "this export has expired or was already downloaded; start a new one")
}

func errNoExport() error {
	return newError(http.StatusNotFound, "not_found", "no such export")
}

type exportEntry struct {
	ticket      string
	id          string
	tokenHash   [32]byte
	userID      string
	server      string
	archive     *BackupRecord // set when access follows the archive, whose server may be gone
	mode        string
	files       bool
	filename    string
	contentType string
	job         string
	state       string
	message     string
	at          time.Time // time of entry into the current state
	upload      *exportUpload
}

type exportUpload struct {
	body io.Reader
	size int64 // declared length; -1 when absent
	// digest is available only after the body ends.
	digest  func() []string
	claimed chan struct{}
	done    chan error // buffered download outcome
}

func (e *exportEntry) active() bool {
	return e.state == exportPending || e.state == exportReady || e.state == exportStreaming
}

type exportRegistry struct {
	mu       sync.Mutex
	byTicket map[string]*exportEntry
	byID     map[string]*exportEntry
	starts   map[exportStarts][]time.Time // oldest first
	// stop deletes expired pending Jobs outside the lock.
	stop func(job string)
}

func (a *API) exportTickets() *exportRegistry {
	a.exportsOnce.Do(func() {
		a.exports = &exportRegistry{
			byTicket: map[string]*exportEntry{},
			byID:     map[string]*exportEntry{},
			starts:   map[exportStarts][]time.Time{},
			stop:     a.stopExportJob,
		}
	})
	return a.exports
}

// ExpireExports sweeps even when no client is polling.
func (a *API) ExpireExports() {
	g := a.exportTickets()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(a.now())
}

// stopExportJob leaves failed deletions to the Job's deadline.
func (a *API) stopExportJob(job string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.Exporter.Stop(ctx, job); err != nil {
		log.Printf("api: stop export job %s: %v", job, err)
	}
}

// sweepLocked deletes stalled pending Jobs so their world-volume holds cannot block startup until the Job deadline.
func (g *exportRegistry) sweepLocked(now time.Time) {
	for t, e := range g.byTicket {
		switch {
		case e.state == exportPending && now.Sub(e.at) >= exportPendingTTL:
			e.state, e.at = exportSpent, now
			go g.stop(e.job)
		case !e.active() && now.Sub(e.at) >= exportKeepSpent:
			delete(g.byTicket, t)
			delete(g.byID, e.id)
		}
	}
	for u, ts := range g.starts {
		for len(ts) > 0 && now.Sub(ts[0]) >= time.Hour {
			ts = ts[1:]
		}
		if len(ts) == 0 {
			delete(g.starts, u)
		} else {
			g.starts[u] = ts
		}
	}
}

func (g *exportRegistry) admit(e *exportEntry, now time.Time) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	active, mine := 0, 0
	for _, o := range g.byTicket {
		if o.active() && o.files == e.files {
			active++
			if o.userID == e.userID {
				mine++
			}
		}
	}
	c, key := e.class(), exportStarts{e.userID, e.files}
	switch starts := g.starts[key]; {
	case mine >= c.perUser:
		return "", newError(http.StatusTooManyRequests, "export_busy", c.busyUser, c.perUser).retryAfter(exportClaimTTL)
	case active >= c.maxActive:
		return "", newError(http.StatusTooManyRequests, "export_busy", c.busyActive, c.maxActive).retryAfter(time.Minute)
	case len(starts) >= c.perHour:
		return "", newError(http.StatusTooManyRequests, "export_busy", c.busyHour, c.perHour).retryAfter(starts[0].Add(time.Hour).Sub(now))
	}
	token := randid.Hex(32)
	e.ticket, e.id, e.tokenHash = randid.Hex(32), randid.Hex(8), sha256.Sum256([]byte(token))
	e.state, e.at = exportPending, now
	g.byTicket[e.ticket] = e
	g.byID[e.id] = e
	g.starts[key] = append(g.starts[key], now)
	return token, nil
}

// drop also refunds the start reservation when Job creation fails.
func (g *exportRegistry) drop(e *exportEntry) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.byTicket, e.ticket)
	delete(g.byID, e.id)
	key := exportStarts{e.userID, e.files}
	ts := g.starts[key]
	for i := len(ts) - 1; i >= 0; i-- {
		if ts[i].Equal(e.at) {
			if rest := append(ts[:i:i], ts[i+1:]...); len(rest) > 0 {
				g.starts[key] = rest
			} else {
				delete(g.starts, key)
			}
			break
		}
	}
}

func (g *exportRegistry) started(e *exportEntry, job string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e.job = job
	if e.state == exportSpent {
		go g.stop(job)
	}
}

// endVolumeReads stops every export that reads server's volume; one that has connected ends with its Job.
func (g *exportRegistry) endVolumeReads(server string, now time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	ended := 0
	for _, e := range g.byTicket {
		if e.server != server || e.mode == worldexport.ModeBackup || !e.active() {
			continue
		}
		if e.state == exportPending {
			e.state, e.at = exportSpent, now
		}
		if e.job != "" {
			go g.stop(e.job)
		}
		ended++
	}
	return ended
}

// lookup returns 404-equivalent unknown for another user's ticket and export_expired for a spent ticket.
func (g *exportRegistry) lookup(ticket, userID string, now time.Time) (exportEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	e, ok := g.byTicket[ticket]
	switch {
	case !ok || e.userID != userID:
		return exportEntry{}, errNoExport()
	case e.state == exportSpent || e.state == exportStreaming:
		return exportEntry{}, errExportExpired()
	}
	return *e, nil
}

// fail applies only while the Job has not connected.
func (g *exportRegistry) fail(ticket, message string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.byTicket[ticket]
	if !ok || e.state != exportPending {
		return false
	}
	e.state, e.message, e.at = exportFailed, message, now
	return true
}

// arrive treats unknown IDs, invalid tokens and non-pending exports identically.
func (g *exportRegistry) arrive(id, token string, up *exportUpload, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	e, ok := g.byID[id]
	if !ok {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(sum[:], e.tokenHash[:]) != 1 || e.state != exportPending {
		return false
	}
	e.state, e.at, e.upload = exportReady, now, up
	return true
}

// giveUp loses to a concurrent claim and then returns false.
func (g *exportRegistry) giveUp(up *exportUpload, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range g.byID {
		if e.upload == up && e.state == exportReady {
			e.state, e.at = exportSpent, now
			return true
		}
	}
	return false
}

// claim spends the ticket even if the subsequent download fails.
func (g *exportRegistry) claim(ticket, userID string, now time.Time) (exportEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	e, ok := g.byTicket[ticket]
	switch {
	case !ok || e.userID != userID:
		return exportEntry{}, errNoExport()
	case e.state == exportPending:
		return exportEntry{}, newError(http.StatusConflict, "export_not_ready",
			"the export is still being prepared; wait until its status reads ready")
	case e.state != exportReady:
		return exportEntry{}, errExportExpired()
	}
	e.state, e.at = exportStreaming, now
	close(e.upload.claimed)
	return *e, nil
}

func (g *exportRegistry) finish(ticket string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.byTicket[ticket]; ok {
		e.state, e.at = exportSpent, now
	}
}

// handleExportBackup requires former-owner or staff access and reads only the backup store, without a world lock.
func (a *API) handleExportBackup(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	name, rec, collabRole, ok := a.exportGate(w, r)
	if !ok {
		return
	}
	backup, err := a.Repo.BackupByID(r.Context(), r.PathValue("id"))
	if err == nil && !backupAccessible(p, rec, collabRole, backup) {
		err = ErrNotFound
	}
	if errors.Is(err, ErrNotFound) {
		err = errNoBackup
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if backup.ServerName != name {
		writeError(w, r, errForbidden)
		return
	}
	a.exportBackup(w, r, backup, &exportEntry{})
}

func (a *API) handleExportArchive(w http.ResponseWriter, r *http.Request) {
	if principalFromContext(r.Context()).UserID == "" {
		writeError(w, r, errForbidden)
		return
	}
	backup, err := a.callerBackup(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	a.exportBackup(w, r, backup, &exportEntry{archive: backup})
}

func (a *API) exportBackup(w http.ResponseWriter, r *http.Request, backup *BackupRecord, e *exportEntry) {
	if backup.Corrupt {
		writeError(w, r, newError(http.StatusConflict, "backup_corrupt",
			"this backup did not read back intact and cannot be exported; pick another"))
		return
	}
	if a.Exporter == nil || a.InternalBaseURL == "" {
		writeError(w, r, errExportUnavailable())
		return
	}
	e.userID, e.server, e.mode = principalFromContext(r.Context()).UserID, backup.ServerName, worldexport.ModeBackup
	e.filename, e.contentType = fmt.Sprintf("%s-backup-%s.tar.gz", backup.ServerName, backup.ID), archiveContentType
	token, err := a.exportTickets().admit(e, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	req := worldexport.Request{BackupRef: backup.BackupRef, BackupSHA256: backup.SHA256, Deadline: slowestDownload(backup.SizeBytes)}
	if !a.startExport(w, r, e, token, req) {
		return
	}
	a.auditDetail(r, "backup.export", backup.ServerName, map[string]any{"backup_id": backup.ID, "size_bytes": backup.SizeBytes})
	writeJSON(w, http.StatusAccepted, exportTicketView{Ticket: e.ticket, State: exportPending, Filename: e.filename})
}

// slowestDownload is the time an archive takes at exportMinRate, with an hour for starting and reading it.
func slowestDownload(bytes int64) time.Duration {
	return time.Hour + time.Duration(float64(bytes)/exportMinRate)*time.Second
}

// handleExportWorld holds the stopped world's volume until download ends to prevent startup during archival.
func (a *API) handleExportWorld(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	name, rec, _, ok := a.exportGate(w, r)
	if !ok {
		return
	}
	const notStopped = "stop the server before exporting its world"
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped) {
		writeError(w, r, newError(http.StatusConflict, "not_stopped", notStopped))
		return
	}
	if exists, err := a.Cluster.WorldVolumeExists(r.Context(), name); err != nil {
		writeError(w, r, err)
		return
	} else if !exists {
		writeError(w, r, errNoWorldVolume())
		return
	}
	if a.Exporter == nil || a.InternalBaseURL == "" {
		writeError(w, r, errExportUnavailable())
		return
	}
	reg := a.exportTickets()
	e := &exportEntry{userID: p.UserID, server: name, mode: worldexport.ModeWorld,
		filename:    fmt.Sprintf("%s-world-%s.tar.gz", name, a.now().UTC().Format("20060102-150405")),
		contentType: archiveContentType}
	token, err := reg.admit(e, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	release, ok := a.acquireWorld(w, r, name, maintenance.KindExport, notStopped)
	if !ok {
		reg.drop(e)
		return
	}
	defer release()
	if !a.startExport(w, r, e, token, worldexport.Request{}) {
		return
	}
	a.audit(r, "world.export", rec.Name)
	writeJSON(w, http.StatusAccepted, exportTicketView{Ticket: e.ticket, State: exportPending, Filename: e.filename})
}

const archiveContentType = "application/gzip"

type fileDownloadTarget struct {
	path  string
	dir   bool
	paths []string
	base  string
}

func parseFileDownloadTarget(w http.ResponseWriter, r *http.Request, serverName string) (fileDownloadTarget, bool) {
	path := r.URL.Query().Get("path")
	dir := r.URL.Query().Get("dir") == "true"
	if r.ContentLength != 0 {
		var body struct {
			Paths []string `json:"paths"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeError(w, r, err)
			return fileDownloadTarget{}, false
		}
		if path != "" || r.URL.Query().Has("dir") {
			writeError(w, r, newError(http.StatusBadRequest, "bad_request", "selected paths cannot be combined with path or dir"))
			return fileDownloadTarget{}, false
		}
		if err := selectedFilePaths(body.Paths); err != nil {
			writeError(w, r, err)
			return fileDownloadTarget{}, false
		}
		return fileDownloadTarget{dir: true, paths: body.Paths, base: serverName + "-files"}, true
	}
	if _, ok := requirePath(w, r); !ok {
		return fileDownloadTarget{}, false
	}
	base := pathpkg.Base(pathpkg.Clean("/" + path))
	if base == "/" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_path",
			"the whole world is not a file download; export the world from the backups page instead"))
		return fileDownloadTarget{}, false
	}
	return fileDownloadTarget{path: path, dir: dir, base: base}, true
}

// handleDownloadFile delegates containment to the Job's os.Root and holds the world volume for the download.
func (a *API) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return
	}
	p := principalFromContext(r.Context())
	if p.UserID == "" {
		writeError(w, r, errForbidden)
		return
	}
	target, ok := parseFileDownloadTarget(w, r, name)
	if !ok {
		return
	}
	if a.Exporter == nil || a.InternalBaseURL == "" {
		writeError(w, r, errExportUnavailable())
		return
	}
	e := &exportEntry{userID: p.UserID, server: name, mode: worldexport.ModeFiles, files: true,
		filename: target.base, contentType: fileedit.DownloadFileType}
	if target.dir {
		e.filename, e.contentType = target.base+".zip", fileedit.DownloadZipType
	}
	reg := a.exportTickets()
	token, err := reg.admit(e, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindExport, "wait for the server to stop or finish starting before downloading its files")
	if !ok {
		reg.drop(e)
		return
	}
	defer release()
	if !a.startExport(w, r, e, token, worldexport.Request{Path: target.path, Dir: target.dir, Paths: target.paths}) {
		return
	}
	extra := map[string]any{"dir": target.dir}
	if len(target.paths) > 0 {
		extra["paths"] = target.paths
	}
	a.auditFile(r, "file.download", name, target.path, extra)
	writeJSON(w, http.StatusAccepted, exportTicketView{Ticket: e.ticket, State: exportPending, Filename: e.filename})
}

func errExportUnavailable() error {
	return newError(http.StatusServiceUnavailable, "export_unavailable", "world export and downloads are not configured")
}

// exportGate binds the ticket to the caller's account after checking server management access.
func (a *API) exportGate(w http.ResponseWriter, r *http.Request) (string, *ServerRecord, string, bool) {
	p := principalFromContext(r.Context())
	if p == nil || p.UserID == "" {
		writeError(w, r, errForbidden)
		return "", nil, "", false
	}
	rec, collabRole, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return "", nil, "", false
	}
	return rec.Name, rec, collabRole, true
}

func (a *API) startExport(w http.ResponseWriter, r *http.Request, e *exportEntry, token string, what worldexport.Request) bool {
	what.Server, what.Mode, what.ID, what.Token = e.server, e.mode, e.id, token
	what.TargetURL = a.InternalBaseURL + "/api/v1/internal/exports/" + e.id
	job, err := a.Exporter.Start(r.Context(), what)
	if err != nil {
		a.exportTickets().drop(e)
		writeError(w, r, err)
		return false
	}
	a.exportTickets().started(e, job)
	return true
}

// handleEndExports frees a server's volume from the downloads that read it, whoever started them.
func (a *API) handleEndExports(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return
	}
	if ended := a.exportTickets().endVolumeReads(rec.Name, a.now()); ended > 0 {
		a.auditDetail(r, "export.end", rec.Name, map[string]any{"count": ended})
	}
	w.WriteHeader(http.StatusNoContent)
}

// lookupExport refuses a caller who no longer manages the server or archive the export reads.
func (a *API) lookupExport(r *http.Request) (exportEntry, error) {
	p := principalFromContext(r.Context())
	e, err := a.exportTickets().lookup(r.PathValue("ticket"), p.UserID, a.now())
	if err != nil {
		return exportEntry{}, err
	}
	return e, a.exportRecheck(e)(r.Context(), p)
}

// exportRecheck lets a passing store failure through, as accessRecheck does.
func (a *API) exportRecheck(e exportEntry) func(ctx context.Context, p *Principal) error {
	if e.archive == nil {
		return a.accessRecheck(e.server, ActionManage)
	}
	return func(ctx context.Context, p *Principal) error {
		err := a.authorizeBackup(ctx, p, e.archive)
		if errors.Is(err, errNoBackup) || errors.Is(err, errForbidden) {
			return errForbidden
		}
		return nil
	}
}

func (a *API) handleExportStatus(w http.ResponseWriter, r *http.Request) {
	reg := a.exportTickets()
	e, err := a.lookupExport(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// Keep the export pending on Job-list failures; polling retries until exportPendingTTL.
	if e.state == exportPending && e.job != "" && a.JobStatus != nil {
		jobs, _ := a.JobStatus.LatestJobs(r.Context(), e.server)
		for _, j := range jobs {
			if j.Name == e.job && JobState(j.State) == JobStateFailed && reg.fail(e.ticket, j.Message, a.now()) {
				e.state, e.message = exportFailed, j.Message
			}
		}
	}
	writeJSON(w, http.StatusOK, exportStatusView{State: e.state, Message: e.message})
}

// handleExportDownload refuses HEAD because claiming spends the ticket before any body bytes are sent.
func (a *API) handleExportDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, r, newError(http.StatusMethodNotAllowed, "method_not_allowed",
			"%s is not allowed here; use GET", r.Method))
		return
	}
	reg := a.exportTickets()
	e, err := a.lookupExport(r)
	if err == nil {
		e, err = reg.claim(e.ticket, e.userID, a.now())
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer func() { reg.finish(e.ticket, a.now()) }()

	h := w.Header()
	h.Set("Content-Type", e.contentType)
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": e.filename}); cd != "" {
		h.Set("Content-Disposition", cd)
	} else {
		h.Set("Content-Disposition", "attachment")
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if e.upload.size >= 0 {
		h.Set("Content-Length", strconv.FormatInt(e.upload.size, 10))
	}
	w.WriteHeader(http.StatusOK)

	allowed := a.streamRecheck(r, a.exportRecheck(e))
	n, sum, err := relayExport(w, e.upload, func() error { return allowed(r.Context()) })
	e.upload.done <- err
	if err != nil {
		log.Printf("api: export %s of %s ended early: %v", e.id, e.server, err)
		// Abort truncated downloads so the browser reports failure instead of accepting an incomplete file.
		panic(http.ErrAbortHandler)
	}
	log.Printf("api: export %s of %s sent %d bytes, sha256 %s", e.id, e.server, n, sum)
}

var (
	errExportDigest       = errors.New("the bytes the export Job sent do not match the SHA-256 it sent with them")
	errExportLength       = errors.New("the export Job sent a different number of bytes than it declared")
	errExportReceiverGone = errors.New("the browser stopped receiving")
	errExportRevoked      = errors.New("the downloading account lost its access")
)

// errExportAbandoned answers an export Job whose download nobody finished, which the Job treats as a clean end.
func errExportAbandoned(format string, args ...any) error {
	return newError(http.StatusGone, "export_abandoned", format, args...)
}

// relayExport holds the final buffer until the Job's digest trailer and declared length match, aborting on mismatch or lost access.
func relayExport(w http.ResponseWriter, up *exportUpload, recheck func() error) (int64, string, error) {
	out := &stallWriter{w: w, rc: http.NewResponseController(w)}
	h := sha256.New()
	var n int64
	next, spare := make([]byte, exportCopyBuffer), make([]byte, exportCopyBuffer)
	var held []byte
	checked := time.Now()
	for {
		if time.Since(checked) >= streamRecheckEvery {
			if err := recheck(); err != nil {
				return n, "", fmt.Errorf("%w: %w", errExportRevoked, err)
			}
			checked = time.Now()
		}
		k, err := up.body.Read(next)
		if k > 0 {
			if len(held) > 0 {
				if _, werr := out.Write(held); werr != nil {
					return n, "", fmt.Errorf("%w: %w", errExportReceiverGone, werr)
				}
			}
			h.Write(next[:k])
			n += int64(k)
			held = next[:k]
			next, spare = spare, next
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, "", err
		}
	}
	want, err := parseContentDigest(up.digest())
	switch {
	case up.size >= 0 && n != up.size:
		return n, "", fmt.Errorf("%w: %d of %d", errExportLength, n, up.size)
	case err != nil:
		return n, "", fmt.Errorf("%w: %w", errExportDigest, err)
	case subtle.ConstantTimeCompare(h.Sum(nil), want) != 1:
		return n, "", errExportDigest
	}
	if len(held) > 0 {
		if _, err := out.Write(held); err != nil {
			return n, "", fmt.Errorf("%w: %w", errExportReceiverGone, err)
		}
	}
	_ = out.rc.SetWriteDeadline(time.Time{}) // clear the deadline before connection reuse
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// stallWriter bounds each write by exportStall and all writes together by the minimum-rate budget.
type stallWriter struct {
	w       io.Writer
	rc      *http.ResponseController
	written int64
	waited  time.Duration
}

func (s *stallWriter) Write(p []byte) (int, error) {
	budget := exportGrace + time.Duration(float64(s.written+int64(len(p)))/exportMinRate*float64(time.Second)) - s.waited
	start := time.Now()
	_ = s.rc.SetWriteDeadline(start.Add(min(budget, exportStall)))
	n, err := s.w.Write(p)
	s.waited += time.Since(start)
	s.written += int64(n)
	return n, err
}

// handleInternalExportUpload uses a one-time token and waits for the browser; invalid or spent tokens return 404.
func (a *API) handleInternalExportUpload(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		writeError(w, r, errNoExport())
		return
	}
	size := int64(-1)
	if v := r.Header.Get(worldexport.LengthHeader); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%s must be a byte count", worldexport.LengthHeader))
			return
		}
		size = n
	}
	rc := takeBodyDeadline(w, r)
	up := &exportUpload{
		body: &stallBody{r: r.Body, rc: rc}, size: size,
		digest:  func() []string { return r.Trailer.Values(worldexport.DigestTrailer) },
		claimed: make(chan struct{}), done: make(chan error, 1),
	}
	reg := a.exportTickets()
	if !reg.arrive(r.PathValue("id"), token, up, a.now()) {
		writeError(w, r, errNoExport())
		return
	}
	timer := time.NewTimer(exportClaimTTL)
	defer timer.Stop()
	select {
	case <-up.claimed:
	case <-timer.C:
		if reg.giveUp(up, a.now()) {
			writeError(w, r, errExportAbandoned("nobody opened the download within %s", exportClaimTTL))
			return
		}
	case <-r.Context().Done():
		if reg.giveUp(up, a.now()) {
			return
		}
	}
	switch err := <-up.done; {
	case errors.Is(err, errExportReceiverGone), errors.Is(err, errExportRevoked):
		writeError(w, r, errExportAbandoned("%v", err))
		return
	case err != nil:
		writeError(w, r, newError(http.StatusGone, "export_expired", "the download ended before the archive did: %v", err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stallBody resets the read deadline for each chunk and clears it when the body ends.
type stallBody struct {
	r    io.Reader
	rc   *http.ResponseController
	done bool
}

func (b *stallBody) Read(p []byte) (int, error) {
	if b.done {
		return b.r.Read(p)
	}
	_ = b.rc.SetReadDeadline(time.Now().Add(exportStall))
	n, err := b.r.Read(p)
	if err != nil {
		b.done = true
		_ = b.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}
