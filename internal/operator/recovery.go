package operator

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/software"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

type BootIDFunc func(ctx context.Context, node string) (string, error)

func NodeBootID(nodes client.Reader) BootIDFunc {
	return func(ctx context.Context, node string) (string, error) {
		var n corev1.Node
		if err := nodes.Get(ctx, types.NamespacedName{Name: node}, &n); err != nil {
			return "", err
		}
		return n.Status.NodeInfo.BootID, nil
	}
}

// LocalBootID serves the operator host's boot ID, for single-node installs.
func LocalBootID() (BootIDFunc, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(string(b))
	return func(context.Context, string) (string, error) { return id, nil }, nil
}

func (r *Reconciler) gamePod(ctx context.Context, server *v1alpha1.MinecraftServer) (*corev1.Pod, error) {
	var pod corev1.Pod
	err := r.podReader().Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name + "-0"}, &pod)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pod, nil
}

// observeRun reports stopping when a crash, a clean exit or a host restart stops the server.
func (r *Reconciler) observeRun(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (stopping bool, err error) {
	if pod == nil || pod.Spec.NodeName == "" || pod.DeletionTimestamp != nil {
		return false, nil
	}
	var game *corev1.ContainerStatus
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Name == containerName {
			game = &pod.Status.ContainerStatuses[i]
		}
	}
	prev := server.Status.Run
	run := v1alpha1.RunStatus{PodUID: string(pod.UID), Node: pod.Spec.NodeName}
	if game != nil {
		run.Restarts = game.RestartCount
	}
	var exits int32
	switch {
	case prev.PodUID == run.PodUID:
		exits = run.Restarts - prev.Restarts
		run.Ready = prev.Ready && exits == 0
	case prev.PodUID != "":
		exits = run.Restarts
	}
	// Host restarts always change the container, so unchanged pods skip the boot ID read.
	if run.PodUID == prev.PodUID && run.Restarts == prev.Restarts && run.Node == prev.Node && prev.BootID != "" {
		return false, nil
	}
	if r.BootID != nil {
		id, err := r.BootID(ctx, run.Node)
		if client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("read the boot ID of node %s: %w", run.Node, err)
		}
		run.BootID = id
	}
	if run.BootID == "" && run.Node == prev.Node {
		run.BootID = prev.BootID
	}
	if run == prev {
		return false, nil
	}
	server.Status.Run = run
	system := server.Labels[v1alpha1.LabelSystemRole] != ""

	if prev.BootID != "" && prev.Node == run.Node && run.BootID != prev.BootID {
		resume := system || server.Spec.Recovery.ResumesAfterHostRestart()
		r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventHostRestarted, Stopping: !resume})
		if !resume {
			r.event(server, corev1.EventTypeWarning, v1alpha1.EventHostRestarted, "the host restarted; the server is set not to resume, stopping it")
			return true, r.stopFor(ctx, server, v1alpha1.StopHostRestart)
		}
		r.event(server, corev1.EventTypeNormal, v1alpha1.EventHostRestarted, "the host restarted; resuming the server")
		return false, r.patchStatus(ctx, server)
	}
	if exits <= 0 {
		return r.observeEviction(ctx, server, prev)
	}
	crash := v1alpha1.CrashRecord{At: r.now()}
	// A program may finish before it was ever seen ready.
	started := server.IsProgram() || prev.PodUID == run.PodUID && prev.Ready
	if !system && started {
		clean := exitedCleanly(game)
		end, err := r.lastWords(ctx, server, pod)
		if err != nil && r.endedJustNow(game) {
			server.Status.Run = prev
			return false, fmt.Errorf("read the log of the ended server process: %w", err)
		}
		switch {
		case clean && !end.restart && !end.unknown:
			r.event(server, corev1.EventTypeNormal, "ProcessExited", "the server process exited with code 0; stopping the server")
			return true, r.stopFor(ctx, server, v1alpha1.StopExited)
		case clean && end.restart && !end.hung:
			r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventRestarted})
			r.event(server, corev1.EventTypeNormal, "ProcessRestarted", "the server process ended itself to restart")
			return false, r.patchStatus(ctx, server)
		case end.hung:
			crash.Reason = v1alpha1.CrashUnresponsive
		}
	}

	if game != nil && game.LastTerminationState.Terminated != nil {
		t := game.LastTerminationState.Terminated
		crash.Reason, crash.ExitCode, crash.Message = cmp.Or(crash.Reason, exitReason(t)), t.ExitCode, t.Message
		if !t.FinishedAt.IsZero() {
			crash.At = t.FinishedAt
		}
	}
	msg := fmt.Sprintf("the server process exited (%s, exit code %d)", crash.Reason, crash.ExitCode)
	if reason := r.noteCrash(server, crash, exits, msg); reason != "" {
		return true, r.stopFor(ctx, server, reason)
	}
	return false, r.patchStatus(ctx, server)
}

// javaOutOfMemoryExit is the exit code of -XX:+ExitOnOutOfMemoryError.
const javaOutOfMemoryExit = 3

// exitReason is the container's termination reason, or CrashHeapExhausted when Java ended itself for a full heap.
func exitReason(t *corev1.ContainerStateTerminated) string {
	heapFull := strings.Contains(t.Message, "java.lang.OutOfMemoryError: Java heap space") ||
		strings.Contains(t.Message, "java.lang.OutOfMemoryError: GC overhead limit exceeded")
	if t.ExitCode == javaOutOfMemoryExit && heapFull {
		return v1alpha1.CrashHeapExhausted
	}
	return t.Reason
}

// EvictionReason tells why the kubelet evicted a pod: CrashScratchFull, ReasonNodeMemory, ReasonNodeDisk, or nothing for any other end.
func EvictionReason(cs kubernetes.Interface) func(ctx context.Context, namespace, podUID string) (string, error) {
	return func(ctx context.Context, namespace, podUID string) (string, error) {
		evictions, err := cs.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{
			FieldSelector: fields.Set{"involvedObject.uid": podUID, "reason": "Evicted"}.String(),
		})
		if err != nil {
			return "", err
		}
		for _, e := range evictions.Items {
			if reason := evictionReason(e.Message); reason != "" {
				return reason, nil
			}
		}
		return "", nil
	}
}

func evictionReason(message string) string {
	switch {
	case strings.Contains(message, "ephemeral storage limit"), strings.Contains(message, "ephemeral local storage usage exceeds"):
		return v1alpha1.CrashScratchFull
	case strings.Contains(message, "low on resource: memory"):
		return v1alpha1.ReasonNodeMemory
	case strings.Contains(message, "low on resource: ephemeral-storage"), strings.Contains(message, "low on resource: inodes"):
		return v1alpha1.ReasonNodeDisk
	}
	return ""
}

// observeEviction records why the previous pod was evicted, and counts files outside the volume that grew too large as a crash.
func (r *Reconciler) observeEviction(ctx context.Context, server *v1alpha1.MinecraftServer, prev v1alpha1.RunStatus) (stopping bool, err error) {
	if r.EvictionReason == nil || prev.PodUID == "" || prev.PodUID == server.Status.Run.PodUID {
		return false, nil
	}
	reason, err := r.EvictionReason(ctx, server.Namespace, prev.PodUID)
	if err != nil {
		log.FromContext(ctx).Info("could not read why the previous pod ended", "error", err.Error())
		return false, nil
	}
	switch reason {
	case "":
		return false, nil
	case v1alpha1.CrashScratchFull:
		crash := v1alpha1.CrashRecord{At: r.now(), Reason: reason}
		if stop := r.noteCrash(server, crash, 1, "the server was evicted for the size of its files outside the volume"); stop != "" {
			return true, r.stopFor(ctx, server, stop)
		}
	default:
		r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventEvicted, Reason: reason})
		r.event(server, corev1.EventTypeWarning, v1alpha1.EventEvicted, "the host ran short of resources and evicted the server; starting it again")
	}
	return false, r.patchStatus(ctx, server)
}

// noteCrash counts exits crashes and returns why they stop the server, or nothing when it restarts; system servers always do.
func (r *Reconciler) noteCrash(server *v1alpha1.MinecraftServer, crash v1alpha1.CrashRecord, exits int32, what string) string {
	if last := server.Status.LastCrash; last == nil || crash.At.Sub(last.At.Time).Abs() > v1alpha1.CrashWindow {
		server.Status.Crashes = 0
	}
	server.Status.Crashes += exits
	server.Status.LastCrash = &crash
	system := server.Labels[v1alpha1.LabelSystemRole] != ""
	limit := server.Spec.Recovery.CrashRestartLimit()
	if system {
		limit = 0
	}
	stop := !system && server.Status.Crashes > limit
	r.addEvent(server, v1alpha1.ServerEvent{
		Type: v1alpha1.EventCrashed, Reason: crash.Reason, ExitCode: crash.ExitCode,
		Crashes: server.Status.Crashes, Limit: limit, Stopping: stop,
	})
	msg := fmt.Sprintf("%s; crash %d in a row", what, server.Status.Crashes)
	if !stop {
		r.event(server, corev1.EventTypeWarning, v1alpha1.EventCrashed, msg+", restarted")
		return ""
	}
	r.event(server, corev1.EventTypeWarning, v1alpha1.EventCrashed, msg+", stopping the server")
	if limit == 0 {
		return v1alpha1.StopCrashed
	}
	return v1alpha1.StopCrashLimit
}

func exitedCleanly(game *corev1.ContainerStatus) bool {
	if game == nil || game.LastTerminationState.Terminated == nil {
		return false
	}
	return game.LastTerminationState.Terminated.ExitCode == 0
}

const (
	endedLogTimeout = 30 * time.Second
	// endedLogPatience is how long after an exit an unreadable log is tried again before the cause counts as unknown.
	endedLogPatience = time.Minute
)

// logHead matches what loggers put before a message, such as "[12:00:00 INFO]: " or "[12:00:00] [main/INFO] [minecraft/Main]: ".
const logHead = `(?:\[[^\]]*\] ){0,2}\[[^\]]*\]: `

// Both patterns start at the line start, so that no chat message passes for them.
var (
	// restartLine is what Spigot and its forks print when the restart command ends the process, which their watchdog also runs for a hung server.
	restartLine = regexp.MustCompile(`^(?:` + logHead + `)?(?:\[(?:STDOUT|(?:[\w.]+\.)?RestartCommand)\]:? )*(?:Attempting to restart with |Startup script '.*' does not exist! Stopping server\.)`)
	// hangLine is what the watchdogs of Spigot and of Mojang's server print before they end a hung server.
	hangLine = regexp.MustCompile(`^` + logHead + `(?:The server has stopped responding!|Considering it to be crashed)`)
	stopLine = []byte("Stopping server")
)

// EndedLog opens the newest log file that the previous game process of a pod left.
func EndedLog(cs kubernetes.Interface) func(ctx context.Context, pod *corev1.Pod) (io.ReadCloser, error) {
	return func(ctx context.Context, pod *corev1.Pod) (io.ReadCloser, error) {
		return cs.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
			Container: containerName, Previous: true,
		}).Stream(ctx)
	}
}

// ending is what the log of an ended process says about its end.
type ending struct {
	restart, hung bool
	// unknown marks a log that is unreadable, or that lost its beginning and shows no reason.
	unknown bool
}

func (r *Reconciler) lastWords(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (ending, error) {
	if r.EndedLog == nil || server.IsProgram() {
		return ending{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, endedLogTimeout)
	defer cancel()
	stream, err := r.EndedLog(ctx, pod)
	if err != nil {
		return ending{unknown: true}, err
	}
	defer stream.Close()
	var end ending
	// Only the log of managed software has a known first line.
	whole := server.Spec.Software == nil
	stopped, continued := false, false
	lines := bufio.NewReader(stream)
	for {
		line, more, err := lines.ReadLine()
		if errors.Is(err, io.EOF) {
			end.unknown = !whole && !stopped && !end.restart && !end.hung
			return end, nil
		}
		if err != nil {
			end.unknown = true
			return end, err
		}
		if !continued {
			end.restart = end.restart || restartLine.Match(line)
			end.hung = end.hung || hangLine.Match(line)
			whole = whole || bytes.HasPrefix(line, []byte(software.LaunchLine))
			stopped = stopped || bytes.Contains(line, stopLine)
		}
		continued = more
	}
}

func (r *Reconciler) endedJustNow(game *corev1.ContainerStatus) bool {
	if game == nil || game.LastTerminationState.Terminated == nil {
		return false
	}
	return r.now().Sub(game.LastTerminationState.Terminated.FinishedAt.Time).Abs() < endedLogPatience
}

// stopFor records AutoStop first so a lost desiredState patch is retried.
func (r *Reconciler) stopFor(ctx context.Context, server *v1alpha1.MinecraftServer, reason string) error {
	server.Status.AutoStop = &v1alpha1.AutoStop{Reason: reason, At: r.now(), Generation: server.Generation + 1}
	if err := r.patchStatus(ctx, server); err != nil {
		return err
	}
	return r.setDesiredState(ctx, server, v1alpha1.DesiredStopped)
}

// setDesiredState changes desiredState only while it still holds the value the decision was based on.
func (r *Reconciler) setDesiredState(ctx context.Context, server *v1alpha1.MinecraftServer, state v1alpha1.DesiredState) error {
	body, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/spec/desiredState", "value": server.Spec.DesiredState},
		{"op": "replace", "path": "/spec/desiredState", "value": state},
	})
	if err != nil {
		return err
	}
	return r.Patch(ctx, server, client.RawPatch(types.JSONPatchType, body))
}

func (r *Reconciler) addEvent(server *v1alpha1.MinecraftServer, ev v1alpha1.ServerEvent) {
	ev.At = r.now()
	ev.Seq = 1
	if n := len(server.Status.Events); n > 0 {
		ev.Seq = server.Status.Events[n-1].Seq + 1
	}
	events := append(server.Status.Events, ev)
	if extra := len(events) - v1alpha1.MaxServerEvents; extra > 0 {
		events = append([]v1alpha1.ServerEvent(nil), events[extra:]...)
	}
	server.Status.Events = events
}

// lastLifecycleEvent skips disk alerts that left the server running.
func lastLifecycleEvent(events []v1alpha1.ServerEvent) string {
	for _, ev := range slices.Backward(events) {
		if ev.Stopping || ev.Type != v1alpha1.EventDiskWarning && ev.Type != v1alpha1.EventDiskFull {
			return ev.Type
		}
	}
	return ""
}

type storedPhaseKey struct{}

// storedPhase is what the API server holds during one pass, so each write can add the event of its own phase change.
type storedPhase struct {
	phase  v1alpha1.Phase
	gaveUp bool
}

func phaseOf(status *v1alpha1.MinecraftServerStatus) storedPhase {
	return storedPhase{phase: status.Phase, gaveUp: v1alpha1.StartGaveUp(status)}
}

// noteLifecycle adds the lifecycle event that the change from prev calls for.
func (r *Reconciler) noteLifecycle(server *v1alpha1.MinecraftServer, prev storedPhase) {
	phase := server.Status.Phase
	if phase == prev.phase {
		return
	}
	last := lastLifecycleEvent(server.Status.Events)
	switch {
	case phase == v1alpha1.PhaseHibernated && last != v1alpha1.EventHibernated:
		r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventHibernated})
	case phase == v1alpha1.PhaseRunning && last != v1alpha1.EventStarted:
		ev := v1alpha1.ServerEvent{Type: v1alpha1.EventStarted}
		switch last {
		case v1alpha1.EventHibernated:
			ev.Reason = v1alpha1.ReasonWoke
		case v1alpha1.EventRestarted:
			ev.Reason = v1alpha1.ReasonRestarted
		}
		r.addEvent(server, ev)
	case phase == v1alpha1.PhaseStopped && prev.phase != "" && last != v1alpha1.EventStopped:
		ev := v1alpha1.ServerEvent{Type: v1alpha1.EventStopped}
		if a := server.Status.AutoStop; a != nil {
			ev.Reason = a.Reason
		}
		r.addEvent(server, ev)
	case phase == v1alpha1.PhaseFailed && !prev.gaveUp && v1alpha1.StartGaveUp(&server.Status):
		ev := v1alpha1.ServerEvent{Type: v1alpha1.EventStartFailed}
		if c := meta.FindStatusCondition(server.Status.Conditions, v1alpha1.ConditionReady); c != nil {
			ev.Reason = c.Reason
		}
		r.addEvent(server, ev)
	}
}
