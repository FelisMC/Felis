package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/operator"
	"felis.lolicon.best/internal/platform"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Request backups through the internal API, which owns Job configuration.

// backupNowOutcome is printed again after the TUI's alternate screen closes.
type backupNowOutcome struct {
	name   string
	status string // "backing_up" on success
}

// Distinguish transport failure from API rejection in recovery output.
func requestBackup(ctx context.Context, hc *http.Client, baseURL, token, name, osUser string) (backupNowOutcome, error) {
	body, _ := json.Marshal(map[string]string{"os_user": osUser})
	url := baseURL + "/api/v1/internal/servers/" + name + "/backup"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return backupNowOutcome{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return backupNowOutcome{}, fmt.Errorf("%w: %w", errBackupAPIUnreachable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted {
		return backupNowOutcome{name: name, status: "backing_up"}, nil
	}
	return backupNowOutcome{}, backupErrorFromResponse(resp)
}

// Prefer known error codes, then the API message, then HTTP status when explaining backup rejection.
func backupErrorFromResponse(resp *http.Response) error {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	_ = json.Unmarshal(raw, &e)

	switch resp.StatusCode {
	case http.StatusConflict:
		if e.Error.Code == "node_operation_busy" {
			return fmt.Errorf("felis-api: %w", errNodeTaskRunning)
		}
		// Several refusals share 409, told apart by the API's text; one without text is the stopped gate.
		if e.Error.Code == "" || (e.Error.Code == "not_stopped" && e.Error.Message == "") {
			return fmt.Errorf("the server is starting or stopping — back it up once it is running or stopped")
		}
	case http.StatusServiceUnavailable:
		switch e.Error.Code {
		case "live_backup_console":
			return fmt.Errorf("the server did not answer over its console (RCON), so it could not be backed up while running: try again, or stop it first")
		case "", "backup_unavailable":
			return fmt.Errorf("the backup subsystem is not configured on felis-api (FELIS_IMAGE / FELIS_BACKUP_PVC unset)")
		}
	case http.StatusNotFound:
		return fmt.Errorf("no such server")
	}
	if e.Error.Message != "" {
		return fmt.Errorf("felis-api: %s", e.Error.Message)
	}
	return fmt.Errorf("felis-api returned HTTP %d", resp.StatusCode)
}

// backupRequestTimeout covers the world flush of a running server, which takes up to two minutes.
const backupRequestTimeout = 3 * time.Minute

// performBackupNow asks the felis-api whose container this console runs in.
func performBackupNow(ctx context.Context, name, osUser string) (backupNowOutcome, error) {
	token, err := podOpsToken()
	if err != nil {
		return backupNowOutcome{}, err
	}
	hc := &http.Client{Timeout: backupRequestTimeout}
	return requestBackup(ctx, hc, podInternalURL, token, name, osUser)
}

// backupPickable excludes system servers, which have no servers-table row for the backup route to accept.
func backupPickable(servers []haltableServer) []haltableServer {
	out := make([]haltableServer, 0, len(servers))
	for _, s := range servers {
		if !s.system {
			out = append(out, s)
		}
	}
	return out
}

// clusterBackupNowRun reads the servers and their Jobs from the cluster; the caller supplies halt and request.
func clusterBackupNowRun(cl client.Client, ns string, stdout, stderr io.Writer) *backupNowRun {
	jobs := api.NewK8sJobStatus(cl, ns)
	return &backupNowRun{
		out:  stdout,
		errw: stderr,
		ns:   ns,
		list: func(ctx context.Context) ([]backupNowWorld, error) { return listBackupNowWorlds(ctx, cl, ns) },
		stopped: func(ctx context.Context, name string) (bool, error) {
			var ms v1alpha1.MinecraftServer
			if err := cl.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &ms); err != nil {
				return false, err
			}
			return backupNowStopped(ctx, cl, &ms)
		},
		jobs: jobs.LatestJobs,
	}
}

func waitCtx(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type backupNowWorld struct {
	name     string
	phase    string // the observed phase, or the desired state before the operator reconciled it
	stopped  bool   // the backup route's stopped gate admits it
	live     bool   // up and ready: the backup route backs it up while it runs
	hasWorld bool   // its world volume exists
}

// Exclude system servers because the backup route requires a business-database row.
func listBackupNowWorlds(ctx context.Context, cl client.Client, namespace string) ([]backupNowWorld, error) {
	var list v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var out []backupNowWorld
	for i := range list.Items {
		ms := &list.Items[i]
		if isSystemServer(ms.Name) {
			continue
		}
		stopped, err := backupNowStopped(ctx, cl, ms)
		if err != nil {
			return nil, err
		}
		var pvc corev1.PersistentVolumeClaim
		err = cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ms.WorldPVC()}, &pvc)
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("look up the world volume of %s: %w", ms.Name, err)
		}
		phase := string(ms.Status.Phase)
		if phase == "" {
			phase = string(ms.Spec.DesiredState)
		}
		live := ms.Spec.DesiredState == v1alpha1.DesiredRunning && ms.Status.Ready && ms.Status.Phase == v1alpha1.PhaseRunning
		out = append(out, backupNowWorld{name: ms.Name, phase: phase, stopped: stopped, live: live, hasWorld: err == nil})
	}
	return out, nil
}

// backupNowStopped must match the stopped gate of the backup route: api.enqueueBackup and K8sCluster.AcquireMaintenance together.
func backupNowStopped(ctx context.Context, cl client.Client, ms *v1alpha1.MinecraftServer) (bool, error) {
	if ms.Frozen() {
		return true, nil
	}
	if ms.Spec.DesiredState != v1alpha1.DesiredStopped || ms.Status.Ready || ms.Status.Phase != v1alpha1.PhaseStopped {
		return false, nil
	}
	var pods corev1.PodList
	if err := cl.List(ctx, &pods, client.InNamespace(ms.Namespace), client.MatchingLabels{
		v1alpha1.LabelServer: ms.Name, v1alpha1.LabelComponent: operator.ComponentValue,
	}); err != nil {
		return false, fmt.Errorf("look up the pod of %s: %w", ms.Name, err)
	}
	return len(pods.Items) == 0, nil
}

// errBackupAPIUnreachable ends the whole run, since every later world would fail the same way after being stopped for nothing.
var errBackupAPIUnreachable = errors.New("felis-api unreachable (a backup needs it alive)")

// errNodeTaskRunning is felis-api's refusal while a node task such as a fence runs.
var errNodeTaskRunning = errors.New("node maintenance is in progress")

// The backup Job's own deadline ends a hung Job, so polling needs no cap of its own.
const (
	backupNowPoll      = 2 * time.Second
	backupNowStopWait  = 10 * time.Minute
	backupNowJobAppear = time.Minute
	backupNowNodeTask  = 2 * time.Minute // how long a node task such as a fence may hold a backup back
)

// kubeOutage is how long a backup or a restore waits for a Kubernetes API that does not answer.
const kubeOutage = 5 * time.Minute

// backupNowRun backs up the user servers of ns one at a time.
type backupNowRun struct {
	out, errw io.Writer
	ns        string // where the servers and their Jobs live, for the kubectl hints
	list      func(ctx context.Context) ([]backupNowWorld, error)
	stopped   func(ctx context.Context, name string) (bool, error)
	halt      func(ctx context.Context, name string) error
	request   func(ctx context.Context, name string) error
	jobs      func(ctx context.Context, name string) ([]api.AsyncJob, error)
}

// pickBackupNowWorlds keeps the order of names; an empty names keeps every world, and gone lists the names without a server.
func pickBackupNowWorlds(worlds []backupNowWorld, names []string) (picked []backupNowWorld, gone []string, err error) {
	if len(names) == 0 {
		return worlds, nil, nil
	}
	byName := make(map[string]backupNowWorld, len(worlds))
	for _, w := range worlds {
		byName[w.name] = w
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		w, ok := byName[n]
		switch {
		case ok:
			picked = append(picked, w)
		case isSystemServer(n):
			return nil, nil, fmt.Errorf("%s is a system server: its world is rebuilt by felis setup and has no backups", n)
		default:
			gone = append(gone, n)
		}
	}
	return picked, gone, nil
}

// backupNowAction is what the plan does with a world.
func backupNowAction(w backupNowWorld, stop bool) string {
	switch {
	case w.stopped && !w.hasWorld:
		return "skip: no world volume (never started, nothing to save)"
	case w.stopped:
		return "back up"
	case stop:
		return "stop, then back up"
	case w.live:
		return "back up while it runs (saving pauses for the copy)"
	default:
		return "skip: starting or stopping (back it up again later, or stop it first)"
	}
}

func (r *backupNowRun) run(ctx context.Context, names []string, stop bool) int {
	all, err := r.list(ctx)
	if err != nil {
		fmt.Fprintf(r.errw, "list the servers: %v\n", err)
		return 1
	}
	worlds, gone, err := pickBackupNowWorlds(all, names)
	if err != nil {
		fmt.Fprintln(r.errw, err)
		return 2
	}
	if len(worlds) == 0 && len(gone) == 0 {
		fmt.Fprintln(r.out, "There are no user servers.")
		return 0
	}

	// Stopped worlds go first so an unreachable felis-api shows before any server is stopped.
	sort.SliceStable(worlds, func(i, j int) bool { return worlds[i].stopped && !worlds[j].stopped })
	r.printPlan(worlds, stop)
	code := r.executeWorlds(ctx, worlds, stop)
	if len(gone) == 0 {
		return code
	}
	fmt.Fprintf(r.out, "No longer on the platform, so not backed up: %s.\n", strings.Join(gone, ", "))
	return 1
}

func (r *backupNowRun) printPlan(worlds []backupNowWorld, stop bool) {
	width := 0
	for _, w := range worlds {
		width = max(width, len(w.name))
	}
	fmt.Fprintf(r.out, "%d server(s), backed up one at a time:\n", len(worlds))
	stopping, work := false, 0
	for _, w := range worlds {
		fmt.Fprintf(r.out, "  %-*s  %-8s  %s\n", width, w.name, w.phase, backupNowAction(w, stop))
		stopping = stopping || (!w.stopped && stop)
		if (w.stopped && w.hasWorld) || (!w.stopped && (stop || w.live)) {
			work++
		}
	}
	if work > 0 {
		fmt.Fprintln(r.out, "Each archive is a manual backup: a server that already holds [archive] manual_keep of them loses its oldest.")
	}
	if stopping {
		fmt.Fprintln(r.out, "Stopping disconnects the players on those servers, and they stay stopped afterwards.")
	}
}

func (r *backupNowRun) executeWorlds(ctx context.Context, worlds []backupNowWorld, stop bool) int {
	var done, failed, busy, empty int
	var leftStopped []string
	for _, w := range worlds {
		if ctx.Err() != nil {
			break
		}
		switch {
		case w.stopped && !w.hasWorld:
			empty++
			continue
		case !w.stopped && !stop && !w.live:
			busy++
			continue
		}
		if !w.stopped && stop {
			halted, err := r.stopWorld(ctx, w.name)
			if halted {
				leftStopped = append(leftStopped, w.name)
			}
			if err != nil {
				fmt.Fprintf(r.out, "  %s: failed: %v\n", w.name, err)
				failed++
				continue
			}
		}
		err := r.backUp(ctx, w.name)
		if errors.Is(err, errBackupAPIUnreachable) {
			fmt.Fprintf(r.out, "  %s: failed: %v\n", w.name, err)
			fmt.Fprintf(r.out, "Stopped: nothing more can be backed up until felis-api answers (sudo k3s kubectl -n %s get pods).\n", platform.ControlNamespace())
			failed++
			break
		}
		if err != nil {
			fmt.Fprintf(r.out, "  %s: failed: %v\n", w.name, err)
			failed++
			continue
		}
		done++
	}
	return r.printSummary(done, failed, busy, empty, leftStopped, ctx.Err() != nil)
}

func (r *backupNowRun) printSummary(done, failed, busy, empty int, leftStopped []string, interrupted bool) int {
	if interrupted {
		fmt.Fprintln(r.out, "Interrupted: a backup Job already started runs to its end.")
	}
	parts := []string{fmt.Sprintf("%d backed up", done)}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if busy > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped (starting or stopping)", busy))
	}
	if empty > 0 {
		parts = append(parts, fmt.Sprintf("%d without a world", empty))
	}
	fmt.Fprintf(r.out, "%s.\n", strings.Join(parts, ", "))
	if len(leftStopped) > 0 {
		fmt.Fprintf(r.out, "Left stopped: %s. Start them from the panel when you are done.\n", strings.Join(leftStopped, ", "))
	}
	if failed > 0 || busy > 0 || interrupted {
		return 1
	}
	return 0
}

// stopWorld waits until the backup route would admit the server; halted stays true when the stop outlasts the wait.
func (r *backupNowRun) stopWorld(ctx context.Context, name string) (halted bool, err error) {
	fmt.Fprintf(r.out, "  %s: stopping\n", name)
	if err := r.halt(ctx, name); err != nil {
		return false, err
	}
	start := time.Now()
	for {
		ok, err := r.stopped(ctx, name)
		if apierrors.IsNotFound(err) || err != nil && time.Since(start) >= backupNowStopWait {
			return true, err
		}
		if ok {
			fmt.Fprintf(r.out, "  %s: stopped after %s\n", name, time.Since(start).Round(time.Second))
			return true, nil
		}
		if time.Since(start) >= backupNowStopWait {
			return true, fmt.Errorf("did not stop within %s (sudo k3s kubectl -n %s describe minecraftserver %s)", backupNowStopWait, r.ns, name)
		}
		if err := waitCtx(ctx, backupNowPoll); err != nil {
			return true, err
		}
	}
}

// listJobs repeats a failed reading for up to kubeOutage, since the Kubernetes API may be restarting.
func (r *backupNowRun) listJobs(ctx context.Context, name string) ([]api.AsyncJob, error) {
	start := time.Now()
	for {
		jobs, err := r.jobs(ctx, name)
		if err == nil || time.Since(start) >= kubeOutage {
			return jobs, err
		}
		if err := waitCtx(ctx, backupNowPoll); err != nil {
			return nil, err
		}
	}
}

// requestWhenFree repeats a request that felis-api refused because a node task was running.
func (r *backupNowRun) requestWhenFree(ctx context.Context, name string) error {
	start := time.Now()
	for {
		err := r.request(ctx, name)
		if !errors.Is(err, errNodeTaskRunning) || time.Since(start) >= backupNowNodeTask {
			return err
		}
		if err := waitCtx(ctx, backupNowPoll); err != nil {
			return err
		}
	}
}

// backUp follows the server's Job that did not exist before the request.
func (r *backupNowRun) backUp(ctx context.Context, name string) error {
	before, err := r.listJobs(ctx, name)
	if err != nil {
		return fmt.Errorf("list its backup Jobs: %w", err)
	}
	known := make(map[string]bool, len(before))
	for _, j := range before {
		known[j.Name] = true
	}
	if err := r.requestWhenFree(ctx, name); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "  %s: backing up\n", name)
	start := time.Now()
	seen := ""
	for {
		jobs, err := r.listJobs(ctx, name)
		if err != nil {
			return fmt.Errorf("list its backup Jobs: %w", err)
		}
		var job *api.AsyncJob
		for i := range jobs {
			if jobs[i].Kind == "backup" && (jobs[i].Name == seen || seen == "" && !known[jobs[i].Name]) {
				job = &jobs[i]
				break
			}
		}
		switch {
		case job == nil && seen != "":
			return fmt.Errorf("its backup Job %s was deleted before it finished", seen)
		case job == nil && time.Since(start) >= backupNowJobAppear:
			return fmt.Errorf("felis-api accepted the backup, but no backup Job appeared within %s (sudo k3s kubectl -n %s get jobs)", backupNowJobAppear, r.ns)
		case job != nil && job.State == "succeeded":
			fmt.Fprintf(r.out, "  %s: archived in %s\n", name, time.Since(start).Round(time.Second))
			return nil
		case job != nil && job.State == "failed":
			msg := job.Message
			if msg == "" {
				msg = "the backup Job failed"
			}
			return fmt.Errorf("%s (sudo k3s kubectl -n %s logs job/%s)", msg, r.ns, job.Name)
		case job != nil:
			seen = job.Name
		}
		if err := waitCtx(ctx, backupNowPoll); err != nil {
			return err
		}
	}
}
