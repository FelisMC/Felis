package archivetransfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/randid"
)

// archivesPath serves whole archives by name to the off-site copy, which reads and restores them with the bearer key.
const archivesPath = "/archives/"

// SHA256Header carries the hex SHA-256 an archive put must hash to.
const SHA256Header = "X-Felis-SHA256"

var archiveNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.tar\.gz$`)

func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request) {
	if !s.bearerAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, archivesPath)
	if !archiveNameRE.MatchString(name) {
		http.Error(w, "bad archive name", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveArchive(w, r, name)
	case http.MethodPut:
		r.Body = &stallBody{r.Body, http.NewResponseController(w)}
		switch err := s.putArchive(r, name); {
		case errors.Is(err, os.ErrExist):
			http.Error(w, "archive exists", http.StatusConflict)
		case errors.Is(err, backup.ErrCorrupt), errors.Is(err, backup.ErrTooManyEntries):
			http.Error(w, "archive put failed: "+err.Error(), http.StatusUnprocessableEntity)
		case err != nil:
			http.Error(w, "archive put failed: "+err.Error(), http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) serveArchive(w http.ResponseWriter, r *http.Request, name string) {
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		http.Error(w, "archive unavailable", http.StatusServiceUnavailable)
		return
	}
	defer root.Close()
	f, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "archive unavailable", http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "archive unavailable", http.StatusServiceUnavailable)
		return
	}
	if !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if r.Method == http.MethodHead {
		return
	}
	sendArchive(w, f)
}

// putArchive keeps the free-space reserve of an upload and never replaces a committed archive.
func (s *Server) putArchive(r *http.Request, name string) error {
	want := strings.ToLower(r.Header.Get(SHA256Header))
	if want != "" {
		if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
			return errors.New("invalid SHA-256")
		}
	}
	dst := filepath.Join(s.Root, name)
	if _, err := os.Lstat(dst); err == nil {
		return os.ErrExist
	}
	tmp := filepath.Join(s.Root, "."+randid.Hex(8)+"-"+name+".partial")
	_, hash, err := s.receive(tmp, r.Body, sizeLimit(s.Limit))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	sum := hex.EncodeToString(hash)
	if want != "" && want != sum {
		return fmt.Errorf("%w: sha256 %s, recorded %s", backup.ErrCorrupt, sum, want)
	}
	if _, err := (&backup.TarLocal{BackupRoot: s.Root}).Verify(r.Context(), backup.ArchiveRef(tmp), sum); err != nil {
		return err
	}
	if err := os.Link(tmp, dst); err != nil {
		return err
	}
	return syncDir(s.Root)
}

func (c Client) archiveURL(name string) string {
	return strings.TrimRight(c.URL, "/") + archivesPath + url.PathEscape(name)
}

func (c Client) archiveRequest(ctx context.Context, method, name, want string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.archiveURL(name), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	if want != "" {
		req.Header.Set(SHA256Header, strings.ToLower(want))
	}
	hc := &http.Client{CheckRedirect: noRedirect}
	return hc.Do(req)
}

func archiveStatusError(name string, resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("archive %s: %w", name, os.ErrNotExist)
	case http.StatusConflict:
		return fmt.Errorf("archive %s: %w", name, os.ErrExist)
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	detail := strings.TrimSpace(string(msg))
	if resp.StatusCode == http.StatusUnprocessableEntity {
		return fmt.Errorf("archive %s: %w: %s", name, backup.ErrCorrupt, detail)
	}
	return fmt.Errorf("archive %s: %s: %s", name, resp.Status, detail)
}

// Size fails with os.ErrNotExist when the archive volume holds no archive by that name.
func (c Client) Size(ctx context.Context, name string) (int64, error) {
	resp, err := c.archiveRequest(ctx, http.MethodHead, name, "", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, archiveStatusError(name, resp)
	}
	return resp.ContentLength, nil
}

func (c Client) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := c.archiveRequest(ctx, http.MethodGet, name, "", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, archiveStatusError(name, resp)
	}
	return resp.Body, nil
}

// Put streams what fill writes onto the archive volume as name, which must hash to a non-empty want.
func (c Client) Put(ctx context.Context, name, want string, fill func(io.Writer) error) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(fill(pw)) }()
	resp, err := c.archiveRequest(ctx, http.MethodPut, name, want, pr)
	pr.CloseWithError(errors.New("archive put finished"))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return archiveStatusError(name, resp)
	}
	return nil
}
