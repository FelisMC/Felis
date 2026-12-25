package main

import (
	"context"
	"errors"
	"testing"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestARestartingAPITakesNoFurtherTask(t *testing.T) {
	const ns, id = "felis", "k8s-storage"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	config := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
		Data:       map[string][]byte{platform.ConfigSecretKey: []byte("[database]\nurl = \"postgres://felis@db/felis\"\n")},
	}
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.SAAPI}}
	for _, tc := range []struct {
		name    string
		objects []client.Object
		state   nodecontrol.TaskState
		next    error
	}{
		{"felis-api is being replaced", []client.Object{config, deployment}, nodecontrol.TaskStateSucceeded, nodecontrol.ErrBusy},
		{"felis-api could not be restarted", []client.Object{config}, nodecontrol.TaskStateFailed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c := newInClusterNodeControl(fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objects...).Build(), ns, nil)
			req := nodecontrol.Request{Action: nodecontrol.ActionStorageConfigure, Params: map[string]string{"mode": "local"}}
			c.running = true
			c.tasks[id] = nodecontrol.Task{ID: id, Request: req, State: nodecontrol.TaskStateRunning}

			c.runTask(id, req)

			if done, err := c.Get(ctx, id); err != nil || done.State != tc.state {
				t.Fatalf("storage task = %s %q (%v), want %s", done.State, done.Error, err, tc.state)
			}
			if _, err := c.Start(ctx, nodecontrol.Request{}, "owner"); !errors.Is(err, tc.next) {
				t.Fatalf("next task: %v, want %v", err, tc.next)
			}
		})
	}
}
