package software

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

// proxyPause is how long requests go directly after the proxy could not be reached.
const proxyPause = time.Minute

type proxyTransport struct {
	proxied, direct http.RoundTripper
	// resumeAt is the Unix time in nanoseconds from which the proxy is tried again.
	resumeAt atomic.Int64
}

// ProxyTransport sends requests through proxy and directly when that fails; a nil proxy gives the default transport.
func ProxyTransport(proxy *url.URL) http.RoundTripper {
	if proxy == nil {
		return http.DefaultTransport
	}
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	proxied := direct.Clone()
	proxied.Proxy = http.ProxyURL(proxy)
	proxied.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	return &proxyTransport{proxied: proxied, direct: direct}
}

func (t *proxyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if time.Now().UnixNano() < t.resumeAt.Load() {
		return t.direct.RoundTrip(req)
	}
	resp, err := t.proxied.RoundTrip(req)
	if err == nil || req.Context().Err() != nil {
		return resp, err
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "proxyconnect" {
		t.resumeAt.Store(time.Now().Add(proxyPause).UnixNano())
	}
	resp, directErr := t.direct.RoundTrip(req)
	if directErr != nil {
		return nil, errors.Join(err, directErr)
	}
	return resp, nil
}
