package artifactcache

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
)

// passwordProxy stands in for the operator's proxy; it repeats what comes through a tunnel and records the targets.
type passwordProxy struct {
	mu      sync.Mutex
	targets []string
}

func (p *passwordProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.targets = append(p.targets, r.Host)
	p.mu.Unlock()
	if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != "Basic ZmVsaXM6cCNzcw==" {
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
	_, _ = io.Copy(conn, buffered)
}

func openTunnel(t *testing.T, cache *httptest.Server, target string) (net.Conn, int) {
	t.Helper()
	conn, err := net.Dial("tcp", cache.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	return conn, resp.StatusCode
}

func TestTunnelsLeadOnlyToOfficialHosts(t *testing.T) {
	proxy := &passwordProxy{}
	upstream := httptest.NewServer(proxy)
	t.Cleanup(upstream.Close)
	address, _ := url.Parse(upstream.URL)
	address.User = url.UserPassword("felis", "p#ss")
	cache := httptest.NewServer(&Cache{Dir: t.TempDir(), Proxy: address})
	t.Cleanup(cache.Close)

	for _, target := range []string{
		"api.modrinth.com:80", "api.modrinth.com.example.org:443", "169.254.169.254:443", "felis-api.felis.svc:443", "10.43.0.1:443", "api.modrinth.com",
	} {
		if _, status := openTunnel(t, cache, target); status != http.StatusForbidden {
			t.Errorf("%s answered %d, want 403", target, status)
		}
	}
	if len(proxy.targets) != 0 {
		t.Fatalf("the proxy was asked for %v", proxy.targets)
	}

	conn, status := openTunnel(t, cache, "api.modrinth.com:443")
	if status != http.StatusOK {
		t.Fatalf("the official host answered %d", status)
	}
	_, _ = io.WriteString(conn, "hello")
	got := make([]byte, 5)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "hello" {
		t.Fatalf("read %q, %v", got, err)
	}
	if !slices.Equal(proxy.targets, []string{"api.modrinth.com:443"}) {
		t.Fatalf("the proxy was asked for %v", proxy.targets)
	}
}
