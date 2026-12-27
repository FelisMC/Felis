package fileedit

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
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

func TestAWriteIsRefusedOnceTheWorldIsHeld(t *testing.T) {
	held := errors.New("a restore holds the world")
	for op, refused := range map[string]bool{OpWrite: true, OpUpload: true, OpDelete: true, OpRead: false} {
		p := testParams(op)
		cs := fake.NewSimpleClientset()
		k := NewK8sRunner(cs)
		k.Admit = func(_ context.Context, server string) error {
			if server != p.Server {
				t.Errorf("asked about server %q, want %q", server, p.Server)
			}
			return held
		}
		_, err := k.createJob(context.Background(), p)
		jobs, listErr := cs.BatchV1().Jobs(p.Namespace).List(context.Background(), metav1.ListOptions{})
		if listErr != nil {
			t.Fatal(listErr)
		}
		if errors.Is(err, held) != refused || (len(jobs.Items) == 0) != refused {
			t.Errorf("%s on a held world: %v, %d Jobs; want refused %v", op, err, len(jobs.Items), refused)
		}
	}
}

func TestADeletionReportedAsFailedDoesNotRunLater(t *testing.T) {
	p := testParams(OpDelete)
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		create := action.(k8stesting.CreateAction)
		if err := cs.Tracker().Create(create.GetResource(), create.GetObject(), create.GetNamespace()); err != nil {
			t.Error(err)
		}
		return true, nil, apierrors.NewTimeoutError("the answer was lost", 1)
	})
	if _, err := NewK8sRunner(cs).Run(context.Background(), p); err == nil {
		t.Fatal("a creation without an answer was reported as done")
	}
	jobs, err := cs.BatchV1().Jobs(p.Namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(jobs.Items) != 0 {
		t.Fatalf("the deletion can still run: %+v %v", jobs, err)
	}
}

func TestADeletionThatOutlastsItsRequestIsListed(t *testing.T) {
	p := testParams(OpDelete)
	p.Path = "world"
	k := NewK8sRunner(fake.NewSimpleClientset(runningPod(p)))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := k.Run(ctx, p); err == nil {
		t.Fatal("a running deletion was reported as done")
	}
	ops, err := k.Ops(context.Background(), p.Namespace, p.Server)
	if err != nil || len(ops) != 1 || ops[0].Op != "delete" || ops[0].Path != "world" || ops[0].State != "running" {
		t.Fatalf("background operations = %+v, %v; want the running deletion of world", ops, err)
	}
	next := opParams(OpUpload)
	next.OpID, next.Async = "aaaaaaaaaaaa0002", true
	if err := k.Start(context.Background(), next); err != nil {
		t.Fatalf("an upload beside the deletion: %v", err)
	}
}

func TestAwaitPodKeepsWritesWaitingForTermination(t *testing.T) {
	p := testParams(OpWrite)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if got, err := NewK8sRunner(fake.NewSimpleClientset(runningPod(p))).awaitPod(ctx, p); err == nil || got != nil {
		t.Fatalf("a running writer was treated as finished: %v, %v", got, err)
	}
}

func runningPod(p JobParams) *corev1.Pod {
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "file-pod", Namespace: p.Namespace, Labels: filesLabels(p)},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{Name: containerName, State: running}},
		},
	}
}
