package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"felis.lolicon.best/internal/maintenance"
)

// maintenanceError phrases what holds the world; the panel's maintenanceBusy.ts matches these words.
func maintenanceError(err error, notStopped string) error {
	var busy *MaintenanceBusyError
	switch {
	case errors.As(err, &busy) && busy.Kind == maintenance.KindMigration:
		return newError(http.StatusConflict, "maintenance_in_progress",
			"this server's migration or failover has not ended; wait for it, or retry or abandon it if it failed")
	case errors.As(err, &busy):
		return newError(http.StatusConflict, "maintenance_in_progress",
			"%s is running on this server's world; retry once it finishes", maintenanceLabel(busy.Kind))
	case errors.Is(err, ErrMaintenanceInProgress):
		return newError(http.StatusConflict, "maintenance_in_progress",
			"another operation is running on this server's world; retry once it finishes")
	case errors.Is(err, ErrNotStopped):
		return newError(http.StatusConflict, "not_stopped", "%s", notStopped)
	}
	return err
}

// besidesBackup clears the refusal of a backup, which leaves everything on a running server open but its files and its saving.
func besidesBackup(err error) error {
	var busy *MaintenanceBusyError
	if errors.As(err, &busy) && busy.Kind == maintenance.KindBackup {
		return nil
	}
	return err
}

func maintenanceLabel(kind string) string {
	switch kind {
	case maintenance.KindRestore:
		return "a restore"
	case maintenance.KindBackup:
		return "a backup"
	case maintenance.KindFileWrite:
		return "a file write"
	case maintenance.KindConfigWrite:
		return "a settings save"
	case maintenance.KindExport:
		return "a world export or file download"
	case maintenance.KindReap:
		return "the idle-world reaper"
	case maintenance.KindAssignment:
		return "a change of owner"
	}
	return "another operation"
}

func detachedCleanupCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// lockWorld returns a release callback detached from ctx so client disconnects cannot strand the admission lock.
func (a *API) lockWorld(ctx context.Context, name, kind, notStopped string) (func(), error) {
	lock, err := a.Cluster.AcquireMaintenance(ctx, name, kind)
	if err != nil {
		return nil, maintenanceError(err, notStopped)
	}
	return func() { a.releaseMaintenance(ctx, name, lock) }, nil
}

func (a *API) acquireWorld(w http.ResponseWriter, r *http.Request, name, kind, notStopped string) (func(), bool) {
	release, err := a.lockWorld(r.Context(), name, kind, notStopped)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	return release, true
}

// lockedWorldOwner is for callers that hold the world's lock, which a change of owner takes as well.
func (a *API) lockedWorldOwner(ctx context.Context, name string) (string, error) {
	rec, err := a.managedServerRecord(ctx, name)
	if err != nil {
		return "", err
	}
	return rec.OwnerID, nil
}

// WithFileWorld runs a write of the platform itself under the locks a user's file write takes.
func (a *API) WithFileWorld(ctx context.Context, name string, write func(context.Context) error) error {
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return err
	}
	if serverIsRunning(*info) {
		if err := a.Cluster.CheckFileAccess(ctx, name); err != nil {
			return err
		}
		return write(ctx)
	}
	lock, err := a.Cluster.AcquireMaintenance(ctx, name, maintenance.KindFileWrite)
	if err != nil {
		return err
	}
	defer a.releaseMaintenance(ctx, name, lock)
	return write(ctx)
}

func (a *API) releaseMaintenance(ctx context.Context, name, lock string) {
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	if err := a.Cluster.ReleaseMaintenance(ctx, name, lock); err != nil {
		log.Printf("api: release the maintenance lock on %s: %v (it lapses after %s)", name, err, maintenance.Grace)
	}
}

type authServerKey struct{}

type authServerSnapshot struct {
	ownerID   string
	claimedAt *time.Time
	protected bool
	action    ServerAction
}

func withAuthorizedServer(ctx context.Context, rec *ServerRecord) context.Context {
	return withAuthorizedServerAction(ctx, rec, ActionManage)
}

func withAuthorizedServerAction(ctx context.Context, rec *ServerRecord, action ServerAction) context.Context {
	var claimedAt *time.Time
	if rec.ClaimedAt != nil {
		t := *rec.ClaimedAt
		claimedAt = &t
	}
	return context.WithValue(ctx, authServerKey{}, authServerSnapshot{
		ownerID:   rec.OwnerID,
		claimedAt: claimedAt,
		protected: rec.Protected,
		action:    action,
	})
}

func sameClaimedAt(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// authorizedServer checks the current record of a server against the principal and server snapshot in ctx.
func (a *API) authorizedServer(ctx context.Context, name string) (*ServerRecord, error) {
	p := principalFromContext(ctx)
	cur, err := a.managedServerRecord(ctx, name)
	if err != nil {
		return nil, err
	}
	action := ActionManage
	snap, hasSnap := ctx.Value(authServerKey{}).(authServerSnapshot)
	if hasSnap {
		action = snap.action
	}
	allowed, collabRole, err := a.checkServerAccess(ctx, p, name, cur, action)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errForbidden
	}
	if hasSnap && (p == nil || (!p.IsAdmin() && collabRole == "")) {
		if cur.OwnerID != snap.ownerID || !sameClaimedAt(cur.ClaimedAt, snap.claimedAt) {
			return nil, errForbidden
		}
	}
	return cur, nil
}

func (a *API) recheckAuthorizedServer(w http.ResponseWriter, r *http.Request, name string) (*ServerRecord, bool) {
	cur, err := a.authorizedServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	return cur, true
}

func (a *API) lockFileWorld(ctx context.Context, name, kind, notStopped string) (func(), error) {
	if _, err := a.authorizedServer(ctx, name); err != nil {
		return nil, err
	}
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return nil, err
	}
	release := func() {}
	if serverIsRunning(*info) {
		err = maintenanceError(a.Cluster.CheckFileAccess(ctx, name), notStopped)
	} else {
		release, err = a.lockWorld(ctx, name, kind, notStopped)
	}
	if err != nil {
		return nil, err
	}
	if _, err := a.authorizedServer(ctx, name); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (a *API) acquireFileWorld(w http.ResponseWriter, r *http.Request, name, kind, notStopped string) (func(), bool) {
	release, err := a.lockFileWorld(r.Context(), name, kind, notStopped)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	return release, true
}
