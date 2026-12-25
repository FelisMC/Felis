package fileedit

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func appendString(s *Stage, user, server, id string, offset int64, part string) (Session, error) {
	return s.Append(user, server, id, offset, strings.NewReader(part), int64(len(part)), sumOf(part))
}

func readStaged(t *testing.T, s *Stage, id, token string) string {
	t.Helper()
	f, size, err := s.Open(id, token)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(b)) {
		t.Fatalf("Open said %d bytes and served %d", size, len(b))
	}
	return string(b)
}

func TestSessionAnswersItsOwnerOnly(t *testing.T) {
	s := roomyStage(t)
	sess, err := s.Begin("u1", "survival", "a.zip", 4)
	if err != nil {
		t.Fatal(err)
	}
	for name, who := range map[string][2]string{
		"another user":   {"u2", "survival"},
		"another server": {"u1", "creative"},
	} {
		if _, err := s.Status(who[0], who[1], sess.ID); !errors.Is(err, ErrNotStaged) {
			t.Errorf("%s: Status err = %v", name, err)
		}
		if _, err := appendString(s, who[0], who[1], sess.ID, 0, "abcd"); !errors.Is(err, ErrNotStaged) {
			t.Errorf("%s: Append err = %v", name, err)
		}
		if _, err := s.Seal(who[0], who[1], sess.ID); !errors.Is(err, ErrNotStaged) {
			t.Errorf("%s: Seal err = %v", name, err)
		}
		if err := s.Drop(who[0], who[1], sess.ID); !errors.Is(err, ErrNotStaged) {
			t.Errorf("%s: Drop err = %v", name, err)
		}
	}
	if _, err := s.Status("u1", "survival", strings.Repeat("0", 32)); !errors.Is(err, ErrNotStaged) {
		t.Errorf("unknown id: err = %v", err)
	}
	if at, err := s.Status("u1", "survival", sess.ID); err != nil || at.Received != 0 {
		t.Fatalf("the owner's session after the others tried: %+v, %v", at, err)
	}
}

func TestBeginDropsOnlyTheLongestIdleUpload(t *testing.T) {
	s := roomyStage(t)
	start := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	now := start
	s.Now = func() time.Time { return now }
	begin := func(size int64) string {
		t.Helper()
		sess, err := s.Begin("u1", "survival", "a.zip", size)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := appendString(s, "u1", "survival", sess.ID, 0, "a"); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		return sess.ID
	}
	landing, err := s.Seal("u1", "survival", begin(1))
	if err != nil {
		t.Fatal(err)
	}
	var paused []string
	for range MaxSessionsPerUser - 1 {
		paused = append(paused, begin(2))
	}

	now = start.Add(15 * time.Minute)
	if _, err := s.Begin("u1", "survival", "new.zip", 1); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("an upload paused for less than 15 minutes: err = %v, want ErrTooManySessions", err)
	}
	now = start.Add(time.Hour)
	if _, err := s.Begin("u1", "survival", "new.zip", 1); err != nil {
		t.Fatalf("uploads paused for almost an hour still block a new one: %v", err)
	}
	if _, err := s.Status("u1", "survival", paused[0]); !errors.Is(err, ErrNotStaged) {
		t.Errorf("the longest-idle upload: err = %v, want ErrNotStaged", err)
	}
	for _, id := range paused[1:] {
		if at, err := s.Status("u1", "survival", id); err != nil || at.Received != 1 {
			t.Errorf("another paused upload: %+v, %v", at, err)
		}
	}
	if body := readStaged(t, s, landing.ID, landing.Token); body != "a" {
		t.Errorf("the upload being landed holds %q", body)
	}
}

func TestSessionRollsBackAFailedPart(t *testing.T) {
	for name, tc := range map[string]struct {
		body io.Reader
		want error // nil: any other failure
	}{
		"breaks":    {io.MultiReader(strings.NewReader("XY"), errReader{io.ErrUnexpectedEOF}), ErrShortUpload},
		"ends":      {strings.NewReader("XY"), ErrShortUpload},
		"runs long": {strings.NewReader("XYZWV"), nil},
		// Four bytes, as declared, that are not the four the digest was made of.
		"changed on the way": {strings.NewReader("dXfg"), ErrDigestMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			s := roomyStage(t)
			sess, err := s.Begin("u1", "survival", "a.zip", 7)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := appendString(s, "u1", "survival", sess.ID, 0, "abc"); err != nil {
				t.Fatal(err)
			}
			at, err := s.Append("u1", "survival", sess.ID, 3, tc.body, 4, sumOf("defg"))
			kind := tc.want
			if kind == nil {
				kind = ErrShortUpload // must not be it
			}
			if err == nil || errors.Is(err, kind) != (tc.want != nil) || at.Received != 3 || len(at.Parts) != 1 {
				t.Fatalf("%+v, err = %v; want a failure at 3 (%v)", at, err, tc.want)
			}
			info, err := os.Stat(filepath.Join(s.Dir, stagedNames(t, s)[0]))
			if err != nil || info.Size() != 3 {
				t.Fatalf("staged file is %v bytes (%v), want it cut back to 3", info.Size(), err)
			}
			if _, err := appendString(s, "u1", "survival", sess.ID, 3, "defg"); err != nil {
				t.Fatalf("resent part: %v", err)
			}
			st, err := s.Seal("u1", "survival", sess.ID)
			if err != nil || st.SHA256 != digest([]byte("abcdefg")) {
				t.Fatalf("Seal = %+v, %v; want the digest of abcdefg", st, err)
			}
			if body := readStaged(t, s, st.ID, st.Token); body != "abcdefg" {
				t.Fatalf("served %q", body)
			}
		})
	}
}

func TestSessionIsBusyWhileAPartArrives(t *testing.T) {
	s := roomyStage(t)
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	sess, err := s.Begin("u1", "survival", "a.zip", 4)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := s.Append("u1", "survival", sess.ID, 0, pr, 4, sumOf("abcd"))
		done <- err
	}()
	// The write returns once Append is copying, which is after it marked busy.
	if _, err := pw.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := appendString(s, "u1", "survival", sess.ID, 0, "abcd"); !errors.Is(err, ErrUploadBusy) {
		t.Errorf("a second part: err = %v, want ErrUploadBusy", err)
	}
	if _, err := s.Seal("u1", "survival", sess.ID); !errors.Is(err, ErrUploadBusy) {
		t.Errorf("Seal: err = %v, want ErrUploadBusy", err)
	}
	if err := s.Drop("u1", "survival", sess.ID); !errors.Is(err, ErrUploadBusy) {
		t.Errorf("Drop: err = %v, want ErrUploadBusy", err)
	}
	now = now.Add(SessionIdle + time.Hour)
	if n := s.Expire(); n != 0 {
		t.Errorf("Expire dropped %d sessions with a part arriving", n)
	}
	if _, err := pw.Write([]byte("cd")); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatalf("the part in flight: %v", err)
	}
	if _, err := s.Seal("u1", "survival", sess.ID); err != nil {
		t.Fatalf("Seal once the part is in: %v", err)
	}
}
