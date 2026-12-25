package api

import (
	"context"
	"slices"
	"testing"

	"felis.lolicon.best/internal/restore"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestOnlyTheArchiveOfTheDamagedRestoreIsCondemned(t *testing.T) {
	job := runningRestore(t)
	job.UID = "current"
	ref := job.Annotations[restore.AnnotationBackupRef]
	for _, tc := range []struct {
		name  string
		owner types.UID
		exit  int32
		want  []string
	}{
		{"the archive is damaged", "current", ExitCorruptArchive, []string{ref}},
		{"the restore failed for another reason", "current", 1, nil},
		{"an earlier restore of another backup found damage", "earlier", ExitCorruptArchive, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c := lockCluster(t, job.DeepCopy(), exitedPod(job, tc.owner, tc.exit))
			got, err := NewK8sJobStatus(c, job.Namespace).CorruptBackupRefs(context.Background())
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("damaged archives = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func exitedPod(job *batchv1.Job, owner types.UID, exit int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: job.Name + "-pod", Namespace: job.Namespace, Labels: job.Spec.Template.Labels,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: owner, Controller: new(true)}},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exit}},
		}}},
	}
}
