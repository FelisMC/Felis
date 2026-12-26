package operator_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/operator"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type emptyServerProber struct{ fakeProber }

func (emptyServerProber) Probe(context.Context, string, string) (operator.PlayerCount, error) {
	return operator.PlayerCount{Known: true}, nil
}

// saveAfterStatus saves change once, right after the operator has stored a status that reached accepts.
func saveAfterStatus(c client.Client, reached func(*v1alpha1.MinecraftServerStatus) bool, change func(*v1alpha1.MinecraftServerSpec)) (client.Client, *bool) {
	saved := false
	return interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, inner client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if err := inner.SubResource(sub).Update(ctx, obj, opts...); err != nil {
				return err
			}
			server, ok := obj.(*v1alpha1.MinecraftServer)
			if !ok || saved || !reached(&server.Status) {
				return nil
			}
			saved = true
			var current v1alpha1.MinecraftServer
			if err := inner.Get(ctx, client.ObjectKeyFromObject(obj), &current); err != nil {
				return err
			}
			change(&current.Spec)
			return inner.Update(ctx, &current)
		},
	}), &saved
}

// freezablePod runs the server's game without the game's own watchdog.
func freezablePod(server *v1alpha1.MinecraftServer) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace, UID: "pod-1"},
		Spec: corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{
			Name: "minecraft", Env: []corev1.EnvVar{{Name: "FELIS_HIBERNATE", Value: "1"}},
		}}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "minecraft", ContainerID: "containerd://" + strings.Repeat("a", 64),
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}}},
	}
}

func TestCrashOfAHungServerSurvivesAConcurrentWrite(t *testing.T) {
	server := runningServer()
	server.Status.Phase = v1alpha1.PhaseRunning
	server.Status.Run = v1alpha1.RunStatus{PodUID: "pod-1", Node: "node-a", Ready: true}
	pod := freezablePod(server)
	r, c := newReconciler(t, fakeProber{}, server, rconSecret(), pod)
	now := fixedNow()
	r.Now = func() metav1.Time { return now }
	raced := false
	r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, inner client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if s, ok := obj.(*v1alpha1.MinecraftServer); ok && s.Status.LastCrash != nil && !raced {
				raced = true
				current := getServer(t, inner, s)
				current.Spec.Motd.Running = "welcome"
				if err := inner.Update(ctx, current); err != nil {
					return err
				}
			}
			return inner.SubResource(sub).Update(ctx, obj, opts...)
		},
	})

	running := true
	for range 20 {
		now = metav1.NewTime(now.Add(time.Minute))
		_, _ = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(server)})
		if running = c.Get(t.Context(), client.ObjectKeyFromObject(pod), &corev1.Pod{}) == nil; !running {
			break
		}
	}
	if running || !raced {
		t.Fatalf("pod still running %v, status write raced %v; want the hung server restarted after a refused write", running, raced)
	}
	if got := getServer(t, c, server); got.Status.Crashes != 1 || got.Status.LastCrash == nil {
		t.Fatalf("%d crashes recorded, last %+v; want the one crash that ended the pod", got.Status.Crashes, got.Status.LastCrash)
	}
}

func TestStopDuringTheFreezeIsKept(t *testing.T) {
	server := runningServer()
	server.Spec.Software = &v1alpha1.SoftwareSpec{Type: "paper", MinecraftVersion: "1.21.4", Build: "232", Java: 21}
	server.Spec.Idle = v1alpha1.IdleSpec{AutoStopEnabled: true, EmptySecondsBeforeStop: 60}
	r, c := newReconciler(t, emptyServerProber{}, server, rconSecret(), freezablePod(server))
	r.HibernateNamespace = "felis"
	key := client.ObjectKeyFromObject(server)

	reconcile(t, r, server.Name)
	var svc corev1.Service
	if err := c.Get(t.Context(), key, &svc); err != nil {
		t.Fatal(err)
	}
	svc.Spec.ClusterIP = "10.43.0.7"
	if err := c.Update(t.Context(), &svc); err != nil {
		t.Fatal(err)
	}
	var sts appsv1.StatefulSet
	if err := c.Get(t.Context(), key, &sts); err != nil {
		t.Fatal(err)
	}
	sts.Status.Replicas, sts.Status.ReadyReplicas = 1, 1
	if err := c.Status().Update(t.Context(), &sts); err != nil {
		t.Fatal(err)
	}
	idle := getServer(t, c, server)
	emptySince := metav1.NewTime(fixedNow().Add(-10 * time.Minute))
	idle.Status.EmptySince = &emptySince
	if err := c.Status().Update(t.Context(), idle); err != nil {
		t.Fatal(err)
	}

	racing, stopped := saveAfterStatus(c,
		func(s *v1alpha1.MinecraftServerStatus) bool { return s.Hibernation != nil },
		func(s *v1alpha1.MinecraftServerSpec) { s.DesiredState = v1alpha1.DesiredStopped })
	r.Client = racing
	_, _ = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	if !*stopped {
		t.Fatal("the idle server never began to freeze")
	}
	if got := getServer(t, c, server); got.Spec.DesiredState != v1alpha1.DesiredStopped {
		t.Fatalf("desired %s after a stop during the freeze, want Stopped", got.Spec.DesiredState)
	}
}

func TestUnrelatedSaveDoesNotCancelAnAutomaticStop(t *testing.T) {
	server := runningServer()
	server.Status.Phase = v1alpha1.PhaseRunning
	server.Status.Run = v1alpha1.RunStatus{PodUID: "pod-1", Node: "node-a", Ready: true}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace, UID: "pod-1"},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "minecraft", RestartCount: 1,
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}},
		}}},
	}
	r, c := newReconciler(t, fakeProber{}, server, rconSecret(), pod)
	racing, saved := saveAfterStatus(c,
		func(s *v1alpha1.MinecraftServerStatus) bool { return s.AutoStop != nil },
		func(s *v1alpha1.MinecraftServerSpec) { s.Motd.Running = "welcome" })
	r.Client = racing

	reconcile(t, r, server.Name)
	if !*saved {
		t.Fatal("the server that ended itself was not recorded as stopped")
	}
	if got := getServer(t, c, server); got.Spec.DesiredState != v1alpha1.DesiredStopped || got.Spec.Motd.Running != "welcome" {
		t.Fatalf("desired %s, motd %q; want Stopped with the saved motd", got.Spec.DesiredState, got.Spec.Motd.Running)
	}
}
