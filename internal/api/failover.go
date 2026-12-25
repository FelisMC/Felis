package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/nodecontrol"
)

// Automatic failover requires a live controller and leaves nodes that went offline together alone to avoid reacting to controller network loss.

const failoverPolicyKey = "failover_policy"

// lostTogether is how close two losses lie when the network of the controller may be their common cause.
const lostTogether = time.Hour

type FailoverPolicy struct {
	Automatic    bool `json:"automatic"`
	AfterMinutes int  `json:"afterMinutes"`
	// ReplicaMinutes=0 disables replicas.
	ReplicaMinutes int `json:"replicaMinutes"`
}

var defaultFailoverPolicy = FailoverPolicy{AfterMinutes: 15, ReplicaMinutes: 60}

func (p FailoverPolicy) valid() bool {
	return p.AfterMinutes >= 10 && p.AfterMinutes <= 1440 &&
		(p.ReplicaMinutes == 0 || (p.ReplicaMinutes >= 15 && p.ReplicaMinutes <= 1440))
}

type failoverPolicyView struct {
	FailoverPolicy
	Revision string `json:"revision"`
	Managed  bool   `json:"managed"`
}

func (a *API) readFailoverPolicy(ctx context.Context) (failoverPolicyView, []byte, error) {
	view := failoverPolicyView{FailoverPolicy: defaultFailoverPolicy}
	raw, err := a.Repo.GetSetting(ctx, failoverPolicyKey)
	switch {
	case errors.Is(err, ErrNotFound):
		raw = nil
	case err != nil:
		return view, nil, err
	default:
		if err := json.Unmarshal(raw, &view.FailoverPolicy); err != nil {
			return view, nil, err
		}
		if !view.valid() {
			return view, nil, errors.New("invalid persisted failover policy")
		}
		view.Managed = true
	}
	view.Revision = revisionOf(view.FailoverPolicy)
	return view, raw, nil
}

func (a *API) handleGetFailoverPolicy(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readFailoverPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetFailoverPolicy(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body struct {
		FailoverPolicy
		Revision string `json:"revision"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !body.valid() {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"automatic failover waits 10–1440 minutes, and replicas run every 15–1440 minutes or not at all"))
		return
	}
	current, expected, err := a.readFailoverPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != current.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "the failover setting changed; reload before saving"))
		return
	}
	raw, _ := json.Marshal(body.FailoverPolicy)
	if err := a.Repo.CompareAndSetSetting(r.Context(), failoverPolicyKey, expected, raw); err != nil {
		writeError(w, r, err)
		return
	}
	a.audit(r, "platform.failover_policy", "platform")
	view, _, err := a.readFailoverPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type FailoverBackup struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	SizeBytes int64     `json:"sizeBytes"`
	Reason    string    `json:"reason"`
}

type FailoverServer struct {
	Name         string                 `json:"name"`
	DesiredState string                 `json:"desiredState"`
	Backup       *FailoverBackup        `json:"backup"`
	Operation    *distributed.Operation `json:"operation"`
}

type FailoverPlan struct {
	Node      string           `json:"node"`
	Lost      bool             `json:"lost"`
	Fenced    bool             `json:"fenced"`
	LostSince *time.Time       `json:"lostSince"`
	Servers   []FailoverServer `json:"servers"`
	Targets   []string         `json:"targets"`
}

func validNode(name string) bool {
	return nodecontrol.Request{Action: nodecontrol.ActionFence, Name: name, ConfirmMaintenance: true}.Validate() == nil
}

// failoverPlanBase offers only the targets that a failover accepts.
func (a *API) failoverPlanBase(ctx context.Context, node string) (FailoverPlan, error) {
	plan := FailoverPlan{Node: node, Servers: []FailoverServer{}, Targets: []string{}}
	nodes, err := a.Distribution.Nodes(ctx)
	if err != nil {
		return plan, err
	}
	found := false
	for _, n := range nodes {
		if n.Name == node {
			found, plan.Fenced, plan.LostSince = true, n.Fenced, n.LostSince
		} else if n.Ready && a.Distribution.ValidateNode(ctx, n.Name) == nil {
			plan.Targets = append(plan.Targets, n.Name)
		}
	}
	if !found {
		return plan, newError(http.StatusNotFound, "not_found", "no such node")
	}
	_, err = a.Distribution.LostNode(ctx, node)
	plan.Lost = err == nil
	if errors.Is(err, distributed.ErrNodeNotLost) {
		return plan, nil
	}
	return plan, err
}

func (a *API) latestFailoverBackup(ctx context.Context, serverName string) (*FailoverBackup, error) {
	b, err := a.Repo.LatestWorldCopy(ctx, serverName)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &FailoverBackup{ID: b.ID, CreatedAt: b.CreatedAt, SizeBytes: b.SizeBytes, Reason: b.Reason}, nil
}

func (a *API) handleFailoverPlan(w http.ResponseWriter, r *http.Request) {
	if !a.distributedReady(w, r) {
		return
	}
	node := r.PathValue("node")
	if !validNode(node) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_node", "invalid node name"))
		return
	}
	plan, err := a.failoverPlanBase(r.Context(), node)
	if err != nil {
		writeError(w, r, err)
		return
	}
	placed, err := a.Distribution.ServersOn(r.Context(), node)
	if err != nil {
		writeError(w, r, err)
		return
	}
	for _, p := range placed {
		backup, err := a.latestFailoverBackup(r.Context(), p.Name)
		if err != nil {
			writeError(w, r, err)
			return
		}
		plan.Servers = append(plan.Servers, FailoverServer{
			Name: p.Name, DesiredState: p.DesiredState, Operation: p.Operation, Backup: backup,
		})
	}
	writeJSON(w, http.StatusOK, plan)
}

type FailoverSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Error  string `json:"error,omitempty"`
}

type FailoverResult struct {
	Operations []distributed.Operation `json:"operations"`
	Skipped    []FailoverSkip          `json:"skipped"`
	// FenceError records a failed fence-task submission; background work retries it.
	FenceTask  *nodecontrol.Task `json:"fenceTask,omitempty"`
	FenceError string            `json:"fenceError,omitempty"`
}

func (a *API) handleFailover(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.distributedReady(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	node := r.PathValue("node")
	if !validNode(node) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_node", "invalid node name"))
		return
	}
	var body struct {
		TargetNode string `json:"targetNode"`
		Confirm    string `json:"confirm"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Confirm != node {
		writeError(w, r, newError(http.StatusBadRequest, "confirm_mismatch", "type the node's name to confirm the failover"))
		return
	}
	if err := a.Distribution.ValidateNode(r.Context(), body.TargetNode); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_node", "%v", err))
		return
	}
	placed, err := a.Distribution.ServersOn(r.Context(), node)
	if err != nil {
		writeError(w, r, err)
		return
	}
	res, err := a.failOver(r.Context(), node, body.TargetNode, auditActor(principalFromContext(r.Context())), placed)
	if err != nil {
		writeFailoverError(w, r, err)
		return
	}
	a.auditDetail(r, "platform.node.failover", node,
		map[string]any{"target": body.TargetNode, "operations": len(res.Operations), "skipped": res.Skipped})
	writeJSON(w, http.StatusAccepted, res)
}

func writeFailoverError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, distributed.ErrNodeNotLost) {
		writeError(w, r, newError(http.StatusConflict, "node_not_lost", "%v", err))
		return
	}
	writeMigrationError(w, r, err)
}

// failOver preserves existing operations and skips servers without an intact backup or an admissible target.
func (a *API) failOver(ctx context.Context, node, target, actor string, placed []distributed.PlacedServer) (FailoverResult, error) {
	res := FailoverResult{Operations: []distributed.Operation{}, Skipped: []FailoverSkip{}}
	lost, err := a.Distribution.LostNode(ctx, node)
	if err != nil {
		return res, err
	}
	for _, p := range placed {
		if op := p.Operation; op != nil && op.Kind == distributed.KindFailover && op.State != distributed.OpStateFailed {
			res.Operations = append(res.Operations, *op)
			continue
		}
		rec, err := a.Repo.ServerByName(ctx, p.Name)
		if errors.Is(err, ErrNotFound) {
			res.Skipped = append(res.Skipped, FailoverSkip{Name: p.Name, Reason: "unknown_server"})
			continue
		} else if err != nil {
			return res, err
		}
		b, err := a.Repo.LatestWorldCopy(ctx, p.Name)
		if errors.Is(err, ErrNotFound) {
			res.Skipped = append(res.Skipped, FailoverSkip{Name: p.Name, Reason: "no_backup"})
			continue
		} else if err != nil {
			return res, err
		}
		if err := a.Repo.HoldBackup(ctx, b.ID, a.now().Add(restoreHold)); err != nil {
			return res, err
		}
		op, err := a.Distribution.BeginFailover(ctx, p.Name, target, rec.OwnerID, archivetransfer.Receipt{Ref: b.BackupRef, Size: b.SizeBytes, SHA256: b.SHA256})
		if err != nil {
			res.Skipped = append(res.Skipped, FailoverSkip{Name: p.Name, Reason: "failed", Error: err.Error()})
			continue
		}
		log.Printf("api: failover of %s from %s to %s started by %s (backup %s)", p.Name, node, target, actor, b.ID)
		res.Operations = append(res.Operations, op)
	}
	// A node removed from the cluster has no UID and nothing left to fence.
	if len(res.Operations) > 0 && lost.UID != "" {
		task, err := a.ensureFence(ctx, node, actor)
		res.FenceTask = task
		if err != nil {
			res.FenceError = err.Error()
		}
	}
	return res, nil
}

const fenceRetry = 2 * time.Minute

var errNoNodeControl = errors.New("felis-api has no Kubernetes access, so the node cannot be fenced; the failover waits")

// ensureFence suppresses concurrent or recent fence requests within fenceRetry.
func (a *API) ensureFence(ctx context.Context, node, actor string) (*nodecontrol.Task, error) {
	if a.NodeControl == nil {
		return nil, errNoNodeControl
	}
	tasks, err := a.NodeControl.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if t.State == nodecontrol.TaskStateRunning && t.Request.Action == nodecontrol.ActionFence && t.Request.Name == node {
			return nil, nil
		}
	}
	if _, ok := a.fenceLimiter().reserve(node, fenceRetry); !ok {
		return nil, nil
	}
	task, err := a.NodeControl.Start(ctx, nodecontrol.Request{Action: nodecontrol.ActionFence, Name: node, ConfirmMaintenance: true}, actor)
	if err != nil {
		return nil, err
	}
	return &task, nil
}

type failoverState struct {
	once      sync.Once
	fences    *cooldownLimiter
	replicas  *cooldownLimiter
	mu        sync.Mutex
	lostSeen  map[string]time.Time
	suspended bool
}

// watchLost reports how long this API has watched each node stay lost, on the monotonic clock so a stepped wall clock cannot shorten the wait.
func (a *API) watchLost(lost map[string]distributed.Loss) map[string]time.Duration {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	now := a.now()
	seen := make(map[string]time.Time, len(lost))
	watched := make(map[string]time.Duration, len(lost))
	for node := range lost {
		first, ok := a.failover.lostSeen[node]
		if !ok {
			first = now
		}
		seen[node], watched[node] = first, now.Sub(first)
	}
	a.failover.lostSeen = seen
	return watched
}

func (a *API) fenceLimiter() *cooldownLimiter {
	a.failover.once.Do(a.initFailoverState)
	return a.failover.fences
}

func (a *API) replicaLimiter() *cooldownLimiter {
	a.failover.once.Do(a.initFailoverState)
	return a.failover.replicas
}

func (a *API) initFailoverState() {
	a.failover.fences = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	a.failover.replicas = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
}

const (
	failoverActor = "failover"
	replicaAction = "backup.replica"
)

// FailoverTick runs every background task independently and joins their errors.
func (a *API) FailoverTick(ctx context.Context) error {
	if a.Distribution == nil {
		return nil
	}
	var errs []error
	pending, err := a.Distribution.FencePending(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("list the fences failovers wait on: %w", err))
	}
	for _, node := range pending {
		if _, err := a.ensureFence(ctx, node, failoverActor); err != nil {
			errs = append(errs, fmt.Errorf("fence %s: %w", node, err))
		}
	}
	policy, _, err := a.readFailoverPolicy(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if policy.Automatic {
		if err := a.autoFailover(ctx, policy.FailoverPolicy); err != nil {
			errs = append(errs, err)
		}
	} else {
		a.watchLost(nil)
	}
	if policy.ReplicaMinutes > 0 {
		if err := a.startReplica(ctx, time.Duration(policy.ReplicaMinutes)*time.Minute); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// autoFailover leaves failed server failovers for manual intervention to avoid automatic retry loops.
func (a *API) autoFailover(ctx context.Context, policy FailoverPolicy) error {
	lost, controllerUp, err := a.Distribution.LostNodes(ctx)
	if err != nil {
		return err
	}
	watched := a.watchLost(lost)
	if !controllerUp {
		return nil
	}
	wait := time.Duration(policy.AfterMinutes) * time.Minute
	var together []string
	var errs []error
	for _, node := range slices.Sorted(maps.Keys(lost)) {
		if lostWithOthers(node, lost) {
			together = append(together, node)
			continue
		}
		loss := lost[node]
		if watched[node] < wait || (!loss.Since.IsZero() && a.now().Sub(loss.Since) < wait) {
			continue
		}
		if err := a.failOverLost(ctx, node, loss); err != nil {
			errs = append(errs, fmt.Errorf("automatic failover of %s: %w", node, err))
		}
	}
	a.noteFailoverSuspended(together)
	return errors.Join(errs...)
}

// lostWithOthers reports whether another node still in the cluster went offline at about the same time as node.
func lostWithOthers(node string, lost map[string]distributed.Loss) bool {
	own := lost[node]
	if own.Removed {
		return false
	}
	for name, other := range lost {
		if name == node || other.Removed {
			continue
		}
		if own.Since.IsZero() || other.Since.IsZero() || other.Since.Sub(own.Since).Abs() <= lostTogether {
			return true
		}
	}
	return false
}

func (a *API) noteFailoverSuspended(nodes []string) {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	suspended := len(nodes) > 0
	if suspended && !a.failover.suspended {
		log.Printf("api: automatic failover is suspended for %s: they went offline within %v of each other, which can also mean that this controller lost its network",
			strings.Join(nodes, ", "), lostTogether)
	}
	a.failover.suspended = suspended
}

func (a *API) failOverLost(ctx context.Context, node string, loss distributed.Loss) error {
	placed, err := a.Distribution.ServersOn(ctx, node)
	if err != nil {
		return err
	}
	var due []distributed.PlacedServer
	for _, p := range placed {
		abandoned := !p.AbandonedAt.IsZero() && (loss.Removed || p.AbandonedAt.After(loss.Since))
		if abandoned || (p.Operation != nil && p.Operation.Kind == distributed.KindFailover) {
			continue
		}
		b, err := a.latestFailoverBackup(ctx, p.Name)
		if err != nil {
			return err
		}
		if b != nil {
			due = append(due, p)
		}
	}
	if len(due) == 0 {
		return nil
	}
	target, err := a.Distribution.FailoverTarget(ctx)
	if err != nil {
		return err
	}
	res, err := a.failOver(ctx, node, target, failoverActor, due)
	if err != nil {
		return err
	}
	for _, s := range res.Skipped {
		err = errors.Join(err, fmt.Errorf("%s: %s %s", s.Name, s.Reason, s.Error))
	}
	if len(res.Operations) == 0 {
		return err
	}
	log.Printf("api: automatic failover of %s to %s: %d started, %d skipped", node, target, len(res.Operations), len(res.Skipped))
	a.writeAudit(ctx, AuditEntry{Actor: failoverActor, Source: failoverActor, Action: "platform.node.failover", ServerName: node,
		Payload: auditPayload(map[string]any{"target": target, "automatic": true, "operations": len(res.Operations), "skipped": res.Skipped})})
	return err
}

// startReplica starts at most one per tick and waits behind all running backup and restore Jobs.
func (a *API) startReplica(ctx context.Context, every time.Duration) error {
	if jobs, ok := a.JobStatus.(WorldJobCounter); ok {
		if n, err := jobs.RunningWorldJobs(ctx); err != nil || n > 0 {
			return err
		}
	}
	candidates, err := a.Distribution.ReplicaCandidates(ctx)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		if !a.replicaLimiter().allowed(c.Name, every) {
			continue
		}
		rec, err := a.Repo.ServerByName(ctx, c.Name)
		if errors.Is(err, ErrNotFound) || (err == nil && rec.Retire != nil) {
			continue
		} else if err != nil {
			return err
		}
		if due, err := a.replicaDue(ctx, c, every); err != nil {
			return err
		} else if !due {
			continue
		}
		start := a.startReplicaAtRest
		if c.Live {
			start = a.startReplicaLive
		}
		var busy *MaintenanceBusyError
		switch err := start(ctx, c.Name, rec.OwnerID); {
		case err == nil:
		case errors.Is(err, ErrNotRunning), errors.Is(err, ErrNotStopped), errors.As(err, &busy), errors.Is(err, ErrMaintenanceInProgress), errors.Is(err, errLiveBackupUnavailable):
			continue
		case errors.Is(err, errLiveBackupConsole), errors.Is(err, errNoReplicaSource):
			a.replicaLimiter().record(c.Name)
			continue
		default:
			a.replicaLimiter().record(c.Name)
			return fmt.Errorf("start the replica of %s: %w", c.Name, err)
		}
		a.replicaLimiter().record(c.Name)
		log.Printf("api: started the replica of %s", c.Name)
		a.writeAudit(ctx, AuditEntry{Actor: failoverActor, Source: failoverActor, Action: replicaAction, ServerName: c.Name,
			Payload: auditPayload(map[string]any{"live": c.Live})})
		return nil
	}
	return nil
}

// replicaDue asks for a copy of a world at rest only when its current owner has none or it changed since the newest one.
func (a *API) replicaDue(ctx context.Context, c distributed.ReplicaCandidate, every time.Duration) (bool, error) {
	newest, err := a.Repo.LatestWorldCopy(ctx, c.Name)
	copied := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	if copied && a.now().Sub(newest.CreatedAt) < every {
		return false, nil
	}
	if c.Live {
		return true, nil
	}
	changed, err := a.Repo.WorldChangedAt(ctx, c.Name)
	return !copied || newest.CreatedAt.Before(changed), err
}

// ReplicaBackuper copies the world of a server that is stopped or frozen.
type ReplicaBackuper interface {
	BackupReplica(ctx context.Context, serverName, formerOwner string) error
}

var errNoReplicaSource = errors.New("the world has no volume to copy")

func (a *API) startReplicaLive(ctx context.Context, name, owner string) error {
	return a.startLiveBackup(ctx, name, owner, backupjob.ReasonReplica)
}

func (a *API) startReplicaAtRest(ctx context.Context, name, owner string) error {
	b, ok := a.Backuper.(ReplicaBackuper)
	if !ok {
		return errNoReplicaSource
	}
	exists, err := a.Cluster.WorldVolumeExists(ctx, name)
	if err != nil {
		return err
	}
	if !exists {
		return errNoReplicaSource
	}
	lock, err := a.Cluster.AcquireMaintenance(ctx, name, maintenance.KindBackup)
	if err != nil {
		return err
	}
	defer a.releaseMaintenance(ctx, name, lock)
	return b.BackupReplica(ctx, name, owner)
}
