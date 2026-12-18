package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"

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
		return c.configureOffsite(ctx, task.ID, req, stage, out)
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

// runOffsiteJob runs the verb in a Job of the felis-offsite CronJob's pod and copies its log.
func (c *inClusterNodeControl) runOffsiteJob(ctx context.Context, verb, taskID string, out io.Writer) error {
	job, err := c.cronJobRun(ctx, c.offsiteCronJob, offsiteJobName(verb, taskID), offsiteVerbArgs[verb], "", 0)
	if err != nil {
		return err
	}
	return c.runJob(ctx, job, out)
}

// startOffsiteSync starts a pass of the felis-offsite CronJob now unless one runs already.
func (c *inClusterNodeControl) startOffsiteSync(ctx context.Context, taskID string, out io.Writer) error {
	var jobs batchv1.JobList
	if err := c.cl.List(ctx, &jobs, client.InNamespace(c.controlNS)); err != nil {
		return fmt.Errorf("list Jobs: %w", err)
	}
	for i := range jobs.Items {
		if j := &jobs.Items[i]; isOffsiteSync(j) && !maintenance.JobFinished(j) {
			fmt.Fprintf(out, "off-site sync is already running (Job %s)\n", j.Name)
			return nil
		}
	}
	job, err := c.cronJobRun(ctx, c.offsiteCronJob, offsiteJobName("sync", taskID), nil, "", 0)
	if err != nil {
		return err
	}
	if err := c.cl.Create(ctx, job); err != nil {
		return fmt.Errorf("start Job %s: %w", job.Name, err)
	}
	fmt.Fprintf(out, "off-site sync started (Job %s)\n", job.Name)
	return nil
}

func isOffsiteSync(j *batchv1.Job) bool {
	cs := j.Spec.Template.Spec.Containers
	return j.Spec.Template.Labels[platform.LabelComponent] == "offsite" &&
		len(cs) == 1 && len(cs[0].Args) >= 2 && cs[0].Args[0] == "offsite" && cs[0].Args[1] == "sync"
}

// configureOffsite writes [offsite] and its credentials, keeps the sealing key, and checks the bucket.
func (c *inClusterNodeControl) configureOffsite(ctx context.Context, taskID string, req nodecontrol.Request, stage func(string), out io.Writer) error {
	p, s := req.Params, req.Secrets
	stage("configure")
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
	switch key := strings.TrimSpace(s["key"]); {
	case key != "":
		if _, err := offsite.ParseKey(key); err != nil {
			return err
		}
		if err := c.keyReplaceable(ctx, string(kept[offsiteKeyKey]), key); err != nil {
			return err
		}
		data[offsiteKeyKey] = []byte(key)
	case len(data[offsiteKeyKey]) == 0:
		generated, err := offsite.NewKey()
		if err != nil {
			return err
		}
		data[offsiteKeyKey] = []byte(generated)
		fmt.Fprintln(out, "generated an encryption key; keep a copy of it away from this install (the off-site copy card shows it)")
	}
	if err := c.keepOffsiteSecret(ctx, data); err != nil {
		return fmt.Errorf("keep the off-site credentials in Secret %s: %w", offsiteSecret, err)
	}
	cfg.Offsite = config.OffsiteConfig{
		Endpoint: p["endpoint"], Region: p["region"], Bucket: p["bucket"], Prefix: p["prefix"], DBKeep: keep,
		AccessKeyRef: config.DefaultOffsiteAccessKeyEnv, SecretKeyRef: config.DefaultOffsiteSecretKeyEnv, KeyRef: config.DefaultOffsiteKeyEnv,
	}
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return err
	}
	fmt.Fprintln(out, "[offsite] written to the install's configuration")
	stage("check_bucket")
	return c.runOffsiteJob(ctx, "check-key", taskID, out)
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

// keyReplaceable refuses another key once a sync has sealed this install's copies with the kept one.
func (c *inClusterNodeControl) keyReplaceable(ctx context.Context, kept, given string) error {
	if kept == "" || kept == given {
		return nil
	}
	old, err := offsite.ParseKey(kept)
	if err != nil {
		return fmt.Errorf("the kept off-site key is unreadable: %w", err)
	}
	st, err := readOffsiteStatusConfigMap(ctx, c.cl, client.ObjectKey{Namespace: c.controlNS, Name: offsiteStatusConfigMap})
	if err != nil {
		return err
	}
	if st != nil && !st.LastSuccess.IsZero() && st.KeyID == offsite.KeyID(old) {
		return fmt.Errorf("this install's copies in the bucket are sealed with the key it keeps (key id %s), so another key does not replace it", st.KeyID)
	}
	return nil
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
		return "", errors.New("no off-site key is kept on this install")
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
	st, err := readOffsiteStatusConfigMap(ctx, c.cl, client.ObjectKey{Namespace: c.controlNS, Name: offsiteStatusConfigMap})
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Status = st
	}
	return out
}
