package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/submit"
	"felis.lolicon.best/internal/watchdog"

	"github.com/BurntSushi/toml"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	unapprovedNodeTaintKey    = "felis.lolicon.best/unapproved"
	maxRetainedInClusterTasks = 100
	maxKeptInClusterTasks     = 20
	keptTaskLogLimit          = 16 << 10
	keptTasksConfigMap        = "felis-node-tasks"
	keptTasksKey              = "tasks.json"

	helmManagedByLabel             = "app.kubernetes.io/managed-by"
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
)

// inClusterNodeControl implements api.NodeControl directly against the Kubernetes API.
type inClusterNodeControl struct {
	cl         client.Client
	controlNS  string
	cfg        *config.Config
	lookupHost func(ctx context.Context, host string) ([]string, error)
	checkS3    func(ctx context.Context, cfg submit.S3StoreConfig) error

	db *sql.DB
	// dbCronJob names the CronJob whose pod the database tasks run in; empty leaves them out.
	dbCronJob string
	// offsiteCronJob names the CronJob whose pod the off-site tasks run in; empty leaves them out.
	offsiteCronJob string
	// watchdogCM names the ConfigMap the watchdog shares its alerts through; empty leaves alerts out.
	watchdogCM string
	// noNetworkPolicies follows the chart's networkPolicies.enabled=false and keeps felis-api's access policies out.
	noNetworkPolicies bool
	// worldBackup is nil when felis-api cannot back up worlds, which leaves backup-now out.
	worldBackup *worldBackupRoute
	artifactDir string
	podLogs     func(ctx context.Context, ns, pod, container string, previous bool) ([]byte, error)

	mu         sync.Mutex
	running    bool
	keptLoaded bool
	tasks      map[string]nodecontrol.Task
	// keepMu orders writes of the kept-task ConfigMap.
	keepMu sync.Mutex
}

func newInClusterNodeControl(cl client.Client, controlNS string, cfg *config.Config) *inClusterNodeControl {
	if controlNS == "" {
		controlNS = platform.DefaultControlNamespace
	}
	return &inClusterNodeControl{
		cl:         cl,
		controlNS:  controlNS,
		cfg:        cfg,
		lookupHost: net.DefaultResolver.LookupHost,
		checkS3:    submit.CheckS3Access,
		tasks:      make(map[string]nodecontrol.Task),
	}
}

func (c *inClusterNodeControl) List(ctx context.Context) ([]nodecontrol.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadKeptTasksLocked(ctx)
	out := make([]nodecontrol.Task, 0, len(c.tasks))
	for _, t := range c.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out, nil
}

func (c *inClusterNodeControl) Get(ctx context.Context, id string) (nodecontrol.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadKeptTasksLocked(ctx)
	t, ok := c.tasks[id]
	if !ok {
		return nodecontrol.Task{}, nodecontrol.ErrNotFound
	}
	return t, nil
}

func pruneCompletedTasks(tasks map[string]nodecontrol.Task, limit int) {
	if limit <= 0 || len(tasks) <= limit {
		return
	}
	type completedEntry struct {
		id string
		at time.Time
	}
	completed := make([]completedEntry, 0, len(tasks))
	for id, t := range tasks {
		if t.State == nodecontrol.TaskStateRunning {
			continue
		}
		at := t.StartedAt
		if t.FinishedAt != nil {
			at = *t.FinishedAt
		}
		completed = append(completed, completedEntry{id: id, at: at})
	}
	sort.Slice(completed, func(i, j int) bool {
		if !completed[i].at.Equal(completed[j].at) {
			return completed[i].at.Before(completed[j].at)
		}
		return completed[i].id < completed[j].id
	})
	for _, entry := range completed {
		if len(tasks) <= limit {
			break
		}
		delete(tasks, entry.id)
	}
}

func (c *inClusterNodeControl) Start(ctx context.Context, req nodecontrol.Request, actor string) (nodecontrol.Task, error) {
	c.mu.Lock()
	c.loadKeptTasksLocked(ctx)
	if c.running {
		c.mu.Unlock()
		return nodecontrol.Task{}, nodecontrol.ErrBusy
	}
	c.running = true
	sanitized := req
	sanitized.Secrets = nil
	task := nodecontrol.Task{
		ID:        "k8s-" + randid.Hex(8),
		Request:   sanitized,
		Actor:     actor,
		State:     nodecontrol.TaskStateRunning,
		Stage:     "starting",
		StartedAt: time.Now().UTC(),
	}
	c.tasks[task.ID] = task
	pruneCompletedTasks(c.tasks, maxRetainedInClusterTasks)
	c.mu.Unlock()

	go c.runTask(task.ID, req)
	return task, nil
}

func (c *inClusterNodeControl) runTask(id string, req nodecontrol.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), nodecontrol.Timeout(req.Action))
	defer cancel()
	ctx, outcome := nodecontrol.WithOutcome(nodecontrol.WithTask(ctx, nodecontrol.TaskInfo{ID: id}))
	var logBuf bytes.Buffer
	stage := func(s string) {
		c.mu.Lock()
		if t, ok := c.tasks[id]; ok {
			t.Stage = s
			c.tasks[id] = t
		}
		c.mu.Unlock()
	}

	err := c.execute(ctx, req, stage, &logBuf)
	c.mu.Lock()
	if t, ok := c.tasks[id]; ok {
		t.Result, t.Artifact = outcome()
		c.tasks[id] = t
	}
	c.mu.Unlock()
	c.finish(ctx, id, err, logBuf.String())
	if err != nil || !restartsAPI(req) {
		c.release()
		return
	}
	// The restart replaces this pod, so the result is kept before it.
	if err := c.restartWorkload(ctx, platform.SAAPI); err != nil {
		c.finish(ctx, id, fmt.Errorf("restart felis-api: %w", err), logBuf.String())
		c.release()
		return
	}
	time.AfterFunc(apiRestartWindow, c.release)
}

// apiRestartWindow is how long a pod that is being replaced takes no further task.
const apiRestartWindow = 2 * time.Minute

func (c *inClusterNodeControl) release() {
	c.mu.Lock()
	c.running = false
	c.mu.Unlock()
}

// restartsAPI reports whether felis-api restarts after the task to read what it changed.
func restartsAPI(req nodecontrol.Request) bool {
	switch req.Action {
	case nodecontrol.ActionConnectionConfigure, nodecontrol.ActionStorageConfigure, nodecontrol.ActionDomainSet:
		return true
	case nodecontrol.ActionRotateToken:
		return req.Params["kind"] != kindForwarding
	}
	return false
}

func (c *inClusterNodeControl) finish(ctx context.Context, id string, err error, logText string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	c.keepMu.Lock()
	defer c.keepMu.Unlock()
	now := time.Now().UTC()
	c.mu.Lock()
	t, ok := c.tasks[id]
	if !ok {
		c.mu.Unlock()
		return
	}
	finishTask(&t, err, logText, now)
	c.tasks[id] = t
	c.loadKeptTasksLocked(ctx)
	pruneCompletedTasks(c.tasks, maxRetainedInClusterTasks)
	kept := c.keptTasksLocked(maxKeptInClusterTasks)
	c.mu.Unlock()
	if err := c.keepTasks(ctx, kept); err != nil {
		fmt.Fprintf(os.Stderr, "felis api: keep node task %s across restarts: %v\n", id, err)
	}
}

// keptTasksLocked are the newest finished tasks and a running restore or rebuild, whose Job records its outcome.
func (c *inClusterNodeControl) keptTasksLocked(limit int) []nodecontrol.Task {
	var out []nodecontrol.Task
	for _, t := range c.tasks {
		if _, isKept := keptJobs[t.Request.Action]; t.State != nodecontrol.TaskStateRunning || isKept {
			t.Log = tail(t.Log, keptTaskLogLimit)
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out[:min(len(out), limit)]
}

// keepNow stores the kept tasks at once, for a task whose outcome is recorded outside this pod.
func (c *inClusterNodeControl) keepNow(ctx context.Context) error {
	c.keepMu.Lock()
	defer c.keepMu.Unlock()
	c.mu.Lock()
	c.loadKeptTasksLocked(ctx)
	kept := c.keptTasksLocked(maxKeptInClusterTasks)
	c.mu.Unlock()
	return c.keepTasks(ctx, kept)
}

// keepTasks stores finished tasks in a ConfigMap so they outlive the API restart that some tasks end with.
func (c *inClusterNodeControl) keepTasks(ctx context.Context, tasks []nodecontrol.Task) error {
	raw, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	data := map[string]string{keptTasksKey: string(raw)}
	var cm corev1.ConfigMap
	switch err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: keptTasksConfigMap}, &cm); {
	case apierrors.IsNotFound(err):
		return c.cl.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: c.controlNS, Name: keptTasksConfigMap},
			Data:       data,
		})
	case err != nil:
		return err
	}
	cm.Data = data
	return c.cl.Update(ctx, &cm)
}

func (c *inClusterNodeControl) loadKeptTasksLocked(ctx context.Context) {
	if c.keptLoaded {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var cm corev1.ConfigMap
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: keptTasksConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		c.keptLoaded = true
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "felis api: read kept node tasks: %v\n", err)
		return
	}
	c.keptLoaded = true
	var kept []nodecontrol.Task
	if err := json.Unmarshal([]byte(cm.Data[keptTasksKey]), &kept); err != nil {
		fmt.Fprintf(os.Stderr, "felis api: read kept node tasks: %v\n", err)
		return
	}
	for _, t := range kept {
		if _, ok := c.tasks[t.ID]; ok {
			continue
		}
		c.tasks[t.ID] = t
		if _, isKept := keptJobs[t.Request.Action]; t.State == nodecontrol.TaskStateRunning && isKept {
			c.running = true
			go c.resumeKept(t)
		}
	}
}

// Actions lists every action execute runs; the API refuses the rest before a task starts.
func (c *inClusterNodeControl) Actions() []nodecontrol.Action {
	actions := []nodecontrol.Action{
		nodecontrol.ActionConnectionConfigure, nodecontrol.ActionStorageConfigure, nodecontrol.ActionDomainSet, nodecontrol.ActionDomainCheck,
		nodecontrol.ActionApprove, nodecontrol.ActionFence, nodecontrol.ActionUnfence, nodecontrol.ActionDoctor, nodecontrol.ActionSupportBundle,
		nodecontrol.ActionServerForwarding, nodecontrol.ActionHostSettings, nodecontrol.ActionRotateToken,
	}
	if c.cfg != nil && c.cfg.Velocity.LoginImage != "" {
		actions = append(actions, nodecontrol.ActionConverge)
	}
	if c.dbCronJob != "" {
		actions = append(actions, dbActions...)
	}
	if c.offsiteCronJob != "" {
		actions = append(actions, offsiteActions...)
	}
	if c.worldBackup != nil {
		actions = append(actions, nodecontrol.ActionBackupNow)
	}
	return actions
}

func (c *inClusterNodeControl) execute(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	if slices.Contains(dbActions, req.Action) {
		return c.dbTask(ctx, req, stage, out)
	}
	if slices.Contains(offsiteActions, req.Action) {
		return c.offsiteTask(ctx, req, stage, out)
	}
	switch req.Action {
	case nodecontrol.ActionConnectionConfigure:
		return c.configureConnection(ctx, req, stage, out)
	case nodecontrol.ActionStorageConfigure:
		return c.configureStorage(ctx, req, stage, out)
	case nodecontrol.ActionDomainSet:
		return c.setDomain(ctx, req, stage, out)
	case nodecontrol.ActionDomainCheck:
		return c.checkDomain(ctx, out)
	case nodecontrol.ActionApprove:
		return c.approveWorkerNode(ctx, req.Name, stage, out)
	case nodecontrol.ActionFence:
		return c.fenceNode(ctx, req.Name, stage, out)
	case nodecontrol.ActionUnfence:
		return c.unfenceController(ctx, req.Name, stage, out)
	case nodecontrol.ActionConverge:
		return c.convergePlayerEntry(ctx, req, stage, out)
	case nodecontrol.ActionDoctor:
		return c.doctor(ctx, out)
	case nodecontrol.ActionSupportBundle:
		return c.supportBundle(ctx, req.Params["serverLogs"] == "true", out)
	case nodecontrol.ActionBackupNow:
		return c.backUpWorlds(ctx, req, stage, out)
	case nodecontrol.ActionServerForwarding:
		return c.setForwarding(ctx, req.Params["server"], req.Params["legacy"] == "true", out)
	case nodecontrol.ActionHostSettings:
		return c.applyHostSettings(ctx, req.Params, stage, out)
	case nodecontrol.ActionRotateToken:
		return c.rotateCredential(ctx, req.Params["kind"], stage, out)
	default:
		return fmt.Errorf("action %q is managed via Helm/Kubernetes in containerized mode", req.Action)
	}
}

func (c *inClusterNodeControl) loadClusterConfig(ctx context.Context) (*config.Config, *corev1.Secret, error) {
	var sec corev1.Secret
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.ConfigSecretName}, &sec); err != nil {
		return nil, nil, fmt.Errorf("read Secret %s/%s: %w", c.controlNS, platform.ConfigSecretName, err)
	}
	raw := sec.Data["felis.toml"]
	var cfg config.Config
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		return nil, nil, fmt.Errorf("decode felis.toml from Secret: %w", err)
	}
	return &cfg, &sec, nil
}

func (c *inClusterNodeControl) saveClusterConfig(ctx context.Context, sec *corev1.Secret, cfg *config.Config) error {
	raw, err := c.writeConfigSecret(ctx, sec, cfg)
	if err != nil {
		return err
	}
	return c.copyConfigSecret(ctx, cfg, raw)
}

// writeConfigSecret stores cfg in the control namespace and returns the felis.toml it wrote.
func (c *inClusterNodeControl) writeConfigSecret(ctx context.Context, sec *corev1.Secret, cfg *config.Config) ([]byte, error) {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode felis.toml: %w", err)
	}
	if err := config.CheckTOML(buf.Bytes()); err != nil {
		return nil, fmt.Errorf("the change is refused, since no Felis process could read the resulting configuration: %w", err)
	}
	if sec.Data == nil {
		sec.Data = make(map[string][]byte)
	}
	sec.Data["felis.toml"] = buf.Bytes()
	if err := c.cl.Update(ctx, sec); err != nil {
		return nil, fmt.Errorf("update Secret %s/%s: %w", c.controlNS, platform.ConfigSecretName, err)
	}
	return buf.Bytes(), nil
}

func (c *inClusterNodeControl) copyConfigSecret(ctx context.Context, cfg *config.Config, raw []byte) error {
	mcNS := strings.TrimSpace(cfg.K8s.Namespace)
	if mcNS == "" || mcNS == c.controlNS {
		return nil
	}
	if err := c.syncConfigSecretToNamespace(ctx, mcNS, raw); err != nil {
		return fmt.Errorf("copy felis.toml to %s: %w", mcNS, err)
	}
	return nil
}

// jobsDBSecret names the login, in the control namespace, that the workload namespace's copy of felis.toml connects with.
const jobsDBSecret = "felis-db-jobs"

var dbURLLogin = regexp.MustCompile(`postgres://[^:/@"]*:[^@"]*@`)

// withJobsLogin rewrites the database login in felis.toml to the jobs role when the control namespace provisions one.
func withJobsLogin(ctx context.Context, cl client.Client, controlNS string, tomlBytes []byte) ([]byte, error) {
	var login corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: controlNS, Name: jobsDBSecret}, &login); err != nil {
		if apierrors.IsNotFound(err) {
			return tomlBytes, nil
		}
		return nil, err
	}
	if len(login.Data["username"]) == 0 || len(login.Data["password"]) == 0 {
		return nil, fmt.Errorf("secret %s/%s lacks a username or password", controlNS, jobsDBSecret)
	}
	user := neturl.UserPassword(string(login.Data["username"]), string(login.Data["password"]))
	return dbURLLogin.ReplaceAllLiteral(tomlBytes, []byte("postgres://"+user.String()+"@")), nil
}

func (c *inClusterNodeControl) syncConfigSecretToNamespace(ctx context.Context, ns string, tomlBytes []byte) error {
	tomlBytes, err := withJobsLogin(ctx, c.cl, c.controlNS, tomlBytes)
	if err != nil {
		return err
	}
	var mcSec corev1.Secret
	key := client.ObjectKey{Namespace: ns, Name: platform.ConfigSecretName}
	err = c.cl.Get(ctx, key, &mcSec)
	if apierrors.IsNotFound(err) {
		return c.cl.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{platform.ConfigSecretKey: tomlBytes},
		})
	}
	if err != nil {
		return err
	}
	before := mcSec.DeepCopy()
	if mcSec.Data == nil {
		mcSec.Data = make(map[string][]byte)
	}
	mcSec.Data[platform.ConfigSecretKey] = tomlBytes
	return c.cl.Patch(ctx, &mcSec, client.MergeFrom(before))
}

func (c *inClusterNodeControl) restartWorkload(ctx context.Context, name string) error {
	return restartWorkload(ctx, c.cl, c.controlNS, name)
}

// convergePlayerEntry is the cluster form of felis converge: it repairs the player entry and fills defaults older servers lack.
func (c *inClusterNodeControl) convergePlayerEntry(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	if c.cfg == nil {
		return errors.New("felis-api runs without a configuration")
	}
	stage("converge")
	ns := c.worldNamespace()
	return errors.Join(
		syncPlayerEntry(ctx, c.cl, c.cfg, c.controlNS, out),
		writeOutcomes(out, append(convergeUserServerIdle(ctx, c.cl, ns), convergeUserServerRcon(ctx, c.cl, ns, req.Params["userRcon"] == "true")...)),
	)
}

func (c *inClusterNodeControl) upsertObject(ctx context.Context, obj client.Object) error {
	existing := obj.DeepCopyObject().(client.Object)
	err := c.cl.Get(ctx, client.ObjectKeyFromObject(obj), existing)
	if apierrors.IsNotFound(err) {
		c.markHelmOwned(ctx, obj)
		return c.cl.Create(ctx, obj)
	}
	if err != nil {
		return err
	}
	obj.SetLabels(mergedStrings(existing.GetLabels(), obj.GetLabels()))
	obj.SetAnnotations(mergedStrings(existing.GetAnnotations(), obj.GetAnnotations()))
	obj.SetResourceVersion(existing.GetResourceVersion())
	return c.cl.Update(ctx, obj)
}

// markHelmOwned stamps the felis-api Service's Helm release on an object the panel recreates, so a later upgrade adopts it.
func (c *inClusterNodeControl) markHelmOwned(ctx context.Context, obj client.Object) {
	if obj.GetNamespace() != c.controlNS {
		return
	}
	var svc corev1.Service
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.SAAPI}, &svc); err != nil {
		return
	}
	release := svc.Annotations[helmReleaseNameAnnotation]
	if release == "" {
		return
	}
	obj.SetLabels(mergedStrings(obj.GetLabels(), map[string]string{helmManagedByLabel: "Helm"}))
	obj.SetAnnotations(mergedStrings(obj.GetAnnotations(), map[string]string{
		helmReleaseNameAnnotation:      release,
		helmReleaseNamespaceAnnotation: svc.Annotations[helmReleaseNamespaceAnnotation],
	}))
}

func mergedStrings(base, over map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(over))
	maps.Copy(out, base)
	maps.Copy(out, over)
	return out
}

func (c *inClusterNodeControl) configureConnection(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	before := configuredNames(cfg)
	// A present empty hostname returns the console to its default name.
	if host, ok := req.Params["panelHost"]; ok {
		cfg.Auth.PanelHostname = strings.TrimSpace(host)
	}
	if host, ok := req.Params["adminHost"]; ok {
		cfg.Auth.AdminHostname = strings.TrimSpace(host)
	}
	if err := movePasskeyDomain(cfg, before); err != nil {
		return err
	}
	params := platform.Params{
		ControlNamespace:   c.controlNS,
		MinecraftNamespace: cfg.K8s.Namespace,
		BuildNamespace:     cfg.Registry.BuildNamespace,
		ControllerHA:       os.Getenv("FELIS_CONTROLLER_HA") == "true",
	}
	switch mode := req.Params["mode"]; mode {
	case "cloudflare":
		err = c.connectTunnel(ctx, params, req, &cfg.Auth, stage, out)
	case "reverse-proxy", "local":
		err = c.connectDirect(ctx, params, req.Params, &cfg.Auth, stage, out)
	default:
		err = fmt.Errorf("unknown connection mode %q", mode)
	}
	if err != nil {
		return err
	}
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return err
	}
	if err := c.refreshAPICert(ctx, cfg, out); err != nil {
		return fmt.Errorf("the access method is saved, and the felis-api certificate still needs the new names (apply it again): %w", err)
	}
	return nil
}

// connectTunnel deploys cloudflared and makes it felis-api's only way in.
func (c *inClusterNodeControl) connectTunnel(ctx context.Context, params platform.Params, req nodecontrol.Request, auth *config.AuthConfig, stage func(string), out io.Writer) error {
	tok := strings.TrimSpace(req.Secrets["tunnelToken"])
	stage("deploy_tunnel")
	cfSec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredSecretName, Namespace: c.controlNS},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{platform.CloudflaredTokenKey: []byte(tok)},
	}
	if err := c.upsertObject(ctx, cfSec); err != nil {
		return fmt.Errorf("apply cloudflared secret: %w", err)
	}
	objs := platform.CloudflaredObjects(params)
	stampTunnelToken(objs, tok)
	for _, obj := range objs {
		if err := c.applyObject(ctx, obj); err != nil {
			return fmt.Errorf("apply cloudflared workload: %w", err)
		}
	}
	stage("await_tunnel")
	if err := c.awaitTunnel(ctx, out); err != nil {
		return err
	}
	if err := c.deleteIfExists(ctx, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.APIInternalIngressPolicyName, Namespace: c.controlNS},
	}); err != nil {
		return fmt.Errorf("remove internal API ingress policy: %w", err)
	}
	setAccessApp(auth, req.Params)
	auth.ClientIPHeader = "CF-Connecting-IP"
	// Tunnel mode trusts only loopback as a proxy.
	auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	if err := c.setAPIServiceType(ctx, corev1.ServiceTypeClusterIP); err != nil {
		return err
	}
	fmt.Fprintln(out, "Cloudflare Tunnel deployed in cluster; felis-api switched to ClusterIP")
	return nil
}

var directModeLabel = map[string]string{"reverse-proxy": "Reverse-proxy", "local": "Local NodePort"}

// connectDirect serves felis-api on its NodePort and then removes the tunnel, which keeps working when the port is refused.
func (c *inClusterNodeControl) connectDirect(ctx context.Context, params platform.Params, reqParams map[string]string, auth *config.AuthConfig, stage func(string), out io.Writer) error {
	stage("update_config")
	auth.AccessJWTAud, auth.AccessTeamDomain = "", ""
	mode := reqParams["mode"]
	if mode == "reverse-proxy" {
		if err := c.trustReverseProxy(ctx, auth, reqParams); err != nil {
			return err
		}
	} else {
		auth.ClientIPHeader = ""
		if isManagedDefaultTrustedProxies(auth.TrustedProxies) {
			auth.TrustedProxies = nil
		}
	}
	if err := c.setAPIServiceType(ctx, corev1.ServiceTypeNodePort); err != nil {
		return err
	}
	if err := c.applyObject(ctx, platform.APIInternalIngressPolicy(params)); err != nil {
		return fmt.Errorf("apply API ingress policy: %w", err)
	}
	if err := c.removeCloudflared(ctx); err != nil {
		return fmt.Errorf("remove cloudflared deployment: %w", err)
	}
	fmt.Fprintf(out, "%s mode applied in cluster\n", directModeLabel[mode])
	return nil
}

// trustReverseProxy forwards client addresses through the cluster's nodes and the proxies the request names.
func (c *inClusterNodeControl) trustReverseProxy(ctx context.Context, auth *config.AuthConfig, reqParams map[string]string) error {
	if auth.ClientIPHeader == "" || auth.ClientIPHeader == "CF-Connecting-IP" {
		auth.ClientIPHeader = "X-Forwarded-For"
	}
	raw, named := reqParams["trustedProxies"]
	if !named && !isManagedDefaultTrustedProxies(auth.TrustedProxies) {
		return nil
	}
	extra, err := nodecontrol.ParseTrustedProxies(raw)
	if err != nil {
		return err
	}
	var nodes corev1.NodeList
	if err := c.cl.List(ctx, &nodes); err != nil {
		return fmt.Errorf("list cluster nodes for reverse proxy allowlist: %w", err)
	}
	auth.TrustedProxies = withExtraProxies(defaultReverseProxyCIDRs(nodes.Items, os.Getenv("FELIS_HOST_IP")), extra)
	return nil
}

// applyObject removes a NetworkPolicy when network policies are off, and upserts anything else.
func (c *inClusterNodeControl) applyObject(ctx context.Context, obj client.Object) error {
	if _, ok := obj.(*networkingv1.NetworkPolicy); ok && c.noNetworkPolicies {
		return c.deleteIfExists(ctx, obj)
	}
	return c.upsertObject(ctx, obj)
}

func (c *inClusterNodeControl) deleteIfExists(ctx context.Context, obj client.Object) error {
	if err := c.cl.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

func (c *inClusterNodeControl) removeCloudflared(ctx context.Context) error {
	targets := []client.Object{
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredName, Namespace: c.controlNS}},
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredName + "-egress", Namespace: c.controlNS}},
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: platform.APICloudflaredIngressPolicyName, Namespace: c.controlNS}},
	}
	for _, obj := range targets {
		if err := c.deleteIfExists(ctx, obj); err != nil {
			return err
		}
	}
	return nil
}

func defaultReverseProxyCIDRs(nodes []corev1.Node, hostIP string) []string {
	seen := map[string]struct{}{
		"127.0.0.1/32": {},
		"::1/128":      {},
	}
	hasPodCIDR := false
	for _, n := range nodes {
		cidrs := n.Spec.PodCIDRs
		if len(cidrs) == 0 && n.Spec.PodCIDR != "" {
			cidrs = []string{n.Spec.PodCIDR}
		}
		for _, raw := range cidrs {
			pfx, err := netip.ParsePrefix(strings.TrimSpace(raw))
			if err != nil || !pfx.Addr().Is4() || pfx.Bits() > 30 {
				continue
			}
			gw := pfx.Masked().Addr().Next()
			seen[gw.String()+"/32"] = struct{}{}
			hasPodCIDR = true
		}
	}
	if !hasPodCIDR {
		seen["10.42.0.1/32"] = struct{}{}
	}
	if p, ok := hostPrefix(hostIP); ok {
		seen[p] = struct{}{}
	}
	ips := nodeInternalIPs(nodes, placement.IsControlPlaneNode)
	if len(ips) == 0 {
		ips = nodeInternalIPs(nodes, func(*corev1.Node) bool { return true })
	}
	for _, p := range ips {
		seen[p] = struct{}{}
	}
	return slices.Sorted(maps.Keys(seen))
}

func hostPrefix(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()).String(), true
}

func nodeInternalIPs(nodes []corev1.Node, include func(*corev1.Node) bool) []string {
	var out []string
	for i := range nodes {
		if !include(&nodes[i]) {
			continue
		}
		for _, a := range nodes[i].Status.Addresses {
			if p, ok := hostPrefix(a.Address); ok && a.Type == corev1.NodeInternalIP {
				out = append(out, p)
			}
		}
	}
	return out
}

// setAccessApp applies the panel's Access application when the request names one, else keeps an explicit audience or falls back to the tunnel marker.
func setAccessApp(auth *config.AuthConfig, params map[string]string) {
	if aud, named := params["accessAud"]; named {
		auth.AccessJWTAud, auth.AccessTeamDomain = aud, params["accessTeamDomain"]
	}
	if !auth.HasExplicitAccessAUD() {
		auth.AccessJWTAud, auth.AccessTeamDomain = config.TunnelAccessMarker, ""
	}
}

func withExtraProxies(defaults []string, extra []netip.Prefix) []string {
	out := slices.Clone(defaults)
	for _, p := range extra {
		if s := p.String(); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// extraTrustedProxies lists the configured proxy ranges beyond the ones Felis always trusts.
func extraTrustedProxies(auth config.AuthConfig, defaults []string) []string {
	out := []string{}
	for _, p := range auth.MustTrustedProxies() {
		if s := p.String(); !slices.Contains(defaults, s) {
			out = append(out, s)
		}
	}
	return out
}

func isManagedDefaultTrustedProxies(list []string) bool {
	if len(list) == 0 {
		return true
	}
	for _, raw := range list {
		switch strings.TrimSpace(raw) {
		case "127.0.0.1/32", "127.0.0.1", "::1/128", "::1", "10.42.0.0/16", "10.42.0.1/32":
		default:
			return false
		}
	}
	return true
}

func (c *inClusterNodeControl) setAPIServiceType(ctx context.Context, svcType corev1.ServiceType) error {
	var svc corev1.Service
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.SAAPI}, &svc); err != nil {
		return fmt.Errorf("get service %s/%s: %w", c.controlNS, platform.SAAPI, err)
	}
	if len(svc.Spec.Ports) == 0 {
		svc.Spec.Ports = []corev1.ServicePort{{Name: "https", Port: 443, TargetPort: intstr.FromString("https")}}
	}
	svc.Spec.Type = svcType
	switch svcType {
	case corev1.ServiceTypeClusterIP:
		svc.Spec.ExternalTrafficPolicy = ""
		for i := range svc.Spec.Ports {
			svc.Spec.Ports[i].NodePort = 0
		}
		return c.cl.Update(ctx, &svc)
	case corev1.ServiceTypeNodePort:
		port := int32(setupPanelNodePort())
		svc.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyTypeLocal
		svc.Spec.Ports[0].NodePort = port
		err := c.cl.Update(ctx, &svc)
		if apierrors.IsInvalid(err) {
			return c.panelPortRefused(ctx, port, err)
		}
		return err
	default:
		return fmt.Errorf("unsupported service type %q for %s", svcType, platform.SAAPI)
	}
}

// panelPortRefused names the Service that holds the panel's NodePort, or returns why Kubernetes refused it.
func (c *inClusterNodeControl) panelPortRefused(ctx context.Context, port int32, refused error) error {
	for _, ns := range []string{c.controlNS, c.worldNamespace()} {
		var services corev1.ServiceList
		if err := c.cl.List(ctx, &services, client.InNamespace(ns)); err != nil {
			return errors.Join(fmt.Errorf("open the panel on port %d: %w", port, refused), fmt.Errorf("list services in %s: %w", ns, err))
		}
		for _, svc := range services.Items {
			if slices.ContainsFunc(svc.Spec.Ports, func(p corev1.ServicePort) bool { return p.NodePort == port }) {
				return fmt.Errorf("port %d is held by Service %s/%s; remove that extra port, then apply the access method again (it is unchanged)", port, ns, svc.Name)
			}
		}
	}
	return fmt.Errorf("open the panel on port %d: %w", port, refused)
}

func (c *inClusterNodeControl) configureStorage(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	switch mode := req.Params["mode"]; mode {
	case "s3":
		base := "s3://" + req.Params["bucket"]
		ak, sk := req.Secrets["accessKey"], req.Secrets["secretKey"]
		s3 := config.RegistryS3Config{
			Endpoint:     req.Params["endpoint"],
			Region:       req.Params["region"],
			AccessKeyRef: platform.UploadsS3AccessKeyEnv,
			SecretKeyRef: platform.UploadsS3SecretKeyEnv,
		}
		fmt.Fprintf(out, "Checking %s at %s\n", base, s3.Endpoint)
		if err := c.checkS3(ctx, submit.S3StoreConfig{Base: base, Endpoint: s3.Endpoint, Region: s3.Region, AccessKey: ak, SecretKey: sk}); err != nil {
			return err
		}
		stage("update_storage")
		if err := c.upsertObject(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: platform.UploadsS3SecretName, Namespace: c.controlNS},
			Type:       corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				platform.UploadsS3SecretAccessKey: []byte(ak),
				platform.UploadsS3SecretSecretKey: []byte(sk),
			},
		}); err != nil {
			return fmt.Errorf("apply uploads S3 secret: %w", err)
		}
		cfg.Registry.UserUploadsContext = base
		cfg.Registry.S3 = s3
		fmt.Fprintf(out, "Uploads storage switched to %s\n", base)
	case "local":
		stage("update_storage")
		cfg.Registry.UserUploadsContext = platform.UploadsLocalPath
		cfg.Registry.S3 = config.RegistryS3Config{}
		fmt.Fprintln(out, "Uploads storage switched to local volume")
	default:
		return fmt.Errorf("unknown storage mode %q", mode)
	}
	return c.saveClusterConfig(ctx, sec, cfg)
}

func (c *inClusterNodeControl) setDomain(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	domain, err := normalizeRootDomain(req.Params["domain"])
	if err != nil {
		return err
	}
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	stage("update_domain")
	before := configuredNames(cfg)
	cfg.Auth.PanelHostname, cfg.Auth.AdminHostname = naming.MovedConsoleHosts(
		cfg.Server.RootDomain, cfg.Auth.PanelHostname, cfg.Auth.AdminHostname, domain)
	cfg.Server.RootDomain = domain
	if err := movePasskeyDomain(cfg, before); err != nil {
		fmt.Fprintf(out, "Passkeys cannot be used on the admin console until its hostname changes: %v\n", err)
	}
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "Root domain updated to %s in felis-config\n", domain)
	if err := c.refreshAPICert(ctx, cfg, out); err != nil {
		return fmt.Errorf("the domain is saved, and the felis-api certificate still needs the new names (run the change again): %w", err)
	}
	return nil
}

// checkDomain verifies what a cluster install owns for its names: the config Secrets, the running API, the login gate and DNS.
func (c *inClusterNodeControl) checkDomain(ctx context.Context, out io.Writer) error {
	cfg, _, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	want := configuredNames(cfg)
	if want == (domainNames{}) {
		fmt.Fprintln(out, noDomainToCheck)
		return nil
	}
	fmt.Fprintf(out, "Checking against %s\n", namesDetail(want))
	var checks []domainCheck
	add := func(status checkStatus, surface, format string, a ...any) {
		checks = append(checks, domainCheck{status, surface, fmt.Sprintf(format, a...)})
	}
	h := domainHost{cl: c.cl, controlNS: c.controlNS, lookupHost: c.lookupHost}
	h.checkConfigSecrets(ctx, cfg.K8s.Namespace, want, add)
	if c.cfg != nil {
		live := configuredNames(c.cfg)
		if live == want {
			add(checkOK, "felis-api", "runs on the names")
		} else {
			add(checkFail, "felis-api", "runs on %s: it restarts after a domain change, so check again once it is back", namesDetail(live))
		}
	}
	h.checkLoginGate(ctx, cfg.K8s.Namespace, want, add)
	checkVelocityLink(ctx, c.cl, c.controlNS, want, add)
	h.checkDNS(ctx, want, add)
	if failed := writeDomainChecks(out, checks); failed > 0 {
		return fmt.Errorf("%d check(s) failed; each FAIL line in the log says what is behind", failed)
	}
	fmt.Fprintln(out, "Every check passed.")
	return nil
}

func findOnlineController(nodes []corev1.Node) *corev1.Node {
	for i := range nodes {
		if placement.IsControlPlaneNode(&nodes[i]) && placement.Online(&nodes[i]) {
			return &nodes[i]
		}
	}
	return nil
}

func validateWorkerApprovalCandidate(candidate *corev1.Node, clusterNodes []corev1.Node) error {
	if candidate == nil {
		return errors.New("candidate node is required")
	}
	if !placement.Online(candidate) {
		return fmt.Errorf("candidate node %q must be Ready", candidate.Name)
	}
	if placement.IsControlPlaneNode(candidate) {
		return fmt.Errorf("cannot approve control-plane node %q as worker", candidate.Name)
	}
	ctrl := findOnlineController(clusterNodes)
	if ctrl == nil {
		return nil
	}
	cArch, kArch := candidate.Status.NodeInfo.Architecture, ctrl.Status.NodeInfo.Architecture
	if cArch != "" && kArch != "" && cArch != kArch {
		return fmt.Errorf("candidate node %q architecture %q does not match controller %q", candidate.Name, cArch, kArch)
	}
	cVer, kVer := candidate.Status.NodeInfo.KubeletVersion, ctrl.Status.NodeInfo.KubeletVersion
	if cVer != "" && kVer != "" && cVer != kVer {
		return fmt.Errorf("candidate node %q kubelet version %q does not match controller %q", candidate.Name, cVer, kVer)
	}
	return nil
}

func (c *inClusterNodeControl) approveWorkerNode(ctx context.Context, nodeName string, stage func(string), out io.Writer) error {
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return errors.New("node name is required")
	}
	stage("approve_node")
	var node corev1.Node
	if err := c.cl.Get(ctx, client.ObjectKey{Name: nodeName}, &node); err != nil {
		return fmt.Errorf("get node %q: %w", nodeName, err)
	}
	var nodes corev1.NodeList
	if err := c.cl.List(ctx, &nodes); err != nil {
		return fmt.Errorf("list cluster nodes: %w", err)
	}
	if err := validateWorkerApprovalCandidate(&node, nodes.Items); err != nil {
		return err
	}
	before := node.DeepCopy()
	if node.Labels == nil {
		node.Labels = map[string]string{}
	}
	node.Labels[placement.LabelRole] = placement.RoleWorker
	node.Labels[placement.LabelIdentity] = nodeName
	node.Labels[placement.LabelApproved] = "true"
	node.Spec.Taints = slices.DeleteFunc(node.Spec.Taints, func(t corev1.Taint) bool { return t.Key == unapprovedNodeTaintKey })
	if distributed.Fenced(before) {
		distributed.LiftFence(&node)
		node.Spec.Unschedulable = false
	}
	if err := c.cl.Patch(ctx, &node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("approve node %q: %w", nodeName, err)
	}
	fmt.Fprintf(out, "Worker node %s approved for scheduling\n", nodeName)
	return nil
}

// fenceNode takes a lost node out of service and releases its server Pods, so failover can restore them elsewhere.
func (c *inClusterNodeControl) fenceNode(ctx context.Context, nodeName string, stage func(string), out io.Writer) error {
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return errors.New("node name is required")
	}
	stage("fence_node")
	var nodes corev1.NodeList
	if err := c.cl.List(ctx, &nodes); err != nil {
		return fmt.Errorf("list cluster nodes: %w", err)
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var node corev1.Node
		if err := c.cl.Get(ctx, client.ObjectKey{Name: nodeName}, &node); err != nil {
			return err
		}
		if placement.IsControlPlaneNode(&node) {
			if err := controllerFenceAllowed(nodeName, nodes.Items); err != nil {
				return err
			}
		} else if node.Labels[placement.LabelRole] != placement.RoleWorker {
			return errors.New("only a worker or, with controller high availability, a controller can be fenced")
		}
		if placement.Online(&node) {
			return errors.New("the node is online: stop or move its servers instead of fencing it")
		}
		before := node.DeepCopy()
		distributed.Fence(&node, metav1.Now())
		return c.cl.Patch(ctx, &node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	removed := apierrors.IsNotFound(err)
	switch {
	case removed:
		fmt.Fprintf(out, "The cluster has no node named %s.\n", nodeName)
	case err != nil:
		return fmt.Errorf("fence node %q: %w", nodeName, err)
	default:
		fmt.Fprintf(out, "Node %s is cordoned, no longer approved, and out of service.\n", nodeName)
	}
	stage("release_pods")
	released, err := c.releasePods(ctx, nodeName, out)
	if err == nil && removed && released == 0 {
		return fmt.Errorf("no node named %q, and no server pod is left on one", nodeName)
	}
	return err
}

func (c *inClusterNodeControl) releasePods(ctx context.Context, nodeName string, out io.Writer) (released int, err error) {
	var pods corev1.PodList
	if err := c.cl.List(ctx, &pods, client.InNamespace(c.worldNamespace())); err != nil {
		return 0, fmt.Errorf("list server pods: %w", err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName != nodeName {
			continue
		}
		if err := c.cl.Delete(ctx, p, client.GracePeriodSeconds(0)); client.IgnoreNotFound(err) != nil {
			return released, fmt.Errorf("release pod %s: %w", p.Name, err)
		}
		released++
		fmt.Fprintf(out, "Released pod %s.\n", p.Name)
	}
	return released, nil
}

// controllerFenceAllowed keeps the controller felis-api runs on and the last online controller in service.
func controllerFenceAllowed(name string, nodes []corev1.Node) error {
	if name == os.Getenv("FELIS_NODE_NAME") {
		return errors.New("a controller cannot fence itself")
	}
	for i := range nodes {
		n := &nodes[i]
		if n.Name != name && placement.IsControlPlaneNode(n) && placement.Online(n) {
			return nil
		}
	}
	return errors.New("the last controller cannot be fenced")
}

// unfenceController returns a fenced controller that is back online to service; a fenced worker returns through approval.
func (c *inClusterNodeControl) unfenceController(ctx context.Context, nodeName string, stage func(string), out io.Writer) error {
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return errors.New("node name is required")
	}
	stage("unfence")
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var node corev1.Node
		if err := c.cl.Get(ctx, client.ObjectKey{Name: nodeName}, &node); err != nil {
			return err
		}
		if !placement.IsControlPlaneNode(&node) {
			return errors.New("a fenced worker returns through approval, which checks it again")
		}
		if !distributed.Fenced(&node) {
			return errors.New("the node is not fenced")
		}
		if !placement.Online(&node) {
			return errors.New("the fenced controller is still offline")
		}
		before := node.DeepCopy()
		distributed.LiftFence(&node)
		node.Spec.Unschedulable = false
		return c.cl.Patch(ctx, &node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	if err != nil {
		return fmt.Errorf("unfence node %q: %w", nodeName, err)
	}
	fmt.Fprintf(out, "Node %s is back in service.\n", nodeName)
	return nil
}

func (c *inClusterNodeControl) worldNamespace() string {
	if c.cfg != nil && strings.TrimSpace(c.cfg.K8s.Namespace) != "" {
		return c.cfg.K8s.Namespace
	}
	return platform.DefaultMinecraftNamespace
}

func (c *inClusterNodeControl) Host(ctx context.Context) (json.RawMessage, error) {
	cfg := c.cfg
	if live, _, err := c.loadClusterConfig(ctx); err == nil {
		cfg = live
	}
	if cfg == nil {
		cfg = &config.Config{}
	}
	var nodes corev1.NodeList
	if err := c.cl.List(ctx, &nodes); err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	units, err := c.units(ctx)
	if err != nil {
		return nil, err
	}
	ov := hostOverview{
		Host:            "kubernetes",
		Namespace:       c.controlNS,
		At:              time.Now().UTC(),
		Version:         version,
		Disks:           []hostDisk{},
		Units:           units,
		Alerts:          []hostAlert{},
		Ignored:         []string{},
		RootDomain:      cfg.Server.RootDomain,
		Connection:      connectionOf(cfg, defaultReverseProxyCIDRs(nodes.Items, os.Getenv("FELIS_HOST_IP"))),
		Storage:         storageOf(cfg),
		Settings:        c.hostSettings(ctx, cfg),
		DatabaseBackups: []hostBundle{},
	}
	if c.dbCronJob != "" && c.db != nil {
		switch st, err := watchdog.RecordedBackup(ctx, c.db); {
		case err != nil:
			ov.DatabaseBackupsError = err.Error()
		case st != nil:
			for _, b := range st.Bundles {
				ov.DatabaseBackups = append(ov.DatabaseBackups, hostBundle(b))
			}
		}
	}
	if w, err := c.watchdog(); err == nil {
		w.describe(ctx, &ov)
	}
	if c.offsiteCronJob != "" {
		ov.Offsite = c.offsiteOverview(ctx, cfg.Offsite)
	}
	raw, err := json.Marshal(ov)
	return json.RawMessage(raw), err
}

// units lists the platform's scheduled tasks; ones the chart left out are skipped.
func (c *inClusterNodeControl) units(ctx context.Context) ([]hostUnit, error) {
	keys := []client.ObjectKey{
		{Namespace: c.controlNS, Name: watchdogCronJobName},
		{Namespace: c.controlNS, Name: platform.BuildToolsCronJobName},
		{Namespace: c.controlNS, Name: c.dbCronJob},
		{Namespace: c.controlNS, Name: c.offsiteCronJob},
		{Namespace: c.worldNamespace(), Name: platform.SAReaper},
	}
	units := []hostUnit{}
	for _, key := range keys {
		if key.Name == "" {
			continue
		}
		var cj batchv1.CronJob
		err := c.cl.Get(ctx, key, &cj)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read CronJob %s: %w", key, err)
		}
		units = append(units, cronJobUnit(&cj))
	}
	return units, nil
}

func cronJobUnit(cj *batchv1.CronJob) hostUnit {
	u := hostUnit{Name: cj.Name, Active: "active"}
	scheduled, succeeded := cj.Status.LastScheduleTime, cj.Status.LastSuccessfulTime
	if scheduled != nil {
		u.Last = &scheduled.Time
	}
	switch {
	case cj.Spec.Suspend != nil && *cj.Spec.Suspend:
		u.Active = "inactive"
	case len(cj.Status.Active) > 0:
		u.Active = "activating"
	case scheduled != nil && (succeeded == nil || succeeded.Before(scheduled)):
		u.Active = "failed"
	}
	return u
}

func (c *inClusterNodeControl) watchdog() (clusterWatchdog, error) {
	if c.watchdogCM == "" {
		return clusterWatchdog{}, errors.New("the watchdog is off: set cronjobs.watchdog.enabled=true in the Helm values")
	}
	return clusterWatchdog{cl: c.cl, ns: c.controlNS, name: c.watchdogCM}, nil
}

func (c *inClusterNodeControl) Quiet(ctx context.Context, until time.Time) error {
	w, err := c.watchdog()
	if err != nil {
		return err
	}
	return w.setQuiet(ctx, until)
}

func (c *inClusterNodeControl) Ignore(ctx context.Context, key string, ignored bool) error {
	w, err := c.watchdog()
	if err != nil {
		return err
	}
	return w.setIgnored(ctx, key, ignored)
}

// Artifact opens a succeeded task's download, a regular file directly inside artifactDir.
func (c *inClusterNodeControl) Artifact(ctx context.Context, id string) (io.ReadCloser, int64, string, error) {
	t, err := c.Get(ctx, id)
	if err != nil || t.State != nodecontrol.TaskStateSucceeded || t.Artifact == "" || c.artifactDir == "" {
		return nil, 0, "", nodecontrol.ErrNotFound
	}
	path := filepath.Clean(t.Artifact)
	if filepath.Dir(path) != filepath.Clean(c.artifactDir) {
		return nil, 0, "", nodecontrol.ErrNotFound
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, "", nodecontrol.ErrNotFound
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, "", nodecontrol.ErrNotFound
	}
	return f, info.Size(), filepath.Base(path), nil
}

func (c *inClusterNodeControl) doctor(ctx context.Context, out io.Writer) error {
	report := collectDoctor(ctx, doctorEnv{now: time.Now(), host: "kubernetes", panel: panelSettings, cronJob: c.watchdogCronJob})
	printDoctor(out, report)
	return nodecontrol.SetResult(ctx, report.view())
}

func (c *inClusterNodeControl) startBuildToolsMirror(ctx context.Context) error {
	job, err := c.cronJobRun(ctx, platform.BuildToolsCronJobName, "felis-build-tools-"+time.Now().UTC().Format("20060102-150405"), nil, "", 2)
	if err != nil {
		return err
	}
	return c.cl.Create(ctx, job)
}

func (c *inClusterNodeControl) watchdogCronJob(ctx context.Context) (*batchv1.CronJob, error) {
	var cj batchv1.CronJob
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: watchdogCronJobName}, &cj); err != nil {
		return nil, err
	}
	return &cj, nil
}

// keptSupportBundles is how many bundles artifactDir holds; older ones are removed.
const keptSupportBundles = 3

func (c *inClusterNodeControl) supportBundle(ctx context.Context, serverLogs bool, out io.Writer) error {
	if c.artifactDir == "" {
		return errors.New("felis-api has no directory for downloads")
	}
	b := podSupportBundle(c.cl, c.podLogs, c.controlNS, c.watchdogCronJob, serverLogs)
	path, err := b.write(ctx, c.artifactDir)
	if err != nil {
		return err
	}
	pruneSupportBundles(c.artifactDir, keptSupportBundles)
	fmt.Fprintf(out, "Collected %s. MANIFEST.txt inside says what it holds and what was taken out; read it through before you send it anywhere.\n", filepath.Base(path))
	return nodecontrol.SetArtifact(ctx, path)
}

func pruneSupportBundles(dir string, keep int) {
	matches, _ := filepath.Glob(filepath.Join(dir, "felis-support-*.tar.gz"))
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	for _, p := range matches[min(len(matches), keep):] {
		os.Remove(p)
	}
	partial, _ := filepath.Glob(filepath.Join(dir, ".felis-support-*.partial"))
	for _, p := range partial {
		if info, err := os.Lstat(p); err == nil && time.Since(info.ModTime()) > time.Hour {
			os.Remove(p)
		}
	}
}
