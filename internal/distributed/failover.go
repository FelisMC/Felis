package distributed

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	KindFailover = "failover"
	// TaintOutOfService permits Pod deletion and volume detachment without waiting for the lost kubelet.
	TaintOutOfService = "node.kubernetes.io/out-of-service"
	AnnotationFenced  = "felis.lolicon.best/fenced"
)

var ErrNodeNotLost = errors.New("only an offline worker, or an offline controller while another one is online, can be failed over")

func Fenced(n *corev1.Node) bool {
	return n.Spec.Unschedulable && n.Labels[placement.LabelApproved] != "true" && slices.ContainsFunc(n.Spec.Taints, isOutOfService)
}

// Fence cordons the node, withdraws its approval and marks it out of service so its Pods and volumes can be released.
func Fence(n *corev1.Node, now metav1.Time) {
	n.Spec.Unschedulable = true
	delete(n.Labels, placement.LabelApproved)
	if n.Annotations == nil {
		n.Annotations = map[string]string{}
	}
	if n.Annotations[AnnotationFenced] == "" {
		n.Annotations[AnnotationFenced] = now.UTC().Format(time.RFC3339)
	}
	if !slices.ContainsFunc(n.Spec.Taints, isOutOfService) {
		n.Spec.Taints = append(n.Spec.Taints, corev1.Taint{Key: TaintOutOfService, Value: "nodeshutdown", Effect: corev1.TaintEffectNoExecute, TimeAdded: &now})
	}
}

// LiftFence takes the node back into service; it stays cordoned until approval readmits it.
func LiftFence(n *corev1.Node) {
	n.Spec.Taints = slices.DeleteFunc(n.Spec.Taints, isOutOfService)
	delete(n.Annotations, AnnotationFenced)
}

func isOutOfService(t corev1.Taint) bool {
	return t.Key == TaintOutOfService && t.Effect == corev1.TaintEffectNoExecute
}

func lostSince(n *corev1.Node) *time.Time {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue && !c.LastTransitionTime.IsZero() {
			t := c.LastTransitionTime.UTC()
			return &t
		}
	}
	return nil
}

func (m *Manager) placedOn(s *v1alpha1.MinecraftServer) string {
	switch {
	case s.Spec.NodeName != "":
		return s.Spec.NodeName
	case s.Status.NodeName != "":
		return s.Status.NodeName
	}
	return m.Controller
}

// LostNode accepts offline workers, or controllers when HA leaves another controller online; a node removed from the cluster is returned without a UID.
func (m *Manager) LostNode(ctx context.Context, name string) (*corev1.Node, error) {
	var nodes corev1.NodeList
	if err := m.Client.List(ctx, &nodes); err != nil {
		return nil, err
	}
	var lost *corev1.Node
	others := false
	for i := range nodes.Items {
		n := &nodes.Items[i]
		if n.Name == name {
			lost = n
		} else if n.Labels[placement.LabelRole] == placement.RoleController && placement.Admitted(n, m.Controller) {
			others = true
		}
	}
	if lost == nil {
		removed, err := m.removedNodes(ctx, nodes.Items)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(removed, name) {
			return nil, apierrors.NewNotFound(corev1.Resource("nodes"), name)
		}
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{placement.LabelRole: placement.RoleWorker}}}, nil
	}
	if placement.Online(lost) {
		return nil, ErrNodeNotLost
	}
	switch lost.Labels[placement.LabelRole] {
	case placement.RoleWorker:
		return lost, nil
	case placement.RoleController:
		if m.HA && others {
			return lost, nil
		}
		return nil, ErrNodeNotLost
	default:
		return nil, ErrNodeNotLost
	}
}

// removedNodes lists the nodes user servers are still placed on after their Node objects were deleted.
func (m *Manager) removedNodes(ctx context.Context, nodes []corev1.Node) ([]string, error) {
	var servers v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &servers, client.InNamespace(m.Namespace)); err != nil {
		return nil, err
	}
	known := map[string]bool{m.Controller: true}
	for i := range nodes {
		known[nodes[i].Name] = true
	}
	var out []string
	for i := range servers.Items {
		s := &servers.Items[i]
		if name := m.placedOn(s); s.Labels[v1alpha1.LabelSystemRole] == "" && !known[name] {
			known[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

type PlacedServer struct {
	Name         string
	DesiredState string
	Operation    *Operation
	// AbandonedAt is when a failover away from this node was last given up; zero when none was.
	AbandonedAt time.Time
}

func (m *Manager) ServersOn(ctx context.Context, node string) ([]PlacedServer, error) {
	var list v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &list, client.InNamespace(m.Namespace)); err != nil {
		return nil, err
	}
	var out []PlacedServer
	for i := range list.Items {
		s := &list.Items[i]
		if s.Labels[v1alpha1.LabelSystemRole] != "" || m.placedOn(s) != node {
			continue
		}
		p := PlacedServer{Name: s.Name, DesiredState: string(s.Spec.DesiredState)}
		if op, err := readOperation(s); err == nil && !op.Settled() {
			p.Operation = &op
		} else if err == nil && op.Kind == KindFailover && op.State == OpStateAborted && op.SourceNode == node {
			p.AbandonedAt = op.Updated
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// BeginFailover is idempotent for the same target; a failed operation is retried, or replaced when the target or backup differs.
func (m *Manager) BeginFailover(ctx context.Context, server, target, owner string, backup archivetransfer.Receipt) (Operation, error) {
	if backup.Ref == "" {
		return Operation{}, errors.New("a failover needs a backup to restore")
	}
	if err := m.ValidateNode(ctx, target); err != nil {
		return Operation{}, err
	}
	var op Operation
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s v1alpha1.MinecraftServer
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
			return err
		}
		if s.Labels[v1alpha1.LabelSystemRole] != "" {
			return ErrSystemServer
		}
		source := m.placedOn(&s)
		if _, err := m.LostNode(ctx, source); err != nil {
			return err
		}
		previous, err := readOperation(&s)
		switch {
		case err == nil && !previous.Settled():
			if previous.Kind == KindFailover {
				same := previous.TargetNode == target
				switch {
				case previous.State != OpStateFailed && !same:
					return ErrBusy
				case previous.State != OpStateFailed:
					op = previous
					return nil
				case same && previous.Backup.Ref == backup.Ref:
					if err := m.attemptEnded(ctx, &s, previous); err != nil {
						return err
					}
					op = previous
					op.retry()
					return m.save(ctx, &s, op, true)
				}
			}
			// The previous operation is given up first, so a later attempt gets past a failed removal of its target volume.
			if err := m.giveUp(ctx, &s, &previous, ""); err != nil {
				return err
			}
			if err := m.discard(ctx, previous); err != nil {
				return err
			}
		case err != nil && !errors.Is(err, ErrNotFound):
			return err
		}
		id := randid.Hex(16)
		now := time.Now().UTC()
		op = Operation{
			ID: id, Kind: KindFailover, Server: server, State: OpStateFencing, Stage: OpStateFencing,
			SourceNode: source, TargetNode: target, SourcePVC: s.WorldPVC(), TargetPVC: "world-" + server + "-f" + id[:12],
			Backup: backup, Owner: owner, Started: now, Updated: now,
		}
		if s.Spec.DesiredState == v1alpha1.DesiredRunning {
			op.Resume = string(v1alpha1.DesiredRunning)
		}
		before := s.DeepCopy()
		s.Spec.DesiredState = v1alpha1.DesiredStopped
		// A live backup frozen on the lost node has nothing left to thaw.
		delete(s.Annotations, v1alpha1.AnnotationLiveBackup)
		return m.saveFrom(ctx, before, &s, op, true)
	})
	return op, err
}

// KeepStopped makes an unfinished failover leave the server stopped when it ends.
func (m *Manager) KeepStopped(ctx context.Context, server string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s v1alpha1.MinecraftServer
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
			return client.IgnoreNotFound(err)
		}
		op, err := readOperation(&s)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if op.Settled() || op.Resume == "" {
			return nil
		}
		op.Resume = ""
		return m.save(ctx, &s, op, true)
	})
}

// downloadsBackup reports an export Job that reads the archive of a backup and no world.
func downloadsBackup(j *batchv1.Job) bool {
	return j.Labels[maintenance.LabelManagedBy] == "felis-export" && j.Labels[maintenance.LabelExportMode] == maintenance.ExportModeBackup
}

// fence removes unfinished maintenance Jobs and waits for node fencing and Pod removal.
func (m *Manager) fence(ctx context.Context, s *v1alpha1.MinecraftServer, op *Operation) error {
	if s.Annotations[maintenance.Annotation] != maintenance.LockValue(maintenance.KindMigration, op.Started) {
		return errors.New("persistent migration lock was changed")
	}
	if s.Spec.DesiredState != v1alpha1.DesiredStopped {
		return errors.New("the server was started during the failover")
	}
	var node corev1.Node
	err := m.Client.Get(ctx, types.NamespacedName{Name: op.SourceNode}, &node)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	present := err == nil
	if present && placement.Online(&node) && !Fenced(&node) {
		return m.giveUp(ctx, s, op, "the node came back online before it was fenced")
	}
	if err := m.ValidateNode(ctx, op.TargetNode); err != nil {
		return err
	}
	var jobs batchv1.JobList
	if err := m.Client.List(ctx, &jobs, client.InNamespace(m.Namespace), client.MatchingLabels{maintenance.LabelServer: op.Server}); err != nil {
		return err
	}
	background := metav1.DeletePropagationBackground
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if maintenance.JobFinished(j) || downloadsBackup(j) {
			continue
		}
		if err := m.Client.Delete(ctx, j, &client.DeleteOptions{PropagationPolicy: &background}); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	if present && !Fenced(&node) {
		return nil
	}
	if err := m.quiet(ctx, s, op.ID); errors.Is(err, ErrNotQuiet) {
		return nil
	} else if err != nil {
		return err
	}
	op.State = OpStateRestoring
	op.Stage = op.State
	return m.save(ctx, s, *op, true)
}

// FencePending includes nodes with remaining server Pods even if they are already fenced.
func (m *Manager) FencePending(ctx context.Context) ([]string, error) {
	var servers v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &servers, client.InNamespace(m.Namespace)); err != nil {
		return nil, err
	}
	pending := map[string]bool{}
	for i := range servers.Items {
		op, err := readOperation(&servers.Items[i])
		if err != nil || op.Kind != KindFailover || op.State != OpStateFencing || pending[op.SourceNode] {
			continue
		}
		var node corev1.Node
		if err := m.Client.Get(ctx, types.NamespacedName{Name: op.SourceNode}, &node); client.IgnoreNotFound(err) != nil {
			return nil, err
		} else if err != nil {
			continue
		}
		if !Fenced(&node) {
			pending[op.SourceNode] = true
			continue
		}
		var pods corev1.PodList
		if err := m.Client.List(ctx, &pods, client.InNamespace(m.Namespace), client.MatchingLabels{v1alpha1.LabelServer: op.Server}); err != nil {
			return nil, err
		}
		for _, p := range pods.Items {
			if p.Spec.NodeName == op.SourceNode {
				pending[op.SourceNode] = true
				break
			}
		}
	}
	out := make([]string, 0, len(pending))
	for n := range pending {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

var errFailoverTarget = errors.New("no online node can take the worlds")

// FailoverTarget prefers the fewest user worlds, breaking ties by controller role then name.
func (m *Manager) FailoverTarget(ctx context.Context) (string, error) {
	var nodes corev1.NodeList
	if err := m.Client.List(ctx, &nodes); err != nil {
		return "", err
	}
	var servers v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &servers, client.InNamespace(m.Namespace)); err != nil {
		return "", err
	}
	load := map[string]int{}
	for i := range servers.Items {
		if servers.Items[i].Labels[v1alpha1.LabelSystemRole] == "" {
			load[m.placedOn(&servers.Items[i])]++
		}
	}
	var candidates []string
	for i := range nodes.Items {
		n := &nodes.Items[i]
		if !n.Spec.Unschedulable && placement.Admitted(n, m.Controller) {
			candidates = append(candidates, n.Name)
		}
	}
	if len(candidates) == 0 {
		return "", errFailoverTarget
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		switch {
		case load[a] != load[b]:
			return load[a] < load[b]
		case (a == m.Controller) != (b == m.Controller):
			return a == m.Controller
		}
		return a < b
	})
	return candidates[0], nil
}

// Loss describes a node whose worlds are out of reach; Since is zero when the cluster has no record of the moment.
type Loss struct {
	Since   time.Time
	Removed bool
	// Fenced nodes are being failed over already, although a server can still be waiting for its failover.
	Fenced bool
}

// LostNodes lists offline nodes and removed nodes that servers are still placed on.
func (m *Manager) LostNodes(ctx context.Context) (lost map[string]Loss, controllerOnline bool, err error) {
	var nodes corev1.NodeList
	if err := m.Client.List(ctx, &nodes); err != nil {
		return nil, false, err
	}
	lost = map[string]Loss{}
	for i := range nodes.Items {
		n := &nodes.Items[i]
		controller := n.Name == m.Controller || n.Labels[placement.LabelRole] == placement.RoleController
		if controller && placement.Admitted(n, m.Controller) {
			controllerOnline = true
			continue
		}
		if placement.Online(n) || (n.Labels[placement.LabelRole] != placement.RoleWorker && !(controller && m.HA)) {
			continue
		}
		since := time.Time{}
		if t := lostSince(n); t != nil {
			since = *t
		}
		lost[n.Name] = Loss{Since: since, Fenced: Fenced(n)}
	}
	removed, err := m.removedNodes(ctx, nodes.Items)
	if err != nil {
		return nil, false, err
	}
	for _, name := range removed {
		lost[name] = Loss{Removed: true}
	}
	return lost, controllerOnline, nil
}

// ReplicaCandidate is a server whose world would be lost with its node; Live says that it runs and needs a live copy.
type ReplicaCandidate struct {
	Name string
	Live bool
}

func (m *Manager) ReplicaCandidates(ctx context.Context) ([]ReplicaCandidate, error) {
	var list v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &list, client.InNamespace(m.Namespace)); err != nil {
		return nil, err
	}
	var out []ReplicaCandidate
	for i := range list.Items {
		s := &list.Items[i]
		if s.Labels[v1alpha1.LabelSystemRole] != "" || (m.placedOn(s) == m.Controller && !m.HA) {
			continue
		}
		live := s.Spec.DesiredState == v1alpha1.DesiredRunning && s.Status.Phase == v1alpha1.PhaseRunning && s.Status.Ready
		atRest := s.Status.Phase == v1alpha1.PhaseStopped || s.Status.Phase == v1alpha1.PhaseHibernated
		if !live && !atRest {
			continue
		}
		if op, err := readOperation(s); err == nil && !op.Settled() {
			continue
		}
		out = append(out, ReplicaCandidate{Name: s.Name, Live: live})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
