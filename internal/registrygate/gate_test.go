package registrygate

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type upstreamLog struct {
	mu   sync.Mutex
	seen []string
	auth []string
}

func (u *upstreamLog) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.seen = append(u.seen, r.Method+" "+r.URL.RequestURI())
		u.auth = append(u.auth, r.Header.Get("Authorization"))
		u.mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			w.Header().Set("Location", "/v2/x/blobs/uploads/abc")
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
}

func (u *upstreamLog) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.seen)
}

func newGate(t *testing.T) (*httptest.Server, *upstreamLog) {
	t.Helper()
	up := &upstreamLog{}
	upSrv := httptest.NewServer(up.handler())
	t.Cleanup(upSrv.Close)
	target, _ := url.Parse(upSrv.URL)
	g := New(target, map[string]string{PrincipalPlatform: "plat-secret", PrincipalBuild: "build-secret"}, nil)
	gs := httptest.NewServer(g)
	t.Cleanup(gs.Close)
	return gs, up
}

func do(t *testing.T, srv *httptest.Server, method, path, user, pass string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestAnonymousReadsPassButTheAPIRootChallenges(t *testing.T) {
	gs, up := newGate(t)
	for _, p := range []string{
		"/v2/felis/felis/manifests/v0.1.0",
		"/v2/felis/felis/blobs/sha256:abc",
		"/v2/mirror/trivy-db/manifests/2",
		"/v2/user-uploads/s1/tags/list",
	} {
		for _, m := range []string{http.MethodGet, http.MethodHead} {
			if resp := do(t, gs, m, p, "", ""); resp.StatusCode != http.StatusOK {
				t.Errorf("%s %s anonymous = %d, want 200", m, p, resp.StatusCode)
			}
		}
	}
	// Docker sends credentials on a push only after the API root answers an anonymous call with 401 and Basic.
	resp := do(t, gs, http.MethodGet, "/v2/", "", "")
	if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("anonymous GET /v2/ = %d %q, want 401 Basic challenge", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	if resp := do(t, gs, http.MethodGet, "/v2/", PrincipalBuild, "build-secret"); resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /v2/ = %d, want 200", resp.StatusCode)
	}
	if resp := do(t, gs, http.MethodGet, "/v2/", PrincipalBuild, "wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v2/ with a bad secret = %d, want 401", resp.StatusCode)
	}
	_ = up
}

func TestBuildsCannotListOtherUploads(t *testing.T) {
	gs, up := newGate(t)
	for _, p := range []string{"/v2/_catalog", "/v2/_catalog/", "/v2/_catalog?n=1000", IndexPathPrefix + "user-uploads/s1"} {
		if resp := do(t, gs, http.MethodGet, p, "", ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("anonymous GET %s = %d, want 401", p, resp.StatusCode)
		}
		if resp := do(t, gs, http.MethodGet, p, PrincipalBuild, "build-secret"); resp.StatusCode != http.StatusForbidden {
			t.Errorf("build GET %s = %d, want 403", p, resp.StatusCode)
		}
	}
	if n := up.count(); n != 0 {
		t.Fatalf("%d refused lists reached the registry: %v", n, up.seen)
	}
	if resp := do(t, gs, http.MethodGet, "/v2/_catalog", PrincipalPlatform, "plat-secret"); resp.StatusCode != http.StatusOK {
		t.Fatalf("platform GET /v2/_catalog = %d, want 200", resp.StatusCode)
	}
}

func TestAnUnreadableManifestStopsTheIndex(t *testing.T) {
	root := t.TempDir()
	digest := strings.Repeat("a", 64)
	storage := filepath.Join(root, "docker", "registry", "v2")
	revision := filepath.Join(storage, "repositories", "user-uploads", "s1", "_manifests", "revisions", "sha256", digest)
	// A directory in place of the manifest opens but fails to read, as a faulty disk does.
	for _, dir := range []string{revision, filepath.Join(storage, "blobs", "sha256", digest[:2], digest, "data")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(revision, "link"), []byte("sha256:"+digest), 0o644); err != nil {
		t.Fatal(err)
	}
	if idx, err := ReadIndex(root, "user-uploads/s1"); err == nil {
		t.Fatalf("ReadIndex = %+v, want an error: pruning would delete the platform manifests of this image", idx)
	}
}

func TestAnonymousWritesNeverReachTheRegistry(t *testing.T) {
	gs, up := newGate(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/v2/felis/felis/blobs/uploads/"},
		{http.MethodPut, "/v2/felis/felis/manifests/v0.1.0"},
		{http.MethodPatch, "/v2/user-uploads/s1/blobs/uploads/abc"},
		{http.MethodDelete, "/v2/user-uploads/s1/manifests/sha256:abc"},
	} {
		resp := do(t, gs, c.method, c.path, "", "")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s = %d, want 401", c.method, c.path, resp.StatusCode)
		}
		if resp := do(t, gs, c.method, c.path, PrincipalPlatform, "not-it"); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("bad-secret %s %s = %d, want 401", c.method, c.path, resp.StatusCode)
		}
		if resp := do(t, gs, c.method, c.path, "intruder", "plat-secret"); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("unknown-user %s %s = %d, want 401", c.method, c.path, resp.StatusCode)
		}
	}
	if n := up.count(); n != 0 {
		t.Fatalf("%d refused writes reached the registry: %v", n, up.seen)
	}
}

func TestBuildPrincipalIsFencedOffPlatformRepos(t *testing.T) {
	gs, up := newGate(t)
	for _, p := range []string{
		"/v2/felis/felis/manifests/v0.1.0",
		"/v2/felis/limbo/blobs/uploads/",
		"/v2/felis/manifests/latest",
		"/v2/mirror/trivy-db/manifests/2",
		"/v2/mirror/trivy-java-db/blobs/uploads/abc",
		"/v2/modpacks/pack/manifests/1.0",
		"/v2/builds/felis/manifests/1",
	} {
		for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
			if resp := do(t, gs, m, p, PrincipalBuild, "build-secret"); resp.StatusCode != http.StatusForbidden {
				t.Errorf("build %s %s = %d, want 403", m, p, resp.StatusCode)
			}
		}
	}
	if resp := do(t, gs, http.MethodDelete, "/v2/user-uploads/s1/manifests/sha256:abc", PrincipalBuild, "build-secret"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("build DELETE = %d, want 403", resp.StatusCode)
	}
	if n := up.count(); n != 0 {
		t.Fatalf("%d refused writes reached the registry: %v", n, up.seen)
	}

	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/v2/user-uploads/s1/blobs/uploads/", http.StatusAccepted},
		{http.MethodPatch, "/v2/user-uploads/s1/blobs/uploads/abc", http.StatusOK},
		{http.MethodPut, "/v2/user-uploads/s1/blobs/uploads/abc?digest=sha256:0", http.StatusCreated},
		{http.MethodPut, "/v2/user-uploads/s1/manifests/latest", http.StatusCreated},
	} {
		if resp := do(t, gs, c.method, c.path, PrincipalBuild, "build-secret"); resp.StatusCode != c.want {
			t.Errorf("build %s %s = %d, want %d", c.method, c.path, resp.StatusCode, c.want)
		}
	}
	for i, a := range up.auth {
		if a != "" {
			t.Errorf("request %d (%s) reached the registry with an Authorization header", i, up.seen[i])
		}
	}
}

func TestBuildPrincipalScopedToken(t *testing.T) {
	gs, up := newGate(t)
	exp := time.Now().Add(time.Hour)

	subTok, err := BuildPushToken("build-secret", "user-uploads/sub-1", exp)
	if err != nil {
		t.Fatalf("BuildPushToken: %v", err)
	}
	if resp := do(t, gs, http.MethodPut, "/v2/user-uploads/sub-1/manifests/latest", PrincipalBuild, subTok); resp.StatusCode != http.StatusCreated {
		t.Fatalf("scoped PUT own repo = %d, want 201", resp.StatusCode)
	}
	for _, p := range []string{
		"/v2/user-uploads/sub-2/manifests/latest",
		"/v2/user-uploads/sub-2/blobs/uploads/",
		"/v2/modpacks/pack/manifests/1.0",
		"/v2/felis/felis/manifests/v1",
	} {
		if resp := do(t, gs, http.MethodPut, p, PrincipalBuild, subTok); resp.StatusCode != http.StatusForbidden {
			t.Errorf("scoped PUT %s = %d, want 403", p, resp.StatusCode)
		}
	}

	adminTok, err := BuildPushToken("build-secret", "modpacks/pack", exp)
	if err != nil {
		t.Fatalf("BuildPushToken(admin): %v", err)
	}
	if resp := do(t, gs, http.MethodPut, "/v2/modpacks/pack/manifests/1.0", PrincipalBuild, adminTok); resp.StatusCode != http.StatusCreated {
		t.Fatalf("scoped admin PUT own repo = %d, want 201", resp.StatusCode)
	}
	if resp := do(t, gs, http.MethodPut, "/v2/modpacks/other/manifests/1.0", PrincipalBuild, adminTok); resp.StatusCode != http.StatusForbidden {
		t.Errorf("scoped admin PUT other repo = %d, want 403", resp.StatusCode)
	}

	expiredTok, err := BuildPushToken("build-secret", "user-uploads/sub-1", time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("BuildPushToken(expired): %v", err)
	}
	if resp := do(t, gs, http.MethodPut, "/v2/user-uploads/sub-1/manifests/latest", PrincipalBuild, expiredTok); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expired scoped PUT = %d, want 401", resp.StatusCode)
	}
	if resp := do(t, gs, http.MethodPut, "/v2/user-uploads/sub-1/manifests/latest", PrincipalBuild, subTok+"x"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("tampered scoped PUT = %d, want 401", resp.StatusCode)
	}
	if _, err := BuildPushToken("build-secret", "felis/felis", exp); err == nil {
		t.Error("BuildPushToken accepted reserved repo")
	}
	if n := up.count(); n != 2 {
		t.Fatalf("upstream saw %d requests, want 2: %v", n, up.seen)
	}
}

func TestPlatformPrincipalMayWriteAndDeleteAnything(t *testing.T) {
	gs, _ := newGate(t)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPut, "/v2/felis/felis/manifests/v0.2.0", http.StatusCreated},
		{http.MethodPost, "/v2/mirror/trivy-db/blobs/uploads/", http.StatusAccepted},
		{http.MethodDelete, "/v2/user-uploads/s1/manifests/sha256:abc", http.StatusOK},
	} {
		if resp := do(t, gs, c.method, c.path, PrincipalPlatform, "plat-secret"); resp.StatusCode != c.want {
			t.Errorf("platform %s %s = %d, want %d", c.method, c.path, resp.StatusCode, c.want)
		}
	}
}

func TestPathTricksAreRefusedBeforeAuthorization(t *testing.T) {
	gs, up := newGate(t)
	for _, p := range []string{
		"/v2/user-uploads/../felis/felis/manifests/v1",
		"/v2/user-uploads/./x/manifests/v1",
		"/v2/user-uploads%2F..%2Ffelis/felis/manifests/v1",
		"/v2/user-uploads//felis/manifests/v1",
	} {
		req, _ := http.NewRequest(http.MethodPut, gs.URL, nil)
		req.URL.Opaque = p // send the path exactly as written, no client-side cleaning
		req.SetBasicAuth(PrincipalBuild, "build-secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", p, resp.StatusCode)
		}
	}
	if n := up.count(); n != 0 {
		t.Fatalf("%d crafted paths reached the registry: %v", n, up.seen)
	}
}

func TestMissingTokenFailsClosed(t *testing.T) {
	up := &upstreamLog{}
	upSrv := httptest.NewServer(up.handler())
	defer upSrv.Close()
	target, _ := url.Parse(upSrv.URL)
	gs := httptest.NewServer(New(target, map[string]string{PrincipalBuild: ""}, nil))
	defer gs.Close()
	if resp := do(t, gs, http.MethodPut, "/v2/user-uploads/s1/manifests/latest", PrincipalBuild, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("empty configured token accepted an empty password: %d", resp.StatusCode)
	}
	if resp := do(t, gs, http.MethodGet, "/v2/user-uploads/s1/manifests/latest", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reads must keep working without tokens: %d", resp.StatusCode)
	}
}
