package backupjob

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"time"

	"felis.lolicon.best/internal/backup"
)

// ConfirmedKey names the platform setting that lists the backups of running servers whose copy is confirmed.
const ConfirmedKey = "live_backups_confirmed"

// WithConfirmed adds id to the stored list, which keeps every id for as long as its Job can run.
func WithConfirmed(stored []byte, id string, now time.Time) ([]byte, error) {
	var confirmed map[string]time.Time
	if json.Unmarshal(stored, &confirmed) != nil || confirmed == nil {
		confirmed = map[string]time.Time{}
	}
	maps.DeleteFunc(confirmed, func(_ string, at time.Time) bool { return now.Sub(at) > backup.MaxJobDeadline })
	confirmed[id] = now
	return json.Marshal(confirmed)
}

// Confirmed reports whether the copy behind the backup id is confirmed.
func Confirmed(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM platform_settings WHERE key = $1 AND value ? $2)`, ConfirmedKey, id).Scan(&ok)
	return ok, err
}
