//go:build k8sint

package build

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/k8sint"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAdmissionLetsOnlyTheBuildContainerHoldPrivileges(t *testing.T) {
	const image = "registry.felis.svc:5000/mirror/any:1"
	ctx := context.Background()
	jobController := k8sint.As(t, "")
	podOf := func(job *batchv1.Job) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: job.Name, Namespace: defaultNamespace, Labels: job.Spec.Template.Labels},
			Spec:       job.Spec.Template.Spec,
		}
	}
	buildPod := func(userNamespaces bool) *corev1.Pod {
		job, err := BuildJob(JobParams{
			BuildID: "bld-1", ImageRef: "registry.felis.svc:5000/user-uploads/sub-1:latest", ContextRef: "http://felis-api-internal/context",
			ServiceAccount: defaultServiceAccount, RegistryURL: "registry.felis.svc:5000",
			FelisImage: image, BuildKitImage: image, TrivyImage: image, UserNamespaces: userNamespaces,
		})
		if err != nil {
			t.Fatal(err)
		}
		return podOf(job)
	}
	builder := func(p *corev1.Pod) *corev1.Container {
		for i := range p.Spec.InitContainers {
			if p.Spec.InitContainers[i].Name == ContainerBuild {
				return &p.Spec.InitContainers[i]
			}
		}
		t.Fatal("the pod has no build container")
		return nil
	}

	for name, pod := range map[string]*corev1.Pod{
		"build in a user namespace": buildPod(true),
		"rootless build":            buildPod(false),
		"user namespace probe":      podOf(UsernsProbeJob(defaultNamespace, defaultServiceAccount, image, "userns-probe-1")),
	} {
		if err := jobController.Create(ctx, pod); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, tc := range map[string]struct {
		userNamespaces bool
		change         func(*corev1.Pod)
	}{
		"privileged in the host's user namespace": {true, func(p *corev1.Pod) { p.Spec.HostUsers = nil }},
		"extra capability without a user namespace": {false, func(p *corev1.Pod) {
			add := &builder(p).SecurityContext.Capabilities.Add
			*add = append(*add, "SYS_ADMIN")
		}},
		"root without a user namespace": {false, func(p *corev1.Pod) {
			sec := builder(p).SecurityContext
			sec.RunAsNonRoot, sec.RunAsUser = nil, new(int64(0))
		}},
		"privileged push": {true, func(p *corev1.Pod) {
			p.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: new(true)}
		}},
		"host directory": {true, func(p *corev1.Pod) {
			p.Spec.Volumes[0].VolumeSource = corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}
		}},
		"registry credential in the build container": {true, func(p *corev1.Pod) {
			builder(p).Env = append(builder(p).Env, p.Spec.Containers[0].Env...)
		}},
		"outside the egress lock": {true, func(p *corev1.Pod) { delete(p.Labels, LabelManagedBy) }},
	} {
		pod := buildPod(tc.userNamespaces)
		tc.change(pod)
		if err := jobController.Create(ctx, pod); !k8sint.DeniedBy(err, "felis-build-pods") {
			t.Errorf("%s: %v, want the build pod policy to refuse it", name, err)
		}
	}
}
