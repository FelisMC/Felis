package api

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/fileedit"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCancelNeverStopsAStartedFileOperation(t *testing.T) {
	onNode := func(phase corev1.PodPhase, since time.Duration) corev1.Pod {
		return corev1.Pod{Spec: corev1.PodSpec{NodeName: "w1"}, Status: corev1.PodStatus{Phase: phase, Conditions: []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(lockNow.Add(-since)),
		}}}}
	}
	for name, tc := range map[string]struct {
		pod       corev1.Pod
		cancelled bool
	}{
		"no node has room":         {corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}, true},
		"cannot start on its node": {onNode(corev1.PodPending, time.Hour), true},
		"start not yet reported":   {onNode(corev1.PodPending, time.Second), false},
		"running":                  {onNode(corev1.PodRunning, time.Hour), false},
	} {
		t.Run(name, func(t *testing.T) {
			const id = "0123456789abcdef"
			meta := metav1.ObjectMeta{Name: "move", Namespace: "minecraft", Labels: map[string]string{
				fileedit.LabelServer: "survival", fileedit.LabelAsync: "true", fileedit.LabelOpID: id,
			}}
			tc.pod.ObjectMeta = meta
			k, c := lockCluster(t, &batchv1.Job{ObjectMeta: meta}, &tc.pod)

			if _, err := k.CancelFileOp(context.Background(), "survival", id); (err == nil) != tc.cancelled {
				t.Fatalf("cancel = %v, want it accepted: %t", err, tc.cancelled)
			}
			err := c.Get(context.Background(), client.ObjectKey{Namespace: "minecraft", Name: "move"}, &batchv1.Job{})
			if apierrors.IsNotFound(err) != tc.cancelled {
				t.Fatalf("read the Job after the cancel = %v, want it gone: %t", err, tc.cancelled)
			}
		})
	}
}
