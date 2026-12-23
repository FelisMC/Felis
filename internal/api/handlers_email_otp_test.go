package api

import (
	"context"
	"sync"
)

// captureMailer records the last code, which production only ever sends by mail.
type captureMailer struct {
	mu          sync.Mutex
	email, code string
	calls       int
	err         error
}

func (m *captureMailer) SendOTP(_ context.Context, email, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.err != nil {
		return m.err
	}
	m.email, m.code = email, code
	return nil
}
