package artifactcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"felis.lolicon.best/internal/software"
)

// origin stands in for a download host and counts how often each file was downloaded.
type origin struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]*int32
	// gate, when set, holds every response until it is closed.
	gate chan struct{}
}

func newOrigin(t *testing.T) *origin {
	o := &origin{files: map[string][]byte{}, hits: map[string]*int32{}}
	o.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		body, ok := o.files[r.URL.Path]
		n := o.hits[r.URL.Path]
		gate := o.gate
		o.mu.Unlock()
		if n != nil {
			atomic.AddInt32(n, 1)
		}
		if gate != nil {
			<-gate
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(o.srv.Close)
	return o
}

func (o *origin) put(path string, body []byte) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.files[path] = body
	var n int32
	o.hits[path] = &n
	return o.srv.URL + path
}

func (o *origin) count(path string) int32 { return atomic.LoadInt32(o.hits[path]) }

func sha256Of(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func newCache(t *testing.T, o *origin) (*Cache, http.Handler) {
	host := strings.TrimPrefix(o.srv.URL, "https://")
	c := &Cache{
		Dir:      t.TempDir(),
		Upstream: o.srv.Client(),
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Allow:    func(h string) bool { return h == host },
	}
	return c, c
}

func fetchVia(h http.Handler, src, algo, digest string) *httptest.ResponseRecorder {
	return fetchCtx(context.Background(), h, src, algo, digest)
}

func fetchCtx(ctx context.Context, h http.Handler, src, algo, digest string) *httptest.ResponseRecorder {
	q := url.Values{"url": {src}, "algo": {algo}, "digest": {digest}}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/fetch?"+q.Encode(), nil).WithContext(ctx))
	return w
}

// interruptedFetch asks the cache for a file and disconnects once the download host has the request.
func interruptedFetch(t *testing.T, o *origin, h http.Handler, path, digest string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fetchCtx(ctx, h, o.srv.URL+path, software.SHA256, digest)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for o.count(path) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the download of %s never started", path)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct{ Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return e.Error
}

func TestCacheDownloadsEachFileOnce(t *testing.T) {
	o := newOrigin(t)
	body := []byte("paper-1.21.4-232.jar contents")
	src := o.put("/v1/objects/paper.jar", body)
	_, h := newCache(t, o)

	gate := make(chan struct{})
	o.mu.Lock()
	o.gate = gate
	o.mu.Unlock()
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 5)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = fetchVia(h, src, software.SHA256, sha256Of(body))
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(gate)
	wg.Wait()
	o.mu.Lock()
	o.gate = nil
	o.mu.Unlock()
	for i := 0; i < 5; i++ {
		results = append(results, fetchVia(h, src, software.SHA256, sha256Of(body)))
	}
	for i, w := range results {
		if w.Code != http.StatusOK || w.Body.String() != string(body) {
			t.Fatalf("request %d = %d %q", i, w.Code, w.Body.String())
		}
	}
	if n := o.count("/v1/objects/paper.jar"); n != 1 {
		t.Errorf("upstream served the file %d times, want once", n)
	}
	if got := results[len(results)-1].Header().Get("X-Felis-Cache"); got != "hit" {
		t.Errorf("later request X-Felis-Cache = %q, want hit", got)
	}
}

func TestRetriedStartRejoinsItsInterruptedDownload(t *testing.T) {
	o := newOrigin(t)
	body := []byte("paper-1.21.4-232.jar contents")
	src := o.put("/paper.jar", body)
	_, h := newCache(t, o)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	o.mu.Lock()
	o.gate = gate
	o.mu.Unlock()

	interruptedFetch(t, o, h, "/paper.jar", sha256Of(body))
	retried := make(chan *httptest.ResponseRecorder, 1)
	go func() { retried <- fetchVia(h, src, software.SHA256, sha256Of(body)) }()
	time.Sleep(100 * time.Millisecond)
	release()

	if w := <-retried; w.Code != http.StatusOK || w.Body.String() != string(body) {
		t.Fatalf("retry = %d %q, want the file", w.Code, w.Body.String())
	}
	if n := o.count("/paper.jar"); n != 1 {
		t.Errorf("upstream served the file %d times, want the first download to continue", n)
	}
}

func TestAbandonedDownloadsFreeTheirSlots(t *testing.T) {
	o := newOrigin(t)
	gate := make(chan struct{})
	// Opens after the cache directory is removed, so no held download writes into it meanwhile.
	t.Cleanup(func() { close(gate) })
	c, h := newCache(t, o)
	c.AbandonAfter = 50 * time.Millisecond
	c.SlotWait = 5 * time.Second
	c.MaxPerSource = DefaultParallel + 1
	o.mu.Lock()
	o.gate = gate
	o.mu.Unlock()

	for i := range DefaultParallel {
		path := fmt.Sprintf("/abandoned-%d.jar", i)
		o.put(path, []byte(path))
		interruptedFetch(t, o, h, path, sha256Of([]byte(path)))
	}
	o.mu.Lock()
	o.gate = nil
	o.mu.Unlock()

	body := []byte("wanted")
	if w := fetchVia(h, o.put("/wanted.jar", body), software.SHA256, sha256Of(body)); w.Code != http.StatusOK {
		t.Fatalf("download after %d abandoned ones = %d %s, want 200", DefaultParallel, w.Code, w.Body.String())
	}
}

func TestCacheKeepsOnlyContentMatchingTheDigest(t *testing.T) {
	o := newOrigin(t)
	real := []byte("the real jar")
	src := o.put("/jar", []byte("something else"))
	_, h := newCache(t, o)

	w := fetchVia(h, src, software.SHA256, sha256Of(real))
	if w.Code != http.StatusBadGateway || errCode(t, w) != "digest_mismatch" {
		t.Fatalf("mismatching content = %d %s, want 502 digest_mismatch", w.Code, w.Body.String())
	}
	o.put("/jar", real)
	w = fetchVia(h, src, software.SHA256, sha256Of(real))
	if w.Code != http.StatusOK || w.Body.String() != string(real) {
		t.Fatalf("after upstream recovered = %d %q", w.Code, w.Body.String())
	}
}

func TestCacheOnlyDownloadsFromAllowedHosts(t *testing.T) {
	o := newOrigin(t)
	_, h := newCache(t, o)
	body := []byte("x")
	for _, tc := range []struct {
		src    string
		status int
		code   string
	}{
		{"https://evil.example.net/x.jar", http.StatusForbidden, "host_not_allowed"},
		{"http://" + strings.TrimPrefix(o.srv.URL, "https://") + "/x.jar", http.StatusBadRequest, "bad_url"},
		{"https://user:pw@" + strings.TrimPrefix(o.srv.URL, "https://") + "/x.jar", http.StatusBadRequest, "bad_url"},
		{"file:///etc/passwd", http.StatusBadRequest, "bad_url"},
	} {
		w := fetchVia(h, tc.src, software.SHA256, sha256Of(body))
		if w.Code != tc.status || errCode(t, w) != tc.code {
			t.Errorf("%s = %d %s, want %d %s", tc.src, w.Code, w.Body.String(), tc.status, tc.code)
		}
	}

	// Both redirect targets answer with the right bytes, so only the redirect rule can refuse them.
	serve := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	offList := httptest.NewTLSServer(serve)
	defer offList.Close()
	plain := httptest.NewServer(serve)
	defer plain.Close()
	plainHost := strings.TrimPrefix(plain.URL, "http://")
	for _, target := range []string{offList.URL + "/x.jar", plain.URL + "/x.jar"} {
		redirect := httptest.NewTLSServer(http.RedirectHandler(target, http.StatusFound))
		host := strings.TrimPrefix(redirect.URL, "https://")
		c := &Cache{Dir: t.TempDir(), Upstream: redirect.Client(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Allow: func(h string) bool { return h == host || h == plainHost }}
		if w := fetchVia(c, redirect.URL+"/x.jar", software.SHA256, sha256Of(body)); w.Code != http.StatusBadGateway {
			t.Errorf("redirect to %s = %d %s, want 502", target, w.Code, w.Body.String())
		}
		redirect.Close()
	}
	for _, h := range []string{"piston-data.mojang.com", "fill-data.papermc.io", "maven.neoforged.net", "cdn.modrinth.com"} {
		if !HostAllowed(h) {
			t.Errorf("%s is an official host and must be allowed", h)
		}
	}
	for _, h := range []string{"evil.example.net", "mojang.com.evil.example.net", "10.43.0.1", "localhost", "piston-data.mojang.com:8443"} {
		if HostAllowed(h) {
			t.Errorf("%s allowed", h)
		}
	}
}

func TestClientChecksEveryByteItself(t *testing.T) {
	o := newOrigin(t)
	body := []byte("fabric-loader-0.19.5.jar")
	src := o.put("/loader.jar", body)
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tampered by the cache"))
	}))
	defer liar.Close()
	f := software.File{Path: "libraries/loader.jar", URL: src, Digest: software.Digest{Algo: software.SHA256, Hex: sha256Of(body)}}
	dest := filepath.Join(t.TempDir(), "loader.jar")
	c := &Client{CacheURL: liar.URL, Direct: o.srv.Client(), Log: io.Discard}
	if err := c.Fetch(context.Background(), f, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); string(got) != string(body) {
		t.Errorf("dest = %q, want the real file", got)
	}
	if n := o.count("/loader.jar"); n != 1 {
		t.Errorf("direct download count = %d, want 1 after the cache lied", n)
	}

	o.put("/loader.jar", []byte("tampered upstream"))
	dest2 := filepath.Join(t.TempDir(), "loader.jar")
	if err := c.Fetch(context.Background(), f, dest2); !errors.Is(err, software.ErrDigestMismatch) {
		t.Errorf("tampered upstream: err = %v, want ErrDigestMismatch", err)
	}
	if _, err := os.Stat(dest2); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a tampered file reached its destination (stat err %v)", err)
	}
}
