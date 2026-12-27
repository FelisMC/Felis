package fileedit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// pollInterval uses Pod lists because the API has pods:list but no pods:watch grant.
const pollInterval = 150 * time.Millisecond

const maxLogBytes = 12 << 20

const (
	defaultMaxAsyncPerServer = 1
	defaultMaxAsyncGlobal    = 4
	defaultMaxSyncPerServer  = 2
	defaultMaxSyncGlobal     = 4
	syncWait                 = 10 * time.Second
	deleteJobTimeout         = 5 * time.Second
	// logWait bounds how long the unreadable log of an ended pod is asked for again.
	logWait = 10 * time.Second
)

// K8sRunner gives file Jobs no Kubernetes credentials.
type K8sRunner struct {
	cs      kubernetes.Interface
	Browser *Browser
	// Admit is asked right before the Job of a write is created, because a backup or restore may have started since the request was checked.
	Admit             func(ctx context.Context, server string) error
	MaxAsyncPerServer int
	MaxAsyncGlobal    int
	MaxSyncPerServer  int
	MaxSyncGlobal     int
	asyncMu           sync.Mutex
	syncMu            sync.Mutex
	syncGlobal        int
	syncByServer      map[string]int
}

func NewK8sRunner(cs kubernetes.Interface) *K8sRunner {
	return &K8sRunner{cs: cs}
}

func (k *K8sRunner) acquireSync(server string) bool {
	maxPerServer := k.MaxSyncPerServer
	if maxPerServer <= 0 {
		maxPerServer = defaultMaxSyncPerServer
	}
	maxGlobal := k.MaxSyncGlobal
	if maxGlobal <= 0 {
		maxGlobal = defaultMaxSyncGlobal
	}
	k.syncMu.Lock()
	defer k.syncMu.Unlock()
	if k.syncGlobal >= maxGlobal || k.syncByServer[server] >= maxPerServer {
		return false
	}
	if k.syncByServer == nil {
		k.syncByServer = map[string]int{}
	}
	k.syncGlobal++
	k.syncByServer[server]++
	return true
}

// waitSync takes a synchronous slot, waiting up to syncWait for one to be freed.
func (k *K8sRunner) waitSync(ctx context.Context, server string) error {
	giveUp := time.NewTimer(syncWait)
	defer giveUp.Stop()
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for !k.acquireSync(server) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-giveUp.C:
			return ErrTooManyJobs
		case <-poll.C:
		}
	}
	return nil
}

func (k *K8sRunner) releaseSync(server string) {
	k.syncMu.Lock()
	defer k.syncMu.Unlock()
	if k.syncGlobal > 0 {
		k.syncGlobal--
	}
	if n := k.syncByServer[server]; n <= 1 {
		delete(k.syncByServer, server)
	} else {
		k.syncByServer[server] = n - 1
	}
}

func (k *K8sRunner) deleteJob(namespace, name string) {
	delCtx, cancel := context.WithTimeout(context.Background(), deleteJobTimeout)
	defer cancel()
	policy := metav1.DeletePropagationBackground
	_ = k.cs.BatchV1().Jobs(namespace).Delete(delCtx, name, metav1.DeleteOptions{PropagationPolicy: &policy})
}

// Run may stream reads early but waits for mutation termination to preserve world-lock ordering; create collisions remain errors.
func (k *K8sRunner) Run(ctx context.Context, p JobParams) ([]byte, error) {
	if k.Browser != nil && !mutates(p.Op) && p.Op != OpDiskUsage {
		payload, err := k.Browser.Run(ctx, p, k.startBrowser)
		// Use bounded one-shot reads when reusable browser workers are at capacity.
		if !errors.Is(err, errBrowserFull) {
			return payload, err
		}
	}
	if p.Op != OpDiskUsage {
		if err := k.waitSync(ctx, p.Server); err != nil {
			return nil, err
		}
		defer k.releaseSync(p.Server)
	}
	job, err := k.createJob(ctx, p)
	if err != nil {
		return nil, err
	}
	finished := false
	defer func() {
		if !finished && !mutates(p.Op) && p.Op != OpDiskUsage && ctx.Err() != nil {
			k.deleteJob(p.Namespace, job.Name)
		}
	}()

	pod, err := k.awaitPod(ctx, p)
	if err != nil {
		if payload, ok := k.hiddenDeletion(p); ok {
			return payload, nil
		}
		// A write that never started must not run later, after the caller has been told it failed.
		if !mutates(p.Op) || !k.jobRan(p) {
			k.deleteJob(p.Namespace, job.Name)
		} else {
			k.showDeletion(p)
		}
		return nil, err
	}
	if pod.Status.Phase != corev1.PodSucceeded && !containerRan(pod) {
		k.deleteJob(p.Namespace, job.Name)
		if rejectedForDisk(pod) {
			return nil, fmt.Errorf("%w: pod %s was rejected", placement.ErrDiskFull, pod.Name)
		}
		return nil, fmt.Errorf("%w: pod %s ended before the operation ran: %s", ErrInterrupted, pod.Name, pod.Status.Reason)
	}
	if mutates(p.Op) || p.Op == OpDiskUsage {
		// A finished write holds the world until its Job is marked complete, and a finished scan's pod keeps a deleted server's volume.
		defer k.deleteJob(p.Namespace, job.Name)
	}

	payload, err := k.awaitResult(ctx, p, pod)
	finished = err == nil
	if err != nil && p.Op == OpDiskUsage && (errors.Is(ctx.Err(), context.DeadlineExceeded) || k.ranOutOfMemory(p)) {
		return nil, fmt.Errorf("%w: %w", ErrScanFailed, err)
	}
	return payload, err
}

// awaitResult asks again for the log of an ended pod when it cannot be read, because the operation may have succeeded.
func (k *K8sRunner) awaitResult(ctx context.Context, p JobParams, pod *corev1.Pod) ([]byte, error) {
	giveUp := time.Now().Add(logWait)
	for {
		payload, err := k.readResult(ctx, p, pod)
		if err == nil || !podEnded(*pod) || errors.Is(err, ErrInterrupted) {
			return payload, err
		}
		if ctx.Err() != nil || time.Now().After(giveUp) {
			return nil, fmt.Errorf("%w: %w", ErrInterrupted, err)
		}
		time.Sleep(pollInterval)
	}
}

func (k *K8sRunner) readResult(ctx context.Context, p JobParams, pod *corev1.Pod) ([]byte, error) {
	stream, err := k.cs.CoreV1().Pods(p.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
		Container: containerName, Follow: true,
	}).Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("fileedit: read file job log: %w", err)
	}
	defer stream.Close()
	sc := bufio.NewScanner(io.LimitReader(stream, maxLogBytes))
	sc.Buffer(make([]byte, 0, 64*1024), maxLogBytes)
	var last string
	for sc.Scan() {
		if payload, ok := strings.CutPrefix(sc.Text(), ResultPrefix); ok {
			return []byte(payload), nil
		}
		last = sc.Text()
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("fileedit: read file job result: %w", err)
	}
	return nil, fmt.Errorf("%w: pod %s produced no result (phase %s): %s", ErrInterrupted, pod.Name, pod.Status.Phase, tail(last))
}

// hiddenDeletion answers for a folder deletion that outlasts its caller: the folder is out of view, and the Job removes the rest.
func (k *K8sRunner) hiddenDeletion(p JobParams) ([]byte, bool) {
	if p.Op != OpDelete {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pods, err := k.podsOf(ctx, p)
	if err != nil {
		return nil, false
	}
	for i := range pods {
		log, _ := k.logTail(ctx, p.Namespace, pods[i].Name)
		if payload, ok := extractResult(log); ok {
			return payload, true
		}
		if _, ok := lastProgress(log); ok {
			k.showDeletion(p)
			return []byte("{}"), true
		}
	}
	return nil, false
}

// showDeletion lists a deletion that outlasts its caller among the background operations, because it still holds a stopped server's world.
func (k *K8sRunner) showDeletion(p JobParams) {
	if p.Op != OpDelete {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	patch := []byte(`{"metadata":{"labels":{"` + LabelAsync + `":"true"}}}`)
	_, _ = k.cs.BatchV1().Jobs(p.Namespace).Patch(ctx, FilesJobName(p.Server, p.OpID), types.MergePatchType, patch, metav1.PatchOptions{})
}

// startBrowser starts a shared read session and ends it early when its pod finds no room or dies.
func (k *K8sRunner) startBrowser(ctx context.Context, p JobParams) error {
	if err := k.Start(ctx, p); err != nil {
		return err
	}
	go k.watchBrowser(p)
	return nil
}

func (k *K8sRunner) watchBrowser(p JobParams) {
	ctx, cancel := context.WithTimeout(context.Background(), browserLifetime)
	defer cancel()
	ticker := time.NewTicker(browserWatch)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s := k.Browser.find(p.OpID)
		if s == nil {
			return
		}
		pods, err := k.podsOf(ctx, p)
		switch {
		case err != nil:
		case unschedulable(pods):
			k.Browser.end(s, ErrNoRoom)
			k.deleteJob(p.Namespace, FilesJobName(p.Server, p.OpID))
			return
		case slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return rejectedForDisk(&pod) }):
			k.Browser.end(s, placement.ErrDiskFull)
			return
		case slices.ContainsFunc(pods, podEnded):
			k.Browser.end(s, errBrowserClosed)
			return
		}
	}
}

func (k *K8sRunner) podsOf(ctx context.Context, p JobParams) ([]corev1.Pod, error) {
	pods, err := k.cs.CoreV1().Pods(p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelOpID + "=" + p.OpID})
	if err != nil {
		return nil, fmt.Errorf("fileedit: find file job pod: %w", err)
	}
	return pods.Items, nil
}

func podEnded(pod corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

func (k *K8sRunner) ranOutOfMemory(p JobParams) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pods, err := k.podsOf(ctx, p)
	return err == nil && slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return killedForMemory(&pod) })
}

// awaitPod returns failed pods too because their logs may carry a valid diagnostic result.
func (k *K8sRunner) awaitPod(ctx context.Context, p JobParams) (*corev1.Pod, error) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		pods, err := k.podsOf(ctx, p)
		if err != nil {
			return nil, err
		}
		if pod := findReadyOrTerminalPod(pods, p.Op); pod != nil {
			return pod, nil
		}
		if unschedulable(pods) {
			return nil, ErrNoRoom
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return nil, fmt.Errorf("fileedit: timed out waiting for the file job to finish: %w", ctx.Err())
		}
	}
}

func findReadyOrTerminalPod(pods []corev1.Pod, op string) *corev1.Pod {
	readOnly := !mutates(op)
	for i := range pods {
		pod := &pods[i]
		if readOnly && fileJobContainerStarted(pod.Status.ContainerStatuses) || podEnded(*pod) {
			return pod
		}
	}
	return nil
}

// containerRan reports whether the files container got as far as running; a pod its node rejected or that failed to start never does.
func containerRan(pod *corev1.Pod) bool {
	for _, c := range pod.Status.ContainerStatuses {
		if c.Name == containerName {
			return c.State.Running != nil || c.State.Terminated != nil && c.State.Terminated.Reason != "StartError"
		}
	}
	return false
}

// rejectedForDisk reports a pod that its node turned away because the node's disk is full.
func rejectedForDisk(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodFailed && !containerRan(pod) && strings.Contains(pod.Status.Message, string(corev1.NodeDiskPressure))
}

// jobRan answers yes when it cannot tell, so a write that may be under way is never deleted.
func (k *K8sRunner) jobRan(p JobParams) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pods, err := k.podsOf(ctx, p)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return containerRan(&pod) || podEnded(pod) })
}

func unschedulable(pods []corev1.Pod) bool {
	for i := range pods {
		for _, c := range pods[i].Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
				return true
			}
		}
	}
	return false
}

func fileJobContainerStarted(statuses []corev1.ContainerStatus) bool {
	for _, c := range statuses {
		if c.Name == containerName && (c.State.Running != nil || c.State.Terminated != nil) {
			return true
		}
	}
	return false
}

// extractResult selects the last marked line because pod logs merge runtime diagnostics with the result payload.
func extractResult(log string) ([]byte, bool) {
	var payload string
	var found bool
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 0, 64*1024), maxLogBytes)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), ResultPrefix); ok {
			payload, found = rest, true
		}
	}
	if !found {
		return nil, false
	}
	return []byte(payload), true
}

func tail(log string) string {
	const n = 512
	log = strings.TrimSpace(log)
	if len(log) <= n {
		return log
	}
	return "..." + log[len(log)-n:]
}

func (k *K8sRunner) Start(ctx context.Context, p JobParams) error {
	_, err := k.createJob(ctx, p)
	return err
}

func (k *K8sRunner) createJob(ctx context.Context, p JobParams) (*batchv1.Job, error) {
	job, err := FilesJob(p)
	if err != nil {
		return nil, err
	}
	if p.Op == OpDiskUsage {
		if err := k.checkDiskUsageJobs(ctx, p.Namespace); err != nil {
			return nil, err
		}
	}
	if p.Async {
		k.asyncMu.Lock()
		defer k.asyncMu.Unlock()
		if err := k.checkAsyncJobs(ctx, p.Namespace, p.Server); err != nil {
			return nil, err
		}
	}
	if k.Admit != nil && mutates(p.Op) {
		if err := k.Admit(ctx, p.Server); err != nil {
			return nil, err
		}
	}
	_, err = k.cs.BatchV1().Jobs(p.Namespace).Create(ctx, job, metav1.CreateOptions{})
	if err == nil {
		return job, nil
	}
	err = fmt.Errorf("fileedit: create file job: %w", err)
	if !mutates(p.Op) || createRefused(err) {
		return nil, err
	}
	// The Job may be stored all the same, and a change reported as failed must not run later.
	if k.jobRan(p) {
		k.showDeletion(p)
		return nil, fmt.Errorf("%w: %w", ErrInterrupted, err)
	}
	k.deleteJob(p.Namespace, job.Name)
	return nil, err
}

// createRefused tells an answer that rules out a stored Job from one that leaves it open.
func createRefused(err error) bool {
	return apierrors.IsAlreadyExists(err) || apierrors.IsForbidden(err) || apierrors.IsInvalid(err) ||
		apierrors.IsBadRequest(err) || apierrors.IsNotFound(err) || apierrors.IsTooManyRequests(err)
}

func jobUnfinished(job batchv1.Job) bool {
	terminal := false
	for _, condition := range job.Status.Conditions {
		if condition.Status == corev1.ConditionTrue && (condition.Type == batchv1.JobComplete || condition.Type == batchv1.JobFailed) {
			terminal = true
		}
	}
	return !terminal || job.Status.Active > 0 || job.Status.Terminating != nil && *job.Status.Terminating > 0
}

// holdsSlot frees a Job's place once the Job controller has ended it, even while its Pod still terminates on a lost node.
func holdsSlot(job batchv1.Job) bool {
	if job.Status.Active > 0 {
		return true
	}
	for _, c := range job.Status.Conditions {
		switch c.Type {
		case batchv1.JobComplete, batchv1.JobFailed, batchv1.JobFailureTarget, batchv1.JobSuccessCriteriaMet:
			if c.Status == corev1.ConditionTrue {
				return false
			}
		}
	}
	return true
}

// checkAsyncJobs leaves out deletions, which free space and may run beside another operation.
func (k *K8sRunner) checkAsyncJobs(ctx context.Context, namespace, server string) error {
	maxPerServer := k.MaxAsyncPerServer
	if maxPerServer <= 0 {
		maxPerServer = defaultMaxAsyncPerServer
	}
	maxGlobal := k.MaxAsyncGlobal
	if maxGlobal <= 0 {
		maxGlobal = defaultMaxAsyncGlobal
	}
	options := metav1.ListOptions{
		LabelSelector: LabelManagedBy + "=" + managedByValue + "," + LabelAsync + "=true," + LabelMode + "!=" + OpDelete,
		Limit:         100,
	}
	var serverCount, globalCount int
	for {
		jobs, err := k.cs.BatchV1().Jobs(namespace).List(ctx, options)
		if err != nil {
			return fmt.Errorf("fileedit: check unfinished async Jobs: %w", err)
		}
		for _, job := range jobs.Items {
			if holdsSlot(job) {
				globalCount++
			}
			if job.Labels[LabelServer] == server && jobUnfinished(job) {
				serverCount++
			}
			if serverCount >= maxPerServer || globalCount >= maxGlobal {
				return ErrTooManyJobs
			}
		}
		if jobs.Continue == "" {
			return nil
		}
		options.Continue = jobs.Continue
	}
}

func (k *K8sRunner) checkDiskUsageJobs(ctx context.Context, namespace string) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	options := metav1.ListOptions{LabelSelector: LabelManagedBy + "=" + managedByValue + "," + LabelMode + "=" + OpDiskUsage, Limit: 100}
	for {
		jobs, err := k.cs.BatchV1().Jobs(namespace).List(ctx, options)
		if err != nil {
			return fmt.Errorf("fileedit: check unfinished disk usage Jobs: %w", err)
		}
		unfinished := false
		for _, job := range jobs.Items {
			if holdsSlot(job) {
				unfinished = true
				break
			}
		}
		if unfinished {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
			options.Continue = ""
			continue
		}
		if jobs.Continue == "" {
			return ctx.Err()
		}
		options.Continue = jobs.Continue
	}
}

const maxOps = 10

const opLogLines = 20

// asyncJobs lists a server's background Jobs and the newest pod of each by operation ID.
func (k *K8sRunner) asyncJobs(ctx context.Context, namespace, server string) ([]batchv1.Job, map[string]*corev1.Pod, error) {
	ofServer := LabelManagedBy + "=" + managedByValue + "," + LabelServer + "=" + server
	jobs, err := k.cs.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: ofServer + "," + LabelAsync + "=true"})
	if err != nil {
		return nil, nil, fmt.Errorf("fileedit: list file jobs: %w", err)
	}
	// The pod of a deletion keeps the labels it started with.
	pods, err := k.cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: ofServer})
	if err != nil {
		return nil, nil, fmt.Errorf("fileedit: list file job pods: %w", err)
	}
	podOf := map[string]*corev1.Pod{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		id := pod.Labels[LabelOpID]
		if cur := podOf[id]; cur == nil || pod.CreationTimestamp.After(cur.CreationTimestamp.Time) {
			podOf[id] = pod
		}
	}
	return jobs.Items, podOf, nil
}

// Ops returns unknown progress for unreadable logs rather than failing the entire listing.
func (k *K8sRunner) Ops(ctx context.Context, namespace, server string) ([]OpState, error) {
	items, podOf, err := k.asyncJobs(ctx, namespace, server)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].CreationTimestamp.After(items[j].CreationTimestamp.Time)
	})
	if len(items) > maxOps {
		items = items[:maxOps]
	}
	out := make([]OpState, 0, len(items))
	for i := range items {
		log := ""
		pod := podOf[items[i].Labels[LabelOpID]]
		if pod != nil && jobUnfinished(items[i]) && pod.Status.Phase == corev1.PodPending && !containerRan(pod) && unschedulable([]corev1.Pod{*pod}) {
			k.deleteJob(namespace, items[i].Name)
			st := opState(&items[i], pod, "")
			st.State, st.Reason, st.Finished = OpFailed, corev1.PodReasonUnschedulable, time.Now()
			out = append(out, st)
			continue
		}
		if pod != nil && pod.Status.Phase != corev1.PodPending {
			log, _ = k.logTail(ctx, namespace, pod.Name)
		}
		out = append(out, opState(&items[i], pod, log))
	}
	return out, nil
}

func (k *K8sRunner) logTail(ctx context.Context, namespace, pod string) (string, error) {
	lines := int64(opLogLines)
	stream, err := k.cs.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: containerName, TailLines: &lines,
	}).Stream(ctx)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	b, err := io.ReadAll(io.LimitReader(stream, maxLogBytes))
	return string(b), err
}

// opState trusts a printed result over Job conditions; absent results use failure reasons or ResultUnavailable when logs cannot be read.
func opState(job *batchv1.Job, pod *corev1.Pod, log string) OpState {
	st := OpState{
		ID: job.Labels[LabelOpID], Op: job.Labels[LabelMode], Path: job.Annotations[AnnotationPath],
		State: OpRunning, Started: job.CreationTimestamp.Time,
	}
	if p, ok := lastProgress(log); ok {
		st.Done, st.Total = p.Done, p.Total
	}
	ended, reason := false, ""
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete, batchv1.JobSuccessCriteriaMet:
			ended, reason = true, "ResultUnavailable"
			st.Finished = c.LastTransitionTime.Time
		case batchv1.JobFailed, batchv1.JobFailureTarget:
			ended, reason = true, c.Reason
			st.Finished = c.LastTransitionTime.Time
		}
	}
	if !ended {
		return st
	}
	if payload, ok := extractResult(log); ok {
		var res Result
		if json.Unmarshal(payload, &res) == nil {
			st.Result = &res
		}
	}
	switch {
	case st.Result != nil && st.Result.Code == "":
		st.State = OpSucceeded
	case st.Result != nil:
		st.State = OpFailed
	default:
		st.State, st.Reason = OpFailed, reason
		if killedForMemory(pod) {
			st.Reason = ReasonOOMKilled
		} else if pod != nil && rejectedForDisk(pod) {
			st.Reason = string(corev1.NodeDiskPressure)
		} else if st.Reason == "" {
			st.Reason = "Failed"
		}
	}
	return st
}

const ReasonOOMKilled = "OOMKilled"

func killedForMemory(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if t := cs.State.Terminated; cs.Name == containerName && t != nil && t.Reason == ReasonOOMKilled {
			return true
		}
	}
	return false
}
