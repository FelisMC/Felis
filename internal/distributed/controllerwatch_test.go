package distributed

import (
	"context"
	"slices"
	"testing"

	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func controllerNode(name, address string, ready corev1.ConditionStatus) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{placement.LabelRole: placement.RoleController}},
		Status: corev1.NodeStatus{
			Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: address}},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}},
		},
	}
}

func clusterDNS(name, node string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: metav1.NamespaceSystem, OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "coredns", UID: "coredns", Controller: new(true)},
		}},
		Spec: corev1.PodSpec{NodeName: node},
	}
}

// watchOnC2 watches c1, which stopped reporting while it runs the cluster DNS and holds the database volume, and the healthy c3.
func watchOnC2(t *testing.T, answering ...string) *ControllerWatch {
	t.Helper()
	volume := "pvc-postgres"
	c := fake.NewClientBuilder().WithScheme(clusterScheme(t)).WithObjects(
		clusterDNS("dns-c1", "c1"),
		clusterDNS("dns-c3", "c3"),
		controllerNode("c1", "10.0.0.1", corev1.ConditionUnknown),
		controllerNode("c2", "10.0.0.2", corev1.ConditionTrue),
		controllerNode("c3", "10.0.0.3", corev1.ConditionTrue),
		&storagev1.VolumeAttachment{
			ObjectMeta: metav1.ObjectMeta{Name: "csi-postgres"},
			Spec: storagev1.VolumeAttachmentSpec{
				Attacher: "driver.longhorn.io", NodeName: "c1",
				Source: storagev1.VolumeAttachmentSource{PersistentVolumeName: &volume},
			},
		},
	).Build()
	return &ControllerWatch{Client: c, Self: "c2", Answers: func(_ context.Context, address string) bool {
		return slices.Contains(answering, address)
	}}
}

func check(t *testing.T, w *ControllerWatch, rounds int) {
	t.Helper()
	for range rounds {
		if err := w.Check(context.Background()); err != nil {
			t.Fatalf("check: %v", err)
		}
	}
}

func getController(t *testing.T, c client.Client, name string) *corev1.Node {
	t.Helper()
	var n corev1.Node
	if err := c.Get(context.Background(), types.NamespacedName{Name: name}, &n); err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return &n
}

func outOfService(n *corev1.Node) bool {
	return slices.ContainsFunc(n.Spec.Taints, func(taint corev1.Taint) bool { return taint.Key == corev1.TaintNodeOutOfService })
}

func servicesOn(t *testing.T, c client.Client) []string {
	t.Helper()
	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace(metav1.NamespaceSystem)); err != nil {
		t.Fatalf("list cluster services: %v", err)
	}
	var nodes []string
	for _, p := range pods.Items {
		nodes = append(nodes, p.Spec.NodeName)
	}
	return nodes
}

func TestVolumesLeaveOnlyAControllerThatIsOff(t *testing.T) {
	for _, tc := range []struct {
		name      string
		answering []string
		released  bool
	}{
		{"powered off", []string{"10.0.0.3"}, true},
		{"still running", []string{"10.0.0.1", "10.0.0.3"}, false},
		{"watch cut off from both others", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := watchOnC2(t, tc.answering...)
			check(t, w, 1)
			if outOfService(getController(t, w.Client, "c1")) {
				t.Fatal("one unanswered probe released the volumes")
			}
			check(t, w, 30)
			if got := outOfService(getController(t, w.Client, "c1")); got != tc.released {
				t.Fatalf("volumes of c1 released = %v, want %v", got, tc.released)
			}
			services := servicesOn(t, w.Client)
			if moved := !slices.Contains(services, "c1"); moved != tc.released || !slices.Contains(services, "c3") {
				t.Fatalf("cluster services left on %v; want those of c1 moved = %v and those of c3 untouched", services, tc.released)
			}
			for _, healthy := range []string{"c2", "c3"} {
				if outOfService(getController(t, w.Client, healthy)) {
					t.Fatalf("volumes of the healthy controller %s were released", healthy)
				}
			}
		})
	}
}

func TestReturnedControllerKeepsItsVolumes(t *testing.T) {
	ctx := context.Background()
	w := watchOnC2(t, "10.0.0.3")
	check(t, w, 30)
	n := getController(t, w.Client, "c1")
	if !outOfService(n) {
		t.Fatal("the volumes of c1 were not released")
	}
	n.Status.Conditions[0].Status = corev1.ConditionTrue
	if err := w.Client.Status().Update(ctx, n); err != nil {
		t.Fatalf("bring c1 back: %v", err)
	}
	check(t, w, 1)
	if outOfService(getController(t, w.Client, "c1")) {
		t.Fatal("c1 is back and its volumes can still be taken away")
	}
}
