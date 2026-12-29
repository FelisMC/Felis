package operator_test

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestCancelledRestartAtTheEndOfTheCountdownKeepsTheServerUp(t *testing.T) {
	server := runningServer()
	server.Annotations = map[string]string{v1alpha1.AnnotationRestartNotice: "2026-06-25T11:59:30Z"}
	server.Status.Phase = v1alpha1.PhaseRunning
	noticed := metav1.NewTime(fixedNow().Add(-v1alpha1.StopNoticeWindow))
	server.Status.RestartNoticeAt = &noticed
	r, c := newReconciler(t, fakeProber{}, server, rconSecret())
	key := client.ObjectKeyFromObject(server)

	cancelled := false
	r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Patch: func(ctx context.Context, inner client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if !cancelled {
				cancelled = true
				var current v1alpha1.MinecraftServer
				if err := inner.Get(ctx, key, &current); err != nil {
					return err
				}
				delete(current.Annotations, v1alpha1.AnnotationRestartNotice)
				if err := inner.Update(ctx, &current); err != nil {
					return err
				}
			}
			return inner.Patch(ctx, obj, patch, opts...)
		},
	})

	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName(key)}); !apierrors.IsConflict(err) {
		t.Fatalf("Reconcile = %v, want a conflict with the cancellation", err)
	}
	reconcile(t, r, server.Name)
	var got v1alpha1.MinecraftServer
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if _, restarting := got.Annotations[v1alpha1.AnnotationRestart]; restarting || got.Status.RestartNoticeAt != nil {
		t.Fatalf("restart requested = %v, notice = %v after a cancelled restart, want neither", restarting, got.Status.RestartNoticeAt)
	}
}
