package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newInClusterTestRig(t *testing.T) (*inClusterNodeControl, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	cfgSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ConfigSecretName, Namespace: platform.DefaultControlNamespace},
		Data:       map[string][]byte{"felis.toml": []byte("[server]\nroot_domain = \"example.com\"\n")},
	}
	apiSvc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.SAAPI, Namespace: platform.DefaultControlNamespace},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort},
	}
	apiDep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.SAAPI, Namespace: platform.DefaultControlNamespace},
	}
	workerNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{{Key: unapprovedNodeTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule}},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cfgSecret, apiSvc, apiDep, workerNode).Build()
	nc := newInClusterNodeControl(cl, platform.DefaultControlNamespace, &config.Config{})
	return nc, cl
}

func waitTaskDone(t *testing.T, nc *inClusterNodeControl, id string) nodecontrol.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		task, err := nc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		if task.State != "running" {
			return task
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s timed out", id)
	return nodecontrol.Task{}
}

func TestInClusterNodeControlOperations(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()

	// 1. Host overview returns local defaults.
	raw, err := nc.Host(ctx)
	if err != nil {
		t.Fatalf("Host: %v", err)
	}
	var ov hostOverview
	if err := json.Unmarshal(raw, &ov); err != nil {
		t.Fatalf("unmarshal hostOverview: %v", err)
	}
	if ov.RootDomain != "example.com" || ov.Connection.Mode != "local" || ov.Storage.Mode != "local" {
		t.Fatalf("unexpected initial overview: %+v", ov)
	}

	// 2. S3 storage configure writes Secret and updates felis-config.
	task, err := nc.Start(ctx, nodecontrol.Request{
		Action:  "storage-configure",
		Params:  map[string]string{"mode": "s3", "endpoint": "https://s3.example.com", "bucket": "felis-uploads", "region": "auto"},
		Secrets: map[string]string{"accessKey": "AKIA_TEST", "secretKey": "SECRET_TEST"},
	}, "u-owner")
	if err != nil {
		t.Fatalf("Start storage-configure: %v", err)
	}
	done := waitTaskDone(t, nc, task.ID)
	if done.State != "succeeded" {
		t.Fatalf("storage-configure failed: %s", done.Error)
	}
	var s3Sec corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.UploadsS3SecretName}, &s3Sec); err != nil {
		t.Fatalf("expected uploads S3 secret: %v", err)
	}

	// 3. Approve worker removes unapproved taint and labels node as worker.
	task, err = nc.Start(ctx, nodecontrol.Request{Action: "approve", Name: "worker-1"}, "u-owner")
	if err != nil {
		t.Fatalf("Start approve: %v", err)
	}
	done = waitTaskDone(t, nc, task.ID)
	if done.State != "succeeded" {
		t.Fatalf("approve failed: %s", done.Error)
	}
	var node corev1.Node
	if err := cl.Get(ctx, client.ObjectKey{Name: "worker-1"}, &node); err != nil {
		t.Fatalf("get worker-1: %v", err)
	}
	if node.Labels[placement.LabelRole] != placement.RoleWorker || len(node.Spec.Taints) != 0 {
		t.Fatalf("worker-1 not properly approved: labels=%v taints=%v", node.Labels, node.Spec.Taints)
	}
}

func TestInClusterNodeControlValidation(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()

	run := func(req nodecontrol.Request) nodecontrol.Task {
		t.Helper()
		task, err := nc.Start(ctx, req, "u-owner")
		if err != nil {
			t.Fatalf("Start %s: %v", req.Action, err)
		}
		return waitTaskDone(t, nc, task.ID)
	}

	if done := run(nodecontrol.Request{Action: "connection-configure", Params: map[string]string{"mode": "magic"}}); done.State != "failed" {
		t.Fatalf("unknown connection mode state = %q, want failed", done.State)
	}
	if done := run(nodecontrol.Request{Action: "storage-configure", Params: map[string]string{"mode": "gcs"}}); done.State != "failed" {
		t.Fatalf("unknown storage mode state = %q, want failed", done.State)
	}
	done := run(nodecontrol.Request{
		Action:  "storage-configure",
		Params:  map[string]string{"mode": "s3", "bucket": ""},
		Secrets: map[string]string{"accessKey": "AK", "secretKey": "SK"},
	})
	if done.State != "failed" {
		t.Fatalf("missing S3 bucket state = %q, want failed", done.State)
	}
	var s3Sec corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.UploadsS3SecretName}, &s3Sec); !apierrors.IsNotFound(err) {
		t.Fatalf("expected S3 secret not to be created on invalid request, got err=%v", err)
	}
	if done := run(nodecontrol.Request{Action: "domain-set", Params: map[string]string{"domain": "https://bad/path"}}); done.State != "failed" {
		t.Fatalf("invalid domain state = %q, want failed", done.State)
	}
	if err := cl.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: platform.SAAPI, Namespace: platform.DefaultControlNamespace}}); err != nil {
		t.Fatal(err)
	}
	if err := nc.restartDeployment(ctx, platform.SAAPI); !apierrors.IsNotFound(err) {
		t.Fatalf("restartDeployment missing = %v, want NotFound error", err)
	}
}
