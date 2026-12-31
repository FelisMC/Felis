package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"felis.lolicon.best/internal/naming"
)

const (
	// scheduleStepTimeout bounds the wait for a command's reply; claimedStale must exceed it.
	scheduleStepTimeout = 4 * time.Minute
	scheduleAnswerAfter = 20 * time.Second
)

func (a *API) scheduleServer(w http.ResponseWriter, r *http.Request) (*ServerRecord, bool) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return nil, false
	}
	rec, _, ok := a.authorizeServerName(w, r, name, ActionManage)
	if !ok {
		return nil, false
	}
	if a.Schedules == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "schedules_unavailable",
			"scheduled tasks are not configured"))
		return nil, false
	}
	return rec, true
}

func scheduleID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, r, newError(http.StatusBadRequest, "bad_id", "invalid schedule id"))
		return 0, false
	}
	return id, true
}

func writeScheduleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrScheduleRunning):
		writeError(w, r, newError(http.StatusConflict, "schedule_running",
			"this schedule is running; try again once the run finishes"))
	case errors.Is(err, ErrScheduleLimit):
		writeError(w, r, newError(http.StatusConflict, "schedule_limit",
			"a server can have at most %d scheduled tasks", maxSchedulesPerServer))
	case errors.Is(err, ErrScheduleChanged):
		writeError(w, r, newError(http.StatusConflict, "schedule_changed",
			"this schedule changed since it was loaded; reload it and try again"))
	default:
		writeLookupError(w, r, err)
	}
}

func (a *API) auditSchedule(r *http.Request, action string, s *Schedule) {
	types := make([]string, len(s.Steps))
	for i, st := range s.Steps {
		types[i] = st.Type
	}
	a.auditDetail(r, action, s.Server, map[string]any{"schedule": s.ID, "steps": types})
}

func (a *API) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.scheduleServer(w, r)
	if !ok {
		return
	}
	list, err := a.Schedules.ListSchedules(r.Context(), rec.Name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if list == nil {
		list = []Schedule{}
	}
	for i := range list {
		list[i].CreatedBy = maskStaffAddress(list[i].CreatedBy)
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": rec.Name, "schedules": list, "limit": maxSchedulesPerServer})
}

func (a *API) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.scheduleServer(w, r)
	if !ok {
		return
	}
	var in scheduleInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	p := principalFromContext(r.Context())
	s := &Schedule{Server: rec.Name, OwnerID: rec.OwnerID, CreatedBy: staffIdentity(p), AuthorID: p.UserID}
	if err := in.applyTo(rec, s, a.now()); err != nil {
		writeError(w, r, err)
		return
	}
	s.NextRunAt = a.firstRun(s)
	if err := a.Schedules.CreateSchedule(r.Context(), s, maxSchedulesPerServer); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	a.auditSchedule(r, "schedule.create", s)
	writeJSON(w, http.StatusCreated, s)
}

// handleUpdateSchedule transfers the schedule to the server's current owner.
func (a *API) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.scheduleServer(w, r)
	if !ok {
		return
	}
	id, ok := scheduleID(w, r)
	if !ok {
		return
	}
	var in scheduleInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	s, err := a.Schedules.GetSchedule(r.Context(), rec.Name, id)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	was := *s
	if err := in.applyTo(rec, s, a.now()); err != nil {
		writeError(w, r, err)
		return
	}
	if !was.Enabled {
		s.RunCount = 0
	}
	if s.Enabled && s.MaxRuns > 0 && s.RunCount >= s.MaxRuns {
		writeError(w, r, badSchedule("this schedule already ran %d times; set max_runs above that or disable it", s.RunCount))
		return
	}
	s.OwnerID, s.AuthorID, s.NextRunAt = rec.OwnerID, principalFromContext(r.Context()).UserID, a.firstRun(s)
	if in.UpdatedAt != nil {
		s.UpdatedAt = *in.UpdatedAt
	}
	if err := a.Schedules.UpdateSchedule(r.Context(), s); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	a.auditSchedule(r, "schedule.update", s)
	a.tellCalledOff(r.Context(), &was, s)
	s.CreatedBy = maskStaffAddress(s.CreatedBy)
	writeJSON(w, http.StatusOK, s)
}

func (a *API) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.scheduleServer(w, r)
	if !ok {
		return
	}
	id, ok := scheduleID(w, r)
	if !ok {
		return
	}
	s, err := a.Schedules.GetSchedule(r.Context(), rec.Name, id)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	if err := a.Schedules.DeleteSchedule(r.Context(), rec.Name, id); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	a.auditSchedule(r, "schedule.delete", s)
	a.tellCalledOff(r.Context(), s, &Schedule{})
	w.WriteHeader(http.StatusNoContent)
}

// handleRunSchedule skips player warnings and keeps the next run, except that a schedule at its last allowed run turns off.
func (a *API) handleRunSchedule(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.scheduleServer(w, r)
	if !ok {
		return
	}
	id, ok := scheduleID(w, r)
	if !ok {
		return
	}
	due, err := a.Schedules.ScheduleToRun(r.Context(), rec.Name, id)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	s := &due.Schedule
	if s.OwnerID != due.ServerOwner {
		writeError(w, r, newError(http.StatusConflict, "schedule_stale",
			"the server has a new owner since this schedule was saved; save it again first"))
		return
	}
	if due.AuthorLostAccess {
		writeError(w, r, newError(http.StatusConflict, "schedule_author_gone",
			"the account that last saved this schedule lost access to the server; save it again first"))
		return
	}
	ctx, now := context.WithoutCancel(r.Context()), a.now()
	claimed, err := a.Schedules.ClaimScheduleRun(ctx, id, nil, nil, now)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !claimed {
		writeScheduleError(w, r, ErrScheduleRunning)
		return
	}
	a.auditSchedule(r, "schedule.run_now", s)
	a.markClaimed(s, now)
	if err := a.beginManualRun(ctx, s); err != nil {
		writeError(w, r, err)
		return
	}
	after, err := a.Schedules.GetSchedule(ctx, rec.Name, id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	after.CreatedBy = maskStaffAddress(after.CreatedBy)
	writeJSON(w, http.StatusAccepted, after)
}

// beginManualRun waits only briefly for the first step, which carries on in the background.
func (a *API) beginManualRun(ctx context.Context, s *Schedule) error {
	id, server := s.ID, s.Server
	// The passes that clear these nodes may run in another replica.
	a.ticks.fullNodes.Clear()
	done := make(chan error, 1)
	go func() {
		err := a.beginStep(ctx, s)
		if err != nil {
			log.Printf("api: schedule %d of %s: %v", id, server, err)
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(scheduleAnswerAfter):
		return nil
	}
}

func (a *API) firstRun(s *Schedule) *time.Time {
	if !s.Enabled {
		return nil
	}
	return s.upcoming(a.now())
}
