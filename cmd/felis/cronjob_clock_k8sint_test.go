//go:build k8sint

package main

import (
	"context"
	"io"
	"testing"
	"time"

	"felis.lolicon.best/internal/k8sint"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/platform"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAdmissionLetsTheAPIReleaseThePlatformsCronJobs(t *testing.T) {
	ctx := context.Background()
	api := k8sint.AsServiceAccount(t, platform.SAAPI)
	beforeInstall := time.Now().AddDate(-1, 0, 0)
	for _, ns := range []string{k8sint.Namespace(), platform.DefaultMinecraftNamespace} {
		var list batchv1.CronJobList
		if err := api.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{platform.LabelName: "felis"}); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) == 0 {
			t.Errorf("namespace %s has no CronJob of the chart", ns)
		}
		for i := range list.Items {
			cj := &list.Items[i]
			if err := releaseCronJob(ctx, api, cj, beforeInstall, io.Discard); err != nil {
				t.Errorf("release %s/%s: %v", ns, cj.Name, err)
			}
		}
	}
}

func TestAdmissionLetsTheAPIDeleteOnlyFinishedCronJobRuns(t *testing.T) {
	ctx := context.Background()
	admin, _ := k8sint.Scratch(t)
	api := k8sint.AsServiceAccount(t, platform.SAAPI)
	create := func(obj client.Object) {
		t.Helper()
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			err := admin.Delete(ctx, obj, client.PropagationPolicy(metav1.DeletePropagationBackground))
			if client.IgnoreNotFound(err) != nil {
				t.Errorf("delete %s: %v", obj.GetName(), err)
			}
		})
	}
	meta := metav1.ObjectMeta{GenerateName: "admission-", Namespace: k8sint.Namespace()}
	pod := corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever,
		Containers:    []corev1.Container{{Name: "probe", Image: "docker.io/library/busybox:1.37", Command: []string{"true"}}},
	}}
	cj := &batchv1.CronJob{ObjectMeta: meta, Spec: batchv1.CronJobSpec{
		Schedule: "0 0 1 1 *", Suspend: new(true),
		JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: pod}},
	}}
	create(cj)
	job := func(ends bool, owners ...metav1.OwnerReference) *batchv1.Job {
		t.Helper()
		j := &batchv1.Job{ObjectMeta: meta, Spec: batchv1.JobSpec{Template: pod, Suspend: new(!ends), ActiveDeadlineSeconds: new(int64(1))}}
		j.OwnerReferences = owners
		create(j)
		for deadline := time.Now().Add(time.Minute); ends && !maintenance.JobFinished(j); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("Job %s did not finish within a minute", j.Name)
			}
			if err := admin.Get(ctx, client.ObjectKeyFromObject(j), j); err != nil {
				t.Fatal(err)
			}
		}
		return j
	}
	run := *metav1.NewControllerRef(cj, batchv1.SchemeGroupVersion.WithKind("CronJob"))

	if err := api.Delete(ctx, job(true, run)); err != nil {
		t.Errorf("a finished run of a CronJob: %v", err)
	}
	if err := api.Delete(ctx, job(true)); !k8sint.DeniedBy(err, "felis-api-job-deletes") {
		t.Errorf("a finished Job outside a CronJob: %v, want the Job deletes policy to refuse it", err)
	}
	if err := api.Delete(ctx, job(false, run)); !k8sint.DeniedBy(err, "felis-api-job-deletes") {
		t.Errorf("a run that has not finished: %v, want the Job deletes policy to refuse it", err)
	}
}

func TestAdmissionCronJobDatedAheadRunsAgainOnceReleased(t *testing.T) {
	ctx := context.Background()
	cl, ns := k8sint.Scratch(t)
	cj := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: ns, Labels: map[string]string{platform.LabelName: "felis"}},
		Spec: batchv1.CronJobSpec{
			Schedule: "* * * * *",
			Suspend:  new(true),
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers:    []corev1.Container{{Name: "probe", Image: "docker.io/library/busybox:1.37", Command: []string{"true"}}},
			}}}},
		},
	}
	if err := cl.Create(ctx, cj); err != nil {
		t.Fatal(err)
	}
	created := cj.DeepCopy()
	cj.Status.LastScheduleTime = &metav1.Time{Time: time.Now().Add(8 * time.Hour)}
	if err := cl.Status().Patch(ctx, cj, client.MergeFrom(created)); err != nil {
		t.Fatal(err)
	}
	dated := cj.DeepCopy()
	cj.Spec.Suspend = new(false)
	if err := cl.Patch(ctx, cj, client.MergeFrom(dated)); err != nil {
		t.Fatal(err)
	}

	if err := releaseCronJobs(ctx, cl, []string{ns}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		var jobs batchv1.JobList
		if err := cl.List(ctx, &jobs, client.InNamespace(ns)); err != nil {
			t.Fatal(err)
		}
		if len(jobs.Items) > 0 {
			return
		}
	}
	t.Error("the CronJob started no run within two minutes of its release")
}
