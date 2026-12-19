package operator

import (
	"slices"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRunningServerKeepsItsPodUntilRestart(t *testing.T) {
	server := &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
		Spec: v1alpha1.MinecraftServerSpec{
			Subdomain:    "survival",
			DesiredState: v1alpha1.DesiredRunning,
			Image:        "registry.internal/felis/paper:latest",
			JavaMemory:   "4G",
		},
	}
	existing, err := buildStatefulSetWith(server, 1, podOptions{FelisImage: "felis:old"})
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := podTemplateStamp(&existing.Spec.Template, "felis:old")
	if err != nil {
		t.Fatal(err)
	}
	existing.Annotations = map[string]string{PodTemplateAnnotation: stamp}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	resized := server.DeepCopy()
	resized.Spec.JavaMemory = "6G"

	for _, tc := range []struct {
		name         string
		serving      bool
		rotated      bool
		wantedMemory string
	}{
		{"an operator upgrade and a memory change wait for the next start", true, false, "4G"},
		{"a pod that is not ready starts again with the new settings", false, false, "6G"},
		{"a reprovisioned RCON password replaces the serving pod", true, true, "6G"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing.DeepCopy()).Build()
			r := &Reconciler{Client: c, FelisImage: "felis:new"}
			desired, err := buildStatefulSetWith(resized, 1, podOptions{FelisImage: "felis:new"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.rotated {
				desired.Spec.Template.Annotations = map[string]string{RconSecretAnnotation: "new-password"}
			}
			if err := r.applyStatefulSet(t.Context(), desired, tc.serving); err != nil {
				t.Fatal(err)
			}
			var got appsv1.StatefulSet
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(existing), &got); err != nil {
				t.Fatal(err)
			}
			containers := got.Spec.Template.Spec.Containers
			game := containers[slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == containerName })]
			memory := game.Env[slices.IndexFunc(game.Env, func(e corev1.EnvVar) bool { return e.Name == "JAVA_MEMORY" })].Value
			if memory != tc.wantedMemory {
				t.Fatalf("game container JAVA_MEMORY = %s, want %s", memory, tc.wantedMemory)
			}
		})
	}
}
