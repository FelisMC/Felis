package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/submit"

	"github.com/BurntSushi/toml"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newInClusterTestRig(t *testing.T) (*inClusterNodeControl, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)

	cfgSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ConfigSecretName, Namespace: platform.DefaultControlNamespace},
		Data:       map[string][]byte{"felis.toml": []byte("[server]\nroot_domain = \"example.com\"\n")},
	}
	apiSvc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name: platform.SAAPI, Namespace: platform.DefaultControlNamespace,
			Labels:      map[string]string{"app.kubernetes.io/managed-by": "Helm"},
			Annotations: map[string]string{"meta.helm.sh/release-name": "felis", "meta.helm.sh/release-namespace": platform.DefaultControlNamespace},
		},
		Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort},
	}
	apiDep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.SAAPI, Namespace: platform.DefaultControlNamespace},
	}
	ctrlNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "controller-1",
			Labels: map[string]string{placement.LabelK8sControlPlane: "true"},
		},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
		},
	}
	workerNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{{Key: unapprovedNodeTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule}},
		},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
		},
	}
	// The tunnel connector comes up as soon as it is applied.
	connected := interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		if d, ok := obj.(*appsv1.Deployment); ok && key.Name == platform.CloudflaredName {
			n := *d.Spec.Replicas
			d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: n, UpdatedReplicas: n, AvailableReplicas: n}
		}
		return nil
	}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cfgSecret, apiSvc, apiDep, ctrlNode, workerNode).WithInterceptorFuncs(connected).Build()
	nc := newInClusterNodeControl(cl, platform.DefaultControlNamespace, &config.Config{})
	nc.checkS3 = func(context.Context, submit.S3StoreConfig) error { return nil }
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
		nc.mu.Lock()
		free := !nc.running
		nc.mu.Unlock()
		if task.State != "running" && free {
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
	if node.Labels[placement.LabelRole] != placement.RoleWorker ||
		node.Labels[placement.LabelIdentity] != "worker-1" ||
		node.Labels[placement.LabelApproved] != "true" ||
		len(node.Spec.Taints) != 0 {
		t.Fatalf("worker-1 not properly approved: labels=%v taints=%v", node.Labels, node.Spec.Taints)
	}
}

func TestInClusterTaskOutlivesTheAPIRestartItEndsWith(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()
	seenByNextPod := make(chan []nodecontrol.Task, 1)
	nc.cl = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if obj.GetName() == platform.SAAPI {
				if _, ok := obj.(*appsv1.Deployment); ok {
					tasks, _ := newInClusterNodeControl(c, platform.DefaultControlNamespace, nil).List(ctx)
					seenByNextPod <- tasks
				}
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	task, err := nc.Start(ctx, nodecontrol.Request{Action: "storage-configure", Params: map[string]string{"mode": "local"}}, "u-owner")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case tasks := <-seenByNextPod:
		if !slices.ContainsFunc(tasks, func(k nodecontrol.Task) bool { return k.ID == task.ID && k.State == "succeeded" }) {
			t.Fatalf("the replacement API pod would not know task %s: %+v", task.ID, tasks)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("felis-api was not restarted")
	}
}

func TestInClusterStorageRefusesABucketItCannotReach(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()
	nc.checkS3 = func(context.Context, submit.S3StoreConfig) error { return errors.New("s3 credentials rejected") }
	task, err := nc.Start(ctx, nodecontrol.Request{
		Action:  "storage-configure",
		Params:  map[string]string{"mode": "s3", "endpoint": "https://s3.example.com", "bucket": "felis-uploads"},
		Secrets: map[string]string{"accessKey": "AKIA_WRONG", "secretKey": "WRONG"},
	}, "u-owner")
	if err != nil {
		t.Fatal(err)
	}
	done := waitTaskDone(t, nc, task.ID)
	if done.State != "failed" || !strings.Contains(done.Error, "credentials rejected") {
		t.Fatalf("state=%s error=%q", done.State, done.Error)
	}
	var cfgSec corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.ConfigSecretName}, &cfgSec); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgSec.Data["felis.toml"]), "s3://") {
		t.Fatalf("uploads moved to the unreachable bucket:\n%s", cfgSec.Data["felis.toml"])
	}
	var dep appsv1.Deployment
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.SAAPI}, &dep); err != nil {
		t.Fatal(err)
	}
	if _, restarted := dep.Spec.Template.Annotations["felis.lolicon.best/restartedAt"]; restarted {
		t.Fatal("felis-api restarted for a refused storage change")
	}
}

func TestInClusterDomainCheckReportsWhatIsBehind(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()
	var looked []string
	nc.lookupHost = func(_ context.Context, host string) ([]string, error) {
		looked = append(looked, host)
		return []string{"192.0.2.1"}, nil
	}
	check := func(toml string, live *config.Config) nodecontrol.Task {
		t.Helper()
		var sec corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.ConfigSecretName}, &sec); err != nil {
			t.Fatal(err)
		}
		sec.Data["felis.toml"] = []byte(toml)
		if err := cl.Update(ctx, &sec); err != nil {
			t.Fatal(err)
		}
		nc.cfg = live
		looked = nil
		task, err := nc.Start(ctx, nodecontrol.Request{Action: "domain-check"}, "u-owner")
		if err != nil {
			t.Fatal(err)
		}
		return waitTaskDone(t, nc, task.ID)
	}

	bare := check("[server]\nroot_domain = \"\"\n", &config.Config{})
	if bare.State != "succeeded" || !strings.Contains(bare.Log, "no domain to check") || len(looked) != 0 {
		t.Fatalf("bare-IP install: state=%s looked=%v log=%q", bare.State, looked, bare.Log)
	}

	panelOnly := check("[auth]\npanel_hostname = \"panel.example.net\"\n", &config.Config{Auth: config.AuthConfig{PanelHostname: "panel.example.net"}})
	if panelOnly.State != "succeeded" || !slices.Equal(looked, []string{"panel.example.net"}) {
		t.Fatalf("panel hostname without a root domain: state=%s looked=%v log=%q", panelOnly.State, looked, panelOnly.Log)
	}

	moved := "[server]\nroot_domain = \"new.example\"\n"
	stale := check(moved, &config.Config{Server: config.ServerConfig{RootDomain: "old.example"}})
	if stale.State != "failed" || !strings.Contains(stale.Log, "FAIL felis-api: runs on root old.example") {
		t.Fatalf("API still on the old domain: state=%s log=%q", stale.State, stale.Log)
	}
	current := check(moved, &config.Config{Server: config.ServerConfig{RootDomain: "new.example"}})
	if current.State != "succeeded" || !strings.Contains(current.Log, "ok   felis-api") || !slices.Contains(looked, "felis-dns-probe.new.example") {
		t.Fatalf("API on the new domain: state=%s looked=%v log=%q", current.State, looked, current.Log)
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

func TestInClusterConnectionModeProxyTrustAndPolicies(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()
	ctrlNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "ctrl-1",
			Labels: map[string]string{placement.LabelRole: placement.RoleController},
		},
		Spec:   corev1.NodeSpec{PodCIDR: "10.42.0.0/24"},
		Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.168.10.5"}}},
	}
	if err := cl.Create(ctx, ctrlNode); err != nil {
		t.Fatalf("create controller node: %v", err)
	}

	readCfg := func() config.Config {
		t.Helper()
		var sec corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.ConfigSecretName}, &sec); err != nil {
			t.Fatalf("get config secret: %v", err)
		}
		var cfg config.Config
		if _, err := toml.Decode(string(sec.Data["felis.toml"]), &cfg); err != nil {
			t.Fatalf("decode felis.toml: %v", err)
		}
		return cfg
	}

	if err := cl.Create(ctx, platform.APIInternalIngressPolicy(platform.Params{ControlNamespace: platform.DefaultControlNamespace})); err != nil {
		t.Fatalf("seed internal API ingress policy: %v", err)
	}

	// Switch to Cloudflare mode: deploys APICloudflaredIngressPolicy, removes internal ingress policy, and narrows trusted_proxies away from 10.42.0.0/16.
	tok := "eyJhIjoiMSIsInQiOiIyIiwicyI6IjMifQ=="
	task, err := nc.Start(ctx, nodecontrol.Request{
		Action:  "connection-configure",
		Params:  map[string]string{"mode": "cloudflare", "adminHost": "op.console.example.com"},
		Secrets: map[string]string{"tunnelToken": tok},
	}, "u-owner")
	if err != nil {
		t.Fatalf("Start cloudflare: %v", err)
	}
	if done := waitTaskDone(t, nc, task.ID); done.State != "succeeded" {
		t.Fatalf("cloudflare failed: %s", done.Error)
	}
	var apiNP networkingv1.NetworkPolicy
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.APICloudflaredIngressPolicyName}, &apiNP); err != nil {
		t.Fatalf("expected API ingress policy: %v", err)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.APIInternalIngressPolicyName}, &apiNP); !apierrors.IsNotFound(err) {
		t.Fatalf("expected internal API ingress policy removed in cloudflare mode, got err=%v", err)
	}
	cfCfg := readCfg()
	if slices.Contains(cfCfg.Auth.TrustedProxies, "10.42.0.0/16") {
		t.Fatalf("cloudflare trusted_proxies leaked broad pod CIDR: %v", cfCfg.Auth.TrustedProxies)
	}

	// Switch to reverse-proxy mode: removes cloudflared policies, restores internal API ingress policy, and populates CNI gateway + node internal IP.
	task, err = nc.Start(ctx, nodecontrol.Request{
		Action: "connection-configure",
		Params: map[string]string{"mode": "reverse-proxy", "adminHost": "op.console.example.com"},
	}, "u-owner")
	if err != nil {
		t.Fatalf("Start reverse-proxy: %v", err)
	}
	if done := waitTaskDone(t, nc, task.ID); done.State != "succeeded" {
		t.Fatalf("reverse-proxy failed: %s", done.Error)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.APICloudflaredIngressPolicyName}, &apiNP); !apierrors.IsNotFound(err) {
		t.Fatalf("expected API ingress policy deleted on reverse-proxy switch, got err=%v", err)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.APIInternalIngressPolicyName}, &apiNP); err != nil {
		t.Fatalf("expected internal API ingress policy restored on reverse-proxy switch: %v", err)
	}
	if apiNP.Labels["app.kubernetes.io/managed-by"] != "Helm" || apiNP.Annotations["meta.helm.sh/release-name"] != "felis" ||
		apiNP.Annotations["meta.helm.sh/release-namespace"] != platform.DefaultControlNamespace {
		t.Fatalf("restored policy metadata = %v %v; helm upgrade cannot adopt it", apiNP.Labels, apiNP.Annotations)
	}
	rpCfg := readCfg()
	if !rpCfg.Auth.HasNonLoopbackTrustedProxy() || !slices.Contains(rpCfg.Auth.TrustedProxies, "10.42.0.1/32") || !slices.Contains(rpCfg.Auth.TrustedProxies, "192.168.10.5/32") {
		t.Fatalf("reverse-proxy trusted_proxies = %v, want CNI gateway and node IP", rpCfg.Auth.TrustedProxies)
	}
	connection := func() hostConnection {
		t.Helper()
		raw, err := nc.Host(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ov hostOverview
		if err := json.Unmarshal(raw, &ov); err != nil {
			t.Fatal(err)
		}
		return ov.Connection
	}
	apply := func(params map[string]string, secrets map[string]string) {
		t.Helper()
		task, err := nc.Start(ctx, nodecontrol.Request{Action: "connection-configure", Params: params, Secrets: secrets}, "u-owner")
		if err != nil {
			t.Fatal(err)
		}
		if done := waitTaskDone(t, nc, task.ID); done.State != "succeeded" {
			t.Fatalf("%v failed: %s", params, done.Error)
		}
	}

	apply(map[string]string{"mode": "reverse-proxy", "adminHost": "op.console.example.com", "trustedProxies": "203.0.113.0/24"}, nil)
	if got := readCfg().Auth.TrustedProxies; !slices.Contains(got, "203.0.113.0/24") || !slices.Contains(got, "192.168.10.5/32") {
		t.Fatalf("named proxy range with defaults: trusted_proxies = %v", got)
	}
	if c := connection(); !slices.Equal(c.TrustedProxies, []string{"203.0.113.0/24"}) {
		t.Fatalf("overview extra proxies = %v, want only the named range", c.TrustedProxies)
	}

	apply(map[string]string{"mode": "cloudflare", "accessAud": "aud-tag-123456", "accessTeamDomain": "acme.cloudflareaccess.com"}, map[string]string{"tunnelToken": tok})
	back := readCfg()
	if back.Auth.HasNonLoopbackTrustedProxy() {
		t.Fatalf("cloudflare after reverse-proxy kept proxy trust %v; the cloudflared peer check needs loopback only", back.Auth.TrustedProxies)
	}
	if back.Auth.AccessJWTAud != "aud-tag-123456" || back.Auth.AccessTeamDomain != "acme.cloudflareaccess.com" {
		t.Fatalf("Access application not saved: %+v", back.Auth)
	}
	if c := connection(); c.AccessAud != "aud-tag-123456" || c.AccessTeamDomain != "acme.cloudflareaccess.com" {
		t.Fatalf("overview Access application = %+v", c)
	}
	apply(map[string]string{"mode": "cloudflare", "accessAud": "", "accessTeamDomain": ""}, map[string]string{"tunnelToken": tok})
	if off := readCfg(); off.Auth.AccessJWTAud != "cloudflare-tunnel" || off.Auth.AccessTeamDomain != "" {
		t.Fatalf("clearing the Access application left %+v", off.Auth)
	}

	// Switch to local mode clears ClientIPHeader and preserves internal API ingress policy.
	task, err = nc.Start(ctx, nodecontrol.Request{
		Action: "connection-configure",
		Params: map[string]string{"mode": "local"},
	}, "u-owner")
	if err != nil {
		t.Fatalf("Start local: %v", err)
	}
	if done := waitTaskDone(t, nc, task.ID); done.State != "succeeded" {
		t.Fatalf("local failed: %s", done.Error)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.APIInternalIngressPolicyName}, &apiNP); err != nil {
		t.Fatalf("expected internal API ingress policy kept in local mode: %v", err)
	}
	localCfg := readCfg()
	if localCfg.Auth.ClientIPHeader != "" || localCfg.Auth.AccessJWTAud != "" {
		t.Fatalf("local mode kept edge fields: %+v", localCfg.Auth)
	}
}

func TestInClusterNodeApproveAndFenceHardening(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()

	seedNodes := []*corev1.Node{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "offline-worker"},
			Spec: corev1.NodeSpec{
				Taints: []corev1.Taint{{Key: unapprovedNodeTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule}},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "cp-label-node",
				Labels: map[string]string{placement.LabelK8sControlPlane: "true"},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "cp-role-node",
				Labels: map[string]string{placement.LabelRole: placement.RoleController},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "arm-worker"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "arm64", KubeletVersion: "v1.31.4+k3s1"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "skew-worker"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.30.0+k3s1"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "custom-taint-worker"},
			Spec: corev1.NodeSpec{
				Taints: []corev1.Taint{
					{Key: unapprovedNodeTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule},
					{Key: "dedicated", Value: "worlds", Effect: corev1.TaintEffectNoSchedule},
				},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				NodeInfo:   corev1.NodeSystemInfo{Architecture: "amd64", KubeletVersion: "v1.31.4+k3s1"},
			},
		},
	}
	for _, n := range seedNodes {
		if err := cl.Create(ctx, n); err != nil {
			t.Fatalf("create %s: %v", n.Name, err)
		}
	}

	run := func(req nodecontrol.Request) nodecontrol.Task {
		t.Helper()
		task, err := nc.Start(ctx, req, "u-owner")
		if err != nil {
			t.Fatalf("Start %s/%s: %v", req.Action, req.Name, err)
		}
		return waitTaskDone(t, nc, task.ID)
	}

	for _, name := range []string{"offline-worker", "cp-label-node", "cp-role-node", "arm-worker", "skew-worker"} {
		if done := run(nodecontrol.Request{Action: "approve", Name: name}); done.State != "failed" {
			t.Fatalf("approve(%s) state = %q, want failed", name, done.State)
		}
	}

	var untouched corev1.Node
	if err := cl.Get(ctx, client.ObjectKey{Name: "offline-worker"}, &untouched); err != nil {
		t.Fatal(err)
	}
	if untouched.Labels[placement.LabelApproved] != "" || len(untouched.Spec.Taints) != 1 {
		t.Fatalf("offline-worker mutated on failed approve: labels=%v taints=%v", untouched.Labels, untouched.Spec.Taints)
	}
	if err := cl.Get(ctx, client.ObjectKey{Name: "cp-label-node"}, &untouched); err != nil {
		t.Fatal(err)
	}
	if untouched.Labels[placement.LabelRole] != "" {
		t.Fatalf("cp-label-node mutated on failed approve: labels=%v", untouched.Labels)
	}

	if done := run(nodecontrol.Request{Action: "approve", Name: "custom-taint-worker"}); done.State != "succeeded" {
		t.Fatalf("approve(custom-taint-worker) failed: %s", done.Error)
	}
	var approved corev1.Node
	if err := cl.Get(ctx, client.ObjectKey{Name: "custom-taint-worker"}, &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Labels[placement.LabelApproved] != "true" ||
		approved.Labels[placement.LabelIdentity] != "custom-taint-worker" ||
		approved.Labels[placement.LabelRole] != placement.RoleWorker {
		t.Fatalf("custom-taint-worker labels = %v", approved.Labels)
	}
	if len(approved.Spec.Taints) != 1 || approved.Spec.Taints[0].Key != "dedicated" {
		t.Fatalf("custom-taint-worker taints = %v, want only dedicated taint kept", approved.Spec.Taints)
	}

	if done := run(nodecontrol.Request{Action: "fence", Name: "custom-taint-worker"}); done.State != "failed" {
		t.Fatalf("fence(online custom-taint-worker) state = %q, want failed", done.State)
	}
	if done := run(nodecontrol.Request{Action: "fence", Name: "cp-label-node"}); done.State != "failed" {
		t.Fatalf("fence(cp-label-node) state = %q, want failed", done.State)
	}

	setReady := func(status corev1.ConditionStatus) {
		t.Helper()
		var n corev1.Node
		if err := cl.Get(ctx, client.ObjectKey{Name: "custom-taint-worker"}, &n); err != nil {
			t.Fatal(err)
		}
		n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}
		if err := cl.Status().Update(ctx, &n); err != nil {
			t.Fatal(err)
		}
	}
	setReady(corev1.ConditionUnknown)
	for _, p := range []*corev1.Pod{
		{ObjectMeta: metav1.ObjectMeta{Name: "lost-world", Namespace: platform.DefaultMinecraftNamespace}, Spec: corev1.PodSpec{NodeName: "custom-taint-worker"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "other-world", Namespace: platform.DefaultMinecraftNamespace}, Spec: corev1.PodSpec{NodeName: "worker-1"}},
	} {
		if err := cl.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if done := run(nodecontrol.Request{Action: "fence", Name: "custom-taint-worker"}); done.State != "succeeded" {
		t.Fatalf("fence(custom-taint-worker) failed: %s", done.Error)
	}
	var fenced corev1.Node
	if err := cl.Get(ctx, client.ObjectKey{Name: "custom-taint-worker"}, &fenced); err != nil {
		t.Fatal(err)
	}
	if !distributed.Fenced(&fenced) {
		t.Fatalf("failover does not see the worker as fenced: unschedulable=%v labels=%v taints=%v", fenced.Spec.Unschedulable, fenced.Labels, fenced.Spec.Taints)
	}
	var pods corev1.PodList
	if err := cl.List(ctx, &pods, client.InNamespace(platform.DefaultMinecraftNamespace)); err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 1 || pods.Items[0].Name != "other-world" {
		t.Fatalf("pods left after fence = %v, want only other-world", pods.Items)
	}

	setReady(corev1.ConditionTrue)
	if done := run(nodecontrol.Request{Action: "approve", Name: "custom-taint-worker"}); done.State != "succeeded" {
		t.Fatalf("approve(fenced custom-taint-worker) failed: %s", done.Error)
	}
	var readmitted corev1.Node
	if err := cl.Get(ctx, client.ObjectKey{Name: "custom-taint-worker"}, &readmitted); err != nil {
		t.Fatal(err)
	}
	if readmitted.Spec.Unschedulable || slices.ContainsFunc(readmitted.Spec.Taints, func(t corev1.Taint) bool { return t.Key == distributed.TaintOutOfService }) {
		t.Fatalf("approval left the fence in place: unschedulable=%v taints=%v", readmitted.Spec.Unschedulable, readmitted.Spec.Taints)
	}
}

func TestInClusterConfigSyncAndTaskBounds(t *testing.T) {
	nc, cl := newInClusterTestRig(t)
	ctx := context.Background()

	// Seed K8s namespace into config so saveClusterConfig mirrors it into minecraft/felis-config.
	var sec corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.ConfigSecretName}, &sec); err != nil {
		t.Fatal(err)
	}
	sec.Data["felis.toml"] = []byte("[server]\nroot_domain = \"example.com\"\n[k8s]\nnamespace = \"minecraft\"\n" +
		"[database]\nurl = \"postgres://felis:control-pass@felis-postgres.felis.svc.cluster.local:5432/felis?sslmode=disable\"\n")
	if err := cl.Update(ctx, &sec); err != nil {
		t.Fatal(err)
	}
	if err := cl.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: platform.DefaultControlNamespace, Name: jobsDBSecret},
		Data:       map[string][]byte{"username": []byte("felis_jobs"), "password": []byte("jobs-pass")},
	}); err != nil {
		t.Fatal(err)
	}

	// First save creates minecraft/felis-config; second save patches it.
	for _, domain := range []string{"alpha.example.com", "beta.example.com"} {
		task, err := nc.Start(ctx, nodecontrol.Request{
			Action: "domain-set",
			Params: map[string]string{"domain": domain},
		}, "u-owner")
		if err != nil {
			t.Fatalf("Start domain-set(%s): %v", domain, err)
		}
		if done := waitTaskDone(t, nc, task.ID); done.State != "succeeded" {
			t.Fatalf("domain-set(%s) failed: %s", domain, done.Error)
		}
		var mcSec corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: platform.ConfigSecretName}, &mcSec); err != nil {
			t.Fatalf("expected minecraft/felis-config synced for %s: %v", domain, err)
		}
		mcToml := string(mcSec.Data[platform.ConfigSecretKey])
		if !strings.Contains(mcToml, domain) {
			t.Fatalf("minecraft/felis-config missing %s: %s", domain, mcToml)
		}
		if !strings.Contains(mcToml, "postgres://felis_jobs:jobs-pass@felis-postgres") || strings.Contains(mcToml, "control-pass") {
			t.Fatalf("minecraft/felis-config = %q; want the database login of felis_jobs and no trace of the control password", mcToml)
		}
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: platform.ConfigSecretName}, &sec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sec.Data["felis.toml"]), "postgres://felis:control-pass@") {
		t.Errorf("the control namespace's felis.toml lost its own login: %s", sec.Data["felis.toml"])
	}

	// Failing randReader returns an error and must not wedge nc.running.
	nc.randReader = iotest.ErrReader(errors.New("entropy failure"))
	if _, err := nc.Start(ctx, nodecontrol.Request{Action: "domain-check"}, "u-owner"); err == nil {
		t.Fatal("expected Start with failing randReader to fail")
	}
	nc.randReader = nil
	task, err := nc.Start(ctx, nodecontrol.Request{Action: "domain-check"}, "u-owner")
	if err != nil {
		t.Fatalf("expected Start after rand failure to succeed (not wedged): %v", err)
	}
	waitTaskDone(t, nc, task.ID)

	// pruneCompletedTasks evicts oldest completed entries while keeping active running tasks.
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tasks := make(map[string]nodecontrol.Task)
	for i := 0; i < 5; i++ {
		fin := base.Add(time.Duration(i) * time.Minute)
		tasks[fmt.Sprintf("done-%d", i)] = nodecontrol.Task{
			ID:         fmt.Sprintf("done-%d", i),
			State:      "succeeded",
			StartedAt:  fin.Add(-time.Second),
			FinishedAt: &fin,
		}
	}
	tasks["active-0"] = nodecontrol.Task{ID: "active-0", State: "running", StartedAt: base}
	pruneCompletedTasks(tasks, 3)
	if len(tasks) != 3 {
		t.Fatalf("len(tasks) = %d, want 3", len(tasks))
	}
	if _, ok := tasks["active-0"]; !ok {
		t.Fatal("running task was unexpectedly pruned")
	}
	for _, oldID := range []string{"done-0", "done-1", "done-2"} {
		if _, ok := tasks[oldID]; ok {
			t.Fatalf("oldest completed task %s should have been evicted", oldID)
		}
	}
	if _, ok := tasks["done-3"]; !ok {
		t.Fatal("newer completed task done-3 should be retained")
	}
	if _, ok := tasks["done-4"]; !ok {
		t.Fatal("newest completed task done-4 should be retained")
	}
}
