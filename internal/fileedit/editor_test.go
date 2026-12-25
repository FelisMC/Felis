package fileedit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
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
