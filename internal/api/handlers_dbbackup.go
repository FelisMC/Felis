package api

import (
	"net/http"

	"felis.lolicon.best/internal/dbbackup"
)

type dbBackupView struct {
	Last          *dbbackup.Status `json:"last"`
	Stale         bool             `json:"stale"`
	MaxAgeSeconds int64            `json:"max_age_seconds"`
}

// handleGetDBBackup treats only missing keys as no backup; store errors remain failures.
func (a *API) handleGetDBBackup(w http.ResponseWriter, r *http.Request) {
	view := dbBackupView{Stale: true, MaxAgeSeconds: int64(dbbackup.StaleAfter.Seconds())}
	st, err := recordedDBBackup(r.Context(), a.Repo)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if st == nil {
		writeJSON(w, http.StatusOK, view)
		return
	}
	st.DailyAt = st.Daily()
	view.Last = st
	view.Stale = a.now().Sub(st.DailyAt) > dbbackup.StaleAfter
	writeJSON(w, http.StatusOK, view)
}
