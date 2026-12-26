package maintenance

import (
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestBackupHoldsTheWorldOnlyWhileItReadsIt(t *testing.T) {
	complete := []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	for name, tc := range map[string]struct {
		labels     map[string]string
		conditions []batchv1.JobCondition
		kind       string
	}{
		"world being archived":                  {map[string]string{LabelArchivePending: "true"}, nil, KindBackup},
		"archive of a stopped world unrecorded": {map[string]string{LabelArchivePending: "true"}, complete, KindBackup},
		"copy of a live world being uploaded":   {map[string]string{LabelArchivePending: "true", LabelWorldCopied: "true"}, nil, ""},
		"copy of a live world unrecorded":       {map[string]string{LabelArchivePending: "true", LabelWorldCopied: "true"}, complete, ""},
		"live world perhaps still being copied": {map[string]string{LabelArchivePending: "true", LabelWorldCopied: WorldCopyUnconfirmed}, nil, KindBackup},
		"uploaded copy never confirmed":         {map[string]string{LabelArchivePending: "true", LabelWorldCopied: WorldCopyUnconfirmed}, complete, ""},
		"snapshot whose restore has not begun":  {map[string]string{LabelThenRestore: ThenRestorePending}, complete, KindRestore},
	} {
		t.Run(name, func(t *testing.T) {
			job := batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{LabelServer: "survival", LabelManagedBy: "felis-backup"}},
				Status:     batchv1.JobStatus{Conditions: tc.conditions},
			}
			for k, v := range tc.labels {
				job.Labels[k] = v
			}
			kind, held := Holder("survival", nil, []batchv1.Job{job}, time.Now())
			if kind != tc.kind || held != (tc.kind != "") {
				t.Fatalf("Holder = %q, %v; want %q", kind, held, tc.kind)
			}
		})
	}
}
