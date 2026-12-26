package fileedit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// fakeRunner records the rendered JobParams and replays a canned payload as a Pod's output.
type fakeRunner struct {
	calls   int
	got     []JobParams
	payload []byte
	err     error

	started  []JobParams
	startErr error
	ops      []OpState
	opsArgs  [][2]string
	grown    int64
}

func (f *fakeRunner) Start(_ context.Context, p JobParams) error {
	f.started = append(f.started, p)
	return f.startErr
}

func (f *fakeRunner) Ops(_ context.Context, namespace, server string) ([]OpState, error) {
	f.opsArgs = append(f.opsArgs, [2]string{namespace, server})
	return f.ops, f.err
}

func (f *fakeRunner) Abandoned(context.Context, string, string) ([]string, error) { return nil, nil }

func (f *fakeRunner) Deleting(context.Context, string, string) ([]string, error) { return nil, nil }

func (f *fakeRunner) Grown(context.Context, string, string, StorageSample) (int64, error) {
	return f.grown, nil
}

func (f *fakeRunner) Run(_ context.Context, p JobParams) ([]byte, error) {
	f.calls++
	f.got = append(f.got, p)
	return f.payload, f.err
}

func mustPayload(t *testing.T, res Result) []byte {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestUploadsDoNotFillTheRoomOtherOperationsTook(t *testing.T) {
	left, sampledAt := int64(1000), time.Now().Add(-time.Minute)
	r := &fakeRunner{payload: mustPayload(t, Result{Grew: 600})}
	e := &Editor{Runner: r, Config: Config{Image: "img", StorageLeft: func(context.Context, string) StorageSample {
		return StorageSample{Left: &left, At: sampledAt}
	}}}
	ctx := context.Background()
	for range 2 {
		if err := e.Upload(ctx, "survival", "world.dat", UploadSource{Size: 600}, false); err != nil {
			t.Fatal(err)
		}
	}
	if first, second := *r.got[0].StorageLeft, *r.got[1].StorageLeft; first != 1000 || second != 400 {
		t.Fatalf("room for the first upload = %d, for the second = %d; want 1000 and 400", first, second)
	}

	sampledAt = time.Now().Add(time.Minute)
	r.grown = 300
	if _, err := e.StartUpload(ctx, "survival", "world.dat", UploadSource{Size: 600}, false); err != nil {
		t.Fatal(err)
	}
	if room := *r.started[0].StorageLeft; room != 700 {
		t.Fatalf("room beside a running operation of 300 bytes after a new scan = %d, want 700", room)
	}
}

func TestEditorReadRefusesBytesChangedOnTheWay(t *testing.T) {
	for _, tc := range []struct {
		name string
		sent string
	}{
		{"hashed otherwise", hex.EncodeToString(sumOf("motd=hi\n"))},
		{"with no digest", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{payload: mustPayload(t, Result{Content: []byte("motd=ho\n"), SHA256: "abc", ContentSHA256: tc.sent})}
			e := &Editor{Runner: r, Config: Config{Image: "img"}}
			got, sum, err := e.Read(context.Background(), "survival", "server.properties")
			if !errors.Is(err, ErrReadDamaged) || got != nil || sum != "" {
				t.Fatalf("Read = %q, %q, %v; want nothing and ErrReadDamaged", got, sum, err)
			}
		})
	}
}
