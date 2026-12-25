package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/randid"
)

const (
	fileDownloadTimeout = 30 * time.Minute
	// A staged download is dropped after fileedit.SessionEmptyIdle, so landing has to start before that.
	fileLandingWait  = 10 * time.Minute
	fileLandingRetry = 5 * time.Second

	endedDownloadsKept = 10
	endedDownloadAge   = 30 * time.Minute
)

type fileDownload struct {
	fileedit.OpState
	cancel context.CancelFunc
}

// fileDownloads lists the downloads from a URL that no landing Job carries yet, newest first per server.
type fileDownloads struct {
	mu       sync.Mutex
	byServer map[string][]fileDownload
}

func (l *fileDownloads) add(server string, d fileDownload) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byServer == nil {
		l.byServer = map[string][]fileDownload{}
	}
	l.byServer[server] = recentDownloads(append([]fileDownload{d}, l.byServer[server]...), d.Started)
}

func (l *fileDownloads) list(server string, now time.Time) []fileedit.OpState {
	l.mu.Lock()
	defer l.mu.Unlock()
	downloads := recentDownloads(l.byServer[server], now)
	if len(downloads) == 0 {
		delete(l.byServer, server)
		return nil
	}
	l.byServer[server] = downloads
	ops := make([]fileedit.OpState, 0, len(downloads))
	for _, d := range downloads {
		ops = append(ops, d.OpState)
	}
	return ops
}

func (l *fileDownloads) update(server, id string, change func(*fileedit.OpState)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	downloads := l.byServer[server]
	if i := slices.IndexFunc(downloads, func(d fileDownload) bool { return d.ID == id }); i >= 0 {
		change(&downloads[i].OpState)
	}
}

// cancel reports false for a download that has ended or whose landing Job has started.
func (l *fileDownloads) cancel(server, id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	downloads := l.byServer[server]
	i := slices.IndexFunc(downloads, func(d fileDownload) bool { return d.ID == id && d.State == fileedit.OpRunning })
	if i < 0 {
		return false
	}
	downloads[i].cancel()
	return true
}

func (l *fileDownloads) fail(server, id string, at time.Time, cause *apiError) {
	l.update(server, id, func(op *fileedit.OpState) {
		op.State, op.Finished = fileedit.OpFailed, at
		op.Result = &fileedit.Result{Code: cause.code, Error: cause.msg}
	})
}

func (l *fileDownloads) remove(server, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	downloads := slices.DeleteFunc(l.byServer[server], func(d fileDownload) bool { return d.ID == id })
	if len(downloads) == 0 {
		delete(l.byServer, server)
		return
	}
	l.byServer[server] = downloads
}

// recentDownloads keeps every running download and the latest ended ones.
func recentDownloads(downloads []fileDownload, now time.Time) []fileDownload {
	ended := 0
	return slices.DeleteFunc(downloads, func(d fileDownload) bool {
		if d.Finished.IsZero() {
			return false
		}
		ended++
		return ended > endedDownloadsKept || now.Sub(d.Finished) > endedDownloadAge
	})
}

// fileOpViews prefers the Job of a download over its entry from before the landing.
func fileOpViews(jobs, downloads []fileedit.OpState) []fileOpView {
	views := make([]fileOpView, 0, len(jobs)+len(downloads))
	for _, op := range jobs {
		views = append(views, opView(op))
	}
	for _, d := range downloads {
		if !slices.ContainsFunc(jobs, func(op fileedit.OpState) bool { return op.ID == d.ID }) {
			views = append(views, downloadView(d))
		}
	}
	slices.SortStableFunc(views, func(x, y fileOpView) int { return y.StartedAt.Compare(x.StartedAt) })
	return views
}

func downloadView(op fileedit.OpState) fileOpView {
	v := opView(op)
	v.Receiving = op.State == fileedit.OpRunning
	return v
}

// downloadBody calls begin at its first read, which Stage.Receive makes only after it has reserved staging room.
type downloadBody struct {
	r        io.Reader
	begin    func()
	progress func(n int)
	begun    bool
}

func (b *downloadBody) Read(p []byte) (int, error) {
	if !b.begun {
		b.begun = true
		b.begin()
	}
	n, err := b.r.Read(p)
	b.progress(n)
	return n, err
}

// checkDownloadTarget refuses before the download what the landing would refuse after it.
func (a *API) checkDownloadTarget(ctx context.Context, server, target string, overwrite bool) error {
	dir, base := filepath.Split(filepath.Clean(target))
	ls, err := a.Files.List(ctx, server, strings.TrimSuffix(dir, "/"))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(ls.Entries, func(e fileedit.Entry) bool { return e.Name == base })
	switch {
	case i < 0:
		return nil
	case ls.Entries[i].IsDir:
		return fmt.Errorf("%w: %s is a folder", fileedit.ErrBadPath, target)
	case !overwrite:
		return fmt.Errorf("%w: %s", fileedit.ErrExists, target)
	}
	return nil
}

// startFileDownload returns once the source has answered and staging room is reserved; the rest outlives the request.
func (a *API) startFileDownload(r *http.Request, user, server string, req fileFromURLRequest) (fileedit.OpState, error) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	fetchCtx, stopFetch := context.WithTimeout(ctx, fileDownloadTimeout)
	resp, err := a.fetchPublicFile(fetchCtx, req.URL)
	if err != nil {
		stopFetch()
		cancel()
		return fileedit.OpState{}, err
	}
	op := fileedit.OpState{
		ID: randid.Hex(8), Op: fileedit.OpUpload, Path: req.Path, State: fileedit.OpRunning,
		Started: a.now(), Total: max(resp.ContentLength, 0),
	}
	accepted, refused := make(chan struct{}), make(chan error, 1)
	source := &downloadBody{
		r: resp.Body,
		begin: func() {
			a.fileDownloads.add(server, fileDownload{OpState: op, cancel: cancel})
			close(accepted)
		},
		progress: func(n int) {
			a.fileDownloads.update(server, op.ID, func(op *fileedit.OpState) { op.Done += int64(n) })
		},
	}
	go func() {
		defer cancel()
		defer stopFetch()
		staged, drop, err := a.FileStage.Receive(user, server, req.Path, source, resp.ContentLength)
		resp.Body.Close()
		if !source.begun {
			refused <- fileSessionError(err)
			return
		}
		if err != nil {
			a.fileDownloads.fail(server, op.ID, a.now(), asAPIError(r, fileDownloadError(err)))
			return
		}
		if err := a.landFileDownload(ctx, r, server, op.ID, req, staged); err != nil {
			drop()
			a.fileDownloads.fail(server, op.ID, a.now(), asAPIError(r, err))
			return
		}
		a.fileDownloads.remove(server, op.ID)
		a.auditFile(r, "file.from_url", server, req.Path, map[string]any{
			"url": req.URL, "size_bytes": staged.Size, "sha256": staged.SHA256, "overwrite": req.Overwrite,
		})
	}()
	select {
	case <-accepted:
		return op, nil
	case err := <-refused:
		return fileedit.OpState{}, err
	}
}

func (a *API) handleCancelFileDownload(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeServerFiles(w, r)
	if !ok {
		return
	}
	if !a.fileDownloads.cancel(name, r.PathValue("id")) {
		writeFileSessionError(w, r, fileedit.ErrNotStaged)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func fileDownloadError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return newError(http.StatusConflict, "download_cancelled", "the download was cancelled")
	case errors.Is(err, context.DeadlineExceeded):
		return newError(http.StatusBadGateway, "download_failed", "the download did not finish within %d minutes", int(fileDownloadTimeout.Minutes()))
	case errors.Is(err, fileedit.ErrShortUpload):
		return newError(http.StatusBadGateway, "download_failed", "the source ended the transfer before the whole file arrived")
	}
	return fileSessionError(err)
}

// landFileDownload repeats the landing while another operation holds the world or every Job slot, or sign-in cannot be checked.
func (a *API) landFileDownload(ctx context.Context, r *http.Request, server, opID string, req fileFromURLRequest, staged fileedit.Staged) error {
	src := fileedit.UploadSource{
		OpID:  opID,
		URL:   a.InternalBaseURL + "/api/v1/internal/file-uploads/" + staged.ID,
		Token: staged.Token, Size: staged.Size, SHA256: staged.SHA256,
	}
	giveUp := time.Now().Add(fileLandingWait)
	for ctx.Err() == nil {
		err := a.startDownloadLanding(r, server, req, src)
		if !landingBlocked(err) || time.Now().After(giveUp) {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(fileLandingRetry):
		}
	}
	return fileDownloadError(ctx.Err())
}

func landingBlocked(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	switch ae.status {
	case http.StatusConflict, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return true
	default:
		return false
	}
}

// landingPrincipal authenticates the finished request again with its present session and role.
func (a *API) landingPrincipal(r *http.Request, server string) (*Principal, error) {
	p, err := a.External.Authenticate(r)
	switch {
	case errors.Is(err, errAuthBackend):
		return nil, errAuthUnavailable
	case err != nil || p == nil:
		return nil, errUnauthorized
	case hostIsDedicatedAdminConsole(r, a.RootDomain, a.PanelHostname, a.AdminHostname) && !p.IsAdmin():
		return nil, errForbidden
	case !loginFileAccessAllowed(r, server, p):
		return nil, errLoginOwner
	}
	allowed, err := a.panelPortalAllowed(r.Context(), p.UserID, p.Role)
	if err != nil {
		return nil, errAuthUnavailable
	}
	if !allowed {
		return nil, errTeamModeOnly
	}
	return p, nil
}

func (a *API) startDownloadLanding(r *http.Request, server string, req fileFromURLRequest, src fileedit.UploadSource) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	p, err := a.landingPrincipal(r.WithContext(ctx), server)
	if err != nil {
		return err
	}
	// lockFileWorld checks the access of the principal it finds in ctx.
	ctx = context.WithValue(ctx, ctxKeyPrincipal, p)
	release, err := a.lockFileWorld(ctx, server, maintenance.KindFileWrite, fileWorldInTransition)
	if errors.Is(err, ErrNotFound) {
		return newError(http.StatusNotFound, "not_found", "the server no longer exists")
	}
	if err != nil {
		return err
	}
	defer release()
	_, err = a.Files.StartUpload(ctx, server, req.Path, src, req.Overwrite)
	return fileEditError(err)
}
