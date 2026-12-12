package operator_test

import (
	"context"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestServersStartOnlyWhenEgressKeepsThemOffEveryNode(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker"},
		Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeHostName, Address: "worker"},
			{Type: corev1.NodeInternalIP, Address: "10.0.0.7"},
			{Type: corev1.NodeExternalIP, Address: "203.0.113.7"},
		}},
	}
	for _, tc := range []struct {
		name        string
		deny, allow []string
		reachable   string
	}{
		{"a public node address left open", nil, nil, "203.0.113.7"},
		{"an allowed LAN range that holds a node", []string{"203.0.113.7/32"}, []string{"10.0.0.0/24"}, "10.0.0.7"},
		{"every node address denied", []string{"203.0.113.7/32"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := runningServer()
			r, c := newReconciler(t, fakeProber{}, server, rconSecret(), node)
			r.NodeLister = c
			egress := platform.ServerEgressPolicies(platform.Params{
				ControlNamespace: "felis", MinecraftNamespace: "minecraft",
				ServerEgressDenyCIDRs: tc.deny, ServerEgressAllowCIDRs: tc.allow,
			})[0]
			var live networkingv1.NetworkPolicy
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(egress), &live); err != nil {
				t.Fatal(err)
			}
			live.Spec = egress.Spec
			if err := c.Update(context.Background(), &live); err != nil {
				t.Fatal(err)
			}

			reconcile(t, r, server.Name)

			var sts appsv1.StatefulSet
			err := c.Get(context.Background(), client.ObjectKeyFromObject(server), &sts)
			if tc.reachable == "" {
				if err != nil {
					t.Fatalf("StatefulSet with every node address denied: %v", err)
				}
				return
			}
			if !apierrors.IsNotFound(err) {
				t.Fatalf("StatefulSet created while game servers can reach %s: %v", tc.reachable, err)
			}
			var updated v1alpha1.MinecraftServer
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(server), &updated); err != nil {
				t.Fatal(err)
			}
			cond := meta.FindStatusCondition(updated.Status.Conditions, v1alpha1.ConditionReady)
			if cond == nil || cond.Reason != "NodeAddressReachable" || !strings.Contains(cond.Message, tc.reachable) {
				t.Fatalf("Ready condition = %+v, want NodeAddressReachable naming %s", cond, tc.reachable)
			}
		})
	}
}
