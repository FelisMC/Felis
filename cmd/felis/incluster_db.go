package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These match the felis-db-backup CronJob's pod and the felis-api-jobs admission policy.
const (
	dbJobConfig      = "/etc/felis/felis.toml"
	dbJobDir         = "/var/backups/felis"
	dbRestoreAccount = "felis-db-restore"
)

const (
	dbJobTTL  = 24 * 60 * 60
	dbJobPoll = 3 * time.Second
	// The restore waits this long, in tries, for the database's other clients to leave.
	restoreClientTries = 12
	restoreClientWait  = 10 * time.Second
)

var dbActions = []nodecontrol.Action{nodecontrol.ActionDBBackup, nodecontrol.ActionDBVerify, nodecontrol.ActionDBDelete, nodecontrol.ActionDBRestore}

// controlPlaneSelector picks the felis-api and felis-operator pods a restore waits out.
var controlPlaneSelector = func() labels.Selector {
	sel, err := labels.Parse("app.kubernetes.io/name=felis,app.kubernetes.io/component in (api,operator)")
	if err != nil {
		panic(err)
	}
	return sel
}()

func dbJobName(verb, taskID string) string {
	return "felis-db-" + verb + "-" + strings.TrimPrefix(taskID, "k8s-")
}

var dbStages = map[nodecontrol.Action]string{
	nodecontrol.ActionDBBackup:  "database_backup",
	nodecontrol.ActionDBVerify:  "verify",
	nodecontrol.ActionDBDelete:  "delete",
	nodecontrol.ActionDBRestore: "restore_database",
}

func (c *inClusterNodeControl) dbTask(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	task, _ := nodecontrol.CurrentTask(ctx)
	bundle := req.Params["bundle"]
	job, err := c.dbActionJob(ctx, req.Action, task.ID, bundle)
	if err != nil {
		return err
	}
	stage(dbStages[req.Action])
	if req.Action == nodecontrol.ActionDBRestore {
		return c.restoreDatabase(ctx, task.ID, bundle, job, out)
	}
	return c.runJob(ctx, job, out)
}

func (c *inClusterNodeControl) dbActionJob(ctx context.Context, action nodecontrol.Action, taskID, bundle string) (*batchv1.Job, error) {
	switch action {
	case nodecontrol.ActionDBBackup:
		return c.dbJob(ctx, dbJobName("backup", taskID), []string{"db", "backup", "-config", dbJobConfig, "-label", dbbackup.LabelManual, "-state-dir", "", "-no-servers", "-dir", dbJobDir}, "", 0)
	case nodecontrol.ActionDBVerify:
		return c.dbJob(ctx, dbJobName("verify", taskID), []string{"db", "verify", "-dir", dbJobDir, bundle}, "", 0)
	case nodecontrol.ActionDBDelete:
		return c.dbJob(ctx, dbJobName("delete", taskID), []string{"db", "delete", "-config", dbJobConfig, "-dir", dbJobDir, "-record", bundle}, "", 0)
	case nodecontrol.ActionDBRestore:
		return c.dbJob(ctx, dbJobName("restore", taskID), []string{"db", "restore-cluster", "-config", dbJobConfig, "-dir", dbJobDir, "-task", taskID, bundle}, dbRestoreAccount, 2)
	}
	return nil, fmt.Errorf("%s is not a database action", action)
}

// dbJob is a Job of the felis-db-backup CronJob's pod running felis with args, as account when one is named.
func (c *inClusterNodeControl) dbJob(ctx context.Context, name string, args []string, account string, backoff int32) (*batchv1.Job, error) {
	return c.cronJobRun(ctx, c.dbCronJob, name, args, account, backoff)
}

// cronJobRun is a Job of cronJob's pod running felis with args, as account when one is named.
func (c *inClusterNodeControl) cronJobRun(ctx context.Context, cronJob, name string, args []string, account string, backoff int32) (*batchv1.Job, error) {
	var cj batchv1.CronJob
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: cronJob}, &cj); err != nil {
		return nil, fmt.Errorf("read the %s CronJob: %w", cronJob, err)
	}
	spec := *cj.Spec.JobTemplate.Spec.DeepCopy()
	pod := &spec.Template.Spec
	if len(pod.Containers) != 1 {
		return nil, fmt.Errorf("the %s CronJob runs %d containers instead of one", cronJob, len(pod.Containers))
	}
	if args != nil {
		pod.Containers[0].Args = args
	}
	if account != "" {
		pod.ServiceAccountName = account
		pod.AutomountServiceAccountToken = new(true)
	}
	ttl := int32(dbJobTTL)
	spec.BackoffLimit, spec.TTLSecondsAfterFinished = &backoff, &ttl
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: c.controlNS, Name: name, Labels: spec.Template.Labels},
		Spec:       spec,
	}, nil
}

func (c *inClusterNodeControl) runJob(ctx context.Context, job *batchv1.Job, out io.Writer) error {
	if err := c.cl.Create(ctx, job); err != nil {
		return fmt.Errorf("start Job %s: %w", job.Name, err)
	}
	completed, err := c.waitJob(ctx, job.Name)
	c.copyJobLog(ctx, job.Name, out)
	if err != nil {
		return err
	}
	if !completed {
		return nodecontrol.Failure{Code: nodecontrol.FailureJobFailed, Err: fmt.Errorf("the %s Job failed; the task log says why", job.Name)}
	}
	return nil
}

// waitJob reports whether the Job completed, once it has completed or failed.
func (c *inClusterNodeControl) waitJob(ctx context.Context, name string) (bool, error) {
	tick := time.NewTicker(dbJobPoll)
	defer tick.Stop()
	for {
		var job batchv1.Job
		err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: name}, &job)
		if apierrors.IsNotFound(err) {
			return false, outcomeError{fmt.Errorf("the %s Job is gone", name), nodecontrol.OutcomeUnknown}
		}
		for _, cond := range job.Status.Conditions {
			if cond.Status == corev1.ConditionTrue && (cond.Type == batchv1.JobComplete || cond.Type == batchv1.JobFailed) {
				return cond.Type == batchv1.JobComplete, nil
			}
		}
		select {
		case <-ctx.Done():
			return false, outcomeError{fmt.Errorf("the %s Job did not finish in time: %w", name, ctx.Err()), nodecontrol.OutcomeUnknown}
		case <-tick.C:
		}
	}
}

func (c *inClusterNodeControl) copyJobLog(ctx context.Context, name string, out io.Writer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var pods corev1.PodList
	if err := c.cl.List(ctx, &pods, client.InNamespace(c.controlNS), client.MatchingLabels{batchv1.JobNameLabel: name}); err != nil {
		fmt.Fprintf(out, "(the %s Job's log does not read: %v)\n", name, err)
		return
	}
	if len(pods.Items) == 0 || c.podLogs == nil {
		fmt.Fprintf(out, "(the %s Job left no log)\n", name)
		return
	}
	newest := slices.MaxFunc(pods.Items, func(a, b corev1.Pod) int {
		return a.CreationTimestamp.Time.Compare(b.CreationTimestamp.Time)
	})
	raw, err := c.podLogs(ctx, c.controlNS, newest.Name, newest.Spec.Containers[0].Name, false)
	if err != nil {
		fmt.Fprintf(out, "(the %s Job's log does not read: %v)\n", name, err)
		return
	}
	out.Write(raw)
}

func (c *inClusterNodeControl) restoreDatabase(ctx context.Context, id, bundle string, job *batchv1.Job, out io.Writer) error {
	running, err := c.runningOffsiteSync(ctx)
	if err != nil {
		return err
	}
	if running != "" {
		return fmt.Errorf("nothing was restored: off-site copy Job %s is still running and uses the database; "+
			"start the restore again once it has ended, or end it on the host with: sudo k3s kubectl -n %s delete job %s", running, c.controlNS, running)
	}
	if err := c.keepNow(ctx); err != nil {
		return fmt.Errorf("keep the task across the restart the restore brings: %w", err)
	}
	if err := c.cl.Create(ctx, job); err != nil {
		return fmt.Errorf("start Job %s: %w", job.Name, err)
	}
	fmt.Fprintf(out, "Job %s checks %s, stops felis-api and felis-operator, restores the database and starts them again; felis-api brings the schema up to date as it starts.\n", job.Name, bundle)
	return c.awaitKeptJob(ctx, id, job.Name, out)
}

// keptJobs name the Job of each action that records its outcome in the kept task, since it restarts felis-api.
var keptJobs = map[nodecontrol.Action]func(id string) string{
	nodecontrol.ActionDBRestore:   func(id string) string { return dbJobName("restore", id) },
	nodecontrol.ActionRestoreHost: rebuildJobName,
}

// awaitKeptJob takes the outcome the Job records in the kept task, or the Job's log when it records none.
func (c *inClusterNodeControl) awaitKeptJob(ctx context.Context, id, name string, out io.Writer) error {
	if _, err := c.waitJob(ctx, name); err != nil {
		return err
	}
	t, err := (clusterTasks{cl: c.cl, ns: c.controlNS}).await(ctx, id)
	if err != nil || t.State == nodecontrol.TaskStateRunning {
		c.copyJobLog(ctx, name, out)
		unrecorded := fmt.Errorf("the %s Job ended without recording its outcome; check that felis-api and felis-operator run again", name)
		return outcomeError{unrecorded, nodecontrol.OutcomeUnknown}
	}
	io.WriteString(out, t.Log)
	if t.Request.Action == nodecontrol.ActionRestoreHost {
		c.mirrorRebuiltTools(ctx, out)
	}
	if t.State == nodecontrol.TaskStateFailed {
		return errors.New(t.Error)
	}
	return nil
}

// resumeKept follows a restore or rebuild a replaced felis-api pod started.
func (c *inClusterNodeControl) resumeKept(t nodecontrol.Task) {
	defer c.release(t.Request.Action)
	ctx, cancel := context.WithTimeout(context.Background(), nodecontrol.Timeout(t.Request.Action))
	defer cancel()
	var log bytes.Buffer
	err := c.awaitKeptJob(ctx, t.ID, keptJobs[t.Request.Action](t.ID), &log)
	c.finish(ctx, t.ID, err, log.String())
}

// clusterTasks are the tasks felis-api keeps in its ConfigMap, read and settled from outside felis-api.
type clusterTasks struct {
	cl client.Client
	ns string
}

func (k clusterTasks) load(ctx context.Context) (*corev1.ConfigMap, []nodecontrol.Task, error) {
	var cm corev1.ConfigMap
	if err := k.cl.Get(ctx, client.ObjectKey{Namespace: k.ns, Name: keptTasksConfigMap}, &cm); err != nil {
		return nil, nil, err
	}
	var tasks []nodecontrol.Task
	if err := json.Unmarshal([]byte(cm.Data[keptTasksKey]), &tasks); err != nil {
		return nil, nil, fmt.Errorf("read the kept tasks: %w", err)
	}
	return &cm, tasks, nil
}

func (k clusterTasks) get(ctx context.Context, id string) (nodecontrol.Task, error) {
	_, tasks, err := k.load(ctx)
	if err != nil {
		return nodecontrol.Task{}, err
	}
	for _, t := range tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return nodecontrol.Task{}, nodecontrol.ErrNotFound
}

// await is get, repeated while the Kubernetes API does not answer.
func (k clusterTasks) await(ctx context.Context, id string) (nodecontrol.Task, error) {
	for {
		t, err := k.get(ctx, id)
		if err == nil || errors.Is(err, nodecontrol.ErrNotFound) || apierrors.IsNotFound(err) {
			return t, err
		}
		if waitCtx(ctx, dbJobPoll) != nil {
			return t, err
		}
	}
}

func (k clusterTasks) finish(ctx context.Context, id string, taskErr error, log string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm, tasks, err := k.load(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(tasks, func(t nodecontrol.Task) bool { return t.ID == id })
		if i < 0 {
			return nodecontrol.ErrNotFound
		}
		finishTask(&tasks[i], taskErr, log, time.Now().UTC())
		raw, err := json.Marshal(tasks)
		if err != nil {
			return err
		}
		cm.Data[keptTasksKey] = string(raw)
		return k.cl.Update(ctx, cm)
	})
}

func finishTask(t *nodecontrol.Task, err error, log string, now time.Time) {
	t.FinishedAt, t.Log = &now, log
	if err != nil {
		t.State, t.Error, t.Outcome = nodecontrol.TaskStateFailed, err.Error(), taskOutcome(err)
		if failure, ok := errors.AsType[nodecontrol.Failure](err); ok {
			t.ErrorCode = failure.Code
		}
		return
	}
	t.State, t.Stage = nodecontrol.TaskStateSucceeded, "complete"
}

// taskOutcome is empty when no marker says what the failure left behind.
func taskOutcome(err error) nodecontrol.TaskOutcome {
	if marked, ok := errors.AsType[outcomeError](err); ok {
		return marked.outcome
	}
	switch {
	case errors.Is(err, errTaskCut), errors.Is(err, errConfigUnknown), errors.Is(err, errNotUndone):
		return nodecontrol.OutcomeUnknown
	case configSaved(err):
		return nodecontrol.OutcomeSaved
	}
	return ""
}

// dbRestoreCluster is the restore Job the panel starts on a Helm install; it records the outcome in the panel's task and always starts the control plane again.
func dbRestoreCluster(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	taskID := fs.String("task", "", "the panel task to record the outcome in")
	arg, ok := parseWithArg(fs, args)
	if !ok {
		return 2
	}
	if arg == "" || *taskID == "" {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore-cluster: %v\n", err)
		return 1
	}
	ns := platform.ControlNamespace()
	ctx, cancel := signalTimeout(75 * time.Minute)
	defer cancel()
	return runClusterTask(ctx, cl, ns, *taskID, "felis db restore-cluster", func(ctx context.Context, out io.Writer) error {
		return restoreClusterDatabase(ctx, cl, ns, *cfgPath, resolveBundle(*dir, arg), *dir, dbbackup.ReconcileInstall, out)
	}, stdout, stderr)
}

// runClusterTask runs a panel task's Job body while the task still runs, records the outcome, and always starts the control plane again.
func runClusterTask(ctx context.Context, cl client.Client, ns, taskID, prog string, run func(context.Context, io.Writer) error, stdout, stderr io.Writer) int {
	tasks := clusterTasks{cl: cl, ns: ns}
	status := 0
	switch t, err := tasks.get(ctx, taskID); {
	case err != nil:
		fmt.Fprintf(stderr, "%s: read task %s: %v\n", prog, taskID, err)
		status = 1
	case t.State == nodecontrol.TaskStateRunning:
		var log bytes.Buffer
		out := io.MultiWriter(stdout, &log)
		runErr := run(ctx, out)
		if runErr != nil {
			fmt.Fprintf(out, "%s: %v\n", prog, runErr)
		}
		record, cancelRecord := context.WithTimeout(context.Background(), time.Minute)
		defer cancelRecord()
		// A failed record leaves the task running for felis-api to settle; a retried Job would run again.
		if err := tasks.finish(record, taskID, runErr, tail(log.String(), keptTaskLogLimit)); err != nil {
			fmt.Fprintf(stderr, "%s: record the outcome in task %s: %v\n", prog, taskID, err)
		}
	}
	start, cancelStart := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelStart()
	if err := scaleClusterControlPlane(start, cl, ns, 1, stdout); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	return status
}

// restoreClusterDatabase stops felis-api and felis-operator only for a bundle this install can start with; a rebuild takes no safety backup.
func restoreClusterDatabase(ctx context.Context, cl client.Client, ns, cfgPath, bundle, dir string, mode dbbackup.Reconcile, out io.Writer) error {
	m, err := dbbackup.Verify(bundle)
	if err != nil {
		return err
	}
	printVerifiedBundle(out, filepath.Base(bundle), m)
	if err := dbbackup.CheckSchema(m); err != nil {
		return err
	}
	db, err := dbDatabase(cfgPath)
	if err != nil {
		return err
	}
	tools, err := dbTools(db)
	if err != nil {
		return err
	}
	if err := waitForDatabase(ctx, db, "db restore-cluster", out); err != nil {
		return err
	}
	if err := scaleClusterControlPlane(ctx, cl, ns, 0, out); err != nil {
		return err
	}
	opts := dbbackup.RestoreOptions{
		DatabaseURL: db.URL, Tools: tools, Bundle: bundle, Dir: dir, SkipSafetyBackup: mode == dbbackup.ReconcileRebuild,
		Safety:    dbbackup.BackupOptions{Keep: defaultKeep[dbbackup.LabelPreRestore], Version: version},
		Reconcile: mode, Log: out,
	}
	for try := 1; ; try++ {
		_, safety, err := dbbackup.Restore(ctx, opts)
		if errors.Is(err, dbbackup.ErrClientsConnected) {
			if try == restoreClientTries {
				return fmt.Errorf("other programs stayed connected to the database for %s, so nothing was restored; try again later", restoreClientTries*restoreClientWait)
			}
			fmt.Fprintf(out, "other programs are still connected to the database; trying again in %s\n", restoreClientWait)
			if err := waitCtx(ctx, restoreClientWait); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, dbbackup.ErrSafetyBackup) {
			return fmt.Errorf("%w; nothing was restored. If the database itself is damaged, run on a controller: sudo felis db recover -yes %s", err, filepath.Base(bundle))
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "restored %s (schema %d)\n", filepath.Base(bundle), m.SchemaVersion)
		if safety != "" {
			fmt.Fprintf(out, "the database as it was before is in %s\n", filepath.Base(safety))
		}
		if dir == dbJobDir {
			return nil
		}
		// The panel and the watchdog read the record of this install's own bundles, which are in dbJobDir.
		if err := dbbackup.RecordNewest(ctx, db.URL, tools, dbJobDir); err != nil {
			fmt.Fprintf(out, "record this install's newest backup for the panel: %v\n", err)
		}
		return nil
	}
}

// scaleClusterControlPlane sets felis-api's and felis-operator's replicas; at zero it waits until their pods are gone.
func scaleClusterControlPlane(ctx context.Context, cl client.Client, ns string, replicas int32, out io.Writer) error {
	patch := client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"spec":{"replicas":%d}}`, replicas))
	for _, name := range []string{platform.SAAPI, platform.SAOperator} {
		dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
		if err := cl.SubResource("scale").Patch(ctx, dep, patch, client.WithSubResourceBody(&autoscalingv1.Scale{})); err != nil {
			return fmt.Errorf("scale %s to %d: %w", name, replicas, err)
		}
		fmt.Fprintf(out, "%s: %d replica(s)\n", name, replicas)
	}
	if replicas > 0 {
		return nil
	}
	return waitControlPlaneStopped(ctx, cl, ns)
}

func waitControlPlaneStopped(ctx context.Context, cl client.Client, ns string) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for {
		var pods corev1.PodList
		err := cl.List(wait, &pods, client.InNamespace(ns), client.MatchingLabelsSelector{Selector: controlPlaneSelector})
		if err == nil && !slices.ContainsFunc(pods.Items, unfinishedPod) {
			return nil
		}
		if err := waitCtx(wait, 2*time.Second); err != nil {
			return fmt.Errorf("wait for felis-api and felis-operator to stop: %w", err)
		}
	}
}

// unfinishedPod leaves out ended pods, such as evicted ones, which stay listed after their Deployment is scaled to zero.
func unfinishedPod(p corev1.Pod) bool {
	return p.Status.Phase != corev1.PodFailed && p.Status.Phase != corev1.PodSucceeded
}

// tail keeps the last limit bytes of s, from a line start.
func tail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[len(s)-limit:]
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return "…\n" + s
}
