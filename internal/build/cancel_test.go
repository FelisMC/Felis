package build

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const cancelledID = "bld-1"

// oneBuild holds a single row with the compare-and-set rules of the Store interface.
type oneBuild struct {
	Store
	mu       sync.Mutex
	bld      Build
	admitted []string
}

func newRunningBuild() *oneBuild {
	return &oneBuild{bld: Build{
		ID:       cancelledID,
		ImageRef: "registry.test:5000/user-uploads/sub-1:latest",
		Status:   StatusBuilding,
		JobName:  BuildJobName(cancelledID),
	}}
}

func (s *oneBuild) GetBuild(context.Context, string) (*Build, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bld := s.bld
	return &bld, nil
}

func (s *oneBuild) FinishBuild(_ context.Context, _ string, status Status, msg string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bld.Status.terminal() {
		return ErrAlreadyTerminal
	}
	s.bld.Status, s.bld.Error = status, msg
	return nil
}

func (s *oneBuild) AdmitBuild(_ context.Context, img Image) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bld.Status.terminal() {
		return ErrAlreadyTerminal
	}
	s.bld.Status = StatusSucceeded
	s.admitted = append(s.admitted, img.ImageRef)
	return nil
}

// runningJob counts as running until it is deleted.
type runningJob struct {
	Jobs
	deleted  bool
	onDelete func()
}

func (j *runningJob) JobPhase(context.Context, string) (JobPhase, error) {
	if j.deleted {
		return JobUnknown, nil
	}
	return JobRunning, nil
}

func (j *runningJob) CancelBuildJob(context.Context, string) error {
	j.deleted = true
	j.onDelete()
	return nil
}

func exited(code int32) corev1.ContainerState {
	return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code}}
}

func scannedPod(push corev1.ContainerState) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BuildJobName(cancelledID) + "-x",
			Namespace: defaultNamespace,
			Labels:    map[string]string{LabelBuildID: cancelledID},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{{Name: ContainerScanGate, State: exited(0)}},
			ContainerStatuses:     []corev1.ContainerStatus{{Name: ContainerPush, State: push}},
		},
	}
}

func TestCancelFollowsWhatThePushDid(t *testing.T) {
	pushing := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	for name, tc := range map[string]struct {
		before, after corev1.ContainerState
		published     bool
	}{
		"published while the job still counts as running": {before: exited(0), after: exited(0), published: true},
		"published while the job is being deleted":        {before: pushing, after: exited(0), published: true},
		"interrupted": {before: pushing, after: exited(1)},
	} {
		t.Run(name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(scannedPod(tc.before))
			store := newRunningBuild()
			jobs := &runningJob{onDelete: func() {
				time.AfterFunc(podStopPoll, func() {
					if _, err := cs.CoreV1().Pods(defaultNamespace).Update(context.Background(), scannedPod(tc.after), metav1.UpdateOptions{}); err != nil {
						t.Errorf("end the push: %v", err)
					}
				})
			}}
			b := &Builder{Store: store, Jobs: jobs, Outcomes: NewK8sOutcomes(cs, Config{})}

			_, err := b.Cancel(t.Context(), cancelledID)
			if tc.published {
				if !errors.Is(err, ErrAlreadyTerminal) || store.bld.Status != StatusSucceeded || len(store.admitted) != 1 {
					t.Fatalf("Cancel = %v, build %s, admitted %q; want the published image recorded", err, store.bld.Status, store.admitted)
				}
				return
			}
			if err != nil || store.bld.Status != StatusCancelled || len(store.admitted) != 0 {
				t.Fatalf("Cancel = %v, build %s, admitted %q; want a cancelled build without an image", err, store.bld.Status, store.admitted)
			}
		})
	}
}

func TestSyncDuringACancelRecordsNoFailure(t *testing.T) {
	store := newRunningBuild()
	jobs := &runningJob{}
	b := &Builder{Store: store, Jobs: jobs}
	synced := make(chan error, 1)
	jobs.onDelete = func() {
		done := make(chan struct{})
		go func() {
			_, err := b.Sync(context.Background(), cancelledID)
			synced <- err
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
		}
	}

	if _, err := b.Cancel(t.Context(), cancelledID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if err := <-synced; err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if store.bld.Status != StatusCancelled {
		t.Fatalf("build is %s (%s), want cancelled", store.bld.Status, store.bld.Error)
	}
}
