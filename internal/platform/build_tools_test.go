package platform

import (
	"testing"

	"felis.lolicon.best/internal/naming"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestBuildToolsCronJob(t *testing.T) {
	base := Params{
		FelisImage:    "registry.felis.svc:5000/felis:v1",
		VelocityCIDRs: []string{"10.0.0.5/32"},
	}
	for _, obj := range Workloads(base) {
		if cj, ok := obj.(*batchv1.CronJob); ok && cj.Name == BuildToolsCronJobName {
			t.Fatal("build-tools CronJob rendered without BuildToolsStatusHostPath")
		}
	}

	p := base
	p.BuildToolsStatusHostPath = BuildToolsStatusHostPath
	var cj *batchv1.CronJob
	for _, obj := range Workloads(p) {
		if c, ok := obj.(*batchv1.CronJob); ok && c.Name == BuildToolsCronJobName {
			cj = c
		}
	}
	if cj == nil {
		t.Fatal("build-tools CronJob not rendered when BuildToolsStatusHostPath is set")
	}
	if cj.Namespace != DefaultControlNamespace {
		t.Fatalf("CronJob namespace = %q, want %q", cj.Namespace, DefaultControlNamespace)
	}
	if cj.Spec.Schedule != buildToolsSchedule {
		t.Fatalf("CronJob schedule = %q, want %q", cj.Spec.Schedule, buildToolsSchedule)
	}
	if cj.Spec.ConcurrencyPolicy != batchv1.ForbidConcurrent {
		t.Fatalf("ConcurrencyPolicy = %q, want Forbid", cj.Spec.ConcurrencyPolicy)
	}
	pod := cj.Spec.JobTemplate.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatal("build-tools CronJob must disable service account token automount")
	}
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot {
		t.Fatal("build-tools CronJob must run as non-root")
	}
	if len(pod.Containers) != 1 {
		t.Fatalf("containers = %d, want 1", len(pod.Containers))
	}
	c := pod.Containers[0]
	if c.SecurityContext == nil || c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatal("build-tools container must use ReadOnlyRootFilesystem")
	}
	if len(c.Env) != 1 || c.Env[0].Name != RegistryPlatformTokenEnv ||
		c.Env[0].ValueFrom == nil || c.Env[0].ValueFrom.SecretKeyRef == nil ||
		c.Env[0].ValueFrom.SecretKeyRef.Name != naming.RegistryAuthSecretName ||
		c.Env[0].ValueFrom.SecretKeyRef.Key != registryPlatformTokenKey {
		t.Fatalf("unexpected build-tools env: %+v", c.Env)
	}
	var hasStatusHostPath bool
	for _, v := range pod.Volumes {
		if v.Name == buildToolsStatusVolume && v.HostPath != nil && v.HostPath.Path == BuildToolsStatusHostPath &&
			v.HostPath.Type != nil && *v.HostPath.Type == corev1.HostPathDirectoryOrCreate {
			hasStatusHostPath = true
		}
	}
	if !hasStatusHostPath {
		t.Fatal("build-tools CronJob missing status hostPath volume")
	}

	btLabels := controlPlanePodLabels(ComponentBuildTools)
	if !admits(t, RegistryIngressPolicy(p), DefaultControlNamespace, btLabels, 5000) {
		t.Fatal("RegistryIngressPolicy must admit build-tools CronJob")
	}
	if !admits(t, PostgresIngressPolicy(p), DefaultControlNamespace, btLabels, PostgresPort) {
		t.Fatal("PostgresIngressPolicy must admit build-tools CronJob")
	}
	if admits(t, PostgresIngressPolicy(p), DefaultMinecraftNamespace, btLabels, PostgresPort) {
		t.Fatal("PostgresIngressPolicy must not admit build-tools labels from minecraft namespace")
	}
}
