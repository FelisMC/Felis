package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// workerWorld is a stopped server whose local volume lives on worker-1.
func workerWorld(t *testing.T, ready corev1.ConditionStatus) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, batchv1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	s := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Namespace: "minecraft", Name: "alice"}}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: "minecraft", Name: s.WorldPVC()},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pvc-alice"},
	}
	pv := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-alice"},
		Spec: corev1.PersistentVolumeSpec{NodeAffinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{
				{Key: hostnameLabel, Operator: corev1.NodeSelectorOpIn, Values: []string{"worker-1"}},
			}}},
		}}},
	}
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Labels: map[string]string{hostnameLabel: "worker-1"}},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}}},
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(s, pvc, pv, node).Build()
}

func reapAlice(t *testing.T, cl client.Client) error {
	t.Helper()
	t.Setenv("FELIS_DISTRIBUTED", "")
	t.Setenv("FELIS_ARCHIVE_URL", "http://felis-archive.minecraft.svc:8090")
	t.Setenv("FELIS_ARCHIVE_KEY", strings.Repeat("k", 64))
	t.Setenv("FELIS_IMAGE", "ghcr.io/felismc/felis:test")
	cfg := &config.Config{K8s: config.K8sConfig{Namespace: "minecraft"}, Archive: config.ArchiveConfig{Store: "tarLocal", LocalPath: "/backups"}}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	archiver, err := buildReaperArchiver(ctx, cfg, "/worlds", cl, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = archiver.Archive(ctx, "alice", naming.WorldPVCName("alice"))
	return err
}

func TestReaperUploadsAWorkerWorldFromItsOwnNode(t *testing.T) {
	cl := workerWorld(t, corev1.ConditionTrue)
	if err := reapAlice(t, cl); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("archive = %v, want it waiting on the upload Job", err)
	}
	var jobs batchv1.JobList
	if err := cl.List(context.Background(), &jobs, client.InNamespace("minecraft")); err != nil || len(jobs.Items) != 1 {
		t.Fatalf("upload Jobs = %d (%v), want one", len(jobs.Items), err)
	}
	pod := jobs.Items[0].Spec.Template.Spec
	if len(pod.NodeSelector) != 0 {
		t.Errorf("the upload is pinned to %v, where the worker's volume cannot mount", pod.NodeSelector)
	}
	mounts := false
	for _, v := range pod.Volumes {
		mounts = mounts || (v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == naming.WorldPVCName("alice"))
	}
	if !mounts {
		t.Errorf("the upload mounts %+v, want the world volume", pod.Volumes)
	}
}

func TestReaperSkipsAWorldWhoseNodeIsOffline(t *testing.T) {
	cl := workerWorld(t, corev1.ConditionUnknown)
	if err := reapAlice(t, cl); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("archive = %v, want an offline-node error", err)
	}
	var jobs batchv1.JobList
	if err := cl.List(context.Background(), &jobs, client.InNamespace("minecraft")); err != nil || len(jobs.Items) != 0 {
		t.Fatalf("upload Jobs = %d (%v), want none for an offline node", len(jobs.Items), err)
	}
}
