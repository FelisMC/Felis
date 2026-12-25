package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func runningServer() *v1alpha1.MinecraftServer {
	ms := stoppedServer()
	ms.Spec.DesiredState = v1alpha1.DesiredRunning
	ms.Status.Phase, ms.Status.Ready = v1alpha1.PhaseRunning, true
	return ms
}

func gamePodOf(uid string, restarts int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "survival-0", Namespace: "minecraft", UID: types.UID(uid),
			Labels: map[string]string{v1alpha1.LabelServer: "survival", v1alpha1.LabelComponent: gamePodComponent}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "server", RestartCount: restarts}}},
	}
}

func TestAcquireLiveBackupTellsASilentConsoleFromABackupInProgress(t *testing.T) {
	for _, c := range []struct {
		held LiveFreeze
		want error
	}{
		{LiveFreeze{Started: lockNow.Add(-time.Minute)}, ErrMaintenanceInProgress},
		{LiveFreeze{Started: lockNow.Add(-10 * time.Minute)}, errLiveBackupConsole},
		{LiveFreeze{Started: lockNow.Add(-10 * time.Minute), Job: "backup-survival-1"}, ErrMaintenanceInProgress},
	} {
		raw, err := json.Marshal(c.held)
		if err != nil {
			t.Fatal(err)
		}
		ms := runningServer()
		ms.Annotations = map[string]string{v1alpha1.AnnotationLiveBackup: string(raw)}
		k, _ := lockCluster(t, ms, gamePodOf("pod-1", 0))
		if _, err := k.AcquireLiveBackup(context.Background(), "survival"); !errors.Is(err, c.want) {
			t.Errorf("held %s: %v, want %v", raw, err, c.want)
		}
	}
}

func TestAcquireLiveBackupAdmitsOnlyARunningFreeServer(t *testing.T) {
	ctx := context.Background()
	k, c := lockCluster(t, runningServer(), gamePodOf("pod-1", 2))
	f, err := k.AcquireLiveBackup(ctx, "survival")
	if err != nil {
		t.Fatal(err)
	}
	if f.PodUID != "pod-1" || f.Restarts != 2 || !f.Started.Equal(lockNow) {
		t.Errorf("freeze = %+v", f)
	}
	ann, _ := annotations(t, c)
	if ann[maintenance.Annotation] != maintenance.LockValue(maintenance.KindBackup, lockNow) || ann[v1alpha1.AnnotationLiveBackup] == "" {
		t.Fatalf("annotations = %v", ann)
	}
	if _, err := k.AcquireLiveBackup(ctx, "survival"); err == nil {
		t.Error("a second live backup was admitted beside the first")
	}

	for name, objs := range map[string][]client.Object{
		"stopped":     {stoppedServer()},
		"stopping":    {stoppedServer(), gamePodOf("pod-1", 0)},
		"no game pod": {runningServer()},
		"restart pending": {func() client.Object {
			ms := runningServer()
			ms.Annotations = map[string]string{v1alpha1.AnnotationRestart: "now"}
			return ms
		}(), gamePodOf("pod-1", 0)},
		"a restore runs": {runningServer(), gamePodOf("pod-1", 0), runningRestore(t)},
	} {
		k, c := lockCluster(t, objs...)
		if _, err := k.AcquireLiveBackup(ctx, "survival"); err == nil {
			t.Errorf("%s: admitted", name)
		}
		if ann, _ := annotations(t, c); ann[v1alpha1.AnnotationLiveBackup] != "" {
			t.Errorf("%s: a refused backup recorded a freeze", name)
		}
	}
	k, _ = lockCluster(t, stoppedServer())
	if _, err := k.AcquireLiveBackup(ctx, "survival"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stopped server: %v, want ErrNotRunning", err)
	}
}
