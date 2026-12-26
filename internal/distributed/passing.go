package distributed

import (
	"errors"
	"net"
	"net/http"
	"time"

	"felis.lolicon.best/internal/backup"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// passingError marks an error of the archive service or the database, which can end by itself.
type passingError struct{ error }

func (e passingError) Unwrap() error { return e.error }

// passing reports an error that can end by itself; a damaged archive never does.
func passing(err error) bool {
	if errors.Is(err, backup.ErrCorrupt) {
		return false
	}
	var marked passingError
	var network net.Error
	if errors.As(err, &marked) || errors.As(err, &network) {
		return true
	}
	var status apierrors.APIStatus
	return errors.As(err, &status) &&
		(status.Status().Code >= http.StatusInternalServerError || status.Status().Code == http.StatusTooManyRequests)
}

// mayPass reports whether an operation can still outlast its passing errors, which it does for nodePatience.
func (m *Manager) mayPass(id string, err error) bool {
	if !passing(err) {
		return false
	}
	since, troubled := m.troubledSince[id]
	if troubled {
		return time.Since(since) < nodePatience
	}
	if m.troubledSince == nil {
		m.troubledSince = map[string]time.Time{}
	}
	m.troubledSince[id] = time.Now()
	return true
}
