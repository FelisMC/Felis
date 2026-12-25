package distributed

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func clusterScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	return scheme
}

func worldLossManager(t *testing.T, workerReady corev1.ConditionStatus) *Manager {
	t.Helper()
	pod := func(name, server, node string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "minecraft", Labels: map[string]string{v1alpha1.LabelServer: server}},
			Spec:       corev1.PodSpec{NodeName: node},
		}
	}
	c := fake.NewClientBuilder().WithScheme(clusterScheme(t)).WithObjects(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "w1", Labels: map[string]string{placement.LabelRole: placement.RoleWorker}},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: workerReady}}},
		},
		&v1alpha1.MinecraftServer{
			ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
			Spec:       v1alpha1.MinecraftServerSpec{NodeName: "w1"},
		},
		pod("survival-0", "survival", "w1"),
		pod("backup-survival", "survival", "w1"),
		pod("export-survival", "survival", "w2"),
		pod("creative-0", "creative", "w1"),
	).Build()
	return &Manager{Client: c, Namespace: "minecraft", Controller: "main"}
}

func podNames(t *testing.T, m *Manager) []string {
	t.Helper()
	var pods corev1.PodList
	if err := m.Client.List(context.Background(), &pods, client.InNamespace(m.Namespace)); err != nil {
		t.Fatalf("list pods: %v", err)
	}
	var names []string
	for _, p := range pods.Items {
		names = append(names, p.Name)
	}
	slices.Sort(names)
	return names
}

func TestConfirmWorldLostReleasesOnlyThePodsOfTheLostWorld(t *testing.T) {
	requestedAt := time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)
	cases := map[string]struct {
		ready     corev1.ConditionStatus
		err       error
		confirmed bool
		pods      []string
	}{
		"node lost": {
			ready: corev1.ConditionUnknown, confirmed: true,
			pods: []string{"creative-0", "export-survival"},
		},
		"node online": {
			ready: corev1.ConditionTrue, err: ErrNodeNotLost,
			pods: []string{"backup-survival", "creative-0", "export-survival", "survival-0"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := worldLossManager(t, tc.ready)
			if err := m.ConfirmWorldLost(context.Background(), "survival", requestedAt); !errors.Is(err, tc.err) {
				t.Fatalf("ConfirmWorldLost = %v, want %v", err, tc.err)
			}
			if got := podNames(t, m); !slices.Equal(got, tc.pods) {
				t.Errorf("pods left = %v, want %v", got, tc.pods)
			}
			confirmed, err := m.WorldLossConfirmed(context.Background(), "survival", requestedAt)
			if err != nil || confirmed != tc.confirmed {
				t.Errorf("WorldLossConfirmed = %v, %v; want %v", confirmed, err, tc.confirmed)
			}
		})
	}
}
