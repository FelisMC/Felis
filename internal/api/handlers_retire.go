package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
)

// Retirement records intent and stops the server; the reaper later archives and releases or deletes it.

// retireRequest requires the server ID as typed confirmation.
type retireRequest struct {
	Confirm string `json:"confirm"`
	Delete  bool   `json:"delete"`
	// WorldLost confirms that a world on a lost node is deleted without an archive.
	WorldLost bool `json:"world_lost"`
}

// WorldLoss records which deletion may remove a world that cannot be archived because its node is lost.
type WorldLoss interface {
	CheckWorldLost(ctx context.Context, server string) error
	ConfirmWorldLost(ctx context.Context, server string, requestedAt time.Time) error
	WorldLossConfirmed(ctx context.Context, server string, requestedAt time.Time) (bool, error)
}

// ErrRemovalStarted means the reaper is already deleting the world, so its request cannot be cancelled.
var ErrRemovalStarted = errors.New("the removal of the server has started")

var errServerRetiring = newError(http.StatusConflict, "server_retiring",
	"this server is being given up, archived after a long idle time or deleted; a pending request can be cancelled until the removal starts")

var errServerProtected = newError(http.StatusConflict, "server_protected",
	"this server is protected; the platform Owner has to turn its protection off first")

var errRemovalStarted = newError(http.StatusConflict, "removal_started",
	"the removal has started and can no longer be cancelled; if the world was archived, restore it from its archive once the removal has finished")

// deletionShielded reports whether only the protection keeps an administrator from deleting the server or cancelling its deletion.
func deletionShielded(p *Principal, rec *ServerRecord) bool {
	return p.IsAdmin() && !canDeleteServer(p, rec)
}

// retireServer admits everyone who could give the server up without its protection; the handlers answer for the protection.
func (a *API) retireServer(w http.ResponseWriter, r *http.Request) (*ServerRecord, bool) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return nil, false
	}
	rec, err := a.Repo.ServerByName(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	unprotected := *rec
	unprotected.Protected = false
	if !canReleaseServer(principalFromContext(r.Context()), &unprotected) {
		writeError(w, r, errForbidden)
		return nil, false
	}
	return rec, true
}

func (a *API) mayConfirmWorldLoss(w http.ResponseWriter, r *http.Request, req retireRequest) bool {
	switch {
	case !principalFromContext(r.Context()).IsOwner():
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "only the platform Owner can confirm that a world is lost"))
	case !req.Delete || a.WorldLoss == nil:
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "world_lost requires delete and a distributed deployment"))
	default:
		return true
	}
	return false
}

// stopForRetirement repeats the stop in a distributed deployment, where a failover may have started the server since desired was read.
func (a *API) stopForRetirement(ctx context.Context, name, desired string) error {
	if a.Distribution == nil && desired == string(v1alpha1.DesiredStopped) {
		return nil
	}
	if err := a.keepStopped(ctx, name); err != nil {
		return err
	}
	return a.Cluster.SetDesiredState(ctx, name, v1alpha1.DesiredStopped)
}

// keepStopped makes a failover in progress leave the server stopped.
func (a *API) keepStopped(ctx context.Context, name string) error {
	if a.Distribution == nil {
		return nil
	}
	return a.Distribution.KeepStopped(ctx, name)
}

// handleRetire refuses reaper-exempt system servers because the reaper cannot complete their retirement.
func (a *API) handleRetire(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.retireServer(w, r)
	if !ok {
		return
	}
	p := principalFromContext(r.Context())
	var req retireRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if req.Delete && deletionShielded(p, rec) {
		writeError(w, r, errServerProtected)
		return
	}
	if req.Delete && !canDeleteServer(p, rec) {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "only an administrator can delete a server"))
		return
	}
	if rec.Program && !req.Delete {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a program is deleted; it cannot be given up for others to claim"))
		return
	}
	if req.WorldLost && !a.mayConfirmWorldLoss(w, r, req) {
		return
	}
	if !req.Delete && !a.requireCommunityMode(w, r) {
		return
	}
	if !req.Delete && rec.Protected {
		writeError(w, r, errServerProtected)
		return
	}
	if req.Confirm != rec.Name {
		writeError(w, r, newError(http.StatusBadRequest, "confirm_mismatch",
			"type the server's ID to confirm"))
		return
	}
	if req.Delete && !a.entryDoesNotTarget(w, r, rec.Name) {
		return
	}

	info, err := a.Cluster.GetServer(r.Context(), rec.Name)
	switch {
	case errors.Is(err, ErrNotFound):
		// A manually deleted CR can leave its PVC behind; archiving that unguarded volume requires operator intervention.
		switch exists, err := a.Cluster.WorldVolumeExists(r.Context(), rec.Name); {
		case err != nil:
			writeError(w, r, err)
			return
		case exists:
			writeError(w, r, newError(http.StatusConflict, "world_volume_orphaned",
				"this server's MinecraftServer is gone but its world volume remains; archive and remove the volume by hand first"))
			return
		}
		info = nil
	case err != nil:
		writeLookupError(w, r, err)
		return
	case info.ReaperExempt:
		writeError(w, r, newError(http.StatusConflict, "system_server",
			"a system server cannot be given up or deleted"))
		return
	}
	confirmLoss := req.WorldLost && info != nil
	if confirmLoss {
		if err := a.WorldLoss.CheckWorldLost(r.Context(), rec.Name); err != nil {
			writeFailoverError(w, r, err)
			return
		}
	}
	// Stop before recording retirement so failed stops leave no pending request; the reaper repeats the stop before archival.
	if info != nil {
		if err := a.stopForRetirement(r.Context(), rec.Name, info.DesiredState); err != nil {
			writeLookupError(w, r, err)
			return
		}
	}
	st, err := a.Repo.RequestRetire(r.Context(), rec.Name, rec.OwnerID, req.Delete, rec.Protected)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}

	var lossErr error
	if confirmLoss {
		lossErr = a.WorldLoss.ConfirmWorldLost(r.Context(), rec.Name, st.RequestedAt)
	}

	action := "server.release"
	if req.Delete {
		action = "server.delete"
	}
	payload := map[string]any{}
	if rec.OwnerID != "" {
		payload["owner_id"] = rec.OwnerID
	}
	if confirmLoss && lossErr == nil {
		payload["world_lost"] = true
	}
	a.auditDetail(r, action, rec.Name, payload)
	if lossErr != nil {
		writeFailoverError(w, r, lossErr)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"name": rec.Name, "retiring": st})
}

// handleCancelRetire leaves the server stopped; only staff can cancel a deletion request.
func (a *API) handleCancelRetire(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.retireServer(w, r)
	if !ok {
		return
	}
	p := principalFromContext(r.Context())
	if deletionShielded(p, rec) {
		writeError(w, r, errServerProtected)
		return
	}
	pending := rec.Retire != nil
	switch err := a.Repo.CancelRetire(r.Context(), rec.Name, canDeleteServer(p, rec)); {
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusForbidden, "forbidden",
			"only an administrator can cancel the deletion of a server"))
		return
	case errors.Is(err, ErrRemovalStarted):
		writeError(w, r, errRemovalStarted)
		return
	case err != nil:
		writeLookupError(w, r, err)
		return
	}
	if pending {
		a.audit(r, "server.retire_cancel", rec.Name)
	}
	w.WriteHeader(http.StatusNoContent)
}

// retireStatus adds whether the loss of the world is confirmed for this deletion.
func (a *API) retireStatus(ctx context.Context, name string, st *RetireState) (*RetireState, error) {
	if st == nil || !st.Delete || a.WorldLoss == nil {
		return st, nil
	}
	lost, err := a.WorldLoss.WorldLossConfirmed(ctx, name, st.RequestedAt)
	if err != nil {
		return nil, err
	}
	out := *st
	out.WorldLost = lost
	return &out, nil
}
