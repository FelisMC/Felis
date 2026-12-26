package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/submit"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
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

func TestAnUpgradeBringsThePanelsTunnelConnectorUpToDate(t *testing.T) {
	const (
		ns       = "felis"
		released = "docker.io/cloudflare/cloudflared:2026.9.1@sha256:b269e8abd07a5bf6f3f4be65d5050b2174eca89c56a0241a8ff32a16aec454e4"
		mirrored = "registry.example.com/cloudflare/cloudflared:2026.9.1"
	)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	deployed := func(image string) *appsv1.Deployment {
		connector := platform.CloudflaredDeployment(platform.Params{ControlNamespace: ns})
		connector.Spec.Template.Annotations = map[string]string{tunnelTokenAnnotation: "current"}
		connector.Spec.Template.Spec.Containers[0].Image = image
		return connector
	}
	fromChart := deployed(released)
	fromChart.Spec.Template.Spec.Containers[0].ReadinessProbe = nil
	current := map[string][]byte{"tunnel-token": []byte("working")}
	for _, tc := range []struct {
		name             string
		connector        *appsv1.Deployment
		tunnel           map[string][]byte
		wantImage, token string
		fails            bool
	}{
		{"connected in the panel of v0.1.0", connectorOfV010(ns), map[string][]byte{"token": []byte("working")}, platform.DefaultCloudflaredImage, "working", false},
		{"connected in the panel of v0.1.0, token lost", connectorOfV010(ns), nil, released, "", true},
		{"connected in the panel later", deployed(released), current, platform.DefaultCloudflaredImage, "working", false},
		{"managed by the chart", fromChart, current, released, "working", false},
		{"image from another registry", deployed(mirrored), current, mirrored, "working", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.connector, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.CloudflaredSecretName},
				Data:       tc.tunnel,
			}).Build()
			stopping := interceptor.NewClient(cl, interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*appsv1.Deployment); ok {
						return errors.New("felis-api stopped")
					}
					return cl.Update(ctx, obj, opts...)
				},
			})

			_ = newInClusterNodeControl(stopping, ns, &config.Config{}).refreshTunnel(ctx)
			if got := tokenOfNewConnectorPod(t, cl, ns); got != tc.token {
				t.Errorf("token of the connector after a refresh that was cut = %q, want %q", got, tc.token)
			}
			if err := newInClusterNodeControl(cl, ns, &config.Config{}).refreshTunnel(ctx); (err != nil) != tc.fails {
				t.Fatalf("refresh of the connector = %v, want a failure: %t", err, tc.fails)
			}

			if got := tokenOfNewConnectorPod(t, cl, ns); got != tc.token {
				t.Errorf("token of the connector = %q, want %q", got, tc.token)
			}
			var got appsv1.Deployment
			if err := cl.Get(ctx, client.ObjectKeyFromObject(tc.connector), &got); err != nil {
				t.Fatal(err)
			}
			if image := got.Spec.Template.Spec.Containers[0].Image; image != tc.wantImage {
				t.Errorf("connector image = %s, want %s", image, tc.wantImage)
			}
			if mark := got.Spec.Template.Annotations[tunnelTokenAnnotation]; mark != tc.connector.Spec.Template.Annotations[tunnelTokenAnnotation] {
				t.Errorf("mark of the connector's token = %q after the refresh", mark)
			}
		})
	}
}

func connectorOfV010(ns string) *appsv1.Deployment {
	labels := map[string]string{"app.kubernetes.io/name": "felis", "app.kubernetes.io/component": "cloudflared"}
	connected := &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/ready", Port: intstr.FromInt32(2000)}}}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "felis-cloudflared", Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name:  "cloudflared",
					Image: "docker.io/cloudflare/cloudflared:2026.9.1@sha256:b269e8abd07a5bf6f3f4be65d5050b2174eca89c56a0241a8ff32a16aec454e4",
					Args:  []string{"tunnel", "--no-autoupdate", "run"},
					Env: []corev1.EnvVar{
						{Name: "TUNNEL_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "felis-cloudflared"},
							Key:                  "token",
						}}},
						{Name: "TUNNEL_METRICS", Value: "127.0.0.1:2000"},
					},
					ReadinessProbe: connected,
					LivenessProbe:  connected,
				}}},
			},
		},
	}
}

func tokenOfNewConnectorPod(t *testing.T, cl client.Client, ns string) string {
	t.Helper()
	ctx := context.Background()
	var connector appsv1.Deployment
	if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: "felis-cloudflared"}, &connector); err != nil {
		t.Fatalf("read the tunnel connector: %v", err)
	}
	ref := connector.Spec.Template.Spec.Containers[0].Env[0].ValueFrom.SecretKeyRef
	var secret corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, &secret); err != nil {
		t.Fatal(err)
	}
	return string(secret.Data[ref.Key])
}

func TestATunnelConnectedInV010SurvivesAFailedChange(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		tunnel       map[string][]byte
		cut, started bool
		want         string
	}{
		{name: "the new token gets no connection", tunnel: map[string][]byte{"token": []byte("working")}, started: true, want: "working"},
		{name: "a change that was cut recorded no token", tunnel: map[string][]byte{"token": []byte("working")}, cut: true, want: "working"},
		{name: "the present token is lost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			settings := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
				Data: map[string][]byte{platform.ConfigSecretKey: []byte(
					"[database]\nurl = \"postgres://felis@db/felis\"\n[auth]\naccess_jwt_aud = \"cloudflare-tunnel\"\n")},
			}
			if tc.cut {
				settings.Data[previousTunnelTokenKey] = []byte{}
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				settings,
				&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.SAAPI}},
				connectorOfV010(ns),
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.CloudflaredSecretName}, Data: tc.tunnel},
			).Build()

			started := false
			if !tc.cut {
				short, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				err := newInClusterNodeControl(cl, ns, nil).configureConnection(short, nodecontrol.Request{
					Params:  map[string]string{"mode": "cloudflare"},
					Secrets: map[string]string{"tunnelToken": "revoked"},
				}, func(string) { started = true }, io.Discard)
				if err == nil {
					t.Fatal("a tunnel without a connection was saved")
				}
			}
			if err := newInClusterNodeControl(cl, ns, nil).settleChanges(ctx); err != nil {
				t.Fatal(err)
			}

			if started != tc.started {
				t.Errorf("the change started: %t, want %t", started, tc.started)
			}
			if got := tokenOfNewConnectorPod(t, cl, ns); got != tc.want {
				t.Errorf("token of the connector = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestATunnelThatDoesNotConnectLeavesThePreviousOneInPlace(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	settings := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
		Data: map[string][]byte{platform.ConfigSecretKey: []byte(
			"[database]\nurl = \"postgres://felis@db/felis\"\n[auth]\naccess_jwt_aud = \"cloudflare-tunnel\"\n")},
	}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.SAAPI}}
	for _, tc := range []struct {
		name   string
		fails  bool
		change func(ctx context.Context, c *inClusterNodeControl) error
	}{
		{"the connector gets no connection", true, func(ctx context.Context, c *inClusterNodeControl) error {
			return c.configureConnection(ctx, nodecontrol.Request{
				Params:  map[string]string{"mode": "cloudflare"},
				Secrets: map[string]string{"tunnelToken": "revoked"},
			}, func(string) {}, io.Discard)
		}},
		{"felis-api stops while the connector starts", false, func(ctx context.Context, c *inClusterNodeControl) error {
			cfg, sec, err := c.loadClusterConfig(ctx)
			if err != nil {
				return err
			}
			return errors.Join(c.keepWayBack(ctx, sec, cfg), c.deployTunnel(ctx, cfg, "revoked"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(settings.DeepCopy(), service.DeepCopy()).Build()
			c := newInClusterNodeControl(cl, ns, nil)
			cfg, _, err := c.loadClusterConfig(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.deployTunnel(ctx, cfg, "working"); err != nil {
				t.Fatal(err)
			}
			connector := client.ObjectKey{Namespace: ns, Name: platform.CloudflaredName}
			var before, after appsv1.Deployment
			if err := cl.Get(ctx, connector, &before); err != nil {
				t.Fatal(err)
			}

			short, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if err := tc.change(short, c); (err != nil) != tc.fails {
				t.Fatalf("change of the tunnel = %v, want a failure: %t", err, tc.fails)
			}
			if err := newInClusterNodeControl(cl, ns, nil).settleChanges(ctx); err != nil {
				t.Fatal(err)
			}

			var token corev1.Secret
			if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.CloudflaredSecretName}, &token); err != nil {
				t.Fatal(err)
			}
			if got := string(token.Data[platform.CloudflaredTokenKey]); got != "working" {
				t.Errorf("tunnel token = %q, want the one that connected", got)
			}
			if err := cl.Get(ctx, connector, &after); err != nil {
				t.Fatal(err)
			}
			if !equality.Semantic.DeepEqual(after.Spec.Template, before.Spec.Template) {
				t.Error("the connector was left on another template than the one that connected")
			}
		})
	}
}

func TestTheFormerTunnelClosesAlthoughFelisAPIStopsAfterTheSave(t *testing.T) {
	const ns = "felis"
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
			Data: map[string][]byte{platform.ConfigSecretKey: []byte(
				"[database]\nurl = \"postgres://felis@db/felis\"\n[auth]\naccess_jwt_aud = \"cloudflare-tunnel\"\n")},
		},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.SAAPI}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.CloudflaredName}},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.CloudflaredSecretName},
			Data:       map[string][]byte{platform.CloudflaredTokenKey: []byte("working")},
		},
	).Build()
	stopping := newInClusterNodeControl(interceptor.NewClient(cl, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errors.New("felis-api stopped")
		},
	}), ns, nil)

	req := nodecontrol.Request{Params: map[string]string{"mode": "local"}}
	if err := stopping.configureConnection(ctx, req, func(string) {}, io.Discard); !configSaved(err) {
		t.Fatalf("change to local access = %v, want a failure after the save", err)
	}
	if err := newInClusterNodeControl(cl, ns, nil).settleChanges(ctx); err != nil {
		t.Fatal(err)
	}

	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.CloudflaredName}, &appsv1.Deployment{})
	if !apierrors.IsNotFound(err) {
		t.Errorf("reading the tunnel connector = %v, want it removed", err)
	}
}

func TestAStorageChangeThatIsCutKeepsTheKeysOfTheSavedStorage(t *testing.T) {
	const ns = "felis"
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	uploads := client.ObjectKey{Namespace: ns, Name: platform.UploadsS3SecretName}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
			Data: map[string][]byte{platform.ConfigSecretKey: []byte(
				"[database]\nurl = \"postgres://felis@db/felis\"\n[registry]\nuser_uploads_context = \"s3://current\"\n")},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: uploads.Namespace, Name: uploads.Name},
			Data:       map[string][]byte{platform.UploadsS3SecretAccessKey: []byte("current"), platform.UploadsS3SecretSecretKey: []byte("current")},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.SAAPI}},
	).Build()
	stopped := false
	stopping := newInClusterNodeControl(interceptor.NewClient(cl, interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if stopped {
				return errors.New("felis-api stopped")
			}
			stopped = obj.GetName() == platform.UploadsS3SecretName
			return cl.Update(ctx, obj, opts...)
		},
	}), ns, nil)
	stopping.checkS3 = func(context.Context, submit.S3StoreConfig) error { return nil }

	req := nodecontrol.Request{
		Params:  map[string]string{"mode": "s3", "bucket": "next", "endpoint": "https://s3.example.com"},
		Secrets: map[string]string{"accessKey": "next", "secretKey": "next"},
	}
	if err := stopping.configureStorage(ctx, req, func(string) {}, io.Discard); err == nil || !stopped {
		t.Fatalf("storage change = %v, want it cut once the new keys are stored", err)
	}
	restarted := newInClusterNodeControl(cl, ns, nil)
	if err := restarted.settleChanges(ctx); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := restarted.loadClusterConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys corev1.Secret
	if err := cl.Get(ctx, uploads, &keys); err != nil {
		t.Fatal(err)
	}
	if got := string(keys.Data[platform.UploadsS3SecretAccessKey]); cfg.Registry.UserUploadsContext != "s3://current" || got != "current" {
		t.Errorf("uploads go to %s with access key %q, want s3://current with its own key", cfg.Registry.UserUploadsContext, got)
	}
}

func TestALostNodeIsFencedWhileAnotherTaskRuns(t *testing.T) {
	const ns, id = "felis", "k8s-running"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		running nodecontrol.Action
		fence   error
	}{
		{nodecontrol.ActionBackupNow, nil},
		{nodecontrol.ActionDBRestore, nodecontrol.ErrBusy},
		{nodecontrol.ActionStorageConfigure, nodecontrol.ErrBusy},
	} {
		t.Run(string(tc.running), func(t *testing.T) {
			ctx := context.Background()
			c := newInClusterNodeControl(fake.NewClientBuilder().WithScheme(scheme).Build(), ns, nil)
			c.running = true
			c.tasks[id] = nodecontrol.Task{ID: id, Request: nodecontrol.Request{Action: tc.running}, State: nodecontrol.TaskStateRunning}

			if _, err := c.Start(ctx, nodecontrol.Request{Action: nodecontrol.ActionApprove, Name: "w2"}, "owner"); !errors.Is(err, nodecontrol.ErrBusy) {
				t.Errorf("approval of a node: %v, want ErrBusy", err)
			}
			if _, err := c.Start(ctx, nodecontrol.Request{Action: nodecontrol.ActionFence, Name: "w1"}, "failover"); !errors.Is(err, tc.fence) {
				t.Errorf("fence of the lost node: %v, want %v", err, tc.fence)
			}
		})
	}
}
