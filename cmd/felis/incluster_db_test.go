package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestADatabaseRestoreIsRefusedDuringAnOffsiteCopy(t *testing.T) {
	const ns, id = "felis", "k8s-restore"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	running := offsiteSyncJob("felis-offsite-29000060", time.Now(), 1)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&running).Build()
	c := newInClusterNodeControl(cl, ns, nil)
	restore := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: dbJobName("restore", id)}}

	err := c.restoreDatabase(ctx, id, "felis-db-20260924T030000Z-daily.tar", restore, io.Discard)
	if err == nil || !strings.Contains(err.Error(), running.Name) {
		t.Errorf("restoreDatabase = %v, want a refusal that names %s", err, running.Name)
	}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(restore), &batchv1.Job{}); !apierrors.IsNotFound(err) {
		t.Errorf("the restore Job was created beside the copy: %v", err)
	}
}

func TestADatabaseRestoreWaitsForTheControlPlaneToStop(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for phase, stopped := range map[corev1.PodPhase]bool{
		corev1.PodRunning: false, corev1.PodPending: false, corev1.PodUnknown: false,
		corev1.PodFailed: true, corev1.PodSucceeded: true,
	} {
		t.Run(string(phase), func(t *testing.T) {
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "felis-api-1", Labels: map[string]string{
					"app.kubernetes.io/name": "felis", "app.kubernetes.io/component": "api",
				}},
				Status: corev1.PodStatus{Phase: phase},
			}).Build()
			synctest.Test(t, func(t *testing.T) {
				if err := waitControlPlaneStopped(t.Context(), cl, ns); (err == nil) != stopped {
					t.Fatalf("a %s felis-api pod: %v, want the wait to end %v", phase, err, stopped)
				}
			})
		})
	}
}
