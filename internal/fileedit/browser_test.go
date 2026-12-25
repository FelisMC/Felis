package fileedit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestBrowserCancellationRevokesToken(t *testing.T) {
	b := &Browser{BaseURL: "http://internal"}
	var started JobParams
	ctx, cancel := context.WithCancel(context.Background())
	p := testParams(OpRead)
	_, err := b.Run(ctx, p, func(_ context.Context, p JobParams) error { started = p; cancel(); return nil })
	if err == nil {
		t.Fatal("cancelled read succeeded")
	}
	r := httptest.NewRequest(http.MethodPost, started.BrowserURL, strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer "+started.BrowserToken)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != http.StatusGone || w.Body.Len() != 0 {
		t.Fatalf("cancelled token returned %d %q, want an empty 410 that ends the worker", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodPost, started.BrowserURL, strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer wrong")
	w = httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("wrong token on a cancelled browser returned %d", w.Code)
	}
}

func TestBrowserServesOthersAfterACallerLeaves(t *testing.T) {
	for name, picked := range map[string]bool{"before the worker connects": false, "while the worker reads": true} {
		t.Run(name, func(t *testing.T) {
			b := &Browser{BaseURL: "http://internal"}
			started := make(chan JobParams, 2)
			start := func(_ context.Context, p JobParams) error { started <- p; return nil }
			post := func(p JobParams, answer string) string {
				r := httptest.NewRequest(http.MethodPost, p.BrowserURL, strings.NewReader(answer))
				r.Header.Set("Authorization", "Bearer "+p.BrowserToken)
				w := httptest.NewRecorder()
				b.ServeHTTP(w, r)
				var command BrowseCommand
				if err := json.Unmarshal(w.Body.Bytes(), &command); err != nil {
					t.Errorf("the worker got %d %q instead of a command", w.Code, w.Body.String())
				}
				return command.ID
			}

			first, second := testParams(OpRead), testParams(OpRead)
			first.OpID, second.OpID = "0000000000000001", "0000000000000002"
			ctx, leave := context.WithCancel(context.Background())
			left := make(chan error, 1)
			go func() { _, err := b.Run(ctx, first, start); left <- err }()
			worker := <-started
			answer := `{}`
			for !picked && !commandQueued(b) {
				time.Sleep(time.Millisecond)
			}
			if picked {
				if id := post(worker, answer); id != first.OpID {
					t.Fatalf("the worker was handed %q", id)
				}
				answer = `{"id":"0000000000000001","result":"first"}`
			}
			leave()
			if err := <-left; !errors.Is(err, context.Canceled) {
				t.Fatalf("the caller that left got %v", err)
			}

			got := make(chan string, 1)
			go func() {
				payload, err := b.Run(context.Background(), second, start)
				if err != nil {
					t.Errorf("the other caller got %v", err)
				}
				got <- string(payload)
			}()
			if id := post(worker, answer); id != second.OpID {
				t.Fatalf("the worker was handed %q", id)
			}
			go func() {
				r := httptest.NewRequest(http.MethodPost, worker.BrowserURL, strings.NewReader(`{"id":"0000000000000002","result":"second"}`))
				r.Header.Set("Authorization", "Bearer "+worker.BrowserToken)
				b.ServeHTTP(httptest.NewRecorder(), r.WithContext(t.Context()))
			}()
			if payload := <-got; payload != `"second"` {
				t.Fatalf("the other caller read %s", payload)
			}
			if len(started) != 0 {
				t.Fatal("a second worker was started")
			}
		})
	}
}

func TestBrowserReplacesAWorkerThatNeverConnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &Browser{BaseURL: "http://internal"}
		starts := 0
		start := func(context.Context, JobParams) error { starts++; return nil }
		ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()
		if _, err := b.Run(ctx, testParams(OpRead), start); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a read without a worker got %v", err)
		}
		if starts != 2 {
			t.Fatalf("%d workers were started within one read's wait, want the dead one replaced once", starts)
		}
	})
}

func TestBrowserReadDoesNotOutliveItsSession(t *testing.T) {
	b := &Browser{BaseURL: "http://internal"}
	p := testParams(OpRead)
	start := func(context.Context, JobParams) error { return nil }
	s, err := b.session(context.Background(), p, start)
	if err != nil {
		t.Fatal(err)
	}
	defer s.timer.Stop()
	s.commands <- BrowseCommand{ID: "unread"}
	close(s.done)
	for range 64 {
		got := make(chan error, 1)
		go func() { _, err := b.exchange(context.Background(), p, start); got <- err }()
		select {
		case err := <-got:
			if !errors.Is(err, errBrowserClosed) {
				t.Fatalf("a read on a closed session got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a read still waits after its session closed")
		}
	}
}

func commandQueued(b *Browser) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		if len(s.commands) > 0 {
			return true
		}
	}
	return false
}

func TestBrowserRejectsWrongTokenAndStaleResult(t *testing.T) {
	b := &Browser{BaseURL: "http://internal"}
	p := testParams(OpRead)
	var started JobParams
	s, err := b.session(context.Background(), p, func(_ context.Context, p JobParams) error { started = p; return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer b.close(s)
	for _, header := range []string{"", "Bearer wrong", started.BrowserToken} {
		r := httptest.NewRequest(http.MethodPost, started.BrowserURL, strings.NewReader(`{}`))
		r.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("wrong token returned %d", w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, started.BrowserURL, strings.NewReader(`{"id":"another-read","result":{}}`))
	r.Header.Set("Authorization", "Bearer "+started.BrowserToken)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale result returned %d", w.Code)
	}
}

func TestBrowseRefusesMutation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "keep.txt")
	os.WriteFile(path, []byte("keep"), 0600)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BrowseCommand{ID: "x", Op: OpDelete, Path: "keep.txt"})
	}))
	defer srv.Close()
	if err := Browse(context.Background(), root, srv.URL, "token"); err == nil {
		t.Fatal("worker accepted a write command")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "keep" {
		t.Fatalf("file changed: %q, %v", got, err)
	}
	p := testParams(OpWrite)
	p.BrowserURL = srv.URL
	p.BrowserToken = "token"
	if _, err := FilesJob(p); err == nil {
		t.Fatal("writable browser Job was allowed")
	}
}

func TestBrowseRefusesPaperGlobalPatch(t *testing.T) {
	root := paperGlobalFixture(t, fakePaperGlobal)
	var exchanges atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if exchanges.Add(1) > 1 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(BrowseCommand{ID: "x", Op: OpPaperGlobalPatch})
	}))
	defer srv.Close()
	if err := Browse(context.Background(), root, srv.URL, "token"); err == nil {
		t.Fatal("read-only worker accepted a protected configuration patch")
	}
	p := opParams(OpPaperGlobalPatch)
	p.BrowserURL, p.BrowserToken = srv.URL, "token"
	if _, err := FilesJob(p); err == nil {
		t.Fatal("protected configuration patch used a read-only browser Job")
	}
	content, err := os.ReadFile(filepath.Join(root, secretConfigPath))
	if err != nil || string(content) != fakePaperGlobal {
		t.Fatal("refused browser patch changed the configuration")
	}
}
