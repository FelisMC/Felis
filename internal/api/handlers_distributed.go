package api

import (
	"context"
	"errors"
	"net/http"

	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

type Distribution interface {
	Nodes(context.Context) ([]distributed.Node, error)
	ValidateNode(context.Context, string) error
	BeginMigration(context.Context, string, string, string) (distributed.Operation, error)
	Migration(context.Context, string, string) (distributed.Operation, error)
	RetryMigration(context.Context, string, string) (distributed.Operation, error)
	AbortMigration(context.Context, string, string) (distributed.Operation, error)
	LostNode(context.Context, string) (*corev1.Node, error)
	ServersOn(context.Context, string) ([]distributed.PlacedServer, error)
	BeginFailover(ctx context.Context, server, target, owner string, backup archivetransfer.Receipt) (distributed.Operation, error)
	KeepStopped(ctx context.Context, server string) error
	FencePending(context.Context) ([]string, error)
	FailoverTarget(context.Context) (string, error)
	LostNodes(context.Context) (map[string]distributed.Loss, bool, error)
	ReplicaCandidates(context.Context) ([]distributed.ReplicaCandidate, error)
	NeedsArchive(ctx context.Context, ref string) (bool, error)
}

func (a *API) distributedReady(w http.ResponseWriter, r *http.Request) bool {
	if a.Distribution == nil {
		writeError(w, r, newError(503, "distributed_unavailable", "distributed deployment is not configured"))
		return false
	}
	return true
}

func (a *API) handleNodes(w http.ResponseWriter, r *http.Request) {
	if !a.distributedReady(w, r) {
		return
	}
	nodes, err := a.Distribution.Nodes(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (a *API) authorizeMigrationServer(w http.ResponseWriter, r *http.Request, action ServerAction) (*ServerRecord, bool) {
	if err := naming.ValidateServerName(r.PathValue("name")); err != nil {
		writeError(w, r, newError(400, "bad_name", "%v", err))
		return nil, false
	}
	rec, _, ok := a.authorizeServer(w, r, action)
	return rec, ok
}

// migrationTarget admits a node move by an administrator while no node maintenance is running.
func (a *API) migrationTarget(w http.ResponseWriter, r *http.Request) (*ServerRecord, bool) {
	if !a.distributedReady(w, r) {
		return nil, false
	}
	rec, ok := a.authorizeMigrationServer(w, r, ActionAdminDestructive)
	if !ok || a.NodeControl == nil {
		return rec, ok
	}
	if err := NodeMaintenanceGuard(a.NodeControl)(r.Context()); err != nil {
		writeError(w, r, err)
		return nil, false
	}
	return rec, true
}

func (a *API) handleMigration(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.migrationTarget(w, r)
	if !ok {
		return
	}
	if rec.leaving() {
		writeError(w, r, errServerRetiring)
		return
	}
	var body struct {
		TargetNode string `json:"targetNode"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Distribution.ValidateNode(r.Context(), body.TargetNode); err != nil {
		writeError(w, r, targetNodeError(err))
		return
	}
	op, err := a.Distribution.BeginMigration(r.Context(), rec.Name, body.TargetNode, rec.OwnerID)
	if err != nil {
		writeMigrationError(w, r, err)
		return
	}
	a.auditDetail(r, "server.migrate", rec.Name, map[string]any{"target_node": body.TargetNode, "migration": op.ID})
	writeJSON(w, http.StatusAccepted, op)
}

func (a *API) handleMigrationStatus(w http.ResponseWriter, r *http.Request) {
	if !a.distributedReady(w, r) {
		return
	}
	if _, ok := a.authorizeMigrationServer(w, r, ActionOperate); !ok {
		return
	}
	op, err := a.Distribution.Migration(r.Context(), r.PathValue("name"), r.PathValue("id"))
	if err != nil {
		writeMigrationError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, op)
}

func (a *API) handleMigrationRetry(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.migrationTarget(w, r)
	if !ok {
		return
	}
	if rec.leaving() {
		writeError(w, r, errServerRetiring)
		return
	}
	op, err := a.Distribution.RetryMigration(r.Context(), rec.Name, r.PathValue("id"))
	if err != nil {
		writeMigrationError(w, r, err)
		return
	}
	a.auditDetail(r, "server.migrate.retry", rec.Name, map[string]any{"migration": op.ID})
	writeJSON(w, http.StatusAccepted, op)
}

func (a *API) handleMigrationAbort(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.migrationTarget(w, r)
	if !ok {
		return
	}
	op, err := a.Distribution.AbortMigration(r.Context(), rec.Name, r.PathValue("id"))
	if err != nil {
		writeMigrationError(w, r, err)
		return
	}
	a.auditDetail(r, "server.migrate.abort", rec.Name, map[string]any{"migration": op.ID})
	writeJSON(w, http.StatusOK, op)
}

// targetNodeError blames the chosen node only when the cluster answered that it cannot be used.
func targetNodeError(err error) error {
	if errors.Is(err, placement.ErrNotAdmitted) {
		return newError(http.StatusBadRequest, "bad_node", "%v", err)
	}
	return err
}

// worldNodeError maps the state of the node that holds a world, or returns nil for any other error.
func worldNodeError(err error) *apiError {
	switch {
	case errors.Is(err, placement.ErrNodeLost):
		return newError(http.StatusServiceUnavailable, "node_unavailable", nodeOfflineDetail)
	case errors.Is(err, placement.ErrNotAdmitted):
		return newError(http.StatusServiceUnavailable, "node_unavailable", nodeWithheldDetail)
	default:
		return nil
	}
}

func writeMigrationError(w http.ResponseWriter, r *http.Request, err error) {
	var held *distributed.HeldError
	switch {
	case errors.As(err, &held):
		writeError(w, r, maintenanceError(&MaintenanceBusyError{Kind: held.Kind}, ""))
	case errors.Is(err, distributed.ErrArchiveDamaged):
		writeError(w, r, newError(409, "migration_archive_damaged", "%v", err))
	case errors.Is(err, distributed.ErrNotQuiet):
		writeError(w, r, newError(409, "not_stopped", "stop the server completely before moving it"))
	case errors.Is(err, distributed.ErrAttemptEnding):
		writeError(w, r, newError(409, "maintenance_in_progress", "%v", err))
	case errors.Is(err, distributed.ErrBusy):
		writeError(w, r, newError(409, "migration_busy", "%v", err))
	case errors.Is(err, distributed.ErrSettled):
		writeError(w, r, newError(409, "migration_settled", "%v", err))
	case errors.Is(err, distributed.ErrSystemServer):
		writeError(w, r, newError(409, "system_server", "%v", err))
	case errors.Is(err, distributed.ErrSameNode):
		writeError(w, r, newError(400, "bad_node", "%v", err))
	case errors.Is(err, distributed.ErrTargetOffline):
		writeError(w, r, newError(503, "node_unavailable", "%v", err))
	case errors.Is(err, placement.ErrNodeLost), errors.Is(err, placement.ErrNotAdmitted):
		writeError(w, r, worldNodeError(err))
	case errors.Is(err, distributed.ErrNoWorld):
		writeError(w, r, errNoWorldVolume())
	case errors.Is(err, distributed.ErrNotFound), apierrors.IsNotFound(err):
		writeError(w, r, newError(404, "not_found", "%v", err))
	case apierrors.IsConflict(err):
		writeError(w, r, newError(409, "conflict", "retry after refreshing migration status"))
	default:
		writeError(w, r, err)
	}
}
