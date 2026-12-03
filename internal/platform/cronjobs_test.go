package platform

import (
	"testing"

	batchv1 "k8s.io/api/batch/v1"
)

func TestInClusterMaintenanceCronJobs(t *testing.T) {
	objs := InClusterMaintenanceCronJobs(Params{
		FelisImage: "ghcr.io/felismc/felis:dev",
		BackupPVC:  "felis-backups",
	})
	if len(objs) != 3 {
		t.Fatalf("len(InClusterMaintenanceCronJobs) = %d, want 3", len(objs))
	}
	seen := map[string]bool{}
	for _, obj := range objs {
		cj, ok := obj.(*batchv1.CronJob)
		if !ok {
			t.Fatalf("expected *batchv1.CronJob, got %T", obj)
		}
		seen[cj.Name] = true
		if cj.Namespace != DefaultControlNamespace {
			t.Errorf("%s namespace = %q, want %q", cj.Name, cj.Namespace, DefaultControlNamespace)
		}
		if cj.Spec.ConcurrencyPolicy != batchv1.ForbidConcurrent {
			t.Errorf("%s ConcurrencyPolicy = %q, want Forbid", cj.Name, cj.Spec.ConcurrencyPolicy)
		}
		pod := cj.Spec.JobTemplate.Spec.Template.Spec
		if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot {
			t.Errorf("%s must run as non-root", cj.Name)
		}
		if len(pod.Containers) != 1 || pod.Containers[0].SecurityContext == nil || !*pod.Containers[0].SecurityContext.ReadOnlyRootFilesystem {
			t.Errorf("%s container must enforce ReadOnlyRootFilesystem", cj.Name)
		}
	}
	for _, name := range []string{DBBackupCronJobName, WatchdogCronJobName, UpdateCheckCronJobName} {
		if !seen[name] {
			t.Errorf("missing CronJob %q", name)
		}
	}
}
