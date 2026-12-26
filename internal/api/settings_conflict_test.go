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
	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{JavaFlags: &theirs, Base: opened}); err != nil {
		t.Fatalf("first save sent again after its answer was lost: %v", err)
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

func TestTwoSoftwareChangesAtOnceKeepSoftwareAndJavaTogether(t *testing.T) {
	ctx := context.Background()
	paper := func(version, build string, java int32) *v1alpha1.SoftwareSpec {
		return &v1alpha1.SoftwareSpec{Type: "paper", MinecraftVersion: version, Build: build, Java: java, Forwarding: "velocity"}
	}
	server := stoppedServer()
	server.Spec.Image, server.Spec.Software = "registry/java:21", paper("1.21.4", "100", 21)
	k, _ := lockCluster(t, server)
	seen, err := k.GetServer(ctx, "survival")
	if err != nil {
		t.Fatal(err)
	}

	java17 := "registry/java:17"
	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{Software: paper("1.20.4", "499", 17), Image: &java17, SoftwareBase: softwareOf(seen)}); err != nil {
		t.Fatalf("first change: %v", err)
	}
	if err := k.PatchServerSpec(ctx, "survival", ServerSpecPatch{Software: paper("1.21.4", "101", 21), SoftwareBase: softwareOf(seen)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second change worked out before the first: %v, want a conflict", err)
	}

	stored, err := k.GetServer(ctx, "survival")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Software.Java != 17 || stored.Image != java17 {
		t.Fatalf("software for Java %d on image %s, want both from the first change", stored.Software.Java, stored.Image)
	}
}
