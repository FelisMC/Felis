package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
)

func TestSettingsSavedFromAnOldPageKeepTheNewerOnes(t *testing.T) {
	ctx := context.Background()
	server := stoppedServer()
	server.Spec.JavaFlags = []string{"-Dfirst=1"}
	server.Spec.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}
	k, c := lockCluster(t, server)

	opened := &settingsBase{JavaFlags: &[]string{"-Dfirst=1"}}
	size := &serverSize{resources: *server.Spec.Resources.DeepCopy()}
	mine, theirs := []string{"-Dfirst=1", "-Dmine=1"}, []string{"-Dfirst=1", "-Dtheirs=1"}
	bigger := corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")}}
	smaller := corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("3Gi")}}

	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{JavaFlags: &theirs, Base: opened, Resources: &bigger, SizeBase: size}); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{JavaFlags: &mine, Base: opened}); !errors.Is(err, ErrConflict) {
		t.Fatalf("startup settings saved from an old page: %v, want a conflict", err)
	}
	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{Resources: &smaller, SizeBase: size}); !errors.Is(err, ErrConflict) {
		t.Fatalf("size worked out from an old one: %v, want a conflict", err)
	}

	var stored v1alpha1.MinecraftServer
	if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &stored); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored.Spec.JavaFlags, theirs) || stored.Spec.Resources.Limits.Memory().String() != "4Gi" {
		t.Fatalf("stored flags %v and memory %s, want the first save", stored.Spec.JavaFlags, stored.Spec.Resources.Limits.Memory())
	}
}
