package api

import (
	"net/http"
	"time"

	"felis.lolicon.best/internal/dbbackup"
)

type dbBackupView struct {
	Last          *dbbackup.Status `json:"last"`
	Stale         bool             `json:"stale"`
	MaxAgeSeconds int64            `json:"max_age_seconds"`
}

// handleGetDBBackup treats only missing keys as no backup; store errors remain failures.
func (a *API) handleGetDBBackup(w http.ResponseWriter, r *http.Request) {
	st, err := recordedDBBackup(r.Context(), a.Repo)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var installed time.Time
	if a.InstalledAt != nil {
		installed = a.InstalledAt(r.Context())
	}
	view := dbBackupView{
		Last:          st,
		Stale:         dbbackup.DailyMissed(st, installed, a.now()),
		MaxAgeSeconds: int64(dbbackup.StaleAfter.Seconds()),
	}
	if st != nil {
		st.DailyAt = st.Daily()
	}
	writeJSON(w, http.StatusOK, view)
}
