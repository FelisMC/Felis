package distributed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/restore"
	"felis.lolicon.best/internal/worldexport"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const MigrationAnnotation = "felis.lolicon.best/migration"

// OpState is a migration's step while it runs, then its outcome.
type OpState string

const (
	OpStateFencing   OpState = "fencing"
	OpStateBackingUp OpState = "backing_up"
	OpStateRestoring OpState = "restoring"
	OpStateSwitching OpState = "switching"

	OpStateSucceeded OpState = "succeeded"
	OpStateFailed    OpState = "failed"
	OpStateAborted   OpState = "aborted"
)

// Admission errors keep HTTP policy in the API layer.
var (
	ErrBusy          = errors.New("another migration or failover of this server is unfinished")
	ErrSettled       = errors.New("this migration or failover has already ended")
	ErrSystemServer  = errors.New("a system server cannot be moved to another node")
	ErrNotQuiet      = errors.New("the server is not fully stopped, or a job still uses its world")
	ErrNotFound      = errors.New("migration not found")
	ErrSameNode      = errors.New("the server is already on that node")
	ErrTargetOffline = errors.New("the target node cannot take the world now")
	ErrNoWorld       = errors.New("the server has no world volume yet; start it once to create it, then retry")
	// ErrAttemptEnding refuses a retry that would write the target world together with the attempt before it.
	ErrAttemptEnding = errors.New("a job of the previous attempt is still running; retry once it has ended")
	// ErrArchiveDamaged leaves aborting as the only way on.
	ErrArchiveDamaged = errors.New("the archive of the world is damaged and the source world cannot be archived again")
)

// HeldError names the maintenance that holds the world.
type HeldError struct{ Kind string }

func (e *HeldError) Error() string { return "world maintenance in progress: " + e.Kind }

func (e *HeldError) Unwrap() error { return ErrNotQuiet }

type Node struct {
	Name         string     `json:"name"`
	Role         string     `json:"role"`
	Ready        bool       `json:"ready"`
	Approved     bool       `json:"approved"`
	Addresses    []string   `json:"addresses"`
	Architecture string     `json:"architecture"`
	K3sVersion   string     `json:"k3sVersion"`
	Fenced       bool       `json:"fenced"`
	LostSince    *time.Time `json:"lostSince,omitempty"`
	// Removed marks a node deleted from the cluster while servers are still placed on it.
	Removed bool `json:"removed,omitempty"`
}

func (m *Manager) Nodes(ctx context.Context) ([]Node, error) {
	var list corev1.NodeList
	if err := m.Client.List(ctx, &list); err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(list.Items))
	for _, n := range list.Items {
		info := Node{Name: n.Name, Role: n.Labels[placement.LabelRole], Ready: placement.Online(&n), Approved: n.Labels[placement.LabelApproved] == "true" && !n.Spec.Unschedulable, Addresses: []string{}, Architecture: n.Status.NodeInfo.Architecture, K3sVersion: n.Status.NodeInfo.KubeletVersion}
		info.Fenced = Fenced(&n)
		if !info.Ready {
			info.LostSince = lostSince(&n)
		}
		for _, a := range n.Status.Addresses {
			if a.Type == corev1.NodeInternalIP || a.Type == corev1.NodeExternalIP {
				info.Addresses = append(info.Addresses, a.Address)
			}
		}
		out = append(out, info)
	}
	removed, err := m.removedNodes(ctx, list.Items)
	if err != nil {
		return nil, err
	}
	for _, name := range removed {
		out = append(out, Node{Name: name, Role: placement.RoleWorker, Addresses: []string{}, Fenced: true, Removed: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ValidateNode requires an online, schedulable controller or approved worker.
func (m *Manager) ValidateNode(ctx context.Context, name string) error {
	var n corev1.Node
	if err := m.Client.Get(ctx, types.NamespacedName{Name: name}, &n); err == nil && (name == m.Controller || n.Labels[placement.LabelRole] == placement.RoleController) {
		if !placement.Admitted(&n, m.Controller) || n.Spec.Unschedulable {
			return fmt.Errorf("%w: controller %q is not online and schedulable", placement.ErrNotAdmitted, name)
		}
		return nil
	}
	return placement.Worker(ctx, m.Client, name)
}

// Operation persists with a non-expiring lock; retries preserve the committed world and retain SourcePVC.
type Operation struct {
	ID         string                  `json:"id"`
	Server     string                  `json:"server"`
	State      OpState                 `json:"state"`
	Stage      OpState                 `json:"stage"`
	SourceNode string                  `json:"sourceNode"`
	TargetNode string                  `json:"targetNode"`
	SourcePVC  string                  `json:"sourcePVC"`
	TargetPVC  string                  `json:"targetPVC"`
	Backup     archivetransfer.Receipt `json:"backup"`
	Owner      string                  `json:"-"`
	Started    time.Time               `json:"started"`
	Updated    time.Time               `json:"updated"`
	Error      string                  `json:"error,omitempty"`
	Switched   bool                    `json:"switched"`
	Attempt    int                     `json:"attempt"`
	Kind       string                  `json:"kind,omitempty"`
	Resume     string                  `json:"resume,omitempty"`
	// Repeated means that a failed restore was already started again without a person.
	Repeated bool `json:"-"`
}

// persistedOperation stores the fields that the public operation view hides.
type persistedOperation struct {
	Operation
	OwnerID  string `json:"ownerId"`
	Repeated bool   `json:"repeated,omitempty"`
}

func (o Operation) encode() ([]byte, error) {
	return json.Marshal(persistedOperation{Operation: o, OwnerID: o.Owner, Repeated: o.Repeated})
}

func (o Operation) Settled() bool {
	return o.State == OpStateSucceeded || o.State == OpStateAborted
}

// retry returns a failed operation to the step it failed in, with new Job names.
func (o *Operation) retry() {
	o.State = o.Stage
	o.Error = ""
	o.Attempt++
	o.Repeated = false
}

// restoreDesired returns the server to the state a failover stopped it from.
func (o *Operation) restoreDesired(s *v1alpha1.MinecraftServer) {
	if o.Resume != "" {
		s.Spec.DesiredState = v1alpha1.DesiredState(o.Resume)
	}
}

func readOperation(s *v1alpha1.MinecraftServer) (Operation, error) {
	var stored persistedOperation
	if s.Annotations[MigrationAnnotation] == "" {
		return Operation{}, ErrNotFound
	}
	if err := json.Unmarshal([]byte(s.Annotations[MigrationAnnotation]), &stored); err != nil {
		return Operation{}, err
	}
	op := stored.Operation
	op.Owner, op.Repeated = stored.OwnerID, stored.Repeated
	return op, nil
}

func (m *Manager) Migration(ctx context.Context, server, id string) (Operation, error) {
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
		return Operation{}, err
	}
	op, err := readOperation(&s)
	if err == nil && id != "" && op.ID != id {
		return Operation{}, ErrNotFound
	}
	return op, err
}

func (m *Manager) quiet(ctx context.Context, s *v1alpha1.MinecraftServer, own ...string) error {
	if s.Spec.DesiredState != v1alpha1.DesiredStopped || s.Status.Phase != v1alpha1.PhaseStopped || s.Status.Ready {
		return ErrNotQuiet
	}
	var pods corev1.PodList
	if err := m.Client.List(ctx, &pods, client.InNamespace(m.Namespace), client.MatchingLabels{v1alpha1.LabelServer: s.Name}); err != nil {
		return err
	}
	// Even terminal maintenance Pods must have exited before a new attempt writes its PVC.
	for _, p := range pods.Items {
		if p.Labels[v1alpha1.LabelComponent] == "server" {
			return ErrNotQuiet
		}
		allowed := (len(own) > 0 && p.Labels[MigrationAnnotation] == own[0]) || onlyReads(p.Labels)
		if allowed || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if kind, holds := podKind(p.Labels); holds {
			return &HeldError{Kind: kind}
		}
		return ErrNotQuiet
	}
	return nil
}

// onlyReads reports a file or export Pod whose mode never writes a world.
func onlyReads(labels map[string]string) bool {
	switch labels[maintenance.LabelManagedBy] {
	case "felis-files", "felis-export":
		_, holds := podKind(labels)
		return !holds
	default:
		return false
	}
}

// podKind names the maintenance a Job's Pod belongs to; the Pod that uploads a backup has the labels of an export.
func podKind(labels map[string]string) (string, bool) {
	kind, holds := maintenance.JobKind(&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Labels: labels}})
	if kind == maintenance.KindExport && labels[LabelTransfer] == "true" {
		return maintenance.KindBackup, true
	}
	return kind, holds
}

// attemptEnded refuses a retry while a Pod of the failed attempt can still write the target world; fencing starts none.
func (m *Manager) attemptEnded(ctx context.Context, s *v1alpha1.MinecraftServer, op Operation) error {
	if op.Stage == OpStateFencing {
		return nil
	}
	err := m.quiet(ctx, s)
	if errors.Is(err, ErrNotQuiet) {
		return ErrAttemptEnding
	}
	return err
}

func (m *Manager) BeginMigration(ctx context.Context, server, target, owner string) (Operation, error) {
	if err := m.ValidateNode(ctx, target); err != nil {
		return Operation{}, err
	}
	var op Operation
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s v1alpha1.MinecraftServer
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
			return err
		}
		if previous, err := readOperation(&s); err == nil && !previous.Settled() {
			if previous.State == OpStateFailed {
				return fmt.Errorf("%w: operation %s failed; retry or abort it", ErrBusy, previous.ID)
			}
			if previous.TargetNode == target {
				op = previous
				return nil
			}
			return ErrBusy
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if s.Spec.ReaperExempt || s.Labels[v1alpha1.LabelSystemRole] != "" {
			return ErrSystemServer
		}
		var jobs batchv1.JobList
		if err := m.Client.List(ctx, &jobs, client.InNamespace(m.Namespace), client.MatchingLabels{maintenance.LabelServer: server}); err != nil {
			return err
		}
		if kind, held := maintenance.Holder(server, s.Annotations, jobs.Items, time.Now()); held {
			return &HeldError{Kind: kind}
		}
		if err := m.quiet(ctx, &s); err != nil {
			return err
		}
		world, err := m.Resolve(ctx, server)
		if err != nil {
			return err
		}
		source := world.Node
		if source == "" {
			source = m.Controller
		}
		if source == target {
			return ErrSameNode
		}
		// Bound local-path worlds have a physical node; reject a guessed or mismatched source.
		var pvc corev1.PersistentVolumeClaim
		err = m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: world.Claim}, &pvc)
		if apierrors.IsNotFound(err) || (err == nil && pvc.Spec.VolumeName == "") {
			return ErrNoWorld
		}
		if err != nil {
			return err
		}
		if err := m.volumeOnNode(ctx, pvc.Spec.VolumeName, source); err != nil {
			return err
		}
		id := randid.Hex(16)
		now := time.Now().UTC()
		op = Operation{ID: id, Server: server, State: OpStateBackingUp, Stage: OpStateBackingUp, SourceNode: source, TargetNode: target, SourcePVC: world.Claim, TargetPVC: "world-" + server + "-m" + id[:12], Owner: owner, Started: now, Updated: now}
		return m.save(ctx, &s, op, true)
	})
	return op, err
}

func (m *Manager) volumeOnNode(ctx context.Context, volume, node string) error {
	var pv corev1.PersistentVolume
	if err := m.Client.Get(ctx, types.NamespacedName{Name: volume}, &pv); err != nil {
		return err
	}
	if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		return errors.New("migration requires a node-local volume with node affinity")
	}
	var n corev1.Node
	if err := m.Client.Get(ctx, types.NamespacedName{Name: node}, &n); err != nil {
		return err
	}
	for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
		if len(term.MatchFields) > 0 {
			continue
		}
		matched := len(term.MatchExpressions) > 0
		for _, e := range term.MatchExpressions {
			if e.Operator != corev1.NodeSelectorOpIn {
				matched = false
				break
			}
			found := false
			for _, v := range e.Values {
				if n.Labels[e.Key] == v {
					found = true
				}
			}
			if !found {
				matched = false
				break
			}
		}
		if matched {
			return nil
		}
	}
	return errors.New("world volume is not on the recorded execution node")
}

func (m *Manager) save(ctx context.Context, s *v1alpha1.MinecraftServer, op Operation, lock bool) error {
	return m.saveFrom(ctx, s.DeepCopy(), s, op, lock)
}

func (m *Manager) saveFrom(ctx context.Context, before, s *v1alpha1.MinecraftServer, op Operation, lock bool) error {
	op.Updated = time.Now().UTC()
	raw, err := op.encode()
	if err != nil {
		return err
	}
	if s.Annotations == nil {
		s.Annotations = map[string]string{}
	}
	s.Annotations[MigrationAnnotation] = string(raw)
	if lock {
		s.Annotations[maintenance.Annotation] = maintenance.LockValue(maintenance.KindMigration, op.Started)
	} else {
		delete(s.Annotations, maintenance.Annotation)
	}
	return m.Client.Patch(ctx, s, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func (m *Manager) RetryMigration(ctx context.Context, server, id string) (Operation, error) {
	var op Operation
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s v1alpha1.MinecraftServer
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
			return err
		}
		var err error
		op, err = readOperation(&s)
		if err != nil {
			return err
		}
		if op.ID != id {
			return ErrNotFound
		}
		if op.Settled() {
			return ErrSettled
		}
		if op.State != OpStateFailed {
			return ErrBusy
		}
		if err := m.quiet(ctx, &s, op.ID); err != nil {
			return err
		}
		if err := m.ValidateNode(ctx, op.TargetNode); errors.Is(err, placement.ErrNotAdmitted) {
			return fmt.Errorf("%w: %w", ErrTargetOffline, err)
		} else if err != nil {
			return err
		}
		if err := m.attemptEnded(ctx, &s, op); err != nil {
			return err
		}
		if op.Stage == OpStateRestoring && op.Backup.Ref == "" {
			if err := m.canArchiveAgain(ctx, &s, op); err != nil {
				return fmt.Errorf("%w: %w", ErrArchiveDamaged, err)
			}
			op.Stage = OpStateBackingUp
		}
		op.retry()
		return m.save(ctx, &s, op, true)
	})
	return op, err
}

// dropArchive forgets a damaged archive once it is no longer offered as a restore point.
func (m *Manager) dropArchive(ctx context.Context, op *Operation) error {
	if m.Damaged != nil {
		if err := m.Damaged(ctx, op.Backup.Ref); err != nil {
			return err
		}
	}
	op.Backup = archivetransfer.Receipt{}
	return nil
}

func (m *Manager) canArchiveAgain(ctx context.Context, s *v1alpha1.MinecraftServer, op Operation) error {
	if op.Kind == KindFailover {
		return errors.New("a failover has no source world to read, choose another backup")
	}
	if err := sourceInPlace(s, op); err != nil {
		return err
	}
	if err := m.sourceOnline(ctx, op); err != nil {
		return err
	}
	var pvc corev1.PersistentVolumeClaim
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: op.SourcePVC}, &pvc); err != nil {
		return err
	}
	return m.volumeOnNode(ctx, pvc.Spec.VolumeName, op.SourceNode)
}

func sourceInPlace(s *v1alpha1.MinecraftServer, op Operation) error {
	if s.WorldPVC() != op.SourcePVC || (s.Spec.NodeName != "" && s.Spec.NodeName != op.SourceNode) {
		return errors.New("source placement changed during migration")
	}
	return nil
}

func (m *Manager) sourceOnline(ctx context.Context, op Operation) error {
	var source corev1.Node
	if err := m.Client.Get(ctx, types.NamespacedName{Name: op.SourceNode}, &source); err != nil {
		return err
	}
	if !placement.Online(&source) {
		return errors.New("source node is offline")
	}
	return nil
}

// AbortMigration releases the lock before it removes the uncommitted target, and needs no node online; ReconcileMigrations repeats a failed removal.
func (m *Manager) AbortMigration(ctx context.Context, server, id string) (Operation, error) {
	var op Operation
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s v1alpha1.MinecraftServer
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
			return err
		}
		var err error
		op, err = readOperation(&s)
		if err != nil {
			return err
		}
		if op.ID != id {
			return ErrNotFound
		}
		if op.Settled() {
			return ErrSettled
		}
		if op.State != OpStateFailed || op.Switched {
			return ErrBusy
		}
		if s.WorldPVC() != op.SourcePVC || op.TargetPVC == op.SourcePVC {
			return errors.New("source placement changed during migration")
		}
		return m.giveUp(ctx, &s, &op, "")
	})
	if err == nil {
		_ = m.discard(ctx, op)
	}
	return op, err
}

// giveUp ends an operation before its switch and lets the server run on its own world again.
func (m *Manager) giveUp(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation, why string) error {
	before := s.DeepCopy()
	op.State = OpStateAborted
	op.Error = why
	op.restoreDesired(s)
	return m.saveFrom(ctx, before, s, *op, false)
}

// discard deletes the Jobs and the uncommitted target volume of an operation.
func (m *Manager) discard(ctx context.Context, op Operation) error {
	var jobs batchv1.JobList
	if err := m.Client.List(ctx, &jobs, client.InNamespace(m.Namespace), client.MatchingLabels{MigrationAnnotation: op.ID}); err != nil {
		return err
	}
	background := metav1.DeletePropagationBackground
	for i := range jobs.Items {
		if err := m.Client.Delete(ctx, &jobs.Items[i], &client.DeleteOptions{PropagationPolicy: &background}); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	var pvc corev1.PersistentVolumeClaim
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: op.TargetPVC}, &pvc)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if pvc.Labels[MigrationAnnotation] != op.ID || !pvc.DeletionTimestamp.IsZero() {
		return nil
	}
	return client.IgnoreNotFound(m.Client.Delete(ctx, &pvc))
}

func (m *Manager) ReconcileMigrations(ctx context.Context) error {
	var servers v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &servers, client.InNamespace(m.Namespace)); err != nil {
		return err
	}
	var errs []error
	for i := range servers.Items {
		s := &servers.Items[i]
		op, err := readOperation(s)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		switch {
		case op.Settled():
			errs = append(errs, m.tidy(ctx, s, op))
		case op.State != OpStateFailed:
			errs = append(errs, m.step(ctx, s, &op))
		}
	}
	return errors.Join(errs...)
}

// tidy removes what an abandoned operation left behind and lets the Jobs of a finished one expire.
func (m *Manager) tidy(ctx context.Context, s *v1alpha1.MinecraftServer, op Operation) error {
	if op.State == OpStateAborted && s.WorldPVC() != op.TargetPVC {
		return m.discard(ctx, op)
	}
	return m.expireMigrationJobs(ctx, op.ID)
}

// step advances an operation once and ends it as failed when the error cannot pass by itself.
func (m *Manager) step(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) error {
	err := m.advance(ctx, s, op)
	if err == nil {
		delete(m.troubledSince, op.ID)
		return nil
	}
	if apierrors.IsConflict(err) {
		return nil
	}
	if m.mayPass(op.ID, err) {
		return fmt.Errorf("migration or failover of %s: %w", op.Server, err)
	}
	delete(m.troubledSince, op.ID)
	var dropErr error
	if errors.Is(err, backup.ErrCorrupt) {
		dropErr = m.dropArchive(ctx, op)
	}
	op.Stage = op.State
	op.State = OpStateFailed
	op.Error = err.Error()
	return errors.Join(dropErr, m.save(ctx, s, *op, true))
}

func (m *Manager) advanceBackingUp(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation, name string) error {
	var j batchv1.Job
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name + "-backup"}, &j)
	if apierrors.IsNotFound(err) {
		if err := m.sourceOnline(ctx, *op); err != nil {
			return err
		}
		job, t, secretName, token, err := m.uploadJob(op.Server, op.SourcePVC, op.SourceNode, name+"-backup", worldexport.HalfRestoredRefuse)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		job.Annotations = map[string]string{archivetransfer.Annotation: string(raw)}
		job.Labels[MigrationAnnotation] = op.ID
		job.Spec.Template.Labels[MigrationAnnotation] = op.ID
		job.Spec.TTLSecondsAfterFinished = nil
		return m.createJobWithSecret(ctx, job, secretName, worldexport.TokenSecretKey, token)
	}
	if err != nil {
		return err
	}
	if !maintenance.JobFinished(&j) {
		return m.sourceOnline(ctx, *op)
	}
	if !jobSucceeded(&j) {
		return errors.New("migration backup job failed")
	}
	var t archivetransfer.Ticket
	if err = json.Unmarshal([]byte(j.Annotations[archivetransfer.Annotation]), &t); err != nil {
		return err
	}
	rec, err := m.Archive.Receipt(ctx, t.ID)
	if err != nil {
		return passingError{fmt.Errorf("migration backup has no durable receipt: %w", err)}
	}
	if rec.Ref != t.Ref || rec.SHA256 == "" {
		return errors.New("migration backup receipt mismatch")
	}
	if m.Record == nil {
		return errors.New("backup recorder unavailable")
	}
	if err = m.Record(ctx, Backup{ID: t.ID, Server: op.Server, Owner: op.Owner, Reason: backupjob.ReasonMigration, TakenAt: j.CreationTimestamp.Time, Receipt: rec}); err != nil {
		return passingError{err}
	}
	op.Backup = rec
	op.State = OpStateRestoring
	op.Stage = op.State
	return m.save(ctx, s, *op, true)
}

func (m *Manager) advanceRestoring(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation, name string) error {
	name += "-restore"
	var j batchv1.Job
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &j)
	if apierrors.IsNotFound(err) {
		if waits, err := m.restoreWaits(ctx, s, op); waits || err != nil {
			return err
		}
		return m.startRestore(ctx, s, op, name)
	}
	if err != nil {
		return err
	}
	if !maintenance.JobFinished(&j) {
		return nil
	}
	if !jobSucceeded(&j) {
		return m.repeatRestore(ctx, s, op, m.restoreError(ctx, &j))
	}
	// Job Complete alone is not enough for a RWO handoff: all its processes must be gone.
	if err := m.quiet(ctx, s); err != nil {
		return nil
	}
	pvc, err := m.targetVolume(ctx, op)
	if err != nil {
		return err
	}
	if err = m.volumeOnNode(ctx, pvc.Spec.VolumeName, op.TargetNode); err != nil {
		return err
	}
	op.State = OpStateSwitching
	op.Stage = op.State
	return m.save(ctx, s, *op, true)
}

// restoreWaits reports whether a Pod of the last attempt still exists or another restore is filling the disk of the target node.
func (m *Manager) restoreWaits(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) (bool, error) {
	if err := m.quiet(ctx, s); errors.Is(err, ErrNotQuiet) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	var restores batchv1.JobList
	if err := m.Client.List(ctx, &restores, client.InNamespace(m.Namespace), client.MatchingLabels{maintenance.LabelManagedBy: "felis-restore"}); err != nil {
		return false, err
	}
	return slices.ContainsFunc(restores.Items, func(j batchv1.Job) bool {
		return j.Spec.Template.Spec.NodeSelector[placement.LabelIdentity] == op.TargetNode && !maintenance.JobFinished(&j)
	}), nil
}

func (m *Manager) startRestore(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation, name string) error {
	if err := m.ensureTarget(ctx, s, op); err != nil {
		return err
	}
	p, err := m.restoreParams(ctx, restore.JobParams{
		Server: op.Server, WorldPVC: op.TargetPVC, BackupRef: op.Backup.Ref, SHA256: op.Backup.SHA256,
		ArchiveStore: "tarLocal", Namespace: m.Namespace, ServiceAccount: "felis-restore", Image: m.Image,
		WorldsRoot: "/world", BackupRoot: m.Archive.Root, Deadline: backup.JobDeadline(op.Backup.Size), KeepOwners: s.IsProgram(),
	})
	if err != nil {
		return passingError{err}
	}
	// Record missing legacy digests from the archive store before verifying the restore.
	if op.Kind == KindFailover && op.Backup.SHA256 == "" {
		op.Backup.SHA256 = p.SHA256
		return m.save(ctx, s, *op, true)
	}
	job, err := restore.RestoreJob(p)
	if err != nil {
		return err
	}
	job.Name = name
	m.pin(&job.Spec.Template.Spec, op.TargetNode)
	job.Labels[LabelTransfer] = "true"
	job.Spec.Template.Labels[LabelTransfer] = "true"
	job.Labels[MigrationAnnotation] = op.ID
	job.Spec.Template.Labels[MigrationAnnotation] = op.ID
	job.Spec.TTLSecondsAfterFinished = nil
	return m.createJobWithSecret(ctx, job, p.TokenSecretName, restore.TokenSecretKey, p.Token)
}

// repeatRestore starts a failed restore once more by itself, because an interrupted download fails its Job.
func (m *Manager) repeatRestore(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation, failure error) error {
	if op.Repeated || passing(failure) || errors.Is(failure, backup.ErrCorrupt) {
		return failure
	}
	op.Repeated = true
	op.Attempt++
	return m.save(ctx, s, *op, true)
}

func (m *Manager) advanceSwitching(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) error {
	if _, err := m.targetVolume(ctx, op); apierrors.IsNotFound(err) || errors.Is(err, errTargetDeleted) {
		op.State = OpStateRestoring
		return errTargetDeleted
	} else if err != nil {
		return err
	}
	var sts appsv1.StatefulSet
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: s.Name}, &sts)
	if err == nil {
		if sts.Spec.Replicas != nil && *sts.Spec.Replicas != 0 {
			return ErrNotQuiet
		}
		if sts.Status.Replicas != 0 {
			return nil
		}
		policy := metav1.DeletePropagationForeground
		return m.Client.Delete(ctx, &sts, &client.DeleteOptions{
			PropagationPolicy: &policy,
			Preconditions:     &metav1.Preconditions{UID: &sts.UID, ResourceVersion: &sts.ResourceVersion},
		})
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	// One optimistic CR write commits node, claim and progress together, past which nothing rolls back.
	target := s.DeepCopy()
	committed := *op
	target.Spec.NodeName = op.TargetNode
	target.Spec.Storage.ClaimName = op.TargetPVC
	op.restoreDesired(target)
	committed.Switched = true
	committed.State = OpStateSucceeded
	committed.Stage = OpStateSucceeded
	committed.Updated = time.Now().UTC()
	raw, err := committed.encode()
	if err != nil {
		return err
	}
	target.Annotations[MigrationAnnotation] = string(raw)
	delete(target.Annotations, maintenance.Annotation)
	if err := m.Client.Patch(ctx, target, client.MergeFromWithOptions(s.DeepCopy(), client.MergeFromWithOptimisticLock{})); err != nil {
		return err
	}
	*s, *op = *target, committed
	return nil
}

// nodePatience is how long an operation waits for a node that went offline; Kubernetes keeps its pods as long.
const nodePatience = 5 * time.Minute

// awaitsNode reports whether a node the operation needs went offline within nodePatience.
func (m *Manager) awaitsNode(ctx context.Context, op *Operation) (bool, error) {
	needed := []string{op.TargetNode}
	if op.State == OpStateBackingUp {
		needed = append(needed, op.SourceNode)
	}
	for _, name := range needed {
		var n corev1.Node
		if err := m.Client.Get(ctx, types.NamespacedName{Name: name}, &n); client.IgnoreNotFound(err) != nil {
			return false, err
		}
		if lost := lostSince(&n); lost != nil && time.Since(*lost) < nodePatience {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) advance(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) error {
	if waits, err := m.awaitsNode(ctx, op); waits || err != nil {
		return err
	}
	if op.Kind == KindFailover && op.State == OpStateFencing {
		return m.fence(ctx, s, op)
	}
	if err := m.quiet(ctx, s, op.ID); err != nil {
		return err
	}
	if s.Annotations[maintenance.Annotation] != maintenance.LockValue(maintenance.KindMigration, op.Started) {
		return errors.New("persistent migration lock was changed")
	}
	if err := m.ValidateNode(ctx, op.TargetNode); err != nil {
		return err
	}
	if !op.Switched {
		if err := sourceInPlace(s, *op); err != nil {
			return err
		}
	}
	name := fmt.Sprintf("migration-%s-%d", op.ID[:16], op.Attempt)
	switch op.State {
	case OpStateBackingUp:
		return m.advanceBackingUp(ctx, s, op, name)
	case OpStateRestoring:
		return m.advanceRestoring(ctx, s, op, name)
	case OpStateSwitching:
		return m.advanceSwitching(ctx, s, op)
	default:
		return fmt.Errorf("unknown migration stage %q", op.State)
	}
}

var errTargetDeleted = errors.New("the target volume was deleted; retry to restore the world again")

// targetVolume returns the target volume of an operation unless it is being deleted.
func (m *Manager) targetVolume(ctx context.Context, op *Operation) (*corev1.PersistentVolumeClaim, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: op.TargetPVC}, &pvc); err != nil {
		return nil, err
	}
	if pvc.Labels[MigrationAnnotation] != op.ID {
		return nil, errors.New("target PVC identity mismatch")
	}
	if !pvc.DeletionTimestamp.IsZero() {
		return nil, errTargetDeleted
	}
	return &pvc, nil
}

func (m *Manager) ensureTarget(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) error {
	if _, err := m.targetVolume(ctx, op); !apierrors.IsNotFound(err) {
		return err
	}
	// Use the source claim size and class, falling back to the server spec if the claim is gone.
	var source corev1.PersistentVolumeClaim
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: op.SourcePVC}, &source)
	if apierrors.IsNotFound(err) && op.Kind == KindFailover {
		if class := s.Spec.Storage.StorageClassName; class != "" {
			source.Spec.StorageClassName = &class
		}
		if q, perr := resource.ParseQuantity(s.Spec.Storage.Size); perr == nil {
			source.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: q}
		}
	} else if err != nil {
		return err
	}
	size := source.Spec.Resources.Requests[corev1.ResourceStorage]
	if size.IsZero() {
		size = resource.MustParse("8Gi")
	}
	pvc := corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: op.TargetPVC, Namespace: m.Namespace, Labels: map[string]string{maintenance.LabelServer: s.Name, MigrationAnnotation: op.ID}}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, StorageClassName: source.Spec.StorageClassName, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}}}}
	return m.Client.Create(ctx, &pvc)
}

func (m *Manager) expireMigrationJobs(ctx context.Context, id string) error {
	var jobs batchv1.JobList
	if err := m.Client.List(ctx, &jobs, client.InNamespace(m.Namespace), client.MatchingLabels{MigrationAnnotation: id}); err != nil {
		return err
	}
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if j.Spec.TTLSecondsAfterFinished != nil || !maintenance.JobFinished(j) {
			continue
		}
		before := j.DeepCopy()
		ttl := int32(600)
		j.Spec.TTLSecondsAfterFinished = &ttl
		if err := m.Client.Patch(ctx, j, client.MergeFrom(before)); err != nil {
			return err
		}
	}
	return nil
}
