// Package podnet connects short-lived Felis pods to felis-api.
package podnet

import (
	"context"
	"net"
	"net/http"
	"time"
)

const (
	// admitWindow covers the delay before the network policy admits a newly started pod.
	admitWindow    = 30 * time.Second
	redialInterval = 500 * time.Millisecond
)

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
