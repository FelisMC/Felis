package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/watchdog"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const restoreTaskID = "k8s-00000000000000aa"

func newDBTestRig(t *testing.T, objs ...client.Object) (*inClusterNodeControl, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = batchv1.AddToScheme(scheme)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return newInClusterNodeControl(cl, platform.DefaultControlNamespace, nil), cl
}

func keptTasks(t *testing.T, tasks ...nodecontrol.Task) *corev1.ConfigMap {
	t.Helper()
	raw, err := json.Marshal(tasks)
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: platform.DefaultControlNamespace, Name: keptTasksConfigMap},
		Data:       map[string]string{keptTasksKey: string(raw)},
	}
}

func runningRestore() nodecontrol.Task {
	return nodecontrol.Task{
		ID:      restoreTaskID,
		Request: nodecontrol.Request{Action: "db-restore", Params: map[string]string{"bundle": "felis-db-20261201T000000Z-daily.tar"}},
		State:   nodecontrol.TaskStateRunning, Stage: "restore_database", StartedAt: time.Now().UTC(),
	}
}

func TestInClusterRestoreHoldsTheSlotAfterTheAPIPodIsReplaced(t *testing.T) {
	nc, _ := newDBTestRig(t, keptTasks(t, runningRestore()))
	if _, err := nc.Start(context.Background(), nodecontrol.Request{Action: "doctor"}, "u-owner"); !errors.Is(err, nodecontrol.ErrBusy) {
		t.Fatalf("a task started during a restore: %v", err)
	}
	done := waitTaskDone(t, nc, restoreTaskID)
	if done.State != nodecontrol.TaskStateFailed || !strings.Contains(done.Error, dbJobName("restore", restoreTaskID)) {
		t.Fatalf("a restore whose Job never ran settled as %s: %q", done.State, done.Error)
	}
}

func TestInClusterRestoreReportsWhatItsJobRecorded(t *testing.T) {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: platform.DefaultControlNamespace, Name: dbJobName("restore", restoreTaskID)},
		Status:     batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
	}
	nc, cl := newDBTestRig(t, keptTasks(t, runningRestore()), job)
	ctx := context.Background()
	if err := (clusterTasks{cl: cl, ns: platform.DefaultControlNamespace}).finish(ctx, restoreTaskID, errors.New("the bundle does not verify"), "checking the bundle\n"); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	err := nc.awaitKeptJob(ctx, restoreTaskID, dbJobName("restore", restoreTaskID), &log)
	if err == nil || err.Error() != "the bundle does not verify" || log.String() != "checking the bundle\n" {
		t.Fatalf("awaitKeptJob = %v with log %q, want the Job's recorded failure and log", err, log.String())
	}
}

func TestInClusterArtifactStaysInsideItsDirectory(t *testing.T) {
	nc, _ := newDBTestRig(t)
	dir, elsewhere := t.TempDir(), t.TempDir()
	bundle := filepath.Join(dir, "felis-support-kubernetes-20261201T000000Z.tar.gz")
	secret := filepath.Join(elsewhere, "felis.toml")
	link := filepath.Join(dir, "felis-support-link.tar.gz")
	for _, p := range []string{bundle, secret} {
		if err := os.WriteFile(p, []byte(filepath.Base(p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	nc.artifactDir = dir
	task := func(state, artifact string) nodecontrol.Task {
		return nodecontrol.Task{State: state, Artifact: artifact, StartedAt: time.Now()}
	}
	nc.tasks = map[string]nodecontrol.Task{
		"bundle":   task(nodecontrol.TaskStateSucceeded, bundle),
		"failed":   task(nodecontrol.TaskStateFailed, bundle),
		"outside":  task(nodecontrol.TaskStateSucceeded, secret),
		"climbing": task(nodecontrol.TaskStateSucceeded, filepath.Join(dir, "..", filepath.Base(elsewhere), "felis.toml")),
		"link":     task(nodecontrol.TaskStateSucceeded, link),
	}
	ctx := context.Background()
	f, _, name, err := nc.Artifact(ctx, "bundle")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(f)
	f.Close()
	if name != filepath.Base(bundle) || string(body) != filepath.Base(bundle) {
		t.Fatalf("Artifact gave %q holding %q", name, body)
	}
	for _, id := range []string{"failed", "outside", "climbing", "link"} {
		if f, _, _, err := nc.Artifact(ctx, id); !errors.Is(err, nodecontrol.ErrNotFound) {
			if f != nil {
				f.Close()
			}
			t.Errorf("Artifact(%s) = %v, want not found", id, err)
		}
	}
}

func TestPanelAndWatchdogShareTheWatchdogConfigMap(t *testing.T) {
	_, cl := newDBTestRig(t)
	ctx := context.Background()
	ns, name := platform.DefaultControlNamespace, "felis-watchdog"
	w := clusterWatchdog{cl: cl, ns: ns, name: name}
	now := time.Now()
	until := now.Add(time.Hour).Truncate(time.Second)

	if err := w.setIgnored(ctx, "disk/root", true); err != nil {
		t.Fatal(err)
	}
	if err := w.setQuiet(ctx, until); err != nil {
		t.Fatal(err)
	}
	open := map[string]*watchdog.Alert{
		"disk/root": {Finding: watchdog.Finding{Key: "disk/root", Severity: watchdog.Warning, SummaryEN: "the disk is nearly full"}, FirstSeen: now},
		"clock":     {Finding: watchdog.Finding{Key: "clock", Severity: watchdog.Warning}, FirstSeen: now, ClearedAt: now},
	}
	if err := publishWatchdogAlerts(ctx, cl, ns, name, open); err != nil {
		t.Fatal(err)
	}

	alerts, ignored, quiet, problem := w.view(ctx, now)
	if problem != "" || len(alerts) != 1 || alerts[0].Key != "disk/root" || !alerts[0].Ignored || !slices.Equal(ignored, []string{"disk/root"}) || quiet == nil || !quiet.Equal(until) {
		t.Fatalf("panel sees alerts %+v, ignored %v, quiet %v, problem %q", alerts, ignored, quiet, problem)
	}

	// The watchdog CronJob mounts the ConfigMap's keys as files.
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cm); err != nil {
		t.Fatal(err)
	}
	mount := t.TempDir()
	for k, v := range cm.Data {
		if err := os.WriteFile(filepath.Join(mount, k), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if set, err := watchdog.LoadIgnored(filepath.Join(mount, watchdogIgnoredKey)); err != nil || !set["disk/root"] || len(set) != 1 {
		t.Fatalf("watchdog reads the ignore list as %v, %v", set, err)
	}
	if got := watchdog.QuietUntil(filepath.Join(mount, watchdogQuietKey)); !got.Equal(until) {
		t.Fatalf("watchdog reads the quiet window as %v, want %v", got, until)
	}

	if err := w.setQuiet(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := w.setIgnored(ctx, "disk/root", false); err != nil {
		t.Fatal(err)
	}
	if alerts, ignored, quiet, _ := w.view(ctx, now); quiet != nil || len(ignored) != 0 || alerts[0].Ignored {
		t.Fatalf("after lifting: alerts %+v, ignored %v, quiet %v", alerts, ignored, quiet)
	}
}

func TestTailKeepsWholeLines(t *testing.T) {
	if got := tail("short\n", 64); got != "short\n" {
		t.Errorf("tail of a short log = %q", got)
	}
	if got := tail("first line\nsecond\nthird\n", 10); got != "…\nthird\n" {
		t.Errorf("tail = %q, want the last whole lines within the limit", got)
	}
}
