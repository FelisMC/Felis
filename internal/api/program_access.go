package api

import (
	"context"
	"slices"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const gamePortPolicyName = "felis-allow-game-from-programs"

// SyncProgramAccess opens the game port to programs, except on the system servers and the protected ones: whoever connects there directly names the player they are.
func (a *API) SyncProgramAccess(ctx context.Context) error {
	a.gamePortsMu.Lock()
	defer a.gamePortsMu.Unlock()
	owners, err := a.Repo.ServerOwners(ctx)
	if err != nil {
		return err
	}
	closed := []string{naming.SystemLoginServer, naming.SystemLobbyServer}
	for name, owner := range owners {
		if owner.Protected {
			closed = append(closed, name)
		}
	}
	slices.Sort(closed)
	return a.Cluster.OpenGamePorts(ctx, slices.Compact(closed))
}

func (k *K8sCluster) OpenGamePorts(ctx context.Context, except []string) error {
	if k.NoNetworkPolicies {
		return nil
	}
	desired := gamePortPolicy(k.namespace, except)
	var stored networkingv1.NetworkPolicy
	err := k.c.Get(ctx, client.ObjectKeyFromObject(desired), &stored)
	if apierrors.IsNotFound(err) {
		return k.c.Create(ctx, desired)
	}
	if err != nil || equality.Semantic.DeepEqual(stored.Spec, desired.Spec) {
		return err
	}
	stored.Spec = desired.Spec
	return k.c.Update(ctx, &stored)
}

func gamePortPolicy(namespace string, except []string) *networkingv1.NetworkPolicy {
	tcp, game := corev1.ProtocolTCP, intstr.FromInt32(25565)
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: gamePortPolicyName, Namespace: namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels:      map[string]string{v1alpha1.LabelComponent: gamePodComponent},
				MatchExpressions: []metav1.LabelSelectorRequirement{{Key: v1alpha1.LabelServer, Operator: metav1.LabelSelectorOpNotIn, Values: except}},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{v1alpha1.LabelProgram: "true"}}}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &game}},
			}},
		},
	}
}
