package api

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type fakeJobStatus struct {
	jobs []AsyncJob
	err  error
	got  string
}

func (f *fakeJobStatus) LatestJobs(_ context.Context, server string) ([]AsyncJob, error) {
	f.got = server
	return f.jobs, f.err
}

func (f *fakeJobStatus) RestoreJobs(context.Context) ([]AsyncJob, error) {
	return f.jobs, f.err
}

func TestEndUnstartedJobsSparesARunningRestore(t *testing.T) {
	started := metav1.NewTime(lockNow.Add(-2 * time.Hour))
	running := runningRestore(t)
	running.Status.StartTime = &started
	waiting := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "backup-creative-1", Namespace: "minecraft",
			Labels: map[string]string{maintenance.LabelServer: "creative", maintenance.LabelManagedBy: "felis-backup"}},
		Status: batchv1.JobStatus{StartTime: &started},
	}
	podOf := func(job string, state corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: job + "-pod", Namespace: "minecraft", Labels: map[string]string{"job-name": job}},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "main", State: state}}},
		}
	}
	_, c := lockCluster(t, running, waiting,
		podOf(running.Name, corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}}),
		podOf(waiting.Name, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}))
	if err := NewK8sJobStatus(c, "minecraft").EndUnstartedJobs(context.Background(), lockNow); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int64{running.Name: 60, waiting.Name: 1} {
		var job batchv1.Job
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: "minecraft", Name: name}, &job); err != nil {
			t.Fatal(err)
		}
		if got := job.Spec.ActiveDeadlineSeconds; got == nil || *got != want {
			t.Errorf("%s: deadline = %v, want %d seconds", name, got, want)
		}
	}
}
