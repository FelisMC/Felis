package distributed

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAFencedNodeStillCountsAsLost(t *testing.T) {
	lostAt := metav1.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)
	controller := controllerNode("c1", "10.0.0.1", corev1.ConditionTrue)
	controller.Labels[placement.LabelIdentity] = "c1"
	worker := readyWorker("w1")
	worker.Status.Conditions[0] = corev1.NodeCondition{
		Type: corev1.NodeReady, Status: corev1.ConditionUnknown, LastTransitionTime: lostAt,
	}
	Fence(worker, metav1.NewTime(lostAt.Add(10*time.Minute)))
	m := &Manager{
		Client:    fake.NewClientBuilder().WithScheme(clusterScheme(t)).WithObjects(controller, worker).Build(),
		Namespace: "minecraft", Controller: "c1",
	}

	lost, controllerOnline, err := m.LostNodes(context.Background())
	if err != nil || !controllerOnline {
		t.Fatalf("LostNodes: controller online = %v, %v; want true without an error", controllerOnline, err)
	}
	loss, listed := lost["w1"]
	if !listed || !loss.Fenced || !loss.Since.Equal(lostAt.Time) {
		t.Fatalf("w1 = %+v (listed: %v), want it fenced and lost since %s", loss, listed, lostAt)
	}
}
