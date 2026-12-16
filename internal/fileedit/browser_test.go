package fileedit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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
