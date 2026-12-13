package fileedit

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubStatfs makes every staging disk report avail of total bytes free.
func stubStatfs(t *testing.T, avail, total uint64) {
	t.Helper()
	prev := statfs
	statfs = func(string) (uint64, uint64, error) { return avail, total, nil }
	t.Cleanup(func() { statfs = prev })
}

// roomyStage is a stage on a disk with room for anything a test stages.
func roomyStage(t *testing.T) *Stage {
	t.Helper()
	stubStatfs(t, 1<<40, 1<<41)
	return &Stage{Dir: filepath.Join(t.TempDir(), "stage")}
}

func stagedNames(t *testing.T, s *Stage) []string {
	t.Helper()
	des, err := os.ReadDir(s.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, de := range des {
		names = append(names, de.Name())
	}
	return names
}

// sumOf is the SHA-256 a client sends with s.
func sumOf(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func TestStageIsPrivate(t *testing.T) {
	s := roomyStage(t)
	_, release, err := s.Put("u", strings.NewReader("x"), 1, sumOf("x"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	defer release()
	dir, err := os.Stat(s.Dir)
	if err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("stage folder = %v, %v; want 0700", dir.Mode().Perm(), err)
	}
	names := stagedNames(t, s)
	file, err := os.Stat(filepath.Join(s.Dir, names[0]))
	if err != nil || file.Mode().Perm() != 0o600 {
		t.Fatalf("staged file = %v, %v; want 0600", file.Mode().Perm(), err)
	}
}

// eofReader serves r and records whether it was read at all, and to its end.
type eofReader struct {
	r            io.Reader
	read, hitEOF bool
}

func (e *eofReader) Read(p []byte) (int, error) {
	e.read = true
	n, err := e.r.Read(p)
	if err == io.EOF {
		e.hitEOF = true
	}
	return n, err
}

func TestStageChecksTheDigest(t *testing.T) {
	stubStatfs(t, 1000, 1200) // floor 600 at MinFree 0.5: room for 400
	s := &Stage{Dir: t.TempDir(), MinFree: 0.5}
	body := strings.Repeat("x", 400)
	_, _, err := s.Put("u", strings.NewReader(body), 400, sumOf(strings.Repeat("y", 400)))
	if !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("a wrong digest: err = %v, want ErrDigestMismatch", err)
	}
	if names := stagedNames(t, s); len(names) != 0 {
		t.Fatalf("left behind: %v", names)
	}
	st, release, err := s.Put("u", strings.NewReader(body), 400, sumOf(body))
	if err != nil {
		t.Fatalf("the same bytes with their digest, in the room the refused ones held: %v", err)
	}
	defer release()
	if st.SHA256 != digest([]byte(body)) {
		t.Fatalf("staged %+v", st)
	}

	for name, want := range map[string][]byte{"none": nil, "too short": sumOf("x")[:31]} {
		unread := &eofReader{r: strings.NewReader("abc")}
		if _, _, err := roomyStage(t).Put("u", unread, 3, want); !errors.Is(err, ErrNoDigest) || unread.read {
			t.Errorf("%s: err = %v, body read = %v; want ErrNoDigest before any read", name, err, unread.read)
		}
	}
}

func TestReceiveReservesSpaceAgainstConcurrentUploads(t *testing.T) {
	stubStatfs(t, 1000, 1200)
	s := &Stage{Dir: t.TempDir(), MinFree: 0.5}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, drop, err := s.Receive("owner", "survival", "a", pr, -1)
		if err == nil {
			drop()
		}
		done <- err
	}()
	if _, err := pw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Put("u", strings.NewReader("x"), 1, sumOf("x")); !errors.Is(err, ErrStageFull) {
		t.Fatalf("a second upload took the stream's reservation: %v", err)
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_, drop, err := s.Put("u", strings.NewReader("x"), 1, sumOf("x"))
	if err != nil {
		t.Fatalf("reservation was not released: %v", err)
	}
	drop()
}
