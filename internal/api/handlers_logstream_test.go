package api

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

type fakeLogStreamer struct {
	src     io.ReadCloser
	err     error
	calls   int
	gotName string
	gotCtx  context.Context

	// srcFromCtx builds the source from StreamLogs' actual context so cancellation propagation is observable.
	srcFromCtx func(ctx context.Context) io.ReadCloser
}

func (f *fakeLogStreamer) StreamLogs(ctx context.Context, name string) (io.ReadCloser, error) {
	f.calls++
	f.gotName = name
	f.gotCtx = ctx
	if f.err != nil {
		return nil, f.err
	}
	if f.srcFromCtx != nil {
		return f.srcFromCtx(ctx), nil
	}
	return f.src, nil
}

// ctxBlockingReadCloser emits one line, then blocks until the supplied context is cancelled.
type ctxBlockingReadCloser struct {
	ctx       context.Context
	first     []byte
	firstRead chan struct{}
	sentFirst bool
	closed    chan struct{}
}

func (b *ctxBlockingReadCloser) Read(p []byte) (int, error) {
	if !b.sentFirst {
		b.sentFirst = true
		n := copy(p, b.first)
		close(b.firstRead) // signal the relay has begun streaming
		return n, nil
	}
	// No more data until the request context is cancelled (client disconnect).
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *ctxBlockingReadCloser) Close() error {
	close(b.closed)
	return nil
}

// switchExternal is an Authenticator a test can revoke mid-stream.
type switchExternal struct {
	mu  sync.Mutex
	p   *Principal
	err error
}

func (s *switchExternal) Authenticate(*http.Request) (*Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.p, s.err
}

func (s *switchExternal) set(p *Principal, err error) {
	s.mu.Lock()
	s.p, s.err = p, err
	s.mu.Unlock()
}

func shrinkStreamTimers(t *testing.T, recheck, lifetime time.Duration) {
	t.Helper()
	origRecheck, origLife := streamRecheckEvery, streamMaxLifetime
	streamRecheckEvery, streamMaxLifetime = recheck, lifetime
	t.Cleanup(func() { streamRecheckEvery, streamMaxLifetime = origRecheck, origLife })
}
