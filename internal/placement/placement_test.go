package placement

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func node(name, role string, ready bool, labels ...string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{LabelIdentity: name}}}
	if role != "" {
		n.Labels[LabelRole] = role
	}
	for i := 0; i+1 < len(labels); i += 2 {
		n.Labels[labels[i]] = labels[i+1]
	}
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}
	return n
}

func TestAdmitted(t *testing.T) {
	spoofed := node("b", RoleWorker, true, LabelApproved, "true")
	spoofed.Labels[LabelIdentity] = "a"
	for name, tc := range map[string]struct {
		n    *corev1.Node
		want bool
	}{
		"the controller":                   {node("a", RoleController, true), true},
		"another controller":               {node("c", RoleController, true), true},
		"an offline controller":            {node("c", RoleController, false), false},
		"an approved worker":               {node("w", RoleWorker, true, LabelApproved, "true"), true},
		"a worker awaiting approval":       {node("w", RoleWorker, true), false},
		"the controller's name, no role":   {node("a", "", true), false},
		"a worker named as the controller": {node("a", RoleWorker, true, LabelApproved, "true"), false},
		"someone else's identity":          {spoofed, false},
		"no role at all":                   {node("x", "", true), false},
	} {
		if got := Admitted(tc.n, "a"); got != tc.want {
			t.Errorf("%s: Admitted = %v, want %v", name, got, tc.want)
		}
	}
	gone := node("c", RoleController, true)
	now := metav1.Now()
	gone.DeletionTimestamp = &now
	if Admitted(gone, "a") {
		t.Error("a node being deleted is admitted")
	}
}

func TestWorkerRefusesControllers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cordoned := node("z", RoleWorker, true, LabelApproved, "true")
	cordoned.Spec.Unschedulable = true
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(node("w", RoleWorker, true, LabelApproved, "true"), node("c", RoleController, true), cordoned).Build()
	ctx := context.Background()
	if err := Worker(ctx, cl, "w"); err != nil {
		t.Errorf("approved worker: %v", err)
	}
	for _, name := range []string{"c", "z", "missing"} {
		if err := Worker(ctx, cl, name); err == nil {
			t.Errorf("%s passed as a worker", name)
		}
	}
}

func TestResolveFindsTheWorldsNode(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	pinned := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "pinned", Namespace: "mc"}, Spec: v1alpha1.MinecraftServerSpec{NodeName: "w"}}
	ran := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "ran", Namespace: "mc"}, Status: v1alpha1.MinecraftServerStatus{NodeName: "c"}}
	home := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "home", Namespace: "mc"}}
	lost := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "lost", Namespace: "mc"}, Spec: v1alpha1.MinecraftServerSpec{NodeName: "gone"}}
	live := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "live", Namespace: "mc"}, Spec: v1alpha1.MinecraftServerSpec{NodeName: "w"}, Status: v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseRunning, NodeName: "c"}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pinned, ran, home, lost, live,
		node("a", RoleController, true), node("c", RoleController, true), node("w", RoleWorker, true, LabelApproved, "true"), node("gone", RoleWorker, false, LabelApproved, "true")).Build()
	resolve := Resolve(cl, "mc", "a")
	ctx := context.Background()
	for server, want := range map[string]string{"pinned": "w", "ran": "c", "home": "a", "live": "c"} {
		w, err := resolve(ctx, server)
		if err != nil || w.Node != want || w.Claim == "" {
			t.Errorf("%s = %+v (%v), want node %s", server, w, err, want)
		}
	}
	if _, err := resolve(ctx, "lost"); err == nil {
		t.Error("a world on an offline node resolved")
	}
}

func TestIsControlPlaneNode(t *testing.T) {
	cases := []struct {
		name string
		node *corev1.Node
		want bool
	}{
		{"nil", nil, false},
		{"worker", node("w1", RoleWorker, true, LabelApproved, "true"), false},
		{"controller role", node("c1", RoleController, true), true},
		{"k3s control-plane", node("c2", "", true, LabelK8sControlPlane, "true"), true},
		{"kubeadm control-plane", node("c3", "", true, LabelK8sControlPlane, ""), true},
		{"legacy master", node("c4", "", true, LabelK8sMaster, ""), true},
	}
	for _, tc := range cases {
		if got := IsControlPlaneNode(tc.node); got != tc.want {
			t.Errorf("%s: IsControlPlaneNode = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPlacementNodeAffinities(t *testing.T) {
	cp := ControlPlaneNodeAffinity()
	if cp == nil || cp.NodeAffinity == nil || cp.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatalf("ControlPlaneNodeAffinity missing required nodeAffinity: %+v", cp)
	}
	cpTerms := cp.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(cpTerms) != 2 ||
		len(cpTerms[0].MatchExpressions) != 1 ||
		cpTerms[0].MatchExpressions[0].Key != LabelK8sControlPlane ||
		cpTerms[0].MatchExpressions[0].Operator != corev1.NodeSelectorOpExists ||
		len(cpTerms[1].MatchExpressions) != 1 ||
		cpTerms[1].MatchExpressions[0].Key != LabelRole ||
		len(cpTerms[1].MatchExpressions[0].Values) != 1 ||
		cpTerms[1].MatchExpressions[0].Values[0] != RoleController {
		t.Fatalf("unexpected ControlPlaneNodeAffinity terms: %+v", cpTerms)
	}

	execAff := ApprovedExecutionNodeAffinity()
	if execAff == nil || execAff.NodeAffinity == nil || execAff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatalf("ApprovedExecutionNodeAffinity missing required nodeAffinity: %+v", execAff)
	}
	execTerms := execAff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(execTerms) != 3 || len(execTerms[2].MatchExpressions) != 2 {
		t.Fatalf("unexpected ApprovedExecutionNodeAffinity terms: %+v", execTerms)
	}
	if execTerms[2].MatchExpressions[0].Key != LabelRole ||
		execTerms[2].MatchExpressions[0].Values[0] != RoleWorker ||
		execTerms[2].MatchExpressions[1].Key != LabelApproved ||
		execTerms[2].MatchExpressions[1].Values[0] != "true" {
		t.Fatalf("unexpected worker approval term: %+v", execTerms[2].MatchExpressions)
	}
}
