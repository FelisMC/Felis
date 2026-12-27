// Package archivetransfer serves archive bytes on the controller, without Kubernetes or database access.
package archivetransfer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/podnet"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/worldexport"
)

const TokenEnv = "FELIS_ARCHIVE_TOKEN"
const KeyEnv = "FELIS_ARCHIVE_KEY"
const Annotation = "felis.lolicon.best/archive-transfer"
const DefaultLimit = backup.MaxArchiveBytes

// SkippedTrailer carries how many world entries the sender left out of the archive.
const SkippedTrailer = "X-Felis-Skipped-Entries"

// SoftwareTrailer carries the server software of the archived world, as encoded by EncodeSoftware.
const SoftwareTrailer = "X-Felis-World-Software"

// maxSoftwareBytes keeps the software within what a trailer and a receipt can hold.
const maxSoftwareBytes = 1024

var idRE = regexp.MustCompile(`^[a-f0-9]{32}$`)

func sizeLimit(configured int64) int64 {
	if configured > 0 {
		return configured
	}
	return DefaultLimit
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Ticket names exactly one operation, server and archive, signed with a key only the controller holds.
type Ticket struct {
	ID      string    `json:"id"`
	Server  string    `json:"server"`
	Method  string    `json:"method"`
	Ref     string    `json:"ref"`
	SHA256  string    `json:"sha256,omitempty"`
	Limit   int64     `json:"limit"`
	Expires time.Time `json:"expires"`
}

type Receipt struct {
	Ref    string `json:"ref"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// SkippedEntries counts the world entries an archive cannot hold.
	SkippedEntries int `json:"skippedEntries,omitempty"`
	// Software is nil when the sender named none.
	Software *backup.Software `json:"software,omitempty"`
	// Declined means the sender ended the transfer without an archive.
	Declined bool `json:"declined,omitempty"`
}

type Client struct {
	URL, Root, Key string
	Limit          int64
}

func (c Client) Issue(server, method, ref, sum string, ttl time.Duration) (Ticket, string, string, error) {
	if len(c.Key) < 32 || c.URL == "" || ttl <= 0 || ttl > 24*time.Hour {
		return Ticket{}, "", "", errors.New("archive transport is not configured or ticket lifetime is invalid")
	}
	id := randid.Hex(16)
	if method == http.MethodPut {
		ref = filepath.Join(c.Root, fmt.Sprintf("%s-%d.tar.gz", server, time.Now().UnixNano()))
	}
	limit := sizeLimit(c.Limit)
	t := Ticket{ID: id, Server: server, Method: method, Ref: ref, SHA256: sum, Limit: limit, Expires: time.Now().Add(ttl)}
	if err := validate(t, c.Root, limit); err != nil {
		return Ticket{}, "", "", err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return Ticket{}, "", "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(c.Key))
	mac.Write([]byte(payload))
	token := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return t, strings.TrimRight(c.URL, "/") + "/transfers/" + id, token, nil
}

func validate(t Ticket, root string, limit int64) error {
	if !idRE.MatchString(t.ID) || t.Limit <= 0 || t.Limit > limit {
		return errors.New("invalid transfer bounds")
	}
	if err := naming.ValidateSystemServerName(t.Server); err != nil {
		return err
	}
	if t.Method != http.MethodPut && t.Method != http.MethodGet {
		return errors.New("invalid transfer operation")
	}
	if !filepath.IsAbs(root) || filepath.Dir(t.Ref) != filepath.Clean(root) || !strings.HasSuffix(t.Ref, ".tar.gz") {
		return errors.New("archive must be directly inside the archive root")
	}
	// A world may be restored from an archive made under another server name.
	if t.Method == http.MethodPut && !strings.HasPrefix(filepath.Base(t.Ref), t.Server+"-") {
		return errors.New("archive belongs to another server")
	}
	if t.SHA256 != "" {
		b, err := hex.DecodeString(t.SHA256)
		if err != nil || len(b) != sha256.Size {
			return errors.New("invalid SHA-256")
		}
	}
	return nil
}

// Server journals ticket consumption before I/O; retries require a new ticket, even after failure.
type Server struct {
	Root, Key string
	Limit     int64
	// mu guards the transfer journal; no transfer holds it while bytes are on the way.
	mu sync.Mutex
}

func (s *Server) bearerAuthorized(r *http.Request) bool {
	return len(s.Key) >= 32 && hmac.Equal([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), []byte(s.Key))
}

func (s *Server) handleDeleteArchive(w http.ResponseWriter, r *http.Request) {
	if !s.bearerAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var q struct {
		Ref string `json:"ref"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&q) != nil || filepath.Dir(q.Ref) != filepath.Clean(s.Root) {
		http.Error(w, "bad ref", 400)
		return
	}
	if err := os.Remove(q.Ref); err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "archive delete failed", 500)
		return
	}
	if err := syncDir(s.Root); err != nil {
		http.Error(w, "archive delete commit failed", 500)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleInspectArchive(w http.ResponseWriter, r *http.Request) {
	if !s.bearerAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var q struct {
		Ref string `json:"ref"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&q) != nil || filepath.Dir(q.Ref) != filepath.Clean(s.Root) {
		http.Error(w, "bad archive ref", 400)
		return
	}
	local := &backup.TarLocal{BackupRoot: s.Root}
	sum, err := local.Verify(r.Context(), backup.ArchiveRef(q.Ref), "")
	if errors.Is(err, backup.ErrCorrupt) {
		http.Error(w, "archive is absent or corrupt", http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		http.Error(w, "archive could not be read", http.StatusInternalServerError)
		return
	}
	st, err := os.Stat(q.Ref)
	if err != nil {
		http.Error(w, "archive absent", 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Receipt{Ref: q.Ref, SHA256: sum, Size: st.Size()})
}

func (s *Server) handleGetReceipt(w http.ResponseWriter, r *http.Request) {
	if !s.bearerAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/receipts/")
	if !idRE.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	rec, err := s.receipt(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rec)
}

func (s *Server) handleTransfer(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	payload, signature, ok := strings.Cut(token, ".")
	mac := hmac.New(sha256.New, []byte(s.Key))
	mac.Write([]byte(payload))
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if !ok || err != nil || len(s.Key) < 32 || !hmac.Equal(sig, mac.Sum(nil)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var t Ticket
	limit := sizeLimit(s.Limit)
	if err != nil || json.Unmarshal(raw, &t) != nil || validate(t, s.Root, limit) != nil || time.Now().After(t.Expires) || t.Expires.After(time.Now().Add(24*time.Hour)) || t.Method != r.Method || r.URL.Path != "/transfers/"+t.ID {
		http.Error(w, "invalid or expired transfer", http.StatusForbidden)
		return
	}
	if err := s.consume(t); err != nil {
		if errors.Is(err, os.ErrExist) {
			http.Error(w, "transfer already consumed", http.StatusConflict)
		} else {
			http.Error(w, "cannot journal transfer", http.StatusInsufficientStorage)
		}
		return
	}
	if t.Method == http.MethodGet {
		s.download(w, r, t)
		return
	}
	r.Body = &stallBody{r.Body, http.NewResponseController(w)}
	if err := s.upload(r, t); err != nil {
		http.Error(w, "archive upload failed: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz" && r.Method == http.MethodGet:
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/archives" && r.Method == http.MethodDelete:
		s.handleDeleteArchive(w, r)
	case r.URL.Path == "/inspect" && r.Method == http.MethodPost:
		s.handleInspectArchive(w, r)
	case strings.HasPrefix(r.URL.Path, "/receipts/") && r.Method == http.MethodGet:
		s.handleGetReceipt(w, r)
	case strings.HasPrefix(r.URL.Path, archivesPath):
		s.handleArchive(w, r)
	default:
		s.handleTransfer(w, r)
	}
}

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (s *Server) consume(t Ticket) error {
	dir := filepath.Join(s.Root, ".transfers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := writeSyncedJSON(filepath.Join(dir, t.ID+".used"), os.O_EXCL, t); err != nil {
		return err
	}
	return syncDir(dir)
}

func writeSyncedJSON(path string, flag int, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return syncAndClose(f, err)
}

// syncAndClose closes f in any case and flushes it only after a successful write.
func syncAndClose(f *os.File, err error) error {
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// stallLimit is how long a transfer may stand still, which covers an off-site copy that sends or retries one part of its object.
const stallLimit = time.Hour

// sendBlock is how much of an archive goes out under one write deadline.
const sendBlock = 8 << 20

// sendArchive replaces the server's limit on the whole answer with one for each block.
func sendArchive(w http.ResponseWriter, f io.Reader) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	for {
		_ = rc.SetWriteDeadline(time.Now().Add(stallLimit))
		if _, err := io.CopyN(w, f, sendBlock); err != nil {
			return
		}
	}
}

// stallBody replaces the server's limit on the whole request with one for each read, and lifts it for the check after the last byte.
type stallBody struct {
	io.ReadCloser
	rc *http.ResponseController
}

func (b *stallBody) Read(p []byte) (int, error) {
	_ = b.rc.SetReadDeadline(time.Now().Add(stallLimit))
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		_ = b.rc.SetReadDeadline(time.Time{})
		_ = b.rc.SetWriteDeadline(time.Time{})
	}
	return n, err
}

// reserveCheckEvery is how much a transfer writes before it looks at the free space again.
const reserveCheckEvery = 64 << 20

// reserveWriter fails once the archive volume is down to its free-space reserve, however many transfers share it.
type reserveWriter struct {
	w         io.Writer
	available func() (int64, error)
	unchecked int64
}

func (r *reserveWriter) Write(p []byte) (int, error) {
	if r.unchecked < int64(len(p)) {
		available, err := r.available()
		if err != nil {
			return 0, err
		}
		if available < int64(len(p)) {
			return 0, backup.ErrNoRoom
		}
		r.unchecked = min(available, reserveCheckEvery)
	}
	n, err := r.w.Write(p)
	r.unchecked -= int64(n)
	return n, err
}

// receive writes body to a new file at path and returns its size and SHA-256; a failed transfer leaves no file.
func (s *Server) receive(path string, body io.Reader, limit int64) (int64, []byte, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, nil, err
	}
	hash := sha256.New()
	w := &reserveWriter{w: io.MultiWriter(f, hash), available: s.availableBytes}
	n, err := io.Copy(w, io.LimitReader(body, limit+1))
	if err == nil && n > limit {
		err = errors.New("archive exceeds the size limit")
	}
	if err = syncAndClose(f, err); err != nil {
		_ = os.Remove(path)
		return 0, nil, err
	}
	return n, hash.Sum(nil), nil
}

func (s *Server) upload(r *http.Request, t Ticket) error {
	if r.Header.Get(worldexport.DeclinedHeader) != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.commitReceipt(t, Receipt{Ref: t.Ref, Declined: true})
	}
	tmp := filepath.Join(s.Root, "."+filepath.Base(t.Ref)+".partial")
	n, hash, err := s.receive(tmp, r.Body, t.Limit)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if r.Trailer.Get(worldexport.DigestTrailer) != "sha-256=:"+base64.StdEncoding.EncodeToString(hash)+":" {
		return errors.New("SHA-256 trailer is absent or incorrect")
	}
	sum := hex.EncodeToString(hash)
	if t.SHA256 != "" && t.SHA256 != sum {
		return errors.New("SHA-256 does not match ticket")
	}
	local := &backup.TarLocal{BackupRoot: s.Root}
	if _, err = local.Verify(r.Context(), backup.ArchiveRef(tmp), sum); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Never overwrite a committed archive, including one whose receipt was interrupted.
	if err = os.Link(tmp, t.Ref); err != nil {
		return err
	}
	if err = os.Remove(tmp); err != nil {
		return err
	}
	if err = syncDir(s.Root); err != nil {
		return err
	}
	return s.commitReceipt(t, Receipt{Ref: t.Ref, Size: n, SHA256: sum, SkippedEntries: skippedEntries(r), Software: worldSoftware(r)})
}

// skippedEntries reads 0 from a sender that reports no count.
func skippedEntries(r *http.Request) int {
	n, err := strconv.Atoi(r.Trailer.Get(SkippedTrailer))
	if err != nil {
		return 0
	}
	return max(n, 0)
}

// EncodeSoftware returns an empty value for software that is unknown or longer than maxSoftwareBytes.
func EncodeSoftware(s *backup.Software) string {
	raw, err := json.Marshal(s)
	if s == nil || err != nil || len(raw) > maxSoftwareBytes {
		return ""
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func worldSoftware(r *http.Request) *backup.Software {
	raw, err := base64.StdEncoding.DecodeString(r.Trailer.Get(SoftwareTrailer))
	if err != nil {
		return nil
	}
	var s backup.Software
	if json.Unmarshal(raw, &s) != nil || s.Type == "" || EncodeSoftware(&s) == "" {
		return nil
	}
	return &s
}

func (s *Server) commitReceipt(t Ticket, rec Receipt) error {
	journal := filepath.Join(s.Root, ".transfers", t.ID+".json")
	if err := writeSyncedJSON(journal, os.O_EXCL, rec); err != nil {
		return err
	}
	return syncDir(filepath.Dir(journal))
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, t Ticket) {
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		http.Error(w, "archive unavailable", http.StatusServiceUnavailable)
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.Base(t.Ref))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > t.Limit {
		http.Error(w, "archive exceeds transfer bounds", http.StatusRequestEntityTooLarge)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	sendArchive(w, f)
}

func (c Client) Receipt(ctx context.Context, id string) (Receipt, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/receipts/"+id, nil)
	if err != nil {
		return Receipt{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	hc := &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect}
	resp, err := hc.Do(req)
	if err != nil {
		return Receipt{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Receipt{}, fmt.Errorf("archive receipt: %s", resp.Status)
	}
	var rec Receipt
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&rec)
	return rec, err
}

// Fetch stages only the authorized archive and returns backup.ErrCorrupt when a complete download does not hash to want.
func Fetch(ctx context.Context, url, token, dest, want string, limit int64) error {
	if want == "" {
		return errors.New("download requires recorded SHA-256")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	hc := &http.Client{Transport: podnet.Transport(), CheckRedirect: noRedirect}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("archive download: %s", resp.Status)
	}
	dir := filepath.Dir(dest)
	if err := backup.CheckDownloadRoom(dir, resp.ContentLength); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	room := &backup.Reserve{Dir: dir, MinFree: backup.MinFreeAfter}
	n, err := io.Copy(io.MultiWriter(room.Writer(f), hash), io.LimitReader(resp.Body, limit+1))
	sum := hex.EncodeToString(hash.Sum(nil))
	switch {
	case err != nil:
	case n > limit:
		err = errors.New("archive exceeds the size limit")
	case sum != want:
		err = fmt.Errorf("%w: sha256 %s, recorded %s", backup.ErrCorrupt, sum, want)
	}
	if err = syncAndClose(f, err); err != nil {
		os.Remove(dest)
	}
	return err
}

func (c Client) Inspect(ctx context.Context, ref string) (Receipt, error) {
	raw, err := json.Marshal(map[string]string{"ref": ref})
	if err != nil {
		return Receipt{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/inspect", strings.NewReader(string(raw)))
	if err != nil {
		return Receipt{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	hc := &http.Client{Timeout: 30 * time.Minute, CheckRedirect: noRedirect}
	resp, err := hc.Do(req)
	if err != nil {
		return Receipt{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnprocessableEntity {
		return Receipt{}, fmt.Errorf("%w: %s", backup.ErrCorrupt, ref)
	}
	if resp.StatusCode != 200 {
		return Receipt{}, fmt.Errorf("archive inspect: %s", resp.Status)
	}
	var rec Receipt
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&rec)
	return rec, err
}

func (c Client) Delete(ctx context.Context, ref backup.ArchiveRef) error {
	raw, err := json.Marshal(map[string]string{"ref": string(ref)})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(c.URL, "/")+"/archives", strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	hc := &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 && resp.StatusCode != 404 {
		return fmt.Errorf("archive delete: %s", resp.Status)
	}
	return nil
}

func (s *Server) receipt(ctx context.Context, id string) (Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.Root, ".transfers", id+".json")
	var rec Receipt
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &rec) == nil {
		return rec, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.Root, ".transfers", id+".used"))
	if err != nil {
		return rec, err
	}
	var t Ticket
	if err = json.Unmarshal(raw, &t); err != nil {
		return rec, err
	}
	if t.Method != http.MethodPut {
		return rec, errors.New("not an upload")
	}
	sum, err := (&backup.TarLocal{BackupRoot: s.Root}).Verify(ctx, backup.ArchiveRef(t.Ref), t.SHA256)
	if err != nil {
		return rec, err
	}
	st, err := os.Stat(t.Ref)
	if err != nil || st.Size() > t.Limit {
		return rec, errors.New("invalid committed archive")
	}
	rec = Receipt{Ref: t.Ref, Size: st.Size(), SHA256: sum}
	tmp := path + ".partial"
	if err = writeSyncedJSON(tmp, os.O_TRUNC, rec); err != nil {
		return rec, err
	}
	if err = os.Rename(tmp, path); err != nil {
		return rec, err
	}
	return rec, syncDir(filepath.Dir(path))
}

func (s *Server) availableBytes() (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.Root, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail)*int64(st.Bsize) - int64(float64(st.Blocks)*float64(st.Bsize)*backup.MinFreeAfter), nil
}

// Sweep retains committed receipts indefinitely and removes expired transfers after an extra day.
func (s *Server) Sweep(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.Root, ".transfers")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".used") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		var ticket Ticket
		if json.Unmarshal(raw, &ticket) != nil || now.Before(ticket.Expires.Add(24*time.Hour)) {
			continue
		}
		if ticket.Method == http.MethodPut {
			if _, err := os.Stat(ticket.Ref); err == nil {
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		for _, name := range []string{e.Name(), ticket.ID + ".json", ticket.ID + ".json.partial"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return syncDir(dir)
}
