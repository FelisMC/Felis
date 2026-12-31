package operator_test

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/operator"
	"felis.lolicon.best/internal/placement"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func frpClient() *v1alpha1.MinecraftServer {
	return &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "tunnel", Namespace: "minecraft", Generation: 1, UID: "uid-tunnel"},
		Spec: v1alpha1.MinecraftServerSpec{
			Subdomain: "tunnel", DesiredState: v1alpha1.DesiredRunning, Image: "registry.internal/mirror/frpc:0",
			Storage: v1alpha1.StorageSpec{Size: "1Gi"},
			Program: &v1alpha1.ProgramSpec{Kind: v1alpha1.ProgramFrpc, Reach: v1alpha1.ProgramReach{
				GameEntry: true, Servers: []string{"survival"}, CIDRs: []string{"10.0.0.0/8"},
			}},
		},
	}
}

// admits evaluates the egress rules the way a network plugin does, for a Pod by its labels or for an address.
func admits(t *testing.T, policies []networkingv1.NetworkPolicy, pod map[string]string, addr string, port int32) bool {
	t.Helper()
	return slices.ContainsFunc(policies, func(policy networkingv1.NetworkPolicy) bool {
		return slices.ContainsFunc(policy.Spec.Egress, func(rule networkingv1.NetworkPolicyEgressRule) bool {
			onPort := len(rule.Ports) == 0 || slices.ContainsFunc(rule.Ports, func(p networkingv1.NetworkPolicyPort) bool {
				return p.Port == nil || p.Port.IntVal == port
			})
			toPeer := len(rule.To) == 0 || slices.ContainsFunc(rule.To, func(peer networkingv1.NetworkPolicyPeer) bool {
				if peer.IPBlock != nil {
					ip := netip.MustParseAddr(addr)
					excepted := slices.ContainsFunc(peer.IPBlock.Except, func(cidr string) bool { return netip.MustParsePrefix(cidr).Contains(ip) })
					return netip.MustParsePrefix(peer.IPBlock.CIDR).Contains(ip) && !excepted
				}
				selector, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
				if err != nil {
					t.Fatal(err)
				}
				return pod != nil && peer.NamespaceSelector == nil && selector.Matches(labels.Set(pod))
			})
			return onPort && toPeer
		})
	})
}

func TestAProgramReachesWhatItWasGivenAndNeverAGamePortOrANode(t *testing.T) {
	game := runningServer()
	game.Spec.ExtraPorts = []v1alpha1.ExtraPort{{Port: 8123, Protocol: corev1.ProtocolTCP}}
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{placement.LabelApproved: "true"}},
		Spec:       corev1.NodeSpec{PodCIDRs: []string{"10.42.0.0/24"}},
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.7"}}},
	}
	r, c := newReconciler(t, fakeProber{}, game, rconSecret(), frpClient(), node)
	r.NodeLister, r.HibernateNamespace = c, "felis"
	reconcile(t, r, "survival")
	reconcile(t, r, "tunnel")

	var program, target appsv1.StatefulSet
	for name, sts := range map[string]*appsv1.StatefulSet{"tunnel": &program, "survival": &target} {
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: "minecraft", Name: name}, sts); err != nil {
			t.Fatalf("StatefulSet %s: %v", name, err)
		}
	}
	var all networkingv1.NetworkPolicyList
	if err := c.List(context.Background(), &all); err != nil {
		t.Fatal(err)
	}
	applied := slices.DeleteFunc(all.Items, func(policy networkingv1.NetworkPolicy) bool {
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
		if err != nil {
			t.Fatal(err)
		}
		return selector.Empty() || !selector.Matches(labels.Set(program.Spec.Template.Labels))
	})
	if len(applied) == 0 {
		t.Fatal("no policy selects the program's Pod")
	}

	gamePod := target.Spec.Template.Labels
	for _, d := range []struct {
		what string
		pod  map[string]string
		addr string
		port int32
		want bool
	}{
		{"the server's additional port", gamePod, "10.42.0.9", 8123, true},
		{"the server's game port", gamePod, "10.42.0.9", operator.GamePort, false},
		{"the server's console", gamePod, "10.42.0.9", 25575, false},
		{"a machine of the granted network", nil, "10.9.9.9", 80, true},
		{"the node itself", nil, "10.0.0.7", 6443, false},
		{"any other Pod", nil, "10.42.0.10", 8080, false},
		{"a machine of another private network", nil, "192.168.1.10", 80, false},
	} {
		if got := admits(t, applied, d.pod, d.addr, d.port); got != d.want {
			t.Errorf("connecting to %s is admitted: %v, want %v", d.what, got, d.want)
		}
	}
}

func TestAProgramHoldsNoSecretOfThePlatform(t *testing.T) {
	r, c := newReconciler(t, fakeProber{}, frpClient())
	r.NodeLister = c
	reconcile(t, r, "tunnel")
	var sts appsv1.StatefulSet
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "minecraft", Name: "tunnel"}, &sts); err != nil {
		t.Fatal(err)
	}
	pod := sts.Spec.Template.Spec
	raw, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "secret") {
		t.Errorf("the program's Pod refers to a Secret: %s", raw)
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("the program's Pod gets a token for the cluster")
	}
}
