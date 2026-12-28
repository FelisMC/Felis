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
	"k8s.io/apimachinery/pkg/api/equality"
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
	taskProgressInterval      = 3 * time.Second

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
	loginDB    func(ctx context.Context, url string) error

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
	// auditRestored writes the audit entry of a finished restore or rebuild unless the restored database has it.
	auditRestored func(ctx context.Context, t nodecontrol.Task) error

	mu      sync.Mutex
	running bool
	// fencing is the place of a fence, which can run beside a long task such as a backup of every world.
	fencing    bool
	keptLoaded bool
	// restartOwed is set while felis-api still runs on settings from before a saved change.
	restartOwed bool
	tasks       map[string]nodecontrol.Task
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
		loginDB:    connectDB,
		tasks:      make(map[string]nodecontrol.Task),
	}
}

func (c *inClusterNodeControl) List(ctx context.Context) ([]nodecontrol.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadKeptTasksLocked(ctx)
	out := make([]nodecontrol.Task, 0, len(c.tasks))
	for _, t := range c.tasks {
		out = append(out, withoutLostArtifact(t))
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
	return withoutLostArtifact(t), nil
}

// withoutLostArtifact drops a download whose file was removed or went with the pod that wrote it.
func withoutLostArtifact(t nodecontrol.Task) nodecontrol.Task {
	if t.Artifact == "" {
		return t
	}
	if _, err := os.Lstat(t.Artifact); err != nil {
		t.Artifact = ""
	}
	return t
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
	if !c.takePlaceLocked(req.Action) {
		c.mu.Unlock()
		return nodecontrol.Task{}, nodecontrol.ErrBusy
	}
	sanitized := req
	sanitized.Secrets = nil
	task := nodecontrol.Task{
		ID:          "k8s-" + randid.Hex(8),
		Request:     sanitized,
		SecretNames: suppliedSecrets(req.Secrets),
		Actor:       actor,
		State:       nodecontrol.TaskStateRunning,
		Stage:       "starting",
		StartedAt:   time.Now().UTC(),
	}
	c.tasks[task.ID] = task
	pruneCompletedTasks(c.tasks, maxRetainedInClusterTasks)
	c.mu.Unlock()

	go c.runTask(task.ID, req)
	return task, nil
}

func suppliedSecrets(secrets map[string]string) []string {
	var names []string
	for name, value := range secrets {
		if value != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c *inClusterNodeControl) takePlaceLocked(action nodecontrol.Action) bool {
	fence := action == nodecontrol.ActionFence
	if c.fencing || (c.running && (!fence || !c.fenceFitsLocked())) {
		return false
	}
	if fence {
		c.fencing = true
	} else {
		c.running = true
	}
	return true
}

// fenceFitsLocked reports whether the task in progress neither holds server starts nor ends by replacing this pod.
func (c *inClusterNodeControl) fenceFitsLocked() bool {
	fits := false
	for _, t := range c.tasks {
		if t.State != nodecontrol.TaskStateRunning {
			continue
		}
		if nodecontrol.Blocking(t.Request.Action) || restartsAPI(t.Request) {
			return false
		}
		fits = true
	}
	return fits
}

func (c *inClusterNodeControl) runTask(id string, req nodecontrol.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), nodecontrol.Timeout(req.Action))
	defer cancel()
	ctx, outcome := nodecontrol.WithOutcome(nodecontrol.WithTask(ctx, nodecontrol.TaskInfo{ID: id}))
	log := &taskLog{}
	stage := func(s string) {
		c.mu.Lock()
		if t, ok := c.tasks[id]; ok {
			t.Stage = s
			c.tasks[id] = t
		}
		c.mu.Unlock()
	}

	if err := c.keepNow(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "felis api: keep node task %s across restarts: %v\n", id, err)
	}
	stopProgress := c.followProgress(ctx, id, req.Action, log)
	err := c.execute(ctx, req, stage, log)
	stopProgress()
	c.mu.Lock()
	if t, ok := c.tasks[id]; ok {
		t.Result, t.Artifact = outcome()
		c.tasks[id] = t
	}
	c.mu.Unlock()
	c.finish(ctx, id, err, log.String())
	if !restartsAPI(req) || (err != nil && !configSaved(err)) {
		c.release(req.Action)
		return
	}
	// The restart replaces this pod, so the result is kept before it.
	if restartErr := c.restartAPI(ctx, req.Action); restartErr != nil {
		c.finish(ctx, id, savedError{errors.Join(err, restartErr)}, log.String())
	}
}

// taskLog is a log that can be read while the task writes it.
type taskLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *taskLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *taskLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// followProgress stores the stage and the log of a running task until stop is called, so that both outlive this pod.
func (c *inClusterNodeControl) followProgress(ctx context.Context, id string, action nodecontrol.Action, log *taskLog) (stop func()) {
	_, recordedByJob := keptJobs[action]
	done := make(chan struct{})
	var follower sync.WaitGroup
	follower.Go(func() {
		tick := time.NewTicker(taskProgressInterval)
		defer tick.Stop()
		stored := ""
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			progress := c.showProgress(id, log.String())
			// A write from here could replace the outcome the Job has recorded.
			if recordedByJob || progress == stored {
				continue
			}
			if err := c.keepNow(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "felis api: keep the progress of node task %s: %v\n", id, err)
				continue
			}
			stored = progress
		}
	})
	return func() {
		close(done)
		follower.Wait()
	}
}

// showProgress puts the log so far into the running task and returns it with the stage.
func (c *inClusterNodeControl) showProgress(id, log string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tasks[id]
	if !ok {
		return ""
	}
	t.Log = tail(log, keptTaskLogLimit)
	c.tasks[id] = t
	return t.Stage + "\n" + t.Log
}

// apiRestartWindow is how long a pod that is being replaced takes no further task.
const apiRestartWindow = 2 * time.Minute

// restartAPI replaces this pod and keeps the task's place taken meanwhile; a restart that fails is tried again by settleChanges.
func (c *inClusterNodeControl) restartAPI(ctx context.Context, action nodecontrol.Action) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := c.restartWorkload(ctx, platform.SAAPI)
	c.mu.Lock()
	c.restartOwed = err != nil
	c.mu.Unlock()
	if err != nil {
		c.release(action)
		return fmt.Errorf("restart felis-api, which runs on the previous settings until then: %w", err)
	}
	time.AfterFunc(apiRestartWindow, func() { c.release(action) })
	return nil
}

// unsettledKeys are the keys of Secret felis-config that exist only while a settings change is under way.
var unsettledKeys = []string{
	previousTunnelTokenKey, formerAccessKey, pendingDBURLKey,
	platform.UploadsS3SecretName + previousKeysSuffix, offsiteSecret + previousKeysSuffix,
}

// settleChanges completes or undoes a settings change that was cut, and restarts felis-api when a saved change still waits for that.
func (c *inClusterNodeControl) settleChanges(ctx context.Context) error {
	_, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	cut := slices.ContainsFunc(unsettledKeys, func(key string) bool {
		_, kept := sec.Data[key]
		return kept
	})
	c.mu.Lock()
	idle := !c.running && !c.fencing
	owed := c.restartOwed
	if !idle || (!cut && !owed) {
		c.mu.Unlock()
		return nil
	}
	c.running = true
	c.mu.Unlock()

	const place = nodecontrol.ActionConnectionConfigure
	accessErr := c.restoreConnection(ctx)
	accessMoved, finishErr := c.finishConnection(ctx, os.Stderr)
	uploadsMoved, uploadsErr := c.restoreKeys(ctx, platform.UploadsS3SecretName)
	_, offsiteErr := c.restoreKeys(ctx, offsiteSecret)
	passwordMoved, dbErr := c.settleDBPassword(ctx, os.Stderr)
	err = errors.Join(accessErr, finishErr, uploadsErr, offsiteErr, dbErr)
	if owed || accessMoved || uploadsMoved || passwordMoved {
		return errors.Join(err, c.restartAPI(ctx, place))
	}
	c.release(place)
	return err
}

func (c *inClusterNodeControl) release(action nodecontrol.Action) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if action == nodecontrol.ActionFence {
		c.fencing = false
		return
	}
	c.running = false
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
	c.mu.Unlock()
	keepErr := c.keepLoaded(ctx)
	for keepErr != nil && waitCtx(ctx, time.Second) == nil {
		keepErr = c.keepLoaded(ctx)
	}
	if keepErr != nil {
		fmt.Fprintf(os.Stderr, "felis api: keep node task %s across restarts: %v\n", id, keepErr)
	}
	c.auditAgain(t)
}

// auditAgain records a restore or rebuild that has just ended, since it replaced the audit log with the one it restored.
func (c *inClusterNodeControl) auditAgain(t nodecontrol.Task) {
	_, replacedDB := keptJobs[t.Request.Action]
	if !replacedDB || c.auditRestored == nil || t.FinishedAt == nil || time.Since(*t.FinishedAt) > 24*time.Hour {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.auditRestored(ctx, t); err != nil {
		fmt.Fprintf(os.Stderr, "felis api: record task %s in the restored audit log: %v\n", t.ID, err)
	}
}

// keptTasksLocked are the newest tasks with the end of their logs.
func (c *inClusterNodeControl) keptTasksLocked(limit int) []nodecontrol.Task {
	out := slices.Collect(maps.Values(c.tasks))
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	out = out[:min(len(out), limit)]
	for i := range out {
		out[i].Log = tail(out[i].Log, keptTaskLogLimit)
	}
	return out
}

// keepNow stores the tasks at once, so that a running one outlives this pod.
func (c *inClusterNodeControl) keepNow(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c.keepMu.Lock()
	defer c.keepMu.Unlock()
	return c.keepLoaded(ctx)
}

// keepLoaded stores the tasks once the stored ones are read; the caller holds keepMu.
func (c *inClusterNodeControl) keepLoaded(ctx context.Context) error {
	c.mu.Lock()
	c.loadKeptTasksLocked(ctx)
	if !c.keptLoaded {
		c.mu.Unlock()
		return errors.New("the stored tasks could not be read")
	}
	kept := c.keptTasksLocked(maxKeptInClusterTasks)
	c.mu.Unlock()
	return c.keepTasks(ctx, kept)
}

// keepTasks stores tasks in a ConfigMap so they outlive the API restart that some tasks end with.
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
		_, recordedByJob := keptJobs[t.Request.Action]
		switch {
		case t.State != nodecontrol.TaskStateRunning:
			go c.auditAgain(t)
		case recordedByJob:
			c.running = true
			go c.resumeKept(t)
		default:
			finishTask(&t, errTaskCut, t.Log, time.Now().UTC())
		}
		c.tasks[t.ID] = t
	}
}

var errTaskCut = errors.New("felis-api restarted during this task, so its result is unknown; the log shows how far it had come")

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

// savedError is a failure after felis.toml was saved, so felis-api restarts all the same.
type savedError struct{ error }

func (e savedError) Unwrap() error { return e.error }

func configSaved(err error) bool {
	_, saved := errors.AsType[savedError](err)
	return saved
}

// outcomeError marks what a failure left behind without asking for a restart of felis-api.
type outcomeError struct {
	error
	outcome nodecontrol.TaskOutcome
}

func (e outcomeError) Unwrap() error { return e.error }

// afterChange marks the failure of a step that follows a change already stored.
func afterChange(err error) error {
	if err == nil {
		return nil
	}
	return outcomeError{err, nodecontrol.OutcomeSaved}
}

// errConfigUnknown marks a write of Secret felis-config that may or may not have been stored.
var errConfigUnknown = errors.New("it could not be read whether the new configuration was saved")

// errNotUndone marks a refused change whose previous settings are not back yet; settleChanges tries again.
var errNotUndone = errors.New("the previous settings are not back yet; felis-api tries again every minute")

// undone returns the failure of a change together with the failure to undo it, if any.
func undone(err, undoErr error) error {
	if undoErr == nil {
		return err
	}
	return errors.Join(err, errNotUndone, undoErr)
}

func (c *inClusterNodeControl) saveClusterConfig(ctx context.Context, sec *corev1.Secret, cfg *config.Config) error {
	raw, err := c.writeConfigSecret(ctx, sec, cfg)
	if errors.Is(err, errConfigUnknown) {
		return savedError{err}
	}
	if err != nil {
		return err
	}
	if err := c.copyConfigSecret(ctx, cfg, raw); err != nil {
		return savedError{fmt.Errorf("the change is saved, and the backup jobs still run on the previous settings; apply it again: %w", err)}
	}
	return nil
}

func encodeConfig(cfg *config.Config) ([]byte, error) {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode felis.toml: %w", err)
	}
	if err := config.CheckTOML(buf.Bytes()); err != nil {
		return nil, fmt.Errorf("the change is refused, since no Felis process could read the resulting configuration: %w", err)
	}
	return buf.Bytes(), nil
}

// writeConfigSecret stores cfg in the control namespace and returns the felis.toml it wrote.
func (c *inClusterNodeControl) writeConfigSecret(ctx context.Context, sec *corev1.Secret, cfg *config.Config) ([]byte, error) {
	raw, err := encodeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if sec.Data == nil {
		sec.Data = make(map[string][]byte)
	}
	sec.Data[platform.ConfigSecretKey] = raw
	if err := c.updateConfigSecret(ctx, sec); err != nil {
		return nil, err
	}
	return raw, nil
}

// updateConfigSecret stores sec; after an error it reads the Secret back, since the write may have been stored although its answer was lost.
func (c *inClusterNodeControl) updateConfigSecret(ctx context.Context, sec *corev1.Secret) error {
	want := maps.Clone(sec.Data)
	err := c.cl.Update(ctx, sec)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("update Secret %s/%s: %w", c.controlNS, platform.ConfigSecretName, err)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var stored corev1.Secret
	for c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.ConfigSecretName}, &stored) != nil {
		if waitCtx(ctx, 2*time.Second) != nil {
			return errors.Join(errConfigUnknown, err)
		}
	}
	if !maps.EqualFunc(stored.Data, want, bytes.Equal) {
		return err
	}
	stored.DeepCopyInto(sec)
	return nil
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
		if err := c.markHelmOwned(ctx, obj); err != nil {
			return err
		}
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
func (c *inClusterNodeControl) markHelmOwned(ctx context.Context, obj client.Object) error {
	if obj.GetNamespace() != c.controlNS {
		return nil
	}
	var svc corev1.Service
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.SAAPI}, &svc); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("read which Helm release owns Service %s: %w", platform.SAAPI, err)
	}
	release := svc.Annotations[helmReleaseNameAnnotation]
	if release == "" {
		return nil
	}
	obj.SetLabels(mergedStrings(obj.GetLabels(), map[string]string{helmManagedByLabel: "Helm"}))
	obj.SetAnnotations(mergedStrings(obj.GetAnnotations(), map[string]string{
		helmReleaseNameAnnotation:      release,
		helmReleaseNamespaceAnnotation: svc.Annotations[helmReleaseNamespaceAnnotation],
	}))
	return nil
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
	mode := req.Params["mode"]
	open := c.openDirect
	switch mode {
	case "cloudflare":
		open = c.openTunnel
	case "reverse-proxy", "local":
	default:
		return fmt.Errorf("unknown connection mode %q", mode)
	}
	if err := c.keepWayBack(ctx, sec, cfg); err != nil {
		return err
	}
	// The new way in opens before the configuration is saved, and the old one closes after it, so one of the two always works.
	if err = open(ctx, cfg, req, stage, out); err == nil {
		delete(sec.Data, previousTunnelTokenKey)
		sec.Data[formerAccessKey] = []byte{}
		_, err = c.writeConfigSecret(ctx, sec, cfg)
	}
	if errors.Is(err, errConfigUnknown) {
		return savedError{err}
	}
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return undone(err, c.restoreConnection(ctx))
	}
	if _, err := c.finishConnection(ctx, out); err != nil {
		return savedError{fmt.Errorf("the access method is saved, and felis-api repeats the steps after that every minute until they succeed: %w", err)}
	}
	fmt.Fprintln(out, connectedLine[mode])
	return nil
}

var connectedLine = map[string]string{
	"cloudflare":    "Cloudflare Tunnel deployed in cluster; felis-api switched to ClusterIP",
	"reverse-proxy": "Reverse-proxy mode applied in cluster",
	"local":         "Local NodePort mode applied in cluster",
}

// previousTunnelTokenKey holds the token of the tunnel that serves the panel, empty without one, until a new access method is saved.
const previousTunnelTokenKey = "tunnel-token.previous"

// keepWayBack records in Secret felis-config how the panel is reached now; restoreConnection reads it.
func (c *inClusterNodeControl) keepWayBack(ctx context.Context, sec *corev1.Secret, cfg *config.Config) error {
	if _, kept := sec.Data[previousTunnelTokenKey]; kept {
		return nil
	}
	tok, err := c.servingTunnelToken(ctx, cfg)
	if err != nil {
		return err
	}
	sec.Data[previousTunnelTokenKey] = tok
	return c.updateConfigSecret(ctx, sec)
}

func (c *inClusterNodeControl) servingTunnelToken(ctx context.Context, cfg *config.Config) ([]byte, error) {
	if cfg.Auth.AccessJWTAud == "" {
		return []byte{}, nil
	}
	var connector appsv1.Deployment
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredName}, &connector)
	if apierrors.IsNotFound(err) {
		return []byte{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the tunnel connector: %w", err)
	}
	_, tok, err := c.tunnelSecret(ctx, &connector)
	return tok, err
}

// formerTunnelTokenKey is the key of the tunnel token in installations of v0.1.0.
const formerTunnelTokenKey = "token"

// tunnelSecret returns the tunnel's Secret and its token, read first under the key that the connector names.
func (c *inClusterNodeControl) tunnelSecret(ctx context.Context, connector *appsv1.Deployment) (*corev1.Secret, []byte, error) {
	var sec corev1.Secret
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredSecretName}, &sec); client.IgnoreNotFound(err) != nil {
		return nil, nil, fmt.Errorf("read Secret %s: %w", platform.CloudflaredSecretName, err)
	}
	for _, key := range []string{connectorTokenKey(connector), platform.CloudflaredTokenKey, formerTunnelTokenKey} {
		if tok := sec.Data[key]; len(tok) > 0 {
			return &sec, tok, nil
		}
	}
	return nil, nil, fmt.Errorf("no tunnel token in Secret %s/%s, so nothing was changed; store the token of the present tunnel there under %q first",
		c.controlNS, platform.CloudflaredSecretName, platform.CloudflaredTokenKey)
}

func connectorTokenKey(connector *appsv1.Deployment) string {
	for _, container := range connector.Spec.Template.Spec.Containers {
		for _, env := range container.Env {
			if env.Name == "TUNNEL_TOKEN" && env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil {
				return env.ValueFrom.SecretKeyRef.Key
			}
		}
	}
	return ""
}

// restoreConnection puts the access method that felis.toml names back after a change that was not saved.
func (c *inClusterNodeControl) restoreConnection(ctx context.Context) error {
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	tok, changed := sec.Data[previousTunnelTokenKey]
	if !changed {
		return nil
	}
	switch {
	case len(tok) > 0:
		err = errors.Join(c.deployTunnel(ctx, cfg, string(tok)), c.closeDirect(ctx))
	case cfg.Auth.AccessJWTAud == "":
		err = c.removeCloudflared(ctx)
	default:
		// The connector stays, because its former pod may still serve the panel.
	}
	if err != nil {
		return fmt.Errorf("put the previous access method back: %w", err)
	}
	delete(sec.Data, previousTunnelTokenKey)
	return c.updateConfigSecret(ctx, sec)
}

// formerAccessKey marks in Secret felis-config that a new access method is saved while the former one may still be open.
const formerAccessKey = "former-access.open"

// finishConnection closes the former access method once felis.toml names the new one; moved reports that felis-api still runs on the former one.
func (c *inClusterNodeControl) finishConnection(ctx context.Context, out io.Writer) (moved bool, err error) {
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return false, err
	}
	if _, open := sec.Data[formerAccessKey]; !open {
		return false, nil
	}
	closeFormer := c.removeCloudflared
	if cfg.Auth.AccessJWTAud != "" {
		closeFormer = c.closeDirect
	}
	err = errors.Join(closeFormer(ctx), c.copyConfigSecret(ctx, cfg, sec.Data[platform.ConfigSecretKey]), c.refreshAPICert(ctx, cfg, out))
	if err != nil {
		return false, err
	}
	delete(sec.Data, formerAccessKey)
	if err := c.updateConfigSecret(ctx, sec); err != nil {
		return false, err
	}
	return c.cfg != nil && !sameAccess(c.cfg, cfg), nil
}

func sameAccess(a, b *config.Config) bool {
	return a.Auth.AccessJWTAud == b.Auth.AccessJWTAud && a.Auth.ClientIPHeader == b.Auth.ClientIPHeader &&
		slices.Equal(a.Auth.TrustedProxies, b.Auth.TrustedProxies) && configuredNames(a) == configuredNames(b)
}

func (c *inClusterNodeControl) accessParams(cfg *config.Config) platform.Params {
	return platform.Params{
		ControlNamespace:   c.controlNS,
		MinecraftNamespace: cfg.K8s.Namespace,
		BuildNamespace:     cfg.Registry.BuildNamespace,
		ControllerHA:       os.Getenv("FELIS_CONTROLLER_HA") == "true",
	}
}

// refreshTunnel brings what the panel deployed for a connected tunnel to the running release.
func (c *inClusterNodeControl) refreshTunnel(ctx context.Context) error {
	return errors.Join(c.refreshTunnelPolicy(ctx), c.refreshConnector(ctx))
}

// refreshTunnelPolicy brings the ingress policy of a connected tunnel up to date after an upgrade.
func (c *inClusterNodeControl) refreshTunnelPolicy(ctx context.Context) error {
	var stored networkingv1.NetworkPolicy
	key := client.ObjectKey{Namespace: c.controlNS, Name: platform.APICloudflaredIngressPolicyName}
	if err := c.cl.Get(ctx, key, &stored); err != nil {
		return client.IgnoreNotFound(err)
	}
	want := platform.APICloudflaredIngressPolicy(c.accessParams(c.cfg)).Spec
	if equality.Semantic.DeepEqual(stored.Spec, want) {
		return nil
	}
	stored.Spec = want
	return client.IgnoreNotFound(c.cl.Update(ctx, &stored))
}

func (c *inClusterNodeControl) refreshConnector(ctx context.Context) error {
	var stored appsv1.Deployment
	key := client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredName}
	if err := c.cl.Get(ctx, key, &stored); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !outdatedConnector(&stored) {
		return nil
	}
	sec, tok, err := c.tunnelSecret(ctx, &stored)
	if err != nil {
		return err
	}
	// The new connector reads this key, so the token is stored first; the former key stays for a rollback.
	if !bytes.Equal(sec.Data[platform.CloudflaredTokenKey], tok) {
		sec.Data[platform.CloudflaredTokenKey] = tok
		if err := c.cl.Update(ctx, sec); err != nil {
			return fmt.Errorf("store the tunnel token: %w", err)
		}
	}
	want := platform.CloudflaredDeployment(c.accessParams(c.cfg)).Spec
	want.Template.Annotations = stored.Spec.Template.Annotations
	stored.Spec = want
	return client.IgnoreNotFound(c.cl.Update(ctx, &stored))
}

// outdatedConnector passes over a connector from the chart, which has no readiness probe, and an image from another registry.
func outdatedConnector(d *appsv1.Deployment) bool {
	current := d.Spec.Template.Spec.Containers[0]
	repository, _, _ := strings.Cut(platform.DefaultCloudflaredImage, ":")
	return current.ReadinessProbe != nil && current.Image != platform.DefaultCloudflaredImage &&
		strings.HasPrefix(current.Image, repository+":")
}

// openTunnel connects cloudflared and sets the configuration that goes with it.
func (c *inClusterNodeControl) openTunnel(ctx context.Context, cfg *config.Config, req nodecontrol.Request, stage func(string), out io.Writer) error {
	stage("deploy_tunnel")
	if err := c.deployTunnel(ctx, cfg, strings.TrimSpace(req.Secrets["tunnelToken"])); err != nil {
		return err
	}
	stage("await_tunnel")
	if err := c.awaitTunnel(ctx, out); err != nil {
		return err
	}
	setAccessApp(&cfg.Auth, req.Params)
	cfg.Auth.ClientIPHeader = "CF-Connecting-IP"
	// Tunnel mode trusts only loopback as a proxy.
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	return nil
}

func (c *inClusterNodeControl) deployTunnel(ctx context.Context, cfg *config.Config, tok string) error {
	cfSec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredSecretName, Namespace: c.controlNS},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{platform.CloudflaredTokenKey: []byte(tok)},
	}
	if err := c.upsertObject(ctx, cfSec); err != nil {
		return fmt.Errorf("apply cloudflared secret: %w", err)
	}
	objs := platform.CloudflaredObjects(c.accessParams(cfg))
	stampTunnelToken(objs, tok)
	for _, obj := range objs {
		if err := c.applyObject(ctx, obj); err != nil {
			return fmt.Errorf("apply cloudflared workload: %w", err)
		}
	}
	return nil
}

// closeDirect leaves the tunnel as the only way to felis-api.
func (c *inClusterNodeControl) closeDirect(ctx context.Context) error {
	if err := c.deleteIfExists(ctx, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.APIInternalIngressPolicyName, Namespace: c.controlNS},
	}); err != nil {
		return fmt.Errorf("remove internal API ingress policy: %w", err)
	}
	return c.setAPIServiceType(ctx, corev1.ServiceTypeClusterIP)
}

// openDirect serves felis-api on its NodePort and sets the configuration that goes with it.
func (c *inClusterNodeControl) openDirect(ctx context.Context, cfg *config.Config, req nodecontrol.Request, stage func(string), _ io.Writer) error {
	stage("update_config")
	auth := &cfg.Auth
	auth.AccessJWTAud, auth.AccessTeamDomain = "", ""
	if req.Params["mode"] == "reverse-proxy" {
		if err := c.trustReverseProxy(ctx, auth, req.Params); err != nil {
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
	if err := c.applyObject(ctx, platform.APIInternalIngressPolicy(c.accessParams(cfg))); err != nil {
		return fmt.Errorf("apply API ingress policy: %w", err)
	}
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
			return fmt.Errorf("remove the tunnel connector: %w", err)
		}
	}
	return nil
}

func defaultReverseProxyCIDRs(nodes []corev1.Node, hostIP string) []string {
	seen := map[string]struct{}{
		"127.0.0.1/32": {},
		"::1/128":      {},
	}
	// A node reaches a pod of its own from the first address of its pod range, and a pod elsewhere from the range's network address.
	trustNode := func(podRange netip.Prefix) {
		flannel := podRange.Masked().Addr()
		seen[flannel.String()+"/32"] = struct{}{}
		seen[flannel.Next().String()+"/32"] = struct{}{}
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
			trustNode(pfx)
			hasPodCIDR = true
		}
	}
	if !hasPodCIDR {
		trustNode(netip.MustParsePrefix("10.42.0.0/24"))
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
		case "127.0.0.1/32", "127.0.0.1", "::1/128", "::1", "10.42.0.0/16", "10.42.0.0/32", "10.42.0.1/32":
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
	base, s3 := platform.UploadsLocalPath, config.RegistryS3Config{}
	switch mode := req.Params["mode"]; mode {
	case "s3":
		base = "s3://" + req.Params["bucket"]
		s3 = config.RegistryS3Config{
			Endpoint:     req.Params["endpoint"],
			Region:       req.Params["region"],
			AccessKeyRef: platform.UploadsS3AccessKeyEnv,
			SecretKeyRef: platform.UploadsS3SecretKeyEnv,
		}
	case "local":
	default:
		return fmt.Errorf("unknown storage mode %q", mode)
	}
	if base != cfg.Registry.UserUploadsContext || s3.Endpoint != cfg.Registry.S3.Endpoint {
		if err := c.noWaitingUploads(ctx); err != nil {
			return err
		}
	}
	var keys map[string][]byte
	if req.Params["mode"] == "s3" {
		ak, sk := req.Secrets["accessKey"], req.Secrets["secretKey"]
		fmt.Fprintf(out, "Checking %s at %s\n", base, s3.Endpoint)
		if err := c.checkS3(ctx, submit.S3StoreConfig{Base: base, Endpoint: s3.Endpoint, Region: s3.Region, AccessKey: ak, SecretKey: sk}); err != nil {
			return bucketFailure(err)
		}
		keys = map[string][]byte{
			platform.UploadsS3SecretAccessKey: []byte(ak),
			platform.UploadsS3SecretSecretKey: []byte(sk),
		}
	}
	stage("update_storage")
	cfg.Registry.UserUploadsContext, cfg.Registry.S3 = base, s3
	if err := c.saveTarget(ctx, sec, cfg, platform.UploadsS3SecretName, keys); err != nil {
		return err
	}
	fmt.Fprintf(out, "Uploads storage switched to %s\n", base)
	return nil
}

// noWaitingUploads refuses while a review or a build still needs an upload, since uploads stay in the storage they were sent to.
func (c *inClusterNodeControl) noWaitingUploads(ctx context.Context) error {
	if c.db == nil {
		return nil
	}
	var reviews, builds int
	const q = `SELECT (SELECT count(*) FROM image_submissions WHERE status = 'pending_review'),
		(SELECT count(*) FROM image_builds b JOIN image_submissions s ON s.context_ref = b.context_ref WHERE b.status IN ('pending', 'building'))`
	if err := c.db.QueryRowContext(ctx, q).Scan(&reviews, &builds); err != nil {
		return fmt.Errorf("count the uploads that are still needed: %w", err)
	}
	if reviews > 0 {
		return nodecontrol.Failure{Code: nodecontrol.FailureUploadsWaiting, Err: fmt.Errorf(
			"%d uploads still wait for review and would stay in the current storage; decide on them first, then change the storage", reviews)}
	}
	if builds > 0 {
		return nodecontrol.Failure{Code: nodecontrol.FailureBuildsRunning, Err: fmt.Errorf(
			"%d builds still use uploads in the current storage; wait for them to end or cancel them, then change the storage", builds)}
	}
	return nil
}

// previousKeysSuffix completes the key of Secret felis-config that holds the credentials of a storage target until felis.toml names the next one.
const previousKeysSuffix = ".previous"

// saveTarget stores the credentials in Secret name and the felis.toml that uses them, or takes both back; nil keys leave the Secret alone.
func (c *inClusterNodeControl) saveTarget(ctx context.Context, sec *corev1.Secret, cfg *config.Config, name string, keys map[string][]byte) error {
	var err error
	if keys != nil {
		err = c.replaceKeys(ctx, sec, name, keys)
	}
	if err == nil {
		delete(sec.Data, name+previousKeysSuffix)
		err = c.saveClusterConfig(ctx, sec, cfg)
	}
	if err == nil || configSaved(err) {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, undoErr := c.restoreKeys(ctx, name)
	return undone(err, undoErr)
}

// replaceKeys records the credentials in Secret name in felis-config before it stores the new ones.
func (c *inClusterNodeControl) replaceKeys(ctx context.Context, sec *corev1.Secret, name string, keys map[string][]byte) error {
	if _, kept := sec.Data[name+previousKeysSuffix]; !kept {
		previous, err := c.secretData(ctx, name)
		if err != nil {
			return err
		}
		if sec.Data[name+previousKeysSuffix], err = json.Marshal(previous); err != nil {
			return err
		}
		if err := c.updateConfigSecret(ctx, sec); err != nil {
			return err
		}
	}
	return c.storeKeys(ctx, name, keys)
}

// restoreKeys puts the credentials back that a change replaced without saving its felis.toml.
func (c *inClusterNodeControl) restoreKeys(ctx context.Context, name string) (restored bool, err error) {
	_, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return false, err
	}
	raw, kept := sec.Data[name+previousKeysSuffix]
	if !kept {
		return false, nil
	}
	previous := map[string][]byte{}
	if err := json.Unmarshal(raw, &previous); err != nil {
		return false, fmt.Errorf("read the previous credentials of Secret %s: %w", name, err)
	}
	if err := c.storeKeys(ctx, name, previous); err != nil {
		return false, fmt.Errorf("put the previous credentials back: %w", err)
	}
	delete(sec.Data, name+previousKeysSuffix)
	if err := c.updateConfigSecret(ctx, sec); err != nil {
		return false, err
	}
	return true, nil
}

// secretData returns the data of a Secret in the control namespace, empty without that Secret.
func (c *inClusterNodeControl) secretData(ctx context.Context, name string) (map[string][]byte, error) {
	var sec corev1.Secret
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: name}, &sec)
	if client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf("read Secret %s: %w", name, err)
	}
	if sec.Data == nil {
		return map[string][]byte{}, nil
	}
	return sec.Data, nil
}

func (c *inClusterNodeControl) storeKeys(ctx context.Context, name string, keys map[string][]byte) error {
	err := c.upsertObject(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.controlNS},
		Type:       corev1.SecretTypeOpaque,
		Data:       keys,
	})
	if err != nil {
		return fmt.Errorf("store the credentials in Secret %s: %w", name, err)
	}
	return nil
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
		return savedError{fmt.Errorf("the domain is saved, and the felis-api certificate still needs the new names (run the change again): %w", err)}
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
	h := domainHost{cl: c.cl, controlNS: c.controlNS, lookupHost: c.lookupHost, direct: cfg.Auth.DirectAccess(), publicIP: controllerPublicIP()}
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
	failed, warned := writeDomainChecks(out, checks)
	if failed > 0 {
		return fmt.Errorf("%d check(s) failed; each FAIL line in the log says what is behind", failed)
	}
	if warned > 0 {
		fmt.Fprintf(out, "No check failed; %d item(s) need attention, see the warn lines above.\n", warned)
		return nil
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
	}
	node.Spec.Unschedulable = false
	if err := c.cl.Patch(ctx, &node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("approve node %q: %w", nodeName, err)
	}
	if before.Spec.Unschedulable {
		fmt.Fprintf(out, "Worker node %s was cordoned; the approval lifted that\n", nodeName)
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
	if w, err := c.watchdog(); err != nil {
		ov.AlertsError = err.Error()
	} else {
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
	_, ahead := watchdog.CronJobDatedAhead(cj, time.Now())
	switch {
	case cj.Spec.Suspend != nil && *cj.Spec.Suspend:
		u.Active = "inactive"
	case ahead:
		u.Active = "failed"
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
