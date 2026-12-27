package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/maintenance"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRebuildStartsOverOnlyWhenNothingIsLeftToResume(t *testing.T) {
	interrupted := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true}}
	finished := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true, stepRestoreWorlds: true}}
	takenOver := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepRestoreWorlds: true, stepTakeOver: true}}
	lacking := &restoreState{Bundle: "a.tar", Done: takenOver.Done, Incomplete: map[string]string{stepUploads: "1 upload is missing"}}
	const task = "second"
	for _, tc := range []struct {
		name string
		st   *restoreState
		o    restoreOptions
		want bool
	}{
		{"a forced rebuild after a finished one", finished, restoreOptions{force: true}, true},
		{"a forced rebuild from another bundle", interrupted, restoreOptions{force: true, bundle: "b.tar"}, true},
		{"a retry of an interrupted forced rebuild", interrupted, restoreOptions{force: true}, false},
		{"a retry that names the same bundle", interrupted, restoreOptions{force: true, bundle: "a.tar"}, false},
		{"another bundle without force", interrupted, restoreOptions{bundle: "b.tar"}, false},
		{"taking the bucket over after a rehearsal", finished, restoreOptions{takeOver: true}, false},
		{"a rebuild after the bucket was taken over", takenOver, restoreOptions{takeOver: true}, true},
		{"a retry of copies the bucket lacked, after it was taken over", lacking, restoreOptions{takeOver: true}, false},
		{"a forced rebuild although the bucket lacks copies", lacking, restoreOptions{takeOver: true, force: true}, true},
		{"a rebuild from another bucket", &restoreState{Bucket: "old", Done: interrupted.Done}, restoreOptions{bucket: "new"}, true},
		{"a second pod of the task that restored the worlds", &restoreState{Task: task, Done: finished.Done}, restoreOptions{force: true}, false},
	} {
		tc.o.task = task
		if got := tc.st.startsOver(tc.o); got != tc.want {
			t.Errorf("%s: startsOver = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAResumedRebuildFetchesTheImagesAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		task string
		done []string
		want bool
	}{
		{"another task before the servers are back", "second", []string{stepFetchDB, stepImages, stepDatabase}, true},
		{"another task after the servers are back", "second", []string{stepFetchDB, stepImages, stepDatabase, stepServers}, false},
		{"another pod of the same task", "first", []string{stepFetchDB, stepImages, stepDatabase}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newRestoreState()
			st.Task, st.Bundle = "first", "a.tar"
			for _, step := range tc.done {
				st.Done[step] = true
			}
			o := restoreOptions{dir: t.TempDir(), task: tc.task, bundle: st.Bundle}
			if err := admitRebuild(t.Context(), &clusterRestoreRunner{stdout: io.Discard}, o, st); err != nil {
				t.Fatal(err)
			}
			if got := !st.Done[stepImages]; got != tc.want {
				t.Fatalf("images are fetched again = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestARebuildRemovesOnlyTheWorldsOfServersThatChangedHands(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	builder := fake.NewClientBuilder().WithScheme(scheme)
	for server, claims := range map[string][]string{
		"moved": {"world-moved-0", "world-moved-m1"}, "same": {"world-same-0"}, "guarded": {"world-guarded-0"}, "free": {"world-free-0"}, "new": {"world-new-0"},
	} {
		for _, claim := range claims {
			builder.WithObjects(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
				Namespace: "minecraft", Name: claim, Labels: map[string]string{maintenance.LabelServer: server},
			}})
		}
	}
	r := &clusterRestoreRunner{cfg: &config.Config{}, cl: builder.Build(), stdout: io.Discard}
	r.cfg.K8s.Namespace = "minecraft"

	before := map[string]string{"moved": "ann", "same": "ann", "guarded": "ann", "free": "ann", "gone": "ann"}
	now := map[string]string{"moved": "ben", "same": "ann", "guarded": dbbackup.Unclaimable, "free": "", "new": "ben"}
	if err := r.removeForeignWorlds(t.Context(), before, now); err != nil {
		t.Fatal(err)
	}
	var left corev1.PersistentVolumeClaimList
	if err := r.cl.List(t.Context(), &left); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, claim := range left.Items {
		names = append(names, claim.Name)
	}
	slices.Sort(names)
	if want := []string{"world-guarded-0", "world-new-0", "world-same-0"}; !slices.Equal(names, want) {
		t.Fatalf("volumes left = %v, want %v", names, want)
	}
}

func TestANewRebuildStillKnowsWhoseWorldsAnUnfinishedOneLeft(t *testing.T) {
	dir, st := t.TempDir(), newRestoreState()
	st.Task, st.Bundle, st.WorldOwners = "first", "a.tar", map[string]string{"survival": "ann"}
	st.Done[stepFetchDB], st.Done[stepDatabase] = true, true

	o := restoreOptions{dir: dir, task: "second", bundle: "b.tar", force: true}
	if err := admitRebuild(t.Context(), &clusterRestoreRunner{stdout: io.Discard}, o, st); err != nil {
		t.Fatal(err)
	}
	st, err := loadRestoreState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Done[stepDatabase] || st.WorldOwners["survival"] != "ann" {
		t.Fatalf("after starting over: database restored = %v, owner of the world = %q; want false and ann", st.Done[stepDatabase], st.WorldOwners["survival"])
	}
}

func TestARebuildWaitsUntilItKnowsWhoseWorldsThisHostHolds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &clusterRestoreRunner{cfg: &config.Config{}, stdout: io.Discard}
	r.cfg.Database.URL = "postgres://felis@127.0.0.1:1/felis"
	if err := newRestoreState().noteWorldOwners(ctx, r); err == nil {
		t.Fatal("the rebuild went on to replace the database although nobody could say whose worlds this host holds")
	}
}

func TestRebuildRefusesABundleItCannotUse(t *testing.T) {
	servers := []dbbackup.ManifestEntry{{Name: dbbackup.ServersEntry}}
	for _, tc := range []struct {
		name  string
		m     dbbackup.Manifest
		named bool
		ok    bool
	}{
		{"the newest one holds the servers", dbbackup.Manifest{Files: servers}, false, true},
		{"the newest one lacks the servers", dbbackup.Manifest{Counts: &dbbackup.Counts{Servers: 2}}, false, false},
		{"one without servers was entered by name", dbbackup.Manifest{Counts: &dbbackup.Counts{Servers: 2}}, true, true},
		{"the old host had no server", dbbackup.Manifest{Counts: &dbbackup.Counts{}}, false, true},
		{"one of a newer Felis was entered by name", dbbackup.Manifest{Files: servers, SchemaVersion: math.MaxInt32}, true, false},
	} {
		tc.m.Format = 1
		if err := checkRebuildBundle(bundleWith(t, tc.m), tc.named); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want it accepted: %v", tc.name, err, tc.ok)
		}
	}
}

// bundleWith writes a bundle that holds only its manifest.
func bundleWith(t *testing.T, m dbbackup.Manifest) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "MANIFEST.json", Mode: 0o600, Size: int64(len(raw))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "felis-db-20260924T033000Z-daily.tar")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// refusingAPI answers the first refusals restore requests with 409 code, or with broken when set, and accepts the next.
type refusingAPI struct {
	code     string
	broken   error
	refusals int
	asked    int
	query    string // of the last request
}

func (a *refusingAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	a.asked++
	a.query = r.URL.RawQuery
	status, body := http.StatusAccepted, `{"backup_id":"bk-1"}`
	if a.asked <= a.refusals {
		if a.broken != nil {
			return nil, a.broken
		}
		status, body = http.StatusConflict, `{"error":{"code":"`+a.code+`"}}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// restoreJob is a client on a cluster whose restore Job of survival has condition.
func restoreJob(t *testing.T, condition batchv1.JobConditionType) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(&batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "minecraft", Name: "restore", Labels: map[string]string{
			maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-restore",
		}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: condition, Status: corev1.ConditionTrue}}},
	}).Build()
}

func TestRebuildReportsAWorldWhoseRestoreFailed(t *testing.T) {
	for _, condition := range []batchv1.JobConditionType{batchv1.JobFailed, batchv1.JobFailureTarget} {
		if err := waitRestoreJob(t.Context(), restoreJob(t, condition), "minecraft", "survival"); err == nil {
			t.Errorf("a restore Job with the condition %s counts as a restored world", condition)
		}
	}
}

func TestARepeatedRebuildSparesServersUsedSinceTheFirstRun(t *testing.T) {
	t.Setenv("FELIS_OPS_TOKEN", "token")
	restores, transport := &refusingAPI{}, http.DefaultTransport
	http.DefaultTransport = restores
	t.Cleanup(func() { http.DefaultTransport = transport })
	r := &clusterRestoreRunner{cfg: &config.Config{}, cl: restoreJob(t, batchv1.JobComplete), ns: "felis"}
	r.cfg.K8s.Namespace = "minecraft"
	dir, st := t.TempDir(), newRestoreState()
	st.Servers, st.Done[stepDatabase], st.Done[stepStart] = []string{"survival"}, true, true

	if err := restoreAllServerWorlds(t.Context(), r, dir, st, io.Discard); err != nil || restores.query != "" {
		t.Fatalf("first run: %v, query %q; want no condition", err, restores.query)
	}
	clear(st.Restored)
	if err := st.leave(dir); err != nil {
		t.Fatal(err)
	}
	firstEnd := st.LeftAt
	st, err := loadRestoreState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.leave(dir); err != nil {
		t.Fatal(err)
	}
	if err := restoreAllServerWorlds(t.Context(), r, dir, st, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := "unless_used_since=" + firstEnd.UTC().Format(time.RFC3339); !st.LeftAt.Equal(firstEnd) || restores.query != want {
		t.Fatalf("a later run asks with %q, want %q", restores.query, want)
	}
}

func TestRebuildRestoresAWorldOnceItsServerStops(t *testing.T) {
	cl := restoreJob(t, batchv1.JobComplete)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	for _, tc := range []struct {
		name     string
		code     string
		broken   error
		refusals int
		want     string
	}{
		{"it stops within a minute", "not_stopped", nil, 20, "bk-1"},
		{"it never stops", "not_stopped", nil, math.MaxInt, ""},
		{"another operation holds its world", "maintenance_in_progress", nil, 1, ""},
		{"its last restore came from a backup that is gone", "only_older_backups", nil, 1, restoredOlder},
		{"it was used since the rebuild first ended", "world_in_use", nil, 1, keptWorld},
		{"the API cannot be reached at first", "", &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}, 3, "bk-1"},
		{"the restore may have started before the connection broke", "", &net.OpError{Op: "read", Err: io.ErrUnexpectedEOF}, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				http.DefaultTransport = &refusingAPI{code: tc.code, broken: tc.broken, refusals: tc.refusals}
				id, err := restoreServerWorld(t.Context(), cl, "http://felis-api", "token", "minecraft", "survival", time.Time{}, time.Now().Add(worldStopWindow))
				if id != tc.want || (err == nil) != (tc.want != "") {
					t.Fatalf("restore = %q, %v; want backup %q", id, err, tc.want)
				}
			})
		})
	}
}
