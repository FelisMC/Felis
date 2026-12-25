package distributed

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"syscall"
	"time"

	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	watchInterval = 3 * time.Second
	probeTimeout  = 2 * time.Second
	// silentRounds is how many probes in a row a controller that is not Ready leaves unanswered before it counts as lost.
	silentRounds = 10
)

// controllerPorts are the API server and kubelet ports open between controllers.
var controllerPorts = []string{"6443", "10250"}

// serviceNamespaces hold the cluster DNS and the parts of Longhorn that attach volumes.
var serviceNamespaces = []string{metav1.NamespaceSystem, "longhorn-system"}

// volumeRelease leaves the game servers of the node alone: NoSchedule evicts nothing, and Kubernetes releases volumes on the key alone.
var volumeRelease = corev1.Taint{Key: TaintOutOfService, Value: "controller-lost", Effect: corev1.TaintEffectNoSchedule}

// ControllerWatch runs on every controller and frees the cluster services and replicated volumes of one that lost power, so that they start elsewhere.
type ControllerWatch struct {
	Client client.Client
	// Self is the node this watch runs on.
	Self string
	// Answers reports whether the machine at an address sends any reply.
	Answers func(ctx context.Context, address string) bool

	silent map[string]int
}

func (w *ControllerWatch) Run(ctx context.Context) {
	tick := time.NewTicker(watchInterval)
	defer tick.Stop()
	for {
		if err := w.Check(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "controller watch", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Check looks at every other controller once.
func (w *ControllerWatch) Check(ctx context.Context) error {
	var nodes corev1.NodeList
	if err := w.Client.List(ctx, &nodes, client.MatchingLabels{placement.LabelRole: placement.RoleController}); err != nil {
		return fmt.Errorf("list controllers: %w", err)
	}
	others := slices.DeleteFunc(nodes.Items, func(n corev1.Node) bool { return n.Name == w.Self })
	var errs []error
	for i := range others {
		if err := w.checkNode(ctx, &others[i], others); err != nil {
			errs = append(errs, fmt.Errorf("controller %s: %w", others[i].Name, err))
		}
	}
	return errors.Join(errs...)
}

func (w *ControllerWatch) checkNode(ctx context.Context, n *corev1.Node, others []corev1.Node) error {
	if placement.Online(n) || w.answers(ctx, n) {
		delete(w.silent, n.Name)
		return w.withdraw(ctx, n)
	}
	if w.silent == nil {
		w.silent = map[string]int{}
	}
	w.silent[n.Name]++
	if w.silent[n.Name] < silentRounds || !w.anotherAnswers(ctx, n.Name, others) {
		return nil
	}
	return errors.Join(w.moveServices(ctx, n.Name), w.settleVolumes(ctx, n))
}

// moveServices starts the cluster services of a lost controller elsewhere at once; Kubernetes on its own waits five minutes.
func (w *ControllerWatch) moveServices(ctx context.Context, node string) error {
	for _, ns := range serviceNamespaces {
		var pods corev1.PodList
		if err := w.Client.List(ctx, &pods, client.InNamespace(ns)); err != nil {
			return fmt.Errorf("list cluster services: %w", err)
		}
		for i := range pods.Items {
			p := &pods.Items[i]
			if p.Spec.NodeName != node || p.DeletionTimestamp != nil || !startsAnywhere(p) {
				continue
			}
			slog.WarnContext(ctx, "controller lost, moving a cluster service", "node", node, "pod", p.Name)
			if err := client.IgnoreNotFound(w.Client.Delete(ctx, p)); err != nil {
				return fmt.Errorf("move cluster service %s: %w", p.Name, err)
			}
		}
	}
	return nil
}

func startsAnywhere(p *corev1.Pod) bool {
	owner := metav1.GetControllerOf(p)
	return owner != nil && owner.Kind == "ReplicaSet"
}

// settleVolumes releases the volumes of a lost controller and lets go of the node once none is left on it.
func (w *ControllerWatch) settleVolumes(ctx context.Context, n *corev1.Node) error {
	attached, err := w.holdsVolume(ctx, n.Name)
	if err != nil {
		return err
	}
	if !attached {
		return w.withdraw(ctx, n)
	}
	return w.release(ctx, n)
}

// anotherAnswers tells a lost controller from a watch that is cut off itself.
func (w *ControllerWatch) anotherAnswers(ctx context.Context, lost string, others []corev1.Node) bool {
	return slices.ContainsFunc(others, func(n corev1.Node) bool {
		return n.Name != lost && placement.Online(&n) && w.answers(ctx, &n)
	})
}

// answers counts a node without an address as answering, since nothing can show that it is lost.
func (w *ControllerWatch) answers(ctx context.Context, n *corev1.Node) bool {
	known := false
	for _, a := range n.Status.Addresses {
		if a.Type != corev1.NodeInternalIP {
			continue
		}
		known = true
		if w.Answers(ctx, a.Address) {
			return true
		}
	}
	return !known
}

func (w *ControllerWatch) holdsVolume(ctx context.Context, node string) (bool, error) {
	var attachments storagev1.VolumeAttachmentList
	if err := w.Client.List(ctx, &attachments); err != nil {
		return false, fmt.Errorf("list volume attachments: %w", err)
	}
	return slices.ContainsFunc(attachments.Items, func(a storagev1.VolumeAttachment) bool { return a.Spec.NodeName == node }), nil
}

func (w *ControllerWatch) release(ctx context.Context, n *corev1.Node) error {
	if slices.ContainsFunc(n.Spec.Taints, func(t corev1.Taint) bool { return t.Key == TaintOutOfService }) {
		return nil
	}
	slog.WarnContext(ctx, "controller lost, releasing its volumes", "node", n.Name)
	return w.setTaints(ctx, n, append(slices.Clone(n.Spec.Taints), volumeRelease))
}

func (w *ControllerWatch) withdraw(ctx context.Context, n *corev1.Node) error {
	own := func(t corev1.Taint) bool { return t.MatchTaint(&volumeRelease) && t.Value == volumeRelease.Value }
	if !slices.ContainsFunc(n.Spec.Taints, own) {
		return nil
	}
	return w.setTaints(ctx, n, slices.DeleteFunc(slices.Clone(n.Spec.Taints), own))
}

// setTaints leaves a node that changed meanwhile to the next round.
func (w *ControllerWatch) setTaints(ctx context.Context, n *corev1.Node, taints []corev1.Taint) error {
	before := n.DeepCopy()
	n.Spec.Taints = taints
	err := w.Client.Patch(ctx, n, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if apierrors.IsConflict(err) {
		return nil
	}
	return err
}

// AnswersTCP reports whether the machine at address accepts or refuses a connection on a port that every controller opens to the others.
func AnswersTCP(ctx context.Context, address string) bool {
	dialer := net.Dialer{Timeout: probeTimeout}
	replies := make(chan bool, len(controllerPorts))
	for _, port := range controllerPorts {
		go func() {
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, port))
			if err == nil {
				_ = conn.Close()
			}
			replies <- !noReply(err)
		}()
	}
	for range controllerPorts {
		if <-replies {
			return true
		}
	}
	return false
}

func noReply(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTDOWN)
}
