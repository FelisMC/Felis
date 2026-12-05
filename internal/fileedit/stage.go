package fileedit

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"sync"
	"syscall"
	"time"
)

// Stage serves uploads once by token hash; its in-memory index does not survive restart, so Sweep clears leftover files at startup.
type Stage struct {
	Dir string
	// MinFree defaults to DefaultStageMinFree and bounds usage on the shared uploads filesystem.
	MinFree float64
	// Non-positive MaxSessionBytes and MaxUserBytes allow half the staging volume, at least MinStageBytes; MaxUnknownLengthBytes defaults to DefaultMaxUnknownLengthBytes.
	MaxSessionBytes       int64
	MaxUserBytes          int64
	MaxUnknownLengthBytes int64

	Now func() time.Time

	mu       sync.Mutex
	items    map[string]*stagedFile
	sessions map[string]*session
	reserved int64
}

const (
	// DefaultStageMinFree must match submit.DefaultUploadsMinFree because both share the uploads volume.
	DefaultStageMinFree          = 0.10
	MinStageBytes                = int64(2 << 30)
	DefaultMaxUnknownLengthBytes = int64(512 << 20)
)

type stagedFile struct {
	user      string
	path      string
	tokenHash [sha256.Size]byte
	size      int64
	used      bool
}

type Staged struct {
	ID     string
	Token  string
	SHA256 string
	Size   int64
}

var (
	ErrStageFull   = errors.New("fileedit: no room to stage the upload")
	ErrShortUpload = errors.New("fileedit: the upload ended before its declared length")
	// ErrNotStaged covers unknown IDs and invalid or spent tokens without exposing which state occurred.
	ErrNotStaged      = errors.New("fileedit: no such staged upload")
	ErrNoDigest       = errors.New("fileedit: the upload carries no SHA-256 digest")
	ErrDigestMismatch = errors.New("fileedit: the bytes that arrived do not match the digest they were sent with")
	ErrUploadTooLarge = errors.New("fileedit: the upload exceeds the maximum allowed size")
	ErrUserStageQuota = errors.New("fileedit: the account's staged upload budget is full")
)

func positiveLimit(v, fallback int64) int64 {
	if v > 0 {
		return v
	}
	return fallback
}

func (s *Stage) limits(total uint64) (maxSession, maxUser int64) {
	half := max(MinStageBytes, int64(min(total/2, math.MaxInt64)))
	return positiveLimit(s.MaxSessionBytes, half), positiveLimit(s.MaxUserBytes, half)
}

func stageDiskBudget(avail, total uint64, minFree float64, reserved int64) (rem int64, floor uint64, pct float64) {
	if minFree <= 0 {
		minFree = DefaultStageMinFree
	}
	floor = uint64(float64(total) * minFree)
	pct = minFree * 100
	res := uint64(max(reserved, 0))
	if avail < res || avail-res < floor {
		return -1, floor, pct
	}
	return int64(min(avail-res-floor, uint64(math.MaxInt64-1))), floor, pct
}

func unknownLengthBudget(diskRem, unknownCap, userRem int64) (budget int64, exceedErr error) {
	budget, exceedErr = unknownCap, ErrUploadTooLarge
	if userRem < budget {
		budget, exceedErr = userRem, ErrUserStageQuota
	}
	if diskRem < budget {
		budget, exceedErr = diskRem, ErrStageFull
	}
	return budget, exceedErr
}

func stageDiskFullErr(avail, total uint64, reserved, size int64, pct float64) error {
	need := uint64(max(reserved, 0)) + uint64(size)
	return fmt.Errorf("%w: %d MiB free of %d MiB, and staging %d MiB would leave less than %.0f%% free",
		ErrStageFull, avail>>20, total>>20, need>>20, pct)
}

func removeFiles(files []string) {
	for _, f := range files {
		if f != "" {
			os.Remove(f)
		}
	}
}

func checkDigest(got, want []byte) error {
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return fmt.Errorf("%w: they hash to %x, sent as %x", ErrDigestMismatch, got, want)
	}
	return nil
}

var statfs = func(dir string) (avail, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil
}

// Sweep must run before the first Put; it deletes all staged files.
func (s *Stage) Sweep() error {
	if err := os.RemoveAll(s.Dir); err != nil {
		return fmt.Errorf("fileedit: clear the upload stage: %w", err)
	}
	return nil
}

// Put requires exact size and SHA-256, reads to EOF, and returns a cleanup callback; mismatches stage nothing.
func (s *Stage) Put(user string, body io.Reader, size int64, want []byte) (Staged, func(), error) {
	if size < 0 || size == math.MaxInt64 {
		return Staged{}, nil, fmt.Errorf("fileedit: an upload of %d bytes", size)
	}
	if len(want) != sha256.Size {
		return Staged{}, nil, ErrNoDigest
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return Staged{}, nil, fmt.Errorf("fileedit: create the upload stage: %w", err)
	}
	hold, err := randomHex(16)
	if err != nil {
		return Staged{}, nil, fmt.Errorf("fileedit: generate an upload id: %w", err)
	}
	if err := s.reserve(hold, user, size); err != nil {
		return Staged{}, nil, err
	}
	st, path, _, err := stageToFile(s.Dir, body, size, size, ErrStageFull, want)
	s.mu.Lock()
	s.reserved -= size
	delete(s.items, hold)
	if err == nil {
		s.items[st.ID] = &stagedFile{user: user, path: path, tokenHash: sha256.Sum256([]byte(st.Token)), size: st.Size}
	}
	s.mu.Unlock()
	if err != nil {
		return Staged{}, nil, err
	}
	return st, func() {
		s.mu.Lock()
		delete(s.items, st.ID)
		s.mu.Unlock()
		os.Remove(path)
	}, nil
}

// Receive streams a size-bounded upload into staging; size == -1 caps unknown-length sources.
func (s *Stage) Receive(user, server, path string, body io.Reader, size int64) (Staged, func(), error) {
	if size < -1 || size == math.MaxInt64 {
		return Staged{}, nil, fmt.Errorf("fileedit: an upload of %d bytes", size)
	}
	id, err := randomHex(16)
	if err != nil {
		return Staged{}, nil, fmt.Errorf("fileedit: generate an upload id: %w", err)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return Staged{}, nil, fmt.Errorf("fileedit: create the upload stage: %w", err)
	}
	avail, total, err := statfs(s.Dir)
	if err != nil {
		return Staged{}, nil, fmt.Errorf("fileedit: measure the upload stage: %w", err)
	}
	if maxSession, _ := s.limits(total); size > maxSession {
		return Staged{}, nil, fmt.Errorf("%w: %d bytes exceeds the %d-byte limit", ErrUploadTooLarge, size, maxSession)
	}
	budget, exceedErr, stale, created, err := s.reserveReceive(id, user, server, path, size, avail, total)
	removeFiles(stale)
	if err != nil && len(stale) > 0 {
		if avail, total, statErr := statfs(s.Dir); statErr == nil {
			budget, exceedErr, stale, created, err = s.reserveReceive(id, user, server, path, size, avail, total)
			removeFiles(stale)
		}
	}
	if err != nil {
		return Staged{}, nil, err
	}

	st, file, h, err := stageToFile(s.Dir, body, size, budget, exceedErr, nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserved -= budget
	if err != nil {
		delete(s.sessions, id)
		return Staged{}, nil, err
	}
	st.ID = id
	s.sessions[id] = &session{
		user: user, server: server, path: path, file: file, size: st.Size, received: st.Size, oneShot: true,
		armed: true, tokenHash: sha256.Sum256([]byte(st.Token)), h: h, created: created, touched: s.now(),
	}
	return st, func() { _ = s.Drop(user, server, id) }, nil
}

func (s *Stage) reserveReceive(id, user, server, path string, size int64, avail, total uint64) (budget int64, exceedErr error, stale []string, created time.Time, err error) {
	_, maxUser := s.limits(total)
	maxUnknown := positiveLimit(s.MaxUnknownLengthBytes, DefaultMaxUnknownLengthBytes)
	created = s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	budget, exceedErr, blocked, err := s.planReceiveLocked(user, size, maxUser, maxUnknown, avail, total)
	if blocked {
		// Reclaim expired sessions only under contention so background expiry tests stay deterministic.
		stale = s.expireLocked(created)
		budget, exceedErr, _, err = s.planReceiveLocked(user, size, maxUser, maxUnknown, avail, total)
	}
	if err != nil {
		return 0, nil, stale, time.Time{}, err
	}
	if s.sessions == nil {
		s.sessions = map[string]*session{}
	}
	s.reserved += budget
	s.sessions[id] = &session{
		user: user, server: server, path: path, size: budget,
		h: sha256.New(), busy: true, created: created, touched: created,
	}
	return budget, exceedErr, stale, created, nil
}

func (s *Stage) planReceiveLocked(user string, size, maxUser, maxUnknown int64, avail, total uint64) (budget int64, exceedErr error, blocked bool, err error) {
	count, used := s.userUsageLocked(user)
	userRem := maxUser - used
	diskRem, _, pct := stageDiskBudget(avail, total, s.MinFree, s.reserved)
	if count >= MaxSessionsPerUser {
		return 0, nil, true, fmt.Errorf("%w: finish or cancel one of your %d uploads first", ErrTooManySessions, count)
	}
	if size < 0 {
		if userRem <= 0 {
			return 0, nil, true, fmt.Errorf("%w: %d of %d bytes already staged", ErrUserStageQuota, used, maxUser)
		}
		if diskRem <= 0 {
			return 0, nil, true, ErrStageFull
		}
		budget, exceedErr = unknownLengthBudget(diskRem, maxUnknown, userRem)
		return budget, exceedErr, false, nil
	}
	if size > userRem {
		return 0, nil, true, fmt.Errorf("%w: %d of %d bytes already staged", ErrUserStageQuota, used, maxUser)
	}
	if size > diskRem {
		return 0, nil, true, stageDiskFullErr(avail, total, s.reserved, size, pct)
	}
	return size, ErrStageFull, false, nil
}

func stageToFile(dir string, body io.Reader, size, budget int64, exceedErr error, want []byte) (Staged, string, hash.Hash, error) {
	f, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		return Staged{}, "", nil, fmt.Errorf("fileedit: stage the upload: %w", err)
	}
	h := sha256.New()
	src := &bodyReader{r: body}
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, budget+1))
	closeErr := f.Close()
	expected := size
	if size < 0 {
		expected = n
	}
	err = stageFailure(src.err, copyErr, closeErr, n, expected)
	if err == nil && n > budget {
		err = exceedErr
	}
	if err == nil && want != nil {
		err = checkDigest(h.Sum(nil), want)
	}
	if err != nil {
		os.Remove(f.Name())
		return Staged{}, "", nil, err
	}
	st, _, err := newHandle(h, n)
	if err != nil {
		os.Remove(f.Name())
	}
	return st, f.Name(), h, err
}

// stageFailure rejects both short bodies and oversized direct callers, even though net/http caps bodies at Content-Length.
func stageFailure(readErr, copyErr, closeErr error, n, size int64) error {
	switch {
	case readErr != nil:
		return fmt.Errorf("%w: %w", ErrShortUpload, readErr)
	case copyErr == nil && n < size:
		return fmt.Errorf("%w: got %d of %d bytes", ErrShortUpload, n, size)
	case copyErr == nil && n > size:
		return fmt.Errorf("fileedit: the upload is longer than its declared %d bytes", size)
	}
	err := copyErr
	if err == nil {
		err = closeErr
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return fmt.Errorf("%w: %w", ErrStageFull, err)
	}
	return fmt.Errorf("fileedit: stage the upload: %w", err)
}

func newHandle(h hash.Hash, size int64) (Staged, [sha256.Size]byte, error) {
	id, err := randomHex(16)
	if err != nil {
		return Staged{}, [sha256.Size]byte{}, fmt.Errorf("fileedit: generate an upload id: %w", err)
	}
	token, err := randomHex(32)
	if err != nil {
		return Staged{}, [sha256.Size]byte{}, fmt.Errorf("fileedit: generate an upload token: %w", err)
	}
	st := Staged{ID: id, Token: token, SHA256: hex.EncodeToString(h.Sum(nil)), Size: size}
	return st, sha256.Sum256([]byte(st.Token)), nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// reserve holds disk and the account's staging budget under hold until Put files the upload, so concurrent uploads cannot overcommit either.
func (s *Stage) reserve(hold, user string, size int64) error {
	avail, total, err := statfs(s.Dir)
	if err != nil {
		return fmt.Errorf("fileedit: measure the upload stage: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, maxUser := s.limits(total)
	if _, used := s.userUsageLocked(user); size > maxUser-used {
		return fmt.Errorf("%w: %d of %d bytes already staged", ErrUserStageQuota, used, maxUser)
	}
	diskRem, _, pct := stageDiskBudget(avail, total, s.MinFree, s.reserved)
	if size > diskRem {
		return stageDiskFullErr(avail, total, s.reserved, size, pct)
	}
	s.reserved += size
	if s.items == nil {
		s.items = map[string]*stagedFile{}
	}
	s.items[hold] = &stagedFile{user: user, size: size, used: true}
	return nil
}

// Open atomically spends the staged upload or sealed-session token; all mismatches return ErrNotStaged.
func (s *Stage) Open(id, token string) (*os.File, int64, error) {
	sum := sha256.Sum256([]byte(token))
	s.mu.Lock()
	name, size, found, err := s.openSession(id, sum)
	if !found {
		it, ok := s.items[id]
		if !ok || it.used || subtle.ConstantTimeCompare(sum[:], it.tokenHash[:]) != 1 {
			err = ErrNotStaged
		} else {
			it.used = true
			name, size = it.path, it.size
		}
	}
	s.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, 0, fmt.Errorf("fileedit: open the staged upload: %w", err)
	}
	return f, size, nil
}

// bodyReader retains source errors so Put can distinguish disconnects from full-disk failures.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.err = err
	}
	return n, err
}
