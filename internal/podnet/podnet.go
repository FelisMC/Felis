// Package podnet connects short-lived Felis pods to felis-api.
package podnet

import (
	"context"
	"net"
	"net/http"
	"time"
)

const (
	// admitWindow covers the delay before the network policy admits a newly started pod on either end.
	admitWindow    = time.Minute
	redialInterval = 500 * time.Millisecond
)

// Client sends over Transport, waits headerTimeout for response headers and never follows a redirect, which would carry the token elsewhere.
func Client(headerTimeout time.Duration) *http.Client {
	t := Transport()
	t.ResponseHeaderTimeout = headerTimeout
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Transport redials failed connections for admitWindow; a request sends nothing until its dial succeeds.
func Transport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		deadline := time.Now().Add(admitWindow)
		for {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err == nil || ctx.Err() != nil || time.Now().After(deadline) {
				return conn, err
			}
			select {
			case <-ctx.Done():
				return nil, err
			case <-time.After(redialInterval):
			}
		}
	}}
}
