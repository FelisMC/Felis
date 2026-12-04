// Package placement resolves worlds and checks the protected node admission labels.
package placement

import (
	"context"
	"fmt"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	LabelRole      = "felis.node-restriction.kubernetes.io/role"
	LabelIdentity  = "felis.node-restriction.kubernetes.io/identity"
	LabelApproved  = "felis.node-restriction.kubernetes.io/approved"
	RoleController = "controller"
	RoleWorker     = "worker"
	// AnnotationFelisVersion records the build last installed on a node.
	AnnotationFelisVersion = "felis.lolicon.best/felis-version"

	LabelK8sControlPlane = "node-role.kubernetes.io/control-plane"
	LabelK8sMaster       = "node-role.kubernetes.io/master"
)

// IsControlPlaneNode reports whether n carries a controller or Kubernetes control-plane role label.
func IsControlPlaneNode(n *corev1.Node) bool {
	if n == nil || len(n.Labels) == 0 {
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
	return requiredNodeAffinity(
		[]corev1.NodeSelectorTerm{
			{MatchExpressions: []corev1.NodeSelectorRequirement{{
				Key:      LabelK8sControlPlane,
				Operator: corev1.NodeSelectorOpExists,
			}}},
			{MatchExpressions: []corev1.NodeSelectorRequirement{{
				Key:      LabelRole,
				Operator: corev1.NodeSelectorOpIn,
				Values:   []string{RoleController},
			}}},
		},
	)
}

// ApprovedExecutionNodeAffinity permits Pods only on control-plane nodes, controller nodes, or approved workers.
func ApprovedExecutionNodeAffinity() *corev1.Affinity {
	return requiredNodeAffinity(
		[]corev1.NodeSelectorTerm{
			{MatchExpressions: []corev1.NodeSelectorRequirement{{
				Key:      LabelK8sControlPlane,
				Operator: corev1.NodeSelectorOpExists,
			}}},
			{MatchExpressions: []corev1.NodeSelectorRequirement{{
				Key:      LabelRole,
				Operator: corev1.NodeSelectorOpIn,
				Values:   []string{RoleController},
			}}},
			{MatchExpressions: []corev1.NodeSelectorRequirement{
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
		},
	)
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

type World struct{ Claim, Node string }
type Resolver func(context.Context, string) (World, error)

func Online(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue && n.DeletionTimestamp == nil
		}
	}
	return false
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
	if err := r.Get(ctx, types.NamespacedName{Name: name}, &n); err != nil {
		return err
	}
	if n.Labels[LabelRole] != RoleWorker || !Admitted(&n, "") || n.Spec.Unschedulable {
		return fmt.Errorf("node %q is not an online, approved worker", name)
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
			var n corev1.Node
			if err := r.Get(ctx, types.NamespacedName{Name: node}, &n); err != nil {
				return World{}, err
			}
			a := ""
			if len(controller) > 0 {
				a = controller[0]
			}
			if !Admitted(&n, a) {
				return World{}, fmt.Errorf("node %q is offline", node)
			}
		}
		return World{Claim: s.WorldPVC(), Node: node}, nil
	}
}
