// Package placement resolves worlds and checks the protected node admission labels.
package placement

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrNodeLost marks a world on a node that is offline or was removed from the cluster.
var ErrNodeLost = errors.New("the node holding the world is lost")

// ErrNotAdmitted marks a node that is unknown, offline, cordoned or not approved.
var ErrNotAdmitted = errors.New("the node cannot be used")

// ErrDiskFull marks a node that takes no new Pods because its disk is full or was a few minutes ago.
var ErrDiskFull = errors.New("the node's disk is full")

const (
	LabelRole      = "felis.node-restriction.kubernetes.io/role"
	LabelIdentity  = "felis.node-restriction.kubernetes.io/identity"
	LabelApproved  = "felis.node-restriction.kubernetes.io/approved"
	RoleController = "controller"
	RoleWorker     = "worker"

	LabelK8sControlPlane = "node-role.kubernetes.io/control-plane"
	LabelK8sMaster       = "node-role.kubernetes.io/master"
)

// IsControlPlaneNode reports whether n carries a controller or Kubernetes control-plane role label.
func IsControlPlaneNode(n *corev1.Node) bool {
	if n == nil {
		return false
	}
	if n.Labels[LabelRole] == RoleController {
		return true
	}
	_, isCP := n.Labels[LabelK8sControlPlane]
	_, isMaster := n.Labels[LabelK8sMaster]
	return isCP || isMaster
}

// ControlPlaneNodeAffinity restricts Pods to control-plane or explicitly labeled controller nodes.
func ControlPlaneNodeAffinity() *corev1.Affinity {
	return requiredNodeAffinity(controlPlaneTerms())
}

func controlPlaneTerms() []corev1.NodeSelectorTerm {
	return []corev1.NodeSelectorTerm{
		{MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key:      LabelK8sControlPlane,
			Operator: corev1.NodeSelectorOpExists,
		}}},
		{MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key:      LabelRole,
			Operator: corev1.NodeSelectorOpIn,
			Values:   []string{RoleController},
		}}},
	}
}

// NodeSelector pins a Pod to the named node; an empty name leaves the choice to the scheduler.
func NodeSelector(node string) map[string]string {
	if node == "" {
		return nil
	}
	return map[string]string{LabelIdentity: node}
}

// ApprovedExecutionNodeAffinity permits Pods only on control-plane nodes, controller nodes, or approved workers.
func ApprovedExecutionNodeAffinity() *corev1.Affinity {
	return requiredNodeAffinity(append(controlPlaneTerms(),
		corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{
			{
				Key:      LabelRole,
				Operator: corev1.NodeSelectorOpIn,
				Values:   []string{RoleWorker},
			},
			{
				Key:      LabelApproved,
				Operator: corev1.NodeSelectorOpIn,
				Values:   []string{"true"},
			},
		}},
	))
}

func requiredNodeAffinity(terms []corev1.NodeSelectorTerm) *corev1.Affinity {
	return &corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: terms,
			},
		},
	}
}

// World names a server's volume; the files of a Program may belong to any user.
type World struct {
	Claim, Node string
	Program     bool
}
type Resolver func(context.Context, string) (World, error)

func Online(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue && n.DeletionTimestamp == nil
		}
	}
	return false
}

// DiskFull reports that the named node, or any node for an empty name, takes no new Pods for want of disk space.
func DiskFull(ctx context.Context, r client.Reader, name string) bool {
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return false
	}
	return slices.ContainsFunc(nodes.Items, func(n corev1.Node) bool {
		return (name == "" || n.Name == name) && diskPressure(&n)
	})
}

func diskPressure(n *corev1.Node) bool {
	return slices.ContainsFunc(n.Status.Conditions, func(c corev1.NodeCondition) bool {
		return c.Type == corev1.NodeDiskPressure && c.Status == corev1.ConditionTrue
	})
}

// Admitted requires an online node with matching identity and an approved role under NodeRestriction.
func Admitted(n *corev1.Node, controller string) bool {
	if !Online(n) || n.Labels[LabelIdentity] != n.Name {
		return false
	}
	if n.Labels[LabelRole] == RoleController {
		return true
	}
	if n.Name == controller {
		return false
	}
	return n.Labels[LabelRole] == RoleWorker && n.Labels[LabelApproved] == "true"
}

func Worker(ctx context.Context, r client.Reader, name string) error {
	var n corev1.Node
	if err := r.Get(ctx, types.NamespacedName{Name: name}, &n); client.IgnoreNotFound(err) != nil {
		return err
	}
	if n.Labels[LabelRole] != RoleWorker || !Admitted(&n, "") || n.Spec.Unschedulable {
		return fmt.Errorf("%w: node %q is not an online, approved worker", ErrNotAdmitted, name)
	}
	return nil
}

func Resolve(r client.Reader, namespace string, controller ...string) Resolver {
	return func(ctx context.Context, name string) (World, error) {
		var s v1alpha1.MinecraftServer
		if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &s); err != nil {
			return World{}, err
		}
		node := s.Spec.NodeName
		if s.Status.Phase == v1alpha1.PhaseRunning && s.Status.NodeName != "" {
			node = s.Status.NodeName
		}
		if node == "" {
			node = s.Status.NodeName
		}
		if node == "" && len(controller) > 0 {
			node = controller[0]
		}
		if node != "" {
			a := ""
			if len(controller) > 0 {
				a = controller[0]
			}
			if err := usable(ctx, r, node, a); err != nil {
				return World{}, err
			}
		}
		return World{Claim: s.WorldPVC(), Node: node, Program: s.IsProgram()}, nil
	}
}

func usable(ctx context.Context, r client.Reader, node, controller string) error {
	var n corev1.Node
	err := r.Get(ctx, types.NamespacedName{Name: node}, &n)
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Errorf("%w: node %q was removed: %w", ErrNodeLost, node, err)
	case err != nil:
		return err
	case !Online(&n):
		return fmt.Errorf("%w: node %q is offline", ErrNodeLost, node)
	case !Admitted(&n, controller):
		return fmt.Errorf("%w: node %q is not approved", ErrNotAdmitted, node)
	}
	return nil
}
