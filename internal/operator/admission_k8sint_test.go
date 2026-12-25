//go:build k8sint

package operator

import (
	"context"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/k8sint"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAdmissionLetsTheOperatorRunOnlyItsHibernateJob(t *testing.T) {
	ns := k8sint.Namespace()
	ctx := context.Background()
	var dep appsv1.Deployment
	if err := k8sint.As(t, "").Get(ctx, client.ObjectKey{Namespace: ns, Name: "felis-operator"}, &dep); err != nil {
		t.Fatal(err)
	}
	var image string
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "FELIS_IMAGE" {
			image = e.Value
		}
	}
	operator := k8sint.AsServiceAccount(t, "felis-operator")
	h := &v1alpha1.HibernationStatus{
		Job: hibernateJobName("freeze", "survival", time.Now()), Node: "worker-1",
		Container: strings.Repeat("0f", 32), SwappedBytes: 1 << 30,
	}
	job := func() *batchv1.Job { return hibernateJob(ns, image, "survival", h, "freeze") }

	if err := operator.Create(ctx, job()); err != nil {
		t.Errorf("hibernate Job: %v", err)
	}
	hostRoot := job()
	hostRoot.Spec.Template.Spec.Volumes[0].HostPath.Path = "/"
	if err := operator.Create(ctx, hostRoot); !k8sint.DeniedBy(err, "felis-operator-jobs") {
		t.Errorf("Job mounting the host root: %v, want the jobs policy to refuse it", err)
	}
	foreign := job()
	foreign.Spec.Template.Spec.Containers[0].Image = "docker.io/library/busybox:1.37"
	if err := operator.Create(ctx, foreign); !k8sint.DeniedBy(err, "felis-operator-jobs") {
		t.Errorf("Job running another image: %v, want the jobs policy to refuse it", err)
	}
}
