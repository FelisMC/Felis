package fileedit

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRunWaitsForABusyServersSlot(t *testing.T) {
	p := testParams(OpWrite)
	cs := fake.NewSimpleClientset()
	k := NewK8sRunner(cs)
	k.MaxSyncPerServer = 1
	if !k.acquireSync(p.Server) {
		t.Fatal("an idle server has no slot")
	}
	jobs := func() int {
		list, err := cs.BatchV1().Jobs(p.Namespace).List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return len(list.Items)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := k.Run(ctx, p)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("refused while the other operation could still finish: %v", err)
	case <-time.After(3 * pollInterval):
	}
	if n := jobs(); n != 0 {
		t.Fatalf("%d Jobs started beyond the server's limit", n)
	}
	k.releaseSync(p.Server)
	for deadline := time.Now().Add(syncWait); jobs() == 0; time.Sleep(pollInterval) {
		if time.Now().After(deadline) {
			t.Fatal("the waiting operation did not start once the slot was free")
		}
	}
	cancel()
	<-done
}

func TestAwaitPodKeepsWritesWaitingForTermination(t *testing.T) {
	p := testParams(OpWrite)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "file-pod", Namespace: p.Namespace, Labels: filesLabels(p)},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: containerName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if got, err := NewK8sRunner(fake.NewSimpleClientset(pod)).awaitPod(ctx, p); err == nil || got != nil {
		t.Fatalf("a running writer was treated as finished: %v, %v", got, err)
	}
}
