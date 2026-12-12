package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// clusterRestoreDir keeps the fetched bundle and the progress record on the database backup volume, where a later Job resumes them.
const clusterRestoreDir = dbJobDir + "/restore-host"

// restoreHostCluster is the rebuild Job the panel starts on a Helm install; it records the outcome in the panel's task and always starts the control plane again.
func restoreHostCluster(cfgPath, taskID string, o restoreOptions, stdout, stderr io.Writer) int {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis restore-host: %v\n", err)
		return 1
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		fmt.Fprintf(stderr, "felis restore-host: %v\n", err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "felis restore-host: %v\n", err)
		return 1
	}
	ns := podNamespace()
	tasks := clusterTasks{cl: cl, ns: ns}
	ctx, cancel := signalTimeout(12 * time.Hour)
	defer cancel()
	t, err := tasks.get(ctx, taskID)
	if err != nil {
		fmt.Fprintf(stderr, "felis restore-host: read task %s: %v\n", taskID, err)
		return 1
	}
	if t.State == nodecontrol.TaskStateRunning {
		var log bytes.Buffer
		out := io.MultiWriter(stdout, &log)
		r := &clusterRestoreRunner{exe: exe, cfg: cfg, cfgPath: cfgPath, cl: cl, ns: ns, stdout: out, stderr: out}
		runErr := r.run(ctx, o)
		if runErr != nil {
			fmt.Fprintf(out, "felis restore-host: %v\n", runErr)
		}
		record, cancelRecord := context.WithTimeout(context.Background(), time.Minute)
		defer cancelRecord()
		// A failed record leaves the task running for felis-api to settle.
		if err := tasks.finish(record, taskID, runErr, tail(log.String(), keptTaskLogLimit)); err != nil {
			fmt.Fprintf(stderr, "felis restore-host: record the outcome in task %s: %v\n", taskID, err)
		}
	}
	start, cancelStart := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelStart()
	if err := scaleClusterControlPlane(start, cl, ns, 1, stdout); err != nil {
		fmt.Fprintf(stderr, "felis restore-host: %v\n", err)
		return 1
	}
	return 0
}

// clusterRestoreRunner carries the rebuild out from a pod, through the cluster's API and services.
type clusterRestoreRunner struct {
	exe            string
	cfg            *config.Config
	cfgPath        string
	cl             client.Client
	ns             string
	stdout, stderr io.Writer
}

func (c *clusterRestoreRunner) run(ctx context.Context, o restoreOptions) error {
	if !c.cfg.Offsite.Enabled() {
		return errors.New("this install has no off-site bucket; set it on the off-site copy card with the old install's bucket and key first")
	}
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	st, err := loadRestoreState(o.dir)
	if err != nil {
		return err
	}
	err = runRestoreHost(ctx, c, o, st, c.stdout)
	printRestoreSummary(c.stdout, st, c.cfg.Server.RootDomain, o.takeOver, true)
	return err
}

func (c *clusterRestoreRunner) felis(ctx context.Context, args ...string) error {
	if len(args) >= 2 && args[0] == "offsite" {
		flags, skip := c.offsiteFlags(args[1])
		if skip != "" {
			fmt.Fprintf(c.stdout, "felis restore-host: %s\n", skip)
			return nil
		}
		args = slices.Concat(args[:2], flags, args[2:])
	}
	cmd := exec.CommandContext(ctx, c.exe, args...)
	cmd.Stdout, cmd.Stderr = c.stdout, c.stderr
	return cmd.Run()
}

// offsiteFlags point an offsite verb at this install's services; skip says why the verb has nothing to do here.
func (c *clusterRestoreRunner) offsiteFlags(verb string) (flags []string, skip string) {
	switch verb {
	case "fetch-worlds":
		url := os.Getenv("FELIS_ARCHIVE_URL")
		if url == "" {
			return nil, "this install runs no archive service, so the world archives stay in the bucket"
		}
		return []string{"-archive-url", url}, ""
	case "fetch-uploads":
		if !isLocalUploadsPath(c.cfg.Registry.UserUploadsContext) {
			return nil, "this install keeps no uploads volume, so the uploads copy stays in the bucket"
		}
		return []string{"-uploads-dir", c.cfg.Registry.UserUploadsContext}, ""
	case "take-over":
		return []string{"-status-configmap", offsiteStatusConfigMap}, ""
	}
	return nil, ""
}

func (c *clusterRestoreRunner) restoreDatabase(ctx context.Context, bundle string) error {
	err := restoreClusterDatabase(ctx, c.cl, c.ns, c.cfgPath, bundle, filepath.Dir(bundle), true, c.stdout)
	if serr := scaleClusterControlPlane(ctx, c.cl, c.ns, 1, c.stdout); err == nil {
		err = serr
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(c.stdout, "felis-api brings the schema up to date as it starts")
	return waitDeploymentReady(ctx, c.cl, c.ns, platform.SAAPI, 10*time.Minute)
}

func (c *clusterRestoreRunner) applyServers(ctx context.Context, list []byte) error {
	var parsed struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(list, &parsed); err != nil {
		return err
	}
	for _, it := range parsed.Items {
		obj := &unstructured.Unstructured{Object: it}
		obj.SetNamespace(c.cfg.K8s.Namespace)
		if err := c.cl.Patch(ctx, obj, client.Apply, client.FieldOwner("felis-restore-host"), client.ForceOwnership); err != nil {
			return fmt.Errorf("create server %s: %w", obj.GetName(), err)
		}
	}
	return nil
}

func (c *clusterRestoreRunner) systemServers(context.Context) error {
	fmt.Fprintln(c.stdout, "felis-api creates them as it starts")
	return nil
}

func (c *clusterRestoreRunner) serverCount(ctx context.Context) (int, error) {
	return countServers(ctx, c.cfg.Database.URL)
}

func (c *clusterRestoreRunner) restoreWorld(ctx context.Context, server string) (string, error) {
	token := os.Getenv("FELIS_OPS_TOKEN")
	if token == "" {
		return "", errors.New("FELIS_OPS_TOKEN is empty, so the API cannot be asked to restore")
	}
	return restoreServerWorld(ctx, c.cl, platform.InternalAPIBaseURL(c.ns), token, c.cfg.K8s.Namespace, server)
}

// waitDeploymentReady waits until the Deployment has a ready pod of its current spec.
func waitDeploymentReady(ctx context.Context, cl client.Client, ns, name string, limit time.Duration) error {
	wait, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		var d appsv1.Deployment
		if err := cl.Get(wait, client.ObjectKey{Namespace: ns, Name: name}, &d); err == nil &&
			d.Status.ObservedGeneration >= d.Generation && d.Status.ReadyReplicas > 0 && d.Status.UpdatedReplicas > 0 {
			return nil
		}
		if err := waitCtx(wait, 3*time.Second); err != nil {
			return fmt.Errorf("%s did not become ready within %s", name, limit)
		}
	}
}
