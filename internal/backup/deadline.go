package backup

import "time"

const (
	minJobDeadline = 2 * time.Hour
	// MaxJobDeadline lets a safety snapshot and the restore behind it end within one day.
	MaxJobDeadline = 10 * time.Hour
	// slowestJobRate is the pace in bytes per second that all passes over a world together must at least reach.
	slowestJobRate = 4 << 20
)

// JobDeadline limits a backup or restore Job by the bytes it reads; zero or less is an unknown size.
func JobDeadline(bytes int64) time.Duration {
	if bytes <= 0 {
		return MaxJobDeadline
	}
	return min(max(minJobDeadline, time.Duration(bytes/slowestJobRate)*time.Second), MaxJobDeadline)
}
