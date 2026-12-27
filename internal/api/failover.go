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
	Name         string          `json:"name"`
	DesiredState string          `json:"desiredState"`
	Backup       *FailoverBackup `json:"backup"`
	OnlyOlder    bool            `json:"onlyOlder"`
	// Retiring servers stay on the lost node, because their removal deletes the volume that may hold more than the backup.
	Retiring  bool                   `json:"retiring"`
	Operation *distributed.Operation `json:"operation"`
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

// failoverServer says what a failover would restore for a server on the lost node.
func (a *API) failoverServer(ctx context.Context, p distributed.PlacedServer) (FailoverServer, error) {
	s := FailoverServer{Name: p.Name, DesiredState: p.DesiredState, Operation: p.Operation}
	rec, err := a.Repo.ServerByName(ctx, p.Name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return s, err
	}
	if rec.leaving() {
		s.Retiring = true
		return s, nil
	}
	b, err := a.Repo.LatestWorldCopy(ctx, p.Name)
	if errors.Is(err, ErrNotFound) {
		s.OnlyOlder = errors.Is(err, errOnlyReplacedCopies)
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.Backup = &FailoverBackup{ID: b.ID, CreatedAt: b.CreatedAt, SizeBytes: b.SizeBytes, Reason: b.Reason}
	return s, nil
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
		s, err := a.failoverServer(r.Context(), p)
		if err != nil {
			writeError(w, r, err)
			return
		}
		plan.Servers = append(plan.Servers, s)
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

// failoverTimeout bounds a started failover, which goes on when its request is cut off.
const failoverTimeout = 2 * time.Minute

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
		writeError(w, r, targetNodeError(err))
		return
	}
	placed, err := a.Distribution.ServersOn(r.Context(), node)
	if err != nil {
		writeError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), failoverTimeout)
	defer cancel()
	p := principalFromContext(ctx)
	by := a.auditRecord(r, AuditEntry{Actor: auditActor(p), ActorUserID: p.UserID})
	res, err := a.failOver(ctx, node, body.TargetNode, by, placed)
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

// failOver preserves existing operations and skips every server whose failover cannot begin.
func (a *API) failOver(ctx context.Context, node, target string, by AuditEntry, placed []distributed.PlacedServer) (FailoverResult, error) {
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
		op, skip := a.beginServerFailover(ctx, p.Name, node, target)
		if skip != nil {
			res.Skipped = append(res.Skipped, *skip)
			continue
		}
		res.Operations = append(res.Operations, op)
		a.auditServerFailover(ctx, by, p.Name, node, target)
	}
	// A node removed from the cluster has no UID and nothing left to fence.
	if len(res.Operations) > 0 && lost.UID != "" {
		task, err := a.ensureFence(ctx, node, by.Actor)
		res.FenceTask = task
		if err != nil {
			res.FenceError = err.Error()
		}
	}
	return res, nil
}

// auditServerFailover records the move under the server's name, for the person or task named in by.
func (a *API) auditServerFailover(ctx context.Context, by AuditEntry, server, node, target string) {
	by.Action, by.ServerName = "server.failover", server
	by.Payload = auditPayload(map[string]any{"from_node": node, "target_node": target})
	a.writeAudit(ctx, by)
}

// beginServerFailover restores a server from its latest intact backup, or returns why the server stays on the lost node.
func (a *API) beginServerFailover(ctx context.Context, name, node, target string) (distributed.Operation, *FailoverSkip) {
	skip := func(reason string, err error) (distributed.Operation, *FailoverSkip) {
		s := &FailoverSkip{Name: name, Reason: reason}
		if err != nil {
			s.Error = err.Error()
		}
		return distributed.Operation{}, s
	}
	rec, err := a.Repo.ServerByName(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return skip("unknown_server", nil)
	}
	if err != nil {
		return skip("failed", fmt.Errorf("read the server: %w", err))
	}
	if rec.leaving() {
		return skip("retiring", nil)
	}
	b, err := a.Repo.LatestWorldCopy(ctx, name)
	switch {
	case errors.Is(err, errOnlyReplacedCopies):
		return skip("only_older_backups", nil)
	case errors.Is(err, ErrNotFound):
		return skip("no_backup", nil)
	case err != nil:
		return skip("failed", fmt.Errorf("read its backups: %w", err))
	}
	if err := a.Repo.HoldBackup(ctx, b.ID, a.now().Add(restoreHold)); err != nil {
		return skip("failed", fmt.Errorf("keep its latest backup: %w", err))
	}
	op, err := a.Distribution.BeginFailover(ctx, name, target, rec.OwnerID, archivetransfer.Receipt{Ref: b.BackupRef, Size: b.SizeBytes, SHA256: b.SHA256})
	if err != nil {
		return skip("failed", err)
	}
	log.Printf("api: failover of %s from %s to %s started (backup %s)", name, node, target, b.ID)
	return op, nil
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
	reserved, ok := a.fenceLimiter().reserve(node, fenceRetry)
	if !ok {
		return nil, nil
	}
	task, err := a.NodeControl.Start(ctx, nodecontrol.Request{Action: nodecontrol.ActionFence, Name: node, ConfirmMaintenance: true}, actor)
	if errors.Is(err, nodecontrol.ErrBusy) {
		a.fenceLimiter().release(node, reserved)
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

type failoverState struct {
	once       sync.Once
	fences     *cooldownLimiter
	replicas   *cooldownLimiter
	leftBehind *cooldownLimiter
	mu         sync.Mutex
	lostSeen   map[string]time.Time
	suspended  bool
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

func (a *API) leftBehindLimiter() *cooldownLimiter {
	a.failover.once.Do(a.initFailoverState)
	return a.failover.leftBehind
}

func (a *API) initFailoverState() {
	a.failover.fences = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	a.failover.replicas = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	a.failover.leftBehind = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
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
		loss := lost[node]
		if lostWithOthers(node, lost) {
			if !loss.Fenced {
				together = append(together, node)
			}
			continue
		}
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
		log.Printf("api: automatic failover is suspended for %s: another node went offline within %v, which can also mean that this controller lost its network",
			strings.Join(nodes, ", "), lostTogether)
	}
	a.failover.suspended = suspended
}

const leftBehindRetry = 5 * time.Minute

// mayBegin spaces the attempts for a server whose failover could not begin before its node was fenced for the others.
func (a *API) mayBegin(server string, loss distributed.Loss) bool {
	if !loss.Fenced {
		return true
	}
	_, ok := a.leftBehindLimiter().reserve(server, leftBehindRetry)
	return ok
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
		s, err := a.failoverServer(ctx, p)
		if err != nil {
			return err
		}
		if s.Backup != nil && a.mayBegin(p.Name, loss) {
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
	res, err := a.failOver(ctx, node, target, AuditEntry{Actor: failoverActor, Source: failoverActor}, due)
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
		if errors.Is(err, ErrNotFound) || (err == nil && rec.leaving()) {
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
		switch err := start(ctx, c.Name); {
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
	ahead := copied && newest.CreatedAt.After(a.now())
	if copied && !ahead && a.now().Sub(newest.CreatedAt) < every {
		return false, nil
	}
	if c.Live {
		return true, nil
	}
	changed, err := a.Repo.WorldChangedAt(ctx, c.Name)
	return !copied || ahead || newest.CreatedAt.Before(changed), err
}

// ReplicaBackuper copies the world of a server that is stopped or frozen.
type ReplicaBackuper interface {
	BackupReplica(ctx context.Context, serverName, formerOwner string) error
}

var errNoReplicaSource = errors.New("the world has no volume to copy")

func (a *API) startReplicaLive(ctx context.Context, name string) error {
	return a.startLiveBackup(ctx, name, backupjob.ReasonReplica)
}

func (a *API) startReplicaAtRest(ctx context.Context, name string) error {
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
	owner, err := a.lockedWorldOwner(ctx, name)
	if err != nil {
		return err
	}
	return b.BackupReplica(ctx, name, owner)
}
