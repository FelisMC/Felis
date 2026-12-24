package operator_test

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestCancelledStopAtTheEndOfTheCountdownKeepsTheServerUp(t *testing.T) {
	one := int32(1)
	server := runningServer()
	server.Spec.DesiredState = v1alpha1.DesiredStopped
	server.Status.Phase = v1alpha1.PhaseRunning
	noticed := metav1.NewTime(fixedNow().Add(-v1alpha1.StopNoticeWindow))
	server.Status.StopNoticeAt = &noticed
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
		Status:     appsv1.StatefulSetStatus{Replicas: 1, ReadyReplicas: 1},
	}
	r, c := newReconciler(t, fakeProber{}, server, rconSecret(), sts)
	key := client.ObjectKeyFromObject(server)

	cancelled := false
	r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, inner client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if !cancelled {
				cancelled = true
				var current v1alpha1.MinecraftServer
				if err := inner.Get(ctx, key, &current); err != nil {
					return err
				}
				current.Spec.DesiredState = v1alpha1.DesiredRunning
				if err := inner.Update(ctx, &current); err != nil {
					return err
				}
			}
			return inner.SubResource(sub).Update(ctx, obj, opts...)
		},
	})

	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName(key)}); !apierrors.IsConflict(err) {
		t.Fatalf("Reconcile = %v, want a conflict with the cancellation", err)
	}
	var got appsv1.StatefulSet
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if *got.Spec.Replicas != 1 {
		t.Fatalf("replicas = %d after a cancelled stop, want 1", *got.Spec.Replicas)
	}
}
