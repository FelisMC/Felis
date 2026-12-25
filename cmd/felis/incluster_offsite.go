package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var offsiteActions = []nodecontrol.Action{
	nodecontrol.ActionOffsiteSync, nodecontrol.ActionOffsiteList, nodecontrol.ActionOffsiteCheckKey, nodecontrol.ActionOffsiteTakeOver,
	nodecontrol.ActionOffsiteConfigure, nodecontrol.ActionOffsiteDisable, nodecontrol.ActionRestoreHost,
}

// These match the felis-offsite CronJob's pod and the felis-api-jobs admission policy.
const (
	offsiteSecret       = "felis-offsite"
	offsiteAccessKeyKey = "access-key"
	offsiteSecretKeyKey = "secret-key"
	offsiteKeyKey       = "key"
	rebuildAccount      = "felis-offsite-restore"
)

func offsiteJobName(verb, taskID string) string {
	return "felis-offsite-" + verb + "-" + strings.TrimPrefix(taskID, "k8s-")
}

func rebuildJobName(taskID string) string { return offsiteJobName("rebuild", taskID) }

func (c *inClusterNodeControl) offsiteTask(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	task, _ := nodecontrol.CurrentTask(ctx)
	switch req.Action {
	case nodecontrol.ActionOffsiteSync:
		if err := c.requireOffsite(ctx); err != nil {
			return err
		}
		stage("start")
		return c.startOffsiteSync(ctx, task.ID, out)
	case nodecontrol.ActionOffsiteList:
		return c.runOffsiteJob(ctx, "list", task.ID, out)
	case nodecontrol.ActionOffsiteCheckKey:
		return c.runOffsiteJob(ctx, "check-key", task.ID, out)
	case nodecontrol.ActionOffsiteTakeOver:
		stage("take_over")
		if err := c.runOffsiteJob(ctx, "take-over", task.ID, out); err != nil {
			return err
		}
		return c.startOffsiteSync(ctx, task.ID, out)
	case nodecontrol.ActionOffsiteConfigure:
		return c.configureOffsite(ctx, req, stage, out)
	case nodecontrol.ActionOffsiteDisable:
		return c.disableOffsite(ctx, stage, out)
	case nodecontrol.ActionRestoreHost:
		return c.rebuild(ctx, task.ID, req.Params, stage, out)
	}
	return fmt.Errorf("%s is not an off-site action", req.Action)
}

func (c *inClusterNodeControl) requireOffsite(ctx context.Context) error {
	cfg, _, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	if !cfg.Offsite.Enabled() {
		return errors.New("the off-site copy is not configured on this install")
	}
	return nil
}

var offsiteVerbArgs = map[string][]string{
	"list":      {"offsite", "list", "-config", dbJobConfig},
	"check-key": {"offsite", "check-key", "-config", dbJobConfig},
	"take-over": {"offsite", "take-over", "-config", dbJobConfig, "-yes", "-status-configmap", offsiteStatusConfigMap},
}

func (c *inClusterNodeControl) runOffsiteJob(ctx context.Context, verb, taskID string, out io.Writer) error {
	job, err := c.cronJobRun(ctx, c.offsiteCronJob, offsiteJobName(verb, taskID), offsiteVerbArgs[verb], "", 0)
	if err != nil {
		return err
	}
	return c.runJob(ctx, job, out)
}

// startOffsiteSync starts a pass of the felis-offsite CronJob now unless one runs already.
func (c *inClusterNodeControl) startOffsiteSync(ctx context.Context, taskID string, out io.Writer) error {
	running, err := c.runningOffsiteSync(ctx)
	if err != nil {
		return err
	}
	if running != "" {
		fmt.Fprintf(out, "off-site sync is already running (Job %s)\n", running)
		return nil
	}
	job, err := c.cronJobRun(ctx, c.offsiteCronJob, offsiteJobName("sync", taskID), nil, "", 0)
	if err != nil {
		return err
	}
	if err := c.cl.Create(ctx, job); err != nil {
		return fmt.Errorf("start Job %s: %w", job.Name, err)
	}
	fmt.Fprintf(out, "off-site sync started (Job %s); the off-site copy card shows its result once it ends\n", job.Name)
	return nil
}

func (c *inClusterNodeControl) runningOffsiteSync(ctx context.Context) (string, error) {
	var jobs batchv1.JobList
	if err := c.cl.List(ctx, &jobs, client.InNamespace(c.controlNS)); err != nil {
		return "", fmt.Errorf("list Jobs: %w", err)
	}
	for i := range jobs.Items {
		if j := &jobs.Items[i]; isOffsiteSync(j) && !maintenance.JobFinished(j) {
			return j.Name, nil
		}
	}
	return "", nil
}

func isOffsiteSync(j *batchv1.Job) bool {
	cs := j.Spec.Template.Spec.Containers
	return j.Spec.Template.Labels[platform.LabelComponent] == "offsite" &&
		len(cs) == 1 && len(cs[0].Args) >= 2 && cs[0].Args[0] == "offsite" && cs[0].Args[1] == "sync"
}

// configureOffsite checks the bucket with the new values, then writes [offsite], its credentials and the sealing key.
func (c *inClusterNodeControl) configureOffsite(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	p, s := req.Params, req.Secrets
	stage("check_bucket")
	keep := config.DefaultOffsiteDBKeep
	if v := p["dbKeep"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid dbKeep %q: must be a non-negative integer", v)
		}
		keep = n
	}
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	kept, err := c.offsiteSecretData(ctx)
	if err != nil {
		return err
	}
	data := maps.Clone(kept)
	if s["accessKey"] != "" && s["secretKey"] != "" {
		data[offsiteAccessKeyKey], data[offsiteSecretKeyKey] = []byte(s["accessKey"]), []byte(s["secretKey"])
	}
	if len(data[offsiteAccessKeyKey]) == 0 || len(data[offsiteSecretKeyKey]) == 0 {
		return errors.New("the bucket's access key and secret key are required")
	}
	generated := false
	switch key := strings.TrimSpace(s["key"]); {
	case key != "":
		data[offsiteKeyKey] = []byte(key)
	case len(data[offsiteKeyKey]) == 0:
		data[offsiteKeyKey] = []byte(offsite.NewKey())
		generated = true
	}
	target := config.OffsiteConfig{
		Endpoint: p["endpoint"], Region: p["region"], Bucket: p["bucket"], Prefix: p["prefix"], DBKeep: keep,
		AccessKeyRef: config.DefaultOffsiteAccessKeyEnv, SecretKeyRef: config.DefaultOffsiteSecretKeyEnv, KeyRef: config.DefaultOffsiteKeyEnv,
	}
	verdict, err := checkOffsiteTarget(ctx, target, data)
	if err != nil {
		return fmt.Errorf("the configuration is unchanged: %w", err)
	}
	fmt.Fprintln(out, verdict)

	stage("configure")
	if t := cfg.Offsite; t.Endpoint != target.Endpoint || t.Bucket != target.Bucket || t.Prefix != target.Prefix {
		running, err := c.runningOffsiteSync(ctx)
		if err != nil {
			return err
		}
		if running != "" {
			return fmt.Errorf("the configuration is unchanged: off-site sync Job %s is still running and records its copies for the current bucket; "+
				"save the change again once it has ended, or end it on the host with: sudo k3s kubectl -n %s delete job %s", running, c.controlNS, running)
		}
		n, err := offsite.PGCatalog{DB: c.db}.ForgetCopies(ctx)
		if err != nil {
			return fmt.Errorf("mark the world archives for a copy to the new bucket: %w", err)
		}
		fmt.Fprintf(out, "%d world archives wait for a copy to this bucket\n", n)
	}
	if err := c.keepOffsiteSecret(ctx, data); err != nil {
		return fmt.Errorf("keep the off-site credentials in Secret %s: %w", offsiteSecret, err)
	}
	cfg.Offsite = target
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return errors.Join(err, c.keepOffsiteSecret(ctx, kept))
	}
	fmt.Fprintln(out, "[offsite] written to the install's configuration")
	if generated {
		fmt.Fprintln(out, "generated an encryption key; keep a copy of it away from this install (the off-site copy card shows it)")
	}
	return nil
}

func checkOffsiteTarget(ctx context.Context, target config.OffsiteConfig, data map[string][]byte) (string, error) {
	env, err := openOffsite(target, string(data[offsiteAccessKeyKey]), string(data[offsiteSecretKeyKey]), string(data[offsiteKeyKey]))
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := env.bucket.Check(ctx); err != nil {
		return "", err
	}
	verdict, err := keyVerdict(ctx, env.bucket, env.key)
	if err != nil {
		return "", err
	}
	return verdict, offsite.ProbeWrite(ctx, env.bucket)
}

func (c *inClusterNodeControl) offsiteSecretData(ctx context.Context) (map[string][]byte, error) {
	var sec corev1.Secret
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: offsiteSecret}, &sec)
	if apierrors.IsNotFound(err) {
		return map[string][]byte{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Secret %s: %w", offsiteSecret, err)
	}
	if sec.Data == nil {
		return map[string][]byte{}, nil
	}
	return sec.Data, nil
}

func (c *inClusterNodeControl) keepOffsiteSecret(ctx context.Context, data map[string][]byte) error {
	var sec corev1.Secret
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: offsiteSecret}, &sec)
	if apierrors.IsNotFound(err) {
		return c.cl.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: c.controlNS, Name: offsiteSecret},
			Type:       corev1.SecretTypeOpaque,
			Data:       data,
		})
	}
	if err != nil {
		return err
	}
	sec.Data = data
	return c.cl.Update(ctx, &sec)
}

// disableOffsite drops [offsite]; Secret felis-offsite stays, since it holds the key the copies already in the bucket are sealed with.
func (c *inClusterNodeControl) disableOffsite(ctx context.Context, stage func(string), out io.Writer) error {
	stage("configure")
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	cfg.Offsite = config.OffsiteConfig{}
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "[offsite] removed; the key stays in Secret %s\n", offsiteSecret)
	return nil
}

// rebuild starts the restore-host Job, which restarts felis-api on the way and so records its outcome in the kept task.
func (c *inClusterNodeControl) rebuild(ctx context.Context, taskID string, p map[string]string, stage func(string), out io.Writer) error {
	if err := c.requireOffsite(ctx); err != nil {
		return err
	}
	job, err := c.rebuildJob(ctx, taskID, p)
	if err != nil {
		return err
	}
	stage("rebuild")
	if err := c.keepNow(ctx); err != nil {
		return fmt.Errorf("keep the task across the restart the rebuild brings: %w", err)
	}
	if err := c.cl.Create(ctx, job); err != nil {
		return fmt.Errorf("start Job %s: %w", job.Name, err)
	}
	fmt.Fprintf(out, "Job %s rebuilds this install from the off-site copy; felis-api restarts while the database is restored.\n", job.Name)
	return c.awaitKeptJob(ctx, taskID, job.Name, out)
}

// mirrorRebuiltTools copies the build tools into the registry, since the off-site copy leaves them out.
func (c *inClusterNodeControl) mirrorRebuiltTools(ctx context.Context, out io.Writer) {
	enabled, err := effectiveCustomImages(ctx, c.cfg, podDBWindow)
	if err == nil && !enabled {
		return
	}
	if err == nil {
		err = c.startBuildToolsMirror(ctx)
	}
	if err != nil {
		fmt.Fprintf(out, "custom images: the copy of the build tools did not start, and the nightly copy brings them: %v\n", err)
		return
	}
	fmt.Fprintln(out, "custom images: a Job is copying the build tools into the registry")
}

// rebuildJob runs restore-host as felis-offsite-restore; the felis-api-jobs policy admits its flags only in this order.
func (c *inClusterNodeControl) rebuildJob(ctx context.Context, taskID string, p map[string]string) (*batchv1.Job, error) {
	args := []string{"restore-host", "-cluster", "-config", dbJobConfig, "-yes", "-task", taskID}
	if b := p["bundle"]; b != "" {
		args = append(args, "-bundle", b)
	}
	if p["takeOver"] == "true" {
		args = append(args, "-take-over")
	}
	if p["force"] == "true" {
		args = append(args, "-force")
	}
	return c.cronJobRun(ctx, c.offsiteCronJob, rebuildJobName(taskID), args, rebuildAccount, 0)
}

func (c *inClusterNodeControl) OffsiteKey(ctx context.Context) (string, error) {
	data, err := c.offsiteSecretData(ctx)
	if err != nil {
		return "", err
	}
	if len(data[offsiteKeyKey]) == 0 {
		return "", nodecontrol.ErrNotFound
	}
	return string(data[offsiteKeyKey]), nil
}

func (c *inClusterNodeControl) offsiteOverview(ctx context.Context, o config.OffsiteConfig) hostOffsite {
	out := hostOffsite{Configured: o.Enabled(), Endpoint: o.Endpoint, Bucket: o.Bucket, Region: o.Region, Prefix: o.Prefix, DBKeep: o.DBKeep}
	data, err := c.offsiteSecretData(ctx)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.KeyKept = len(data[offsiteKeyKey]) > 0
	if !o.Enabled() {
		return out
	}
	running, err := c.runningOffsiteSync(ctx)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Syncing = running != ""
	st, err := readOffsiteStatusConfigMap(ctx, c.cl, client.ObjectKey{Namespace: c.controlNS, Name: offsiteStatusConfigMap})
	switch {
	case err != nil:
		out.Error = err.Error()
	case st.At(o.Endpoint, o.Bucket, o.Prefix):
		out.Status = st
	}
	return out
}
