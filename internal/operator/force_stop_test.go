package operator_test

import (
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestForceStopHoldsTheWorldUntilTheOldProcessIsGone(t *testing.T) {
	container := strings.Repeat("a", 64)
	server := runningServer()
	server.Spec.DesiredState = v1alpha1.DesiredStopped
	server.Status.Phase = v1alpha1.PhaseStopping
	server.Annotations = map[string]string{v1alpha1.AnnotationKill: "2026-06-25T12:00:00Z"}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace},
		Spec:       appsv1.StatefulSetSpec{Replicas: new(int32(0))},
	}
	now := fixedNow()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: server.Name + "-0", Namespace: server.Namespace,
			DeletionTimestamp: &now, Finalizers: []string{"felis.test/still-saving"},
		},
		Spec: corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "minecraft", ContainerID: "containerd://" + container,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}}},
	}
	r, c := newReconciler(t, fakeProber{}, server, rconSecret(), sts, pod)
	r.HibernateNamespace = "felis"
	key := client.ObjectKeyFromObject(server)

	for range 2 {
		reconcile(t, r, server.Name)
	}
	var got v1alpha1.MinecraftServer
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if _, pending := got.Annotations[v1alpha1.AnnotationKill]; !pending || got.Status.Phase != v1alpha1.PhaseStopping {
		t.Fatalf("phase %s, request pending %v while the old process still has the world open", got.Status.Phase, pending)
	}
	var jobs batchv1.JobList
	if err := c.List(t.Context(), &jobs, client.InNamespace("felis")); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 {
		t.Fatalf("%d node jobs for one force stop, want 1", len(jobs.Items))
	}
	spec := jobs.Items[0].Spec.Template.Spec
	if spec.NodeName != "node-a" || !slices.Contains(spec.Containers[0].Command, container) {
		t.Fatalf("node job on %q runs %v, want it to end %s on node-a", spec.NodeName, spec.Containers[0].Command, container)
	}

	if err := c.Get(t.Context(), client.ObjectKeyFromObject(pod), pod); err != nil {
		t.Fatal(err)
	}
	pod.Finalizers = nil
	if err := c.Update(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r, server.Name)
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if _, pending := got.Annotations[v1alpha1.AnnotationKill]; pending || got.Status.Phase != v1alpha1.PhaseStopped {
		t.Fatalf("phase %s, request pending %v after the process ended, want Stopped", got.Status.Phase, pending)
	}
}
