package offsite

import (
	"errors"
	"fmt"

	"felis.lolicon.best/internal/backup"
)

// ErrIncomplete means a fetch brought back everything except the copies its result lists as unreadable.
var ErrIncomplete = errors.New("offsite: some copies in the bucket are missing or damaged")

// damagedError means the content differs from what was recorded, which no retry changes.
type damagedError string

func (e damagedError) Error() string { return string(e) }

func damaged(format string, args ...any) error { return damagedError(fmt.Sprintf(format, args...)) }

func unreadable(err error) bool {
	var d damagedError
	return errors.As(err, &d) || errors.Is(err, ErrAuth) || errors.Is(err, ErrNotFound) || errors.Is(err, backup.ErrCorrupt)
}

// damagedCopy leaves out an object that vanished after it was listed, which the next listing settles.
func damagedCopy(err error) bool { return unreadable(err) && !errors.Is(err, ErrNotFound) }

// FetchProblems separates failures a retry can clear from copies that are missing or damaged for good.
type FetchProblems struct {
	Failures   []string
	Unreadable []string
}

func (p *FetchProblems) note(what string, err error) {
	line := fmt.Sprintf("%s: %v", what, err)
	if unreadable(err) {
		p.Unreadable = append(p.Unreadable, line)
		return
	}
	p.Failures = append(p.Failures, line)
}

func (p *FetchProblems) outcome(things string) error {
	if len(p.Failures) > 0 {
		return fmt.Errorf("%d %s failed; first: %s", len(p.Failures), things, p.Failures[0])
	}
	if len(p.Unreadable) > 0 {
		return fmt.Errorf("%w: %d %s", ErrIncomplete, len(p.Unreadable), things)
	}
	return nil
}
