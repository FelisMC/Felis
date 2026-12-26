package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func offsiteSyncJob(name string, created time.Time, ready int32) batchv1.Job {
	return batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "felis", Name: name, CreationTimestamp: metav1.NewTime(created)},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{platform.LabelComponent: "offsite"}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "offsite", Args: []string{"offsite", "sync"}}}},
		}},
		Status: batchv1.JobStatus{Ready: new(ready)},
	}
}

func TestTwoCopiesAtOnceKeepOneWriterID(t *testing.T) {
	const first, second = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	key := client.ObjectKey{Namespace: "felis", Name: offsiteStatusConfigMap}
	for _, id := range []string{first, second} {
		if kept, err := keepHostID(ctx, cl, key, id); err != nil || strings.TrimSpace(kept) != first {
			t.Fatalf("keepHostID(%s) = %q, %v; want %s", id, kept, err, first)
		}
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, offsite.HostIDFile), []byte(second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pushOffsiteStatus(cl, key, dir); err != nil {
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, key, &cm); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(cm.Data[offsite.HostIDFile]); got != first {
		t.Fatalf("writer id after the second copy = %s, want %s", got, first)
	}
}

func TestACopyEndsBesideAnEarlierOne(t *testing.T) {
	const own, other = "felis-offsite-29000060", "felis-offsite-now"
	start := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	ended := offsiteSyncJob(other, start.Add(-time.Hour), 1)
	ended.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	for _, tc := range []struct {
		name  string
		other batchv1.Job
		want  string
	}{
		{"an earlier one copies", offsiteSyncJob(other, start.Add(-time.Hour), 1), other},
		{"an earlier one has no running pod", offsiteSyncJob(other, start.Add(-time.Hour), 0), ""},
		{"an earlier one has ended", ended, ""},
		{"a later one copies", offsiteSyncJob(other, start.Add(time.Hour), 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := []batchv1.Job{tc.other, offsiteSyncJob(own, start, 1)}
			if got := earlierOffsiteSync(jobs, own+"-x7k2p"); got != tc.want {
				t.Fatalf("earlier copy = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAFetchTellsDamagedCopiesFromFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		problems offsite.FetchProblems
		err      error
		want     int
	}{
		{"everything is back", offsite.FetchProblems{}, nil, 0},
		{"an index version is damaged", offsite.FetchProblems{Unreadable: []string{"registry index 20260924T120000Z"}}, nil, offsiteIncompleteExit},
		{"the bucket did not answer", offsite.FetchProblems{Unreadable: []string{"a"}, Failures: []string{"b"}}, io.ErrUnexpectedEOF, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := finishFetch("fetch-images", tc.problems, tc.err, io.Discard, io.Discard); got != tc.want {
				t.Fatalf("exit code = %d, want %d", got, tc.want)
			}
		})
	}
}
