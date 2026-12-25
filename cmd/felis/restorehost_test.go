package main

import (
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"felis.lolicon.best/internal/maintenance"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRebuildStartsOverOnlyWhenNothingIsLeftToResume(t *testing.T) {
	interrupted := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true}}
	finished := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true, stepRestoreWorlds: true}}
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
	} {
		if got := tc.st.startsOver(tc.o); got != tc.want {
			t.Errorf("%s: startsOver = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// refusingAPI answers the first refusals restore requests with 409 code and accepts the next.
type refusingAPI struct {
	code     string
	refusals int
	asked    int
}

func (a *refusingAPI) RoundTrip(*http.Request) (*http.Response, error) {
	a.asked++
	status, body := http.StatusAccepted, `{"backup_id":"bk-1"}`
	if a.asked <= a.refusals {
		status, body = http.StatusConflict, `{"error":{"code":"`+a.code+`"}}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestRebuildRestoresAWorldOnceItsServerStops(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	restored := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "minecraft", Name: "restore", Labels: map[string]string{
			maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-restore",
		}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(restored).Build()
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	for _, tc := range []struct {
		name     string
		code     string
		refusals int
		want     string
	}{
		{"it stops within a minute", "not_stopped", 20, "bk-1"},
		{"it never stops", "not_stopped", math.MaxInt, ""},
		{"another operation holds its world", "maintenance_in_progress", 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				http.DefaultTransport = &refusingAPI{code: tc.code, refusals: tc.refusals}
				id, err := restoreServerWorld(t.Context(), cl, "http://felis-api", "token", "minecraft", "survival", time.Now().Add(worldStopWindow))
				if id != tc.want || (err == nil) != (tc.want != "") {
					t.Fatalf("restore = %q, %v; want backup %q", id, err, tc.want)
				}
			})
		})
	}
}
