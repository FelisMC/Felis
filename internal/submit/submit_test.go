package submit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/build"
)

// oneSubmission holds a single row with the compare-and-set rules of the Store interface.
type oneSubmission struct {
	Store
	sub Submission
}

func (s *oneSubmission) GetSubmission(context.Context, string) (*Submission, error) {
	sub := s.sub
	return &sub, nil
}

func (s *oneSubmission) ListSubmissions(context.Context) ([]Submission, error) {
	return []Submission{s.sub}, nil
}

func (s *oneSubmission) ApproveSubmission(_ context.Context, _, _, _, digest string, _ time.Time) (bool, error) {
	if s.sub.Status != StatusPendingReview || s.sub.ContextSHA256 != digest {
		return false, nil
	}
	s.sub.Status = StatusApproved
	return true, nil
}

func (s *oneSubmission) SetContextDigest(_ context.Context, _, digest string, _ time.Time) (bool, error) {
	if s.sub.Status != StatusPendingReview {
		return false, nil
	}
	s.sub.ContextSHA256 = digest
	return true, nil
}

func (s *oneSubmission) ClearContextDigest(context.Context, string) (bool, error) {
	if s.sub.Status != StatusPendingReview {
		return false, nil
	}
	s.sub.ContextSHA256 = ""
	return true, nil
}

func (s *oneSubmission) LinkBuild(context.Context, string, string) error { return nil }

// lostRecord loses the database once an archive is in place.
type lostRecord struct{ *oneSubmission }

func (lostRecord) SetContextDigest(context.Context, string, string, time.Time) (bool, error) {
	return false, errors.New("the database is unreachable")
}

// departingClient disconnects while its approval is stored.
type departingClient struct {
	*oneSubmission
	disconnect context.CancelFunc
}

func (s departingClient) ApproveSubmission(ctx context.Context, id, reviewedBy, imageRef, digest string, at time.Time) (bool, error) {
	s.disconnect()
	return s.oneSubmission.ApproveSubmission(ctx, id, reviewedBy, imageRef, digest, at)
}

type startedBuild struct{}

func (startedBuild) Submit(ctx context.Context, _ build.Request) (*build.Build, error) {
	return &build.Build{ID: "build-1"}, ctx.Err()
}

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func archiveOf(t *testing.T, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestARefusedArchiveKeepsTheStoredOne(t *testing.T) {
	const id = "sub-1"
	stored, refused := archiveOf(t, "Dockerfile", "FROM stored"), archiveOf(t, "mods/pack.jar", "no Dockerfile")
	store := &oneSubmission{sub: Submission{ID: id, SubmittedBy: "player", Status: StatusPendingReview}}
	blobs := &LocalContextStore{Base: t.TempDir(), MinFree: 1e-9}
	m := &Manager{Store: store, Blobs: blobs, MaxContextBytes: 1 << 10}
	if _, err := m.UploadContext(t.Context(), id, "player", bytes.NewReader(stored), int64(len(stored))); err != nil {
		t.Fatal(err)
	}

	if _, err := m.UploadContext(t.Context(), id, "player", bytes.NewReader(refused), int64(len(refused))); !errors.Is(err, build.ErrBadContext) {
		t.Fatalf("upload without a Dockerfile = %v, want ErrBadContext", err)
	}
	left, err := filepath.Glob(filepath.Join(blobs.Base, id, "*"))
	if err != nil || len(left) != 1 {
		t.Fatalf("files after the refusal = %q, %v; want only the stored archive", left, err)
	}
	if got, err := os.ReadFile(left[0]); err != nil || !bytes.Equal(got, stored) || store.sub.ContextSHA256 != digestHex(stored) {
		t.Fatalf("stored archive = %q, %v with digest %s; want the first upload", got, err, store.sub.ContextSHA256)
	}
}

// awaitingReview is a manager with one submission whose archive is uploaded.
func awaitingReview(t *testing.T, id string, archive []byte) (*Manager, *oneSubmission, *LocalContextStore) {
	t.Helper()
	const origin = "http://felis-api.test"
	store := &oneSubmission{sub: Submission{
		ID:          id,
		SubmittedBy: "player",
		ContextRef:  origin + "/api/v1/internal/submissions/" + id + "/context",
		Status:      StatusPendingReview,
	}}
	blobs := &LocalContextStore{Base: t.TempDir(), MinFree: 1e-9}
	m := &Manager{
		Store:           store,
		Builds:          startedBuild{},
		Registry:        "registry.test:5000",
		ContextBaseURL:  origin,
		Blobs:           blobs,
		MaxContextBytes: 1 << 10,
	}
	if _, err := m.UploadContext(t.Context(), id, "player", bytes.NewReader(archive), int64(len(archive))); err != nil {
		t.Fatal(err)
	}
	return m, store, blobs
}

func TestAReplacedArchiveIsNotApprovedUnderItsOldDigest(t *testing.T) {
	const id = "sub-1"
	reviewed, replacement := archiveOf(t, "Dockerfile", "FROM reviewed"), archiveOf(t, "Dockerfile", "FROM replacement")
	m, store, _ := awaitingReview(t, id, reviewed)

	m.Store = lostRecord{store}
	if _, err := m.UploadContext(t.Context(), id, "player", bytes.NewReader(replacement), int64(len(replacement))); err == nil {
		t.Fatal("re-upload without a recorded digest succeeded")
	}
	_, err := m.Approve(t.Context(), id, Reviewer{ID: "admin", Name: "admin"}, digestHex(reviewed))
	if err == nil || store.sub.Status != StatusPendingReview {
		t.Fatalf("approval of a replaced archive = %v with status %s, want a refusal that keeps it pending", err, store.sub.Status)
	}
}

func TestAnApprovalStartsItsBuildAfterTheClientLeft(t *testing.T) {
	const id = "sub-1"
	archive := archiveOf(t, "Dockerfile", "FROM reviewed")
	m, store, _ := awaitingReview(t, id, archive)

	ctx, disconnect := context.WithCancel(t.Context())
	m.Store = departingClient{store, disconnect}
	sub, err := m.Approve(ctx, id, Reviewer{ID: "admin", Name: "admin"}, digestHex(archive))
	if err != nil || sub.BuildID != "build-1" {
		t.Fatalf("approval of a client that left = %+v, %v; want its build started", sub, err)
	}
}

func TestApprovalIsRefusedWhileAReuploadReplacesTheArchive(t *testing.T) {
	const id = "sub-1"
	reviewed, replacement := archiveOf(t, "Dockerfile", "FROM reviewed"), archiveOf(t, "Dockerfile", "FROM replacement")
	admin := Reviewer{ID: "admin", Name: "admin"}
	m, store, blobs := awaitingReview(t, id, reviewed)

	approvals := 0
	blobs.sync = func(f *os.File) error {
		if !strings.HasSuffix(f.Name(), ".tmp") {
			return nil
		}
		approvals++
		if _, err := m.Approve(t.Context(), id, admin, digestHex(reviewed)); !errors.Is(err, ErrContextChanged) {
			t.Errorf("approval during the re-upload = %v, want ErrContextChanged", err)
		}
		if _, err := m.approve(t.Context(), id, admin.Name, m.deriveImageRef(id), digestHex(reviewed), time.Now()); !errors.Is(err, ErrContextChanged) {
			t.Errorf("verdict of an approval that began before the re-upload = %v, want ErrContextChanged", err)
		}
		return nil
	}
	if _, err := m.UploadContext(t.Context(), id, "player", bytes.NewReader(replacement), int64(len(replacement))); err != nil {
		t.Fatalf("re-upload: %v", err)
	}
	if approvals != 1 {
		t.Fatalf("approvals during the re-upload = %d, want 1", approvals)
	}
	stored, err := os.ReadFile(filepath.Join(blobs.Base, id, contextBlobName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, replacement) || store.sub.ContextSHA256 != digestHex(replacement) {
		t.Fatalf("stored archive %q with digest %s, want the re-upload and its digest", stored, store.sub.ContextSHA256)
	}
	if _, err := m.Approve(t.Context(), id, admin, digestHex(replacement)); err != nil {
		t.Fatalf("approval after the re-upload: %v", err)
	}
}
