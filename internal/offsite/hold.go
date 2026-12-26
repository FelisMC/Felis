package offsite

import (
	"context"
	"errors"
	"time"
)

// defaultRenewEvery keeps the writer record well inside WriterLive while one large object uploads.
const defaultRenewEvery = 15 * time.Minute

// holdLease renews the writer record until release, and cancels the returned context with the WriterError once another host has the bucket.
func (s *Syncer) holdLease(ctx context.Context) (held context.Context, release func()) {
	if s.Lease == nil {
		return ctx, func() {}
	}
	every := s.RenewEvery
	if every <= 0 {
		every = defaultRenewEvery
	}
	held, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-held.Done():
				return
			case <-tick.C:
				s.renewLease(held, cancel)
			}
		}
	}()
	return held, func() {
		cancel(nil)
		<-done
	}
}

func (s *Syncer) renewLease(ctx context.Context, cancel context.CancelCauseFunc) {
	err := s.Lease.Acquire(ctx, s.Bucket, false, s.now())
	var lost *WriterError
	if errors.As(err, &lost) {
		cancel(lost)
		return
	}
	if err != nil && ctx.Err() == nil {
		s.logf("renew this host's writer record: %v", err)
	}
}

// stillWriter fails once this host may no longer write the bucket; a pass that was stopped keeps its own error.
func (s *Syncer) stillWriter(ctx context.Context) error {
	if s.Lease == nil {
		return nil
	}
	if ctx.Err() != nil {
		return lostLease(ctx)
	}
	return s.Lease.Acquire(ctx, s.Bucket, false, s.now())
}

// lostLease returns the WriterError that ended ctx, if one did.
func lostLease(ctx context.Context) error {
	var lost *WriterError
	if errors.As(context.Cause(ctx), &lost) {
		return lost
	}
	return nil
}
