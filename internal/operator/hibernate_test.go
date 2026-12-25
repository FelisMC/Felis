package operator_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/operator"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// consoleProber records the commands a server took, or refuses them all.
type consoleProber struct {
	fakeProber
	refuse bool
	took   []string
}

func (p *consoleProber) Commands(_ context.Context, _, _ string, commands []string) error {
	if p.refuse {
		return errors.New("connection reset by peer")
	}
	p.took = append(p.took, commands...)
	return nil
}

func getServer(t *testing.T, c client.Client, server *v1alpha1.MinecraftServer) *v1alpha1.MinecraftServer {
	t.Helper()
	var got v1alpha1.MinecraftServer
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(server), &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

func TestWorldSavingComesBackAfterAWakeTheConsoleMissed(t *testing.T) {
	server := runningServer()
	server.Status.SavingOff = true
	prober := &consoleProber{refuse: true}
	r, c := newReconciler(t, prober, server, rconSecret())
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

	reconcile(t, r, server.Name)
	if got := getServer(t, c, server); got.Status.Phase != v1alpha1.PhaseRunning || !got.Status.SavingOff {
		t.Fatalf("phase %s, saving off %v after the server refused save-on, want Running and still recorded as off", got.Status.Phase, got.Status.SavingOff)
	}
	prober.refuse = false
	for range 2 {
		reconcile(t, r, server.Name)
	}
	if got := getServer(t, c, server); got.Status.SavingOff || !slices.Equal(prober.took, []string{"save-on"}) {
		t.Fatalf("saving off %v, commands %q; want one save-on and saving recorded as on", got.Status.SavingOff, prober.took)
	}
}

func freezingServer(verdict string) (server *v1alpha1.MinecraftServer, container string, objs []client.Object) {
	const job = "freeze-survival-1"
	container = strings.Repeat("a", 64)
	server = runningServer()
	server.Status.Phase = v1alpha1.PhaseHibernating
	server.Status.SavingOff = true
	server.Status.Hibernation = &v1alpha1.HibernationStatus{
		Stage: v1alpha1.HibernationFreezing, Job: job, Since: fixedNow(), Node: "node-a", Container: container,
	}
	game := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "minecraft", ContainerID: "containerd://" + container,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}}},
	}
	freeze := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: job, Namespace: "felis"}, Status: batchv1.JobStatus{Failed: 1}}
	objs = []client.Object{server, rconSecret(), game, freeze}
	if verdict != "" {
		objs = append(objs, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: job + "-x", Namespace: "felis", Labels: map[string]string{"job-name": job}},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name: "hibernate", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: verdict}},
			}}},
		})
	}
	return server, container, objs
}

func TestWakeDuringARefusedFreezeKeepsTheServerUp(t *testing.T) {
	server, _, objs := freezingServer(`{"ok":false,"code":"incomplete","message":"900 MiB stayed in memory"}`)
	r, c := newReconciler(t, fakeProber{}, objs...)
	r.HibernateNamespace = "felis"

	reconcile(t, r, server.Name)
	got := getServer(t, c, server)
	if got.Spec.DesiredState != v1alpha1.DesiredRunning || got.Status.Hibernation != nil || !got.Status.SavingOff {
		t.Fatalf("desired %s, hibernation %+v, saving off %v; want a running server whose saving is still to be switched on",
			got.Spec.DesiredState, got.Status.Hibernation, got.Status.SavingOff)
	}
}

func TestWakeDuringALostFreezeResumesTheProcess(t *testing.T) {
	server, container, objs := freezingServer("")
	r, c := newReconciler(t, fakeProber{}, objs...)
	r.HibernateNamespace = "felis"

	for range 2 {
		reconcile(t, r, server.Name)
	}
	if got := getServer(t, c, server); got.Spec.DesiredState != v1alpha1.DesiredRunning {
		t.Fatalf("desired %s after a wake, want Running", got.Spec.DesiredState)
	}
	var jobs batchv1.JobList
	if err := c.List(t.Context(), &jobs, client.InNamespace("felis"), client.MatchingLabels{operator.LabelHibernateJob: "thaw"}); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 || !slices.Contains(jobs.Items[0].Spec.Template.Spec.Containers[0].Command, container) {
		t.Fatalf("%d thaw jobs for the possibly frozen process, want one that names it", len(jobs.Items))
	}
}
