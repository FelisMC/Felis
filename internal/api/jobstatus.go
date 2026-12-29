package api

import (
	"context"
	"net/http"
	"time"
)

type AsyncJob struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	Message    string    `json:"message,omitempty"`
	Dropped    string    `json:"dropped,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	// ThenRestore tracks the safety snapshot's follow-up restore as pending, started or abandoned with a reason.
	ThenRestore       string `json:"then_restore,omitempty"`
	ThenRestoreReason string `json:"then_restore_reason,omitempty"`
	RestoreBackupID   string `json:"restore_backup_id,omitempty"`
	RestoreRef        string `json:"-"`
	Server            string `json:"-"`
	// Scheduled marks the daily backup and those of scheduled tasks, Task only the latter.
	Scheduled bool `json:"scheduled,omitempty"`
	Task      bool `json:"task,omitempty"`
	Replica   bool `json:"-"`
}

type JobStatusReader interface {
	LatestJobs(ctx context.Context, serverName string) ([]AsyncJob, error)
	// RestoreJobs lists restore Jobs and safety snapshots chained to a restore on every server.
	RestoreJobs(ctx context.Context) ([]AsyncJob, error)
}

func (a *API) handleServerJobs(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	name := rec.Name
	if a.JobStatus == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "jobs_unavailable",
			"job status is not configured"))
		return
	}
	jobs, err := a.JobStatus.LatestJobs(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if jobs == nil {
		jobs = []AsyncJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": name, "jobs": jobs})
}
