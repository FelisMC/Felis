package retention

import (
	"testing"
	"time"
)

func TestAChangedClockHoldsTheRemoval(t *testing.T) {
	const day = 24 * time.Hour
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	last := lastRun{At: start}
	for _, s := range []struct {
		name     string
		at       time.Duration
		unsynced bool
		held     bool
	}{
		{"six hours later", day / 4, false, false},
		{"the clock jumps 60 days ahead", 60 * day, true, true},
		{"two days later the clock is still wrong", 62 * day, true, true},
		{"the clock is set back", day / 2, false, true},
		{"less than a day after that", day, false, true},
		{"a day after that", 3 * day / 2, false, false},
	} {
		last = last.next(start.Add(s.at), s.unsynced)
		if held := !last.HeldSince.IsZero(); held != s.held {
			t.Fatalf("%s: removal held = %t, want %t", s.name, held, s.held)
		}
	}
}
