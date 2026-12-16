package operator

import (
	"slices"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestOperatorUpgradeKeepsRunningServerPod(t *testing.T) {
	server := &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
		Spec: v1alpha1.MinecraftServerSpec{
			Subdomain:    "survival",
			DesiredState: v1alpha1.DesiredRunning,
			Image:        "registry.internal/felis/paper:latest",
			JavaMemory:   "4G",
		},
	}
	desired, err := buildStatefulSetWith(server, 1, podOptions{FelisImage: "felis:test"})
	if err != nil {
		t.Fatal(err)
	}
	existing := desired.DeepCopy()
	containers := existing.Spec.Template.Spec.Containers
	game := &containers[slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == containerName })]
	// Templates stamped before the policy existed left it empty.
	game.TerminationMessagePolicy = ""
	stamp, err := podTemplateStamp(&existing.Spec.Template, "felis:test")
	if err != nil {
		t.Fatal(err)
	}
	existing.Annotations = map[string]string{PodTemplateAnnotation: stamp}
	game.TerminationMessagePolicy = corev1.TerminationMessageReadFile

	deferred, err := deferStartupTemplate(existing, desired, "felis:test")
	if err != nil || !deferred {
		t.Fatalf("operator upgrade would restart the running server: deferred=%v err=%v", deferred, err)
	}
}
