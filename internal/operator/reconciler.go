// Package operator reconciles MinecraftServer lifecycle state into managed workloads.
package operator

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/metrics"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	requeueStarting                 = 2 * time.Second // readiness probe interval while Starting
	requeueStopping                 = 5 * time.Second
	requeueSecret                   = 10 * time.Second
	requeueIdleProbe                = 30 * time.Second
	requeueRunningProbe             = 60 * time.Second
	requeueProbeRetry               = 10 * time.Second // retry interval after a Running probe miss
	runningProbeMissesBeforeDegrade = 3                // consecutive misses before readiness demotion
	requeueFailed                   = 5 * time.Minute
	requeueMaintenance              = 5 * time.Second
	maxAutoRestarts                 = v1alpha1.MaxAutoRestarts
	autoRestartBaseBackoff          = time.Minute // initial restart backoff, doubled per attempt
	// Ignore empty samples during arrivalWindow so initial joining players do not trigger idle shutdown.
	arrivalWindow = 3 * time.Minute
)

// RconSecretAnnotation fingerprints the password to restart Pods when the Secret is reprovisioned.
const RconSecretAnnotation = "felis.lolicon.best/rcon-secret"

func rconStamp(password []byte) string {
	sum := sha256.Sum256(password)
	return hex.EncodeToString(sum[:8])
}

// PodTemplateAnnotation ignores platform image and stdin so upgrades await a start.
const PodTemplateAnnotation = "felis.lolicon.best/pod-template"

func podTemplateStamp(tmpl *corev1.PodTemplateSpec, felisImage string) (string, error) {
	t := tmpl.DeepCopy()
	for i := range t.Spec.InitContainers {
		if felisImage != "" && t.Spec.InitContainers[i].Image == felisImage {
			t.Spec.InitContainers[i].Image = ""
		}
	}
	for i := range t.Spec.Containers {
		if t.Spec.Containers[i].Name == containerName {
			t.Spec.Containers[i].Stdin = false
		}
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("fingerprint pod template: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8]), nil
}

type Reconciler struct {
	Nodes          client.Reader
	EgressProbe    string
	ControllerNode string
	// ControllerHA allows unpinned replicated system servers to move between controllers.
	ControllerHA bool
	client.Client
	Scheme        *runtime.Scheme
	Prober        Prober
	FelisImage    string
	ArtifactCache string
	Now           func() metav1.Time // nil uses metav1.Now
	// Jobs must be uncached for maintenance checks; nil skips them.
	Jobs client.Reader
	// Secrets avoids a Secret informer; nil falls back to the embedded client.
	Secrets client.Reader
	// Pods avoids a Pod informer; nil falls back to the embedded client.
	Pods    client.Reader
	Volumes client.Reader
	// ExtraResources reads uncached to confirm port cleanup before ownership release.
	ExtraResources client.Reader
	// NodeLister lists every node before a game pod is created; nil skips the node-address egress check.
	NodeLister client.Reader
	// A nil BootID counts every restart as a crash.
	BootID   BootIDFunc
	Recorder events.EventRecorder // nil disables Events
	Watch    *ReconcileWatch      // nil disables liveness tracking

	// HibernateNamespace hosts the node Jobs that freeze and thaw servers; empty turns hibernation off.
	HibernateNamespace string
	// Resize changes a pod's resources in place; nil patches the pod's resize subresource.
	Resize func(ctx context.Context, pod *corev1.Pod, res corev1.ResourceRequirements) error
	// EndedLog reads what the previous game process of a pod printed; nil takes every exit with code 0 for a stop.
	EndedLog func(ctx context.Context, pod *corev1.Pod) (io.ReadCloser, error)
	// EvictionReason tells why the kubelet evicted a pod, or nothing for other pod replacements; nil records no evictions.
	EvictionReason func(ctx context.Context, namespace, podUID string) (string, error)

	// probeFailures and stalls are process-local and reset on success, stop or deletion.
	probeMu       sync.Mutex
	probeFailures map[types.NamespacedName]int
	stalls        map[types.NamespacedName]stall
}

func (r *Reconciler) now() metav1.Time {
	if r.Now != nil {
		return r.Now()
	}
	return metav1.Now()
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.ExtraResources == nil {
		r.ExtraResources = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.MinecraftServer{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.Service{}).
		Owns(&networkingv1.NetworkPolicy{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		Complete(r)
}

const maxConcurrentReconciles = 4

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	if r.Watch != nil {
		defer r.Watch.begin(req.Name)()
	}
	return r.reconcile(ctx, req)
}

func (r *Reconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var server v1alpha1.MinecraftServer
	if err := r.Get(ctx, req.NamespacedName, &server); err != nil {
		if apierrors.IsNotFound(err) {
			r.forgetProbes(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	stored := phaseOf(&server.Status)
	ctx = context.WithValue(ctx, storedPhaseKey{}, &stored)
	if err := r.adoptWorldNode(ctx, &server); err != nil {
		return ctrl.Result{}, err
	}
	if clampAnchors(&server.Status, r.now()) {
		if err := r.patchStatus(ctx, &server); err != nil {
			return ctrl.Result{}, err
		}
	}

	desired := server.Spec.DesiredState
	if desired == "" {
		desired = v1alpha1.DesiredStopped
	}
	prevPhase, prevRestarts := server.Status.Phase, server.Status.AutoRestarts
	killing := false
	if _, asked := server.Annotations[v1alpha1.AnnotationKill]; asked {
		var err error
		if killing, err = r.takeKillRequest(ctx, &server, desired); err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked, err := r.reconcileDiskQuota(ctx, &server); err != nil {
		return ctrl.Result{}, err
	} else if blocked && desired == v1alpha1.DesiredRunning {
		return ctrl.Result{RequeueAfter: requeueStopping}, nil
	}
	if err := r.pinFrozenRestart(ctx, &server); err != nil {
		return ctrl.Result{}, err
	}
	restartIn, err := r.announceRestart(ctx, &server, desired)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, annotation := range []string{v1alpha1.AnnotationStartRetry, v1alpha1.AnnotationRestart} {
		if _, ok := server.Annotations[annotation]; ok && server.Status.Hibernation == nil {
			if wait, err := r.takeRestartRequest(ctx, &server, desired, annotation); err != nil || wait {
				return ctrl.Result{RequeueAfter: requeueStarting}, err
			}
		}
	}
	var res ctrl.Result
	switch {
	case killing:
		r.forgetProbes(req.NamespacedName)
		r.markStopping(&server)
		res, err = ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, &server)
	case desired == v1alpha1.DesiredStopped:
		r.forgetProbes(req.NamespacedName)
		res, err = r.reconcileStopped(ctx, &server)
	case server.Status.Hibernation != nil:
		res, err = r.reconcileHibernation(ctx, &server, desired)
	case desired == v1alpha1.DesiredHibernated:
		// Hibernated without a frozen process means the freeze record is gone; the saved world is what remains.
		err = r.stopFor(ctx, &server, v1alpha1.StopIdle)
	default:
		res, err = r.reconcileRunning(ctx, &server)
	}
	if err == nil {
		r.recordTransition(ctx, &server, prevPhase, prevRestarts)
	}
	if restartIn > 0 && (res.RequeueAfter == 0 || res.RequeueAfter > restartIn) {
		res.RequeueAfter = restartIn
	}
	if extraErr := r.reconcileExtraPorts(ctx, &server); extraErr != nil {
		if !apierrors.IsConflict(extraErr) {
			log.FromContext(ctx).Error(extraErr, "could not synchronize extra ports")
		}
		if res.RequeueAfter == 0 || res.RequeueAfter > extraPortsRetry {
			res.RequeueAfter = extraPortsRetry
		}
	}
	return res, err
}

// clampAnchors moves timer starts that lie in the future, as after the clock was set back, to now.
func clampAnchors(status *v1alpha1.MinecraftServerStatus, now metav1.Time) (changed bool) {
	for _, at := range []*metav1.Time{status.EmptySince, status.StartRequestedAt, status.StopNoticeAt, status.RestartNoticeAt, status.ReadySignalAt} {
		if at != nil && at.After(now.Time) {
			*at = now
			changed = true
		}
	}
	return changed
}

func (r *Reconciler) recordTransition(ctx context.Context, server *v1alpha1.MinecraftServer, prevPhase v1alpha1.Phase, prevRestarts int32) {
	phase := server.Status.Phase
	if phase == prevPhase {
		return
	}
	reason, msg := string(phase), ""
	if c := meta.FindStatusCondition(server.Status.Conditions, v1alpha1.ConditionReady); c != nil {
		reason, msg = c.Reason, c.Message
	}
	eventType := corev1.EventTypeNormal
	if phase == v1alpha1.PhaseFailed || server.Status.AutoRestarts > prevRestarts ||
		(prevPhase == v1alpha1.PhaseRunning && phase == v1alpha1.PhaseStarting) {
		eventType = corev1.EventTypeWarning
	}
	from := string(prevPhase)
	if from == "" {
		from = "New"
	}
	log.FromContext(ctx).Info("phase changed", "from", from, "to", phase, "reason", reason, "message", msg)
	r.event(server, eventType, reason, fmt.Sprintf("%s → %s: %s", from, phase, msg))
}

// takeKillRequest keeps the request, and with it the refusal to start, until the pod is gone; killing reports it is not.
func (r *Reconciler) takeKillRequest(ctx context.Context, server *v1alpha1.MinecraftServer, desired v1alpha1.DesiredState) (killing bool, err error) {
	// reconcileStopped ends a hibernated server from the node by itself.
	if desired == v1alpha1.DesiredStopped && server.Status.Hibernation == nil {
		killing, err = r.killGame(ctx, server)
		if err != nil || killing {
			return killing, err
		}
	}
	patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
	delete(server.Annotations, v1alpha1.AnnotationKill)
	return false, r.Patch(ctx, server, patch)
}

// killGame ends the game process from the node without its grace period.
func (r *Reconciler) killGame(ctx context.Context, server *v1alpha1.MinecraftServer) (killing bool, err error) {
	var sts appsv1.StatefulSet
	err = r.Get(ctx, client.ObjectKeyFromObject(server), &sts)
	if client.IgnoreNotFound(err) != nil {
		return false, err
	}
	// Scale down before deletion so the StatefulSet cannot replace the killed pod.
	if err == nil && (sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0) {
		sts.Spec.Replicas = new(int32(0))
		if err := r.Update(ctx, &sts); err != nil {
			return false, err
		}
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil || pod == nil {
		return false, err
	}
	if pod.DeletionTimestamp == nil {
		if err := r.Delete(ctx, pod); client.IgnoreNotFound(err) != nil {
			return false, err
		}
	}
	container := gameContainerID(pod)
	if container == "" || r.HibernateNamespace == "" || r.FelisImage == "" {
		return true, nil
	}
	asked, err := time.Parse(time.RFC3339Nano, server.Annotations[v1alpha1.AnnotationKill])
	if err != nil {
		asked = pod.CreationTimestamp.Time
	}
	// The time of the request names the Job, so later passes find it instead of starting another.
	target := &v1alpha1.HibernationStatus{Job: hibernateJobName("kill", server.Name, asked), Node: pod.Spec.NodeName, Container: container}
	err = r.Create(ctx, hibernateJob(r.HibernateNamespace, r.FelisImage, server.Name, target, "kill"))
	return true, client.IgnoreAlreadyExists(err)
}

// maxEventNote is the API server's limit; it rejects an Event with a longer note.
const maxEventNote = 1024

func (r *Reconciler) event(server *v1alpha1.MinecraftServer, eventType, reason, msg string) {
	if r.Recorder == nil {
		return
	}
	if len(msg) > maxEventNote {
		msg = strings.ToValidUTF8(msg[:maxEventNote], "")
	}
	r.Recorder.Eventf(server, nil, eventType, reason, "Reconcile", "%s", msg)
}

func (r *Reconciler) checkExecutionNodeOnline(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (ctrl.Result, bool, error) {
	if r.Nodes == nil {
		return ctrl.Result{}, false, nil
	}
	if pod != nil {
		server.Status.NodeName = pod.Spec.NodeName
	}
	node := resolveExecutionNode(server, pod, r.ControllerNode)
	if node == "" || r.floats(server) {
		return ctrl.Result{}, false, nil
	}
	var n corev1.Node
	err := r.Nodes.Get(ctx, types.NamespacedName{Name: node}, &n)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, false, err
	}
	if err == nil && placement.Admitted(&n, r.ControllerNode) {
		return ctrl.Result{}, false, nil
	}
	var svc corev1.Service
	if err := r.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name}, &svc); err == nil {
		if svc.Spec.Selector == nil {
			svc.Spec.Selector = map[string]string{}
		}
		svc.Spec.Selector["felis.lolicon.best/node-online"] = "true"
		if err := r.Update(ctx, &svc); err != nil {
			return ctrl.Result{}, false, err
		}
	} else if !apierrors.IsNotFound(err) {
		return ctrl.Result{}, false, err
	}
	server.Status.Ready = false
	server.Status.Players = v1alpha1.PlayersStatus{}
	// Time without the node does not count towards the start time limit.
	server.Status.StartRequestedAt = nil
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointFallback}
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "NodeUnavailable", "execution node is offline; automatic relocation is disabled")
	return ctrl.Result{RequeueAfter: 10 * time.Second}, true, r.patchStatus(ctx, server)
}

// podEndMargin is how long past its grace period an old pod may linger before the start timer runs anyway.
const podEndMargin = 30 * time.Second

func (r *Reconciler) reconcilePodNotReady(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod, current *appsv1.StatefulSet) (ctrl.Result, error) {
	if pod != nil && pod.DeletionTimestamp != nil && r.now().Time.Before(pod.DeletionTimestamp.Add(podEndMargin)) {
		r.markStarting(server, "PodNotReady", "waiting for the previous process to end")
		server.Status.StartRequestedAt = nil
		return ctrl.Result{RequeueAfter: requeueStarting}, r.patchStatus(ctx, server)
	}
	if replaced, err := r.replaceStalePod(ctx, server, current); err != nil {
		return ctrl.Result{}, err
	} else if replaced {
		server.Status.AutoRestarts = 0
		server.Status.StartRequestedAt = nil
		r.markStarting(server, "SpecChanged", "the spec changed while the pod was not ready; recreated the pod from the new spec")
		if err := r.patchStatus(ctx, server); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeueStarting}, nil
	}
	closed, limit := portClosed(server, pod, r.now().Time), closedPortLimit(server)
	if r.noteStall(client.ObjectKeyFromObject(server), gameContainerID(pod), closed) >= limit {
		return ctrl.Result{}, r.restartHung(ctx, server, pod, limit)
	}
	r.markStarting(server, "PodNotReady", "waiting for pod TCP readiness")
	if closed {
		// Whichever process follows this one gets the full start time.
		server.Status.StartRequestedAt = nil
	}
	if r.startupTimedOut(server) {
		r.markFailed(server, v1alpha1.ReasonStartupTimeout, "pod did not become ready within startup timeout")
		if err := r.recoverFailedStart(ctx, server, startupTimeout(server)); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.patchStatus(ctx, server); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: r.startingRequeue(server, startupTimeout(server))}, nil
}

func (r *Reconciler) probeRunningServer(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (PlayerCount, ctrl.Result, bool, error) {
	if !server.Spec.Rcon.Enabled {
		return PlayerCount{}, ctrl.Result{}, false, nil
	}
	password, err := r.rconPassword(ctx, server)
	if server.Status.Ready && errors.Is(err, errSecretUnread) {
		return PlayerCount{}, ctrl.Result{}, true, err
	}
	if err != nil {
		r.markStarting(server, "RconSecretUnavailable", err.Error())
		if perr := r.patchStatus(ctx, server); perr != nil {
			return PlayerCount{}, ctrl.Result{}, true, perr
		}
		return PlayerCount{}, ctrl.Result{RequeueAfter: requeueSecret}, true, nil
	}
	addr := rconAddress(server, pod)
	pc, err := r.prober(server).Probe(ctx, addr, password)
	// Only a pod that hibernates runs without the game's own watchdog, so elsewhere an unanswered list is left to that one.
	hung := pc.Stalled && pod != nil && server.Status.Run.Ready && (err != nil || podHibernates(pod)) &&
		!liveBackupFreezing(server, r.now().Time)
	if r.noteStall(client.ObjectKeyFromObject(server), gameContainerID(pod), hung) >= stallLimit {
		return PlayerCount{}, ctrl.Result{}, true, r.restartHung(ctx, server, pod, stallLimit)
	}
	if err != nil {
		// Require consecutive probe misses before demoting a Running server.
		if server.Status.Phase == v1alpha1.PhaseRunning && r.noteProbeFailure(client.ObjectKeyFromObject(server)) < runningProbeMissesBeforeDegrade {
			return PlayerCount{}, ctrl.Result{RequeueAfter: requeueProbeRetry}, true, nil
		}
		msg, named := probeFailureMessage(err)
		if !named {
			log.FromContext(ctx).Info("RCON probe failed", "error", err.Error())
		}
		r.markStarting(server, "RconNotReachable", msg)
		if r.readinessTimedOut(server) {
			r.markFailed(server, v1alpha1.ReasonReadinessTimeout, "RCON probe did not succeed within readiness timeout")
			if err := r.recoverFailedStart(ctx, server, readinessTimeout(server)); err != nil {
				return PlayerCount{}, ctrl.Result{}, true, err
			}
		}
		if perr := r.patchStatus(ctx, server); perr != nil {
			return PlayerCount{}, ctrl.Result{}, true, perr
		}
		return PlayerCount{}, ctrl.Result{RequeueAfter: r.startingRequeue(server, readinessTimeout(server))}, true, nil
	}
	r.clearProbeFailures(client.ObjectKeyFromObject(server))
	if server.Status.SavingOff && !pc.Stalled && !liveBackupFreezing(server, r.now().Time) {
		r.resumeSaving(ctx, server, addr, password)
	}
	if pc.Known {
		r.setCondition(server, v1alpha1.ConditionPlayersCounted, metav1.ConditionTrue, "Counted", "RCON list reply read")
	} else {
		r.setCondition(server, v1alpha1.ConditionPlayersCounted, metav1.ConditionFalse, "ListUnreadable",
			"RCON list failed or its reply matched no known format; idle auto-stop is paused until the player count can be read")
	}
	return pc, ctrl.Result{}, false, nil
}

func (r *Reconciler) reconcileIdleTimer(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod, players PlayerCount) (ctrl.Result, bool, error) {
	// Unknown player counts must neither start nor clear the empty-server timer.
	if !players.Known || !idleStopApplies(server) {
		return ctrl.Result{}, false, nil
	}
	if players.Online > 0 {
		server.Status.EmptySince = nil
		return ctrl.Result{}, false, nil
	}
	if server.Status.EmptySince == nil {
		if now := r.now(); !arriving(server, now) {
			server.Status.EmptySince = &now
		}
		return ctrl.Result{}, false, nil
	}
	if used, err := time.Parse(time.RFC3339, server.Annotations[v1alpha1.AnnotationPanelUsed]); err == nil &&
		used.After(server.Status.EmptySince.Time) && !used.After(r.now().Time) {
		server.Status.EmptySince = &metav1.Time{Time: used}
	}
	if !idleDeadlineReached(server.Status.EmptySince, r.now().Time, server.Spec.Idle.EmptySecondsBeforeStop) {
		return ctrl.Result{}, false, nil
	}
	if liveBackupFreezing(server, r.now().Time) {
		// Preserve EmptySince while live backup delays stopping so shutdown follows thaw.
		return ctrl.Result{RequeueAfter: liveBackupPoll}, true, nil
	}
	if r.canHibernate(server, pod) {
		res, err := r.beginHibernate(ctx, server, pod)
		return res, true, err
	}
	if err := r.stopFor(ctx, server, v1alpha1.StopIdle); err != nil {
		return ctrl.Result{}, true, err
	}
	msg := fmt.Sprintf("no players online for %ds; set desiredState to Stopped", server.Spec.Idle.EmptySecondsBeforeStop)
	log.FromContext(ctx).Info("idle stop", "emptySeconds", server.Spec.Idle.EmptySecondsBeforeStop)
	r.event(server, corev1.EventTypeNormal, "IdleStop", msg)
	return ctrl.Result{}, true, nil
}

func (r *Reconciler) reconcileRunning(ctx context.Context, server *v1alpha1.MinecraftServer) (ctrl.Result, error) {
	if a := server.Status.AutoStop; a != nil {
		if server.Generation < a.Generation {
			return ctrl.Result{}, r.setDesiredState(ctx, server, v1alpha1.DesiredStopped)
		}
		server.Status.AutoStop = nil
		server.Status.Crashes = 0
	}
	if server.Status.StopNoticeAt != nil {
		if err := r.callOffStop(ctx, server); err != nil {
			return ctrl.Result{}, err
		}
	}
	if kind, held, err := r.maintenanceHold(ctx, server); err != nil {
		return ctrl.Result{}, err
	} else if held {
		// Keep the start anchor unchanged during restore so maintenance time cannot exhaust startup timeout.
		server.Status.ObservedGeneration = server.Generation
		r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "MaintenanceInProgress",
			"waiting for the "+kind+" on this server's world to finish before starting")
		if err := r.patchStatus(ctx, server); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeueMaintenance}, nil
	}

	pod, err := r.gamePod(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	if stopping, err := r.observeRun(ctx, server, pod); err != nil || stopping {
		return ctrl.Result{}, err
	}
	if res, offline, err := r.checkExecutionNodeOnline(ctx, server, pod); err != nil || offline {
		return res, err
	}

	missingPolicies, err := r.missingBaselineNetworkPolicies(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(missingPolicies) > 0 {
		return r.holdStart(ctx, server, "NetworkPolicyMissing",
			"missing or invalid baseline NetworkPolicy: "+strings.Join(missingPolicies, ", "))
	}
	addr, err := r.nodeReachableFromServers(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	if addr != "" {
		return r.holdStart(ctx, server, "NodeAddressReachable", ServerEgressPolicy+" lets game servers reach node address "+addr+
			"; deny it with networkPolicies.serverEgressDenyCIDRs or narrow serverEgressAllowCIDRs")
	}

	endpointAddress, err := r.ensureServices(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	// Create the RCON Secret before the StatefulSet to avoid CreateContainerConfigError from an unresolved secretKeyRef.
	passwordStamp, err := r.ensureRconSecret(ctx, server)
	if server.Status.Ready && errors.Is(err, errSecretUnread) {
		return ctrl.Result{}, err
	}
	if err != nil {
		r.markStarting(server, "RconSecretUnavailable", err.Error())
		// Time in which the operator holds the start back does not count towards the start time limit.
		server.Status.StartRequestedAt = nil
		if perr := r.patchStatus(ctx, server); perr != nil {
			return ctrl.Result{}, perr
		}
		return ctrl.Result{RequeueAfter: requeueSecret}, nil
	}

	if server.IsProgram() {
		if err := r.applyReach(ctx, server); err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{}, err
			}
			return r.holdStart(ctx, server, "ReachNotApplied", "what the program may connect to could not be applied: "+err.Error())
		}
	}

	desired, err := r.desiredStatefulSet(server, passwordStamp)
	if err != nil {
		r.markFailed(server, statefulSetErrorReason(err), err.Error())
		return ctrl.Result{}, r.patchStatus(ctx, server)
	}
	if err := controllerutil.SetControllerReference(server, desired, r.Scheme); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.applyStatefulSet(ctx, desired, keepsTemplate(server, pod)); err != nil {
		return ctrl.Result{}, err
	}

	var current appsv1.StatefulSet
	if err := r.Get(ctx, client.ObjectKeyFromObject(desired), &current); err != nil {
		return ctrl.Result{}, err
	}
	if current.Status.ReadyReplicas < 1 || (pod != nil && pod.DeletionTimestamp != nil) {
		return r.reconcilePodNotReady(ctx, server, pod, &current)
	}
	if endpointAddress == "" {
		r.markStarting(server, "ServiceAddressPending", "waiting for the client Service ClusterIP")
		if err := r.patchStatus(ctx, server); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeueStarting}, nil
	}

	players, res, handled, err := r.probeRunningServer(ctx, server, pod)
	if handled || err != nil {
		return res, err
	}
	if res, handled, err := r.reconcileIdleTimer(ctx, server, pod, players); handled || err != nil {
		return res, err
	}

	r.markRunningReady(server, players, endpointAddress)
	if err := r.patchStatus(ctx, server); err != nil {
		return ctrl.Result{}, err
	}
	requeue := nextRunningRequeue(server, r.now().Time)
	if players.Stalled || server.Status.SavingOff {
		requeue = min(requeue, requeueProbeRetry)
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// keepsTemplate reports a pod whose process serves players or has served them, for which a changed template waits.
func keepsTemplate(server *v1alpha1.MinecraftServer, pod *corev1.Pod) bool {
	// The login space holds no world, so its changed template takes effect at once.
	if isLoginSpace(server) || pod == nil || pod.DeletionTimestamp != nil {
		return false
	}
	return podReady(pod) || server.Status.Run.Ready && server.Status.Run.PodUID == string(pod.UID)
}

func resolveExecutionNode(server *v1alpha1.MinecraftServer, pod *corev1.Pod, controllerNode string) string {
	if server.Spec.NodeName != "" {
		return server.Spec.NodeName
	}
	if pod != nil && pod.Spec.NodeName != "" {
		return pod.Spec.NodeName
	}
	return controllerNode
}

func statefulSetErrorReason(err error) string {
	if errors.Is(err, errNoFelisImage) {
		return "EgressGateUnavailable"
	}
	return "InvalidSpec"
}

// holdStart keeps the server starting for reason, warns with msg, and retries later.
func (r *Reconciler) holdStart(ctx context.Context, server *v1alpha1.MinecraftServer, reason, msg string) (ctrl.Result, error) {
	r.markStarting(server, reason, msg)
	server.Status.StartRequestedAt = nil
	r.event(server, corev1.EventTypeWarning, reason, msg)
	if err := r.patchStatus(ctx, server); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: requeueSecret}, nil
}

func requiredBaselineNetworkPolicies(server *v1alpha1.MinecraftServer) []string {
	req := []string{
		"felis-default-deny-ingress",
		"felis-allow-rcon-from-control-plane",
		"felis-allow-game-from-velocity",
		ServerEgressPolicy,
	}
	if isLoginSpace(server) {
		req = append(req, "felis-login-to-internal-api")
	}
	return req
}

func baselineNetworkPolicyValid(name string, np *networkingv1.NetworkPolicy) bool {
	kinds := np.Spec.PolicyTypes
	switch name {
	case "felis-default-deny-ingress":
		return len(np.Spec.PodSelector.MatchLabels) == 0 &&
			len(np.Spec.PodSelector.MatchExpressions) == 0 &&
			slices.Contains(kinds, networkingv1.PolicyTypeIngress) &&
			len(np.Spec.Ingress) == 0
	case "felis-allow-rcon-from-control-plane", "felis-allow-game-from-velocity":
		return slices.Contains(kinds, networkingv1.PolicyTypeIngress)
	case ServerEgressPolicy, "felis-login-to-internal-api":
		return slices.Contains(kinds, networkingv1.PolicyTypeEgress)
	default:
		return false
	}
}

func (r *Reconciler) missingBaselineNetworkPolicies(ctx context.Context, server *v1alpha1.MinecraftServer) ([]string, error) {
	var missing []string
	for _, name := range requiredBaselineNetworkPolicies(server) {
		var np networkingv1.NetworkPolicy
		err := r.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: name}, &np)
		if apierrors.IsNotFound(err) {
			missing = append(missing, name)
			continue
		}
		if err != nil {
			return nil, err
		}
		if !baselineNetworkPolicyValid(name, &np) {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

func idleDeadlineReached(emptySince *metav1.Time, now time.Time, thresholdSec int32) bool {
	if emptySince == nil {
		return false
	}
	return now.Sub(emptySince.Time).Seconds() >= float64(thresholdSec)
}

// Player joins do not modify the CRD, so a server with an idle limit is polled, and looked at once more when the limit ends.
func nextRunningRequeue(server *v1alpha1.MinecraftServer, now time.Time) time.Duration {
	if !server.Spec.Rcon.Enabled || !idleStopApplies(server) {
		return requeueRunningProbe
	}
	if server.Status.EmptySince != nil {
		deadline := server.Status.EmptySince.Time.Add(time.Duration(server.Spec.Idle.EmptySecondsBeforeStop) * time.Second)
		if wait := deadline.Sub(now); wait > 0 {
			return min(wait, requeueIdleProbe)
		}
	}
	return requeueIdleProbe
}

// System servers cannot idle-stop because shutting down the login gate would prevent player ingress.
func idleStopApplies(server *v1alpha1.MinecraftServer) bool {
	return server.Labels[v1alpha1.LabelSystemRole] == "" &&
		server.Spec.Idle.AutoStopEnabled && server.Spec.Idle.EmptySecondsBeforeStop > 0
}

func arriving(server *v1alpha1.MinecraftServer, now metav1.Time) bool {
	ready := server.Status.ReadySignalAt
	return ready == nil || now.Time.Before(ready.Add(arrivalWindow))
}

func (r *Reconciler) reconcileStopped(ctx context.Context, server *v1alpha1.MinecraftServer) (ctrl.Result, error) {
	var sts appsv1.StatefulSet
	err := r.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name}, &sts)
	if apierrors.IsNotFound(err) {
		server.Status.Hibernation = nil
		r.markStopped(server)
		return ctrl.Result{}, r.patchStatus(ctx, server)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if server.Status.Hibernation != nil {
		return r.stopFrozen(ctx, server, &sts)
	}

	hung, err := r.hungPod(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		if hung == nil {
			if wait, err := r.noticeStop(ctx, server, &sts); err != nil || wait > 0 {
				return ctrl.Result{RequeueAfter: wait}, err
			}
		}
		// Wait for live-backup thaw so shutdown saving cannot tear the staged copy.
		if liveBackupFreezing(server, r.now().Time) {
			return ctrl.Result{RequeueAfter: liveBackupPoll}, nil
		}
		// Committing the stop before the save makes a late cancellation conflict instead of being undone by the scale-down.
		if server.Status.StopNoticeAt != nil {
			r.markStopping(server)
			if err := r.patchStatus(ctx, server); err != nil {
				return ctrl.Result{}, err
			}
			r.broadcast(ctx, server, stopNowText)
		}
		// The kubelet keeps to the grace period a stop began with, so the short one of a hung process comes before the scale-down.
		if hung == nil {
			r.saveBeforeStop(ctx, server, &sts)
		} else if err := r.endHung(ctx, server, hung); err != nil {
			return ctrl.Result{}, err
		}
		zero := int32(0)
		sts.Spec.Replicas = &zero
		if err := r.Update(ctx, &sts); err != nil {
			return ctrl.Result{}, err
		}
	}

	if sts.Status.Replicas > 0 || sts.Status.ReadyReplicas > 0 {
		r.markStopping(server)
		if err := r.patchStatus(ctx, server); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeueStopping}, nil
	}

	r.markStopped(server)
	return ctrl.Result{}, r.patchStatus(ctx, server)
}

const (
	stopNoticeText = "[Felis] 服务器将在 30 秒后关闭，请尽快找安全的地方 / This server stops in 30 seconds"
	stopNowText    = "[Felis] 正在保存世界并关闭服务器 / Saving the world and stopping now"
)

// noticeStop returns zero when no players can be notified; idle stops do not wait for an undeliverable warning.
func (r *Reconciler) noticeStop(ctx context.Context, server *v1alpha1.MinecraftServer, sts *appsv1.StatefulSet) (time.Duration, error) {
	if at := server.Status.StopNoticeAt; at != nil {
		return max(0, at.Time.Add(v1alpha1.StopNoticeWindow).Sub(r.now().Time)), nil
	}
	if server.Status.Phase == v1alpha1.PhaseStopping || sts.Status.ReadyReplicas == 0 || !r.warnPlayers(ctx, server, stopNoticeText) {
		return 0, nil
	}
	now := r.now()
	server.Status.StopNoticeAt = &now
	if err := r.patchStatus(ctx, server); err != nil {
		return 0, err
	}
	r.event(server, corev1.EventTypeNormal, "StopNotice",
		fmt.Sprintf("players warned; stopping in %s", v1alpha1.StopNoticeWindow))
	return v1alpha1.StopNoticeWindow, nil
}

// warnPlayers returns false when nobody is online or the warning cannot be delivered.
func (r *Reconciler) warnPlayers(ctx context.Context, server *v1alpha1.MinecraftServer, text string) bool {
	if !server.Spec.Rcon.Enabled {
		return false
	}
	addr, password, err := r.rconTarget(ctx, server)
	if err != nil {
		return false
	}
	players, err := r.prober(server).Probe(ctx, addr, password)
	if err != nil || (players.Known && players.Online == 0) {
		return false
	}
	if err := r.prober(server).Broadcast(ctx, addr, password, text); err != nil {
		ctrl.LoggerFrom(ctx).Info("could not warn players; going ahead now", "error", err.Error())
		return false
	}
	return true
}

func (r *Reconciler) callOffStop(ctx context.Context, server *v1alpha1.MinecraftServer) error {
	r.broadcast(ctx, server, v1alpha1.StopCalledOffText)
	server.Status.StopNoticeAt = nil
	return r.patchStatus(ctx, server)
}

func (r *Reconciler) broadcast(ctx context.Context, server *v1alpha1.MinecraftServer, text string) {
	if !server.Spec.Rcon.Enabled {
		return
	}
	addr, password, err := r.rconTarget(ctx, server)
	if err != nil {
		return
	}
	if err := r.prober(server).Broadcast(ctx, addr, password, text); err != nil {
		ctrl.LoggerFrom(ctx).Info("player broadcast failed", "error", err.Error())
	}
}

func (r *Reconciler) saveBeforeStop(ctx context.Context, server *v1alpha1.MinecraftServer, sts *appsv1.StatefulSet) {
	if !server.Spec.Rcon.Enabled || sts.Status.ReadyReplicas == 0 {
		return
	}
	logger := ctrl.LoggerFrom(ctx)
	addr, password, err := r.rconTarget(ctx, server)
	if err != nil {
		logger.Info("skipping pre-stop world save: RCON password or pod unavailable")
		return
	}
	start := time.Now()
	if err := r.prober(server).Save(ctx, addr, password); err != nil {
		logger.Info("pre-stop world save failed; stopping anyway, the server saves again on SIGTERM",
			"elapsed", time.Since(start).Round(time.Millisecond).String())
	} else {
		logger.Info("pre-stop world save done", "elapsed", time.Since(start).Round(time.Millisecond).String())
	}
	if len(server.Spec.Lifecycle.StopCommands) == 0 {
		return
	}
	start = time.Now()
	if err := r.prober(server).Commands(ctx, addr, password, server.Spec.Lifecycle.StopCommands); err != nil {
		logger.Info("pre-stop commands failed; stopping anyway", "count", len(server.Spec.Lifecycle.StopCommands),
			"elapsed", time.Since(start).Round(time.Millisecond).String())
	}
}

// maintenanceHold gates only Pods about to be created, not workloads already scaled up.
func (r *Reconciler) maintenanceHold(ctx context.Context, server *v1alpha1.MinecraftServer) (string, bool, error) {
	if r.Jobs == nil {
		return "", false, nil
	}
	if zero, err := r.scaledToZero(ctx, server); err != nil || !zero {
		return "", false, err
	}
	var jobs batchv1.JobList
	if err := r.Jobs.List(ctx, &jobs, client.InNamespace(server.Namespace),
		client.MatchingLabels{maintenance.LabelServer: server.Name}); err != nil {
		return "", false, err
	}
	kind, held := maintenance.Holder(server.Name, server.Annotations, jobs.Items, r.now().Time)
	return kind, held, nil
}

// scaledToZero reports whether the server has no game pod and none requested, so the next step creates one.
func (r *Reconciler) scaledToZero(ctx context.Context, server *v1alpha1.MinecraftServer) (bool, error) {
	var sts appsv1.StatefulSet
	err := r.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name}, &sts)
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return sts.Spec.Replicas != nil && *sts.Spec.Replicas <= 0 && sts.Status.Replicas <= 0, nil
}

func (r *Reconciler) ensureServices(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	endpointAddress := ""
	for _, svc := range []*corev1.Service{buildHeadlessService(server), buildClientService(server)} {
		if err := controllerutil.SetControllerReference(server, svc, r.Scheme); err != nil {
			return "", err
		}
		if err := r.applyService(ctx, server, svc); err != nil {
			return "", err
		}
		if svc.Name == server.Name {
			var current corev1.Service
			if err := r.Get(ctx, client.ObjectKeyFromObject(svc), &current); err != nil {
				return "", err
			}
			if current.Spec.ClusterIP != "" && current.Spec.ClusterIP != corev1.ClusterIPNone {
				endpointAddress = fmt.Sprintf("%s:%d", current.Spec.ClusterIP, GamePort)
			}
		}
	}
	return endpointAddress, nil
}

// errSecretUnread marks an RCON Secret that the API server did not deliver, which says nothing about the server.
var errSecretUnread = errors.New("could not read the RCON Secret")

// ensureRconSecret creates once and fingerprints the stored value; it never rotates existing credentials.
func (r *Reconciler) ensureRconSecret(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	if !server.Spec.Rcon.Enabled {
		return "", nil
	}
	ref := server.Spec.Rcon.SecretRef
	if ref.Name == "" || ref.Key == "" {
		return "", fmt.Errorf("rcon.secretRef.name and .key are required when rcon is enabled")
	}
	var existing corev1.Secret
	err := r.secretReader().Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: ref.Name}, &existing)
	if err == nil {
		if b, ok := existing.Data[ref.Key]; ok {
			return rconStamp(b), nil
		}
		return "", fmt.Errorf("secret %s exists but has no key %q", ref.Name, ref.Key)
	}
	if !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("%w: %w", errSecretUnread, err)
	}

	password := randid.Hex(16)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ref.Name,
			Namespace: server.Namespace,
			Labels:    map[string]string{v1alpha1.LabelServer: server.Name},
		},
		Type: corev1.SecretTypeOpaque,
		// Use Data because StringData is write-only and reads back empty.
		Data: map[string][]byte{ref.Key: []byte(password)},
	}
	if err := controllerutil.SetControllerReference(server, secret, r.Scheme); err != nil {
		return "", err
	}
	if err := r.Create(ctx, secret); err != nil {
		// Read the concurrent creator's value before fingerprinting to avoid a redundant second Pod restart.
		if apierrors.IsAlreadyExists(err) {
			var winner corev1.Secret
			if gerr := r.secretReader().Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: ref.Name}, &winner); gerr != nil {
				return "", gerr
			}
			return rconStamp(winner.Data[ref.Key]), nil
		}
		return "", err
	}
	log.FromContext(ctx).Info("provisioned the RCON password Secret", "secret", ref.Name)
	r.event(server, corev1.EventTypeNormal, "RconSecretCreated", "created the RCON password Secret "+ref.Name)
	return rconStamp([]byte(password)), nil
}

func (r *Reconciler) secretReader() client.Reader {
	if r.Secrets != nil {
		return r.Secrets
	}
	return r.Client
}

func (r *Reconciler) podReader() client.Reader {
	if r.Pods != nil {
		return r.Pods
	}
	return r.Client
}

// replaceStalePod recreates not-ready Pods because OrderedReady cannot roll them to a repaired template on its own.
func (r *Reconciler) replaceStalePod(ctx context.Context, server *v1alpha1.MinecraftServer, sts *appsv1.StatefulSet) (bool, error) {
	update := sts.Status.UpdateRevision
	if update == "" || sts.Status.ObservedGeneration < sts.Generation {
		return false, nil
	}
	var pod corev1.Pod
	if err := r.podReader().Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name + "-0"}, &pod); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if pod.DeletionTimestamp != nil || pod.Labels[appsv1.ControllerRevisionHashLabelKey] == update || podReady(&pod) {
		return false, nil
	}
	// Require the checked UID so a concurrent StatefulSet replacement cannot be deleted.
	if err := r.Delete(ctx, &pod, client.Preconditions{UID: &pod.UID}); err != nil {
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return false, nil
		}
		return false, err
	}
	log.FromContext(ctx).Info("recreated a pod left on an old spec", "pod", pod.Name, "revision", pod.Labels[appsv1.ControllerRevisionHashLabelKey], "updateRevision", update)
	r.event(server, corev1.EventTypeNormal, "PodReplaced", "the spec changed while the pod was not ready; recreated the pod from the new spec")
	return true, nil
}

func podReady(pod *corev1.Pod) bool {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func (r *Reconciler) rconTarget(ctx context.Context, server *v1alpha1.MinecraftServer) (addr, password string, err error) {
	if password, err = r.rconPassword(ctx, server); err != nil {
		return "", "", err
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil {
		return "", "", err
	}
	return rconAddress(server, pod), password, nil
}

func (r *Reconciler) rconPassword(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	ref := server.Spec.Rcon.SecretRef
	if ref.Name == "" || ref.Key == "" {
		return "", fmt.Errorf("rcon.secretRef.name and .key are required when rcon is enabled")
	}
	var secret corev1.Secret
	err := r.secretReader().Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: ref.Name}, &secret)
	if apierrors.IsNotFound(err) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSecretUnread, err)
	}
	b, ok := secret.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("secret %q has no key %q", ref.Name, ref.Key)
	}
	return string(b), nil
}

// applyStatefulSet holds back a changed template under keepPod until the next start unless the RCON password was reprovisioned.
func (r *Reconciler) applyStatefulSet(ctx context.Context, desired *appsv1.StatefulSet, keepPod bool) error {
	stamp, err := podTemplateStamp(&desired.Spec.Template, r.FelisImage)
	if err != nil {
		return err
	}
	if desired.Annotations == nil {
		desired.Annotations = map[string]string{}
	}
	desired.Annotations[PodTemplateAnnotation] = stamp

	var existing appsv1.StatefulSet
	err = r.Get(ctx, client.ObjectKeyFromObject(desired), &existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, desired)
	}
	if err != nil {
		return err
	}
	running := existing.Spec.Replicas != nil && *existing.Spec.Replicas > 0
	existing.Labels = desired.Labels
	existing.Spec.Replicas = desired.Spec.Replicas
	sameRcon := existing.Spec.Template.Annotations[RconSecretAnnotation] == desired.Spec.Template.Annotations[RconSecretAnnotation]
	if running && (existing.Annotations[PodTemplateAnnotation] == stamp || keepPod && sameRcon) {
		return r.Update(ctx, &existing)
	}
	existing.Spec.Template = desired.Spec.Template
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	existing.Annotations[PodTemplateAnnotation] = stamp
	return r.Update(ctx, &existing)
}

func (r *Reconciler) applyService(ctx context.Context, server *v1alpha1.MinecraftServer, desired *corev1.Service) error {
	var existing corev1.Service
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, desired)
	}
	if err != nil {
		return err
	}
	if !controlsExtraResource(server, &existing) {
		return fmt.Errorf("service %s/%s is not controlled by MinecraftServer %s", existing.Namespace, existing.Name, server.Name)
	}
	desired.ResourceVersion = existing.ResourceVersion
	desired.Spec.ClusterIP = existing.Spec.ClusterIP
	desired.Spec.ClusterIPs = existing.Spec.ClusterIPs
	return r.Update(ctx, desired)
}

// patchStatus stores the status together with the lifecycle event that its phase change calls for.
func (r *Reconciler) patchStatus(ctx context.Context, server *v1alpha1.MinecraftServer) error {
	stored, tracked := ctx.Value(storedPhaseKey{}).(*storedPhase)
	if !tracked {
		return r.Status().Update(ctx, server)
	}
	events := server.Status.Events
	r.noteLifecycle(server, *stored)
	if err := r.Status().Update(ctx, server); err != nil {
		server.Status.Events = events
		return err
	}
	*stored = phaseOf(&server.Status)
	return nil
}

func (r *Reconciler) markStarting(server *v1alpha1.MinecraftServer, reason, msg string) {
	server.Status.Phase = v1alpha1.PhaseStarting
	server.Status.Ready = false
	server.Status.ObservedGeneration = server.Generation
	// Set once per start attempt and clear on stop to anchor startup-duration measurement.
	if server.Status.StartRequestedAt == nil {
		t := r.now()
		server.Status.StartRequestedAt = &t
	}
	// Clear ready time so each new start is measured.
	server.Status.ReadySignalAt = nil
	server.Status.EmptySince = nil
	server.Status.Players = v1alpha1.PlayersStatus{}
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointFallback, Address: server.Spec.FallbackServer}
	server.Status.LiveMotd = server.Spec.Motd.Starting
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, reason, msg)
	r.setCondition(server, v1alpha1.ConditionRconReached, metav1.ConditionFalse, reason, msg)
}

func (r *Reconciler) markRunningReady(server *v1alpha1.MinecraftServer, players PlayerCount, endpointAddress string) {
	server.Status.AutoRestarts = 0
	server.Status.Phase = v1alpha1.PhaseRunning
	server.Status.Ready = true
	server.Status.Run.Ready = true
	server.Status.ObservedGeneration = server.Generation
	// Retain the last displayed count when sampling fails.
	if players.Known {
		server.Status.Players = v1alpha1.PlayersStatus{Online: players.Online, Max: players.Max}
	}
	if server.Status.ReadySignalAt == nil {
		t := r.now()
		server.Status.ReadySignalAt = &t
		// A nil StartRequestedAt means the server never entered Starting.
		if server.Status.StartRequestedAt != nil {
			metrics.StartDurationSeconds.Observe(t.Sub(server.Status.StartRequestedAt.Time).Seconds())
		}
	}
	// Clear the anchor so later Pod failures receive a fresh startup budget.
	server.Status.StartRequestedAt = nil
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointDirect, Address: endpointAddress}
	server.Status.LiveMotd = server.Spec.Motd.Running
	r.setCondition(server, v1alpha1.ConditionRconReached, metav1.ConditionTrue, "Probed", "RCON probe succeeded")
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionTrue, "RconReached", "server is accepting RCON")
	r.setCondition(server, v1alpha1.ConditionProvisioned, metav1.ConditionTrue, "Provisioned", "server is provisioned and accepting RCON")
}

func (r *Reconciler) markStopping(server *v1alpha1.MinecraftServer) {
	server.Status.Phase = v1alpha1.PhaseStopping
	server.Status.StopNoticeAt = nil
	// A wake during scale-down must not inherit the previous run's idle timer.
	server.Status.EmptySince = nil
	server.Status.ReadySignalAt = nil
	server.Status.Ready = false
	server.Status.Players = v1alpha1.PlayersStatus{}
	server.Status.ObservedGeneration = server.Generation
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointFallback, Address: server.Spec.FallbackServer}
	server.Status.LiveMotd = server.Spec.Motd.Stopped
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "Stopping", "scaling down")
}

func (r *Reconciler) markStopped(server *v1alpha1.MinecraftServer) {
	server.Status.AutoRestarts = 0
	server.Status.Phase = v1alpha1.PhaseStopped
	// A host restart while the server is stopped must not count for its next start.
	server.Status.Run = v1alpha1.RunStatus{}
	server.Status.StopNoticeAt = nil
	server.Status.Ready = false
	server.Status.ObservedGeneration = server.Generation
	server.Status.ReadySignalAt = nil
	server.Status.StartRequestedAt = nil
	server.Status.EmptySince = nil
	server.Status.Players = v1alpha1.PlayersStatus{}
	server.Status.SavingOff = false
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointFallback, Address: server.Spec.FallbackServer}
	server.Status.LiveMotd = server.Spec.Motd.Stopped
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "Stopped", "desiredState is Stopped")
	r.setCondition(server, v1alpha1.ConditionRconReached, metav1.ConditionFalse, "Stopped", "server is stopped")
}

func (r *Reconciler) markFailed(server *v1alpha1.MinecraftServer, reason, msg string) {
	server.Status.Phase = v1alpha1.PhaseFailed
	server.Status.Ready = false
	server.Status.Players = v1alpha1.PlayersStatus{}
	server.Status.ObservedGeneration = server.Generation
	server.Status.LiveMotd = server.Spec.Motd.Failed
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, reason, msg)
	r.setCondition(server, v1alpha1.ConditionProvisioned, metav1.ConditionFalse, reason, msg)
}

func (r *Reconciler) setCondition(server *v1alpha1.MinecraftServer, condType string, status metav1.ConditionStatus, reason, msg string) {
	meta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: server.Generation,
		LastTransitionTime: r.now(),
	})
}

func (r *Reconciler) startupTimedOut(server *v1alpha1.MinecraftServer) bool {
	if server.Status.StartRequestedAt == nil {
		return false
	}
	return r.now().Time.Sub(server.Status.StartRequestedAt.Time) >= startupTimeout(server)
}

func startupTimeout(server *v1alpha1.MinecraftServer) time.Duration {
	return time.Duration(cmp.Or(server.Spec.Startup.TimeoutSeconds, v1alpha1.DefaultStartTimeoutSeconds)) * time.Second
}

func (r *Reconciler) readinessTimedOut(server *v1alpha1.MinecraftServer) bool {
	if server.Status.StartRequestedAt == nil {
		return false
	}
	return r.now().Time.Sub(server.Status.StartRequestedAt.Time) >= readinessTimeout(server)
}

func readinessTimeout(server *v1alpha1.MinecraftServer) time.Duration {
	return time.Duration(cmp.Or(server.Spec.Startup.ReadinessTimeoutSeconds, v1alpha1.DefaultStartTimeoutSeconds)) * time.Second
}

func (r *Reconciler) startingRequeue(server *v1alpha1.MinecraftServer, timeout time.Duration) time.Duration {
	if server.Status.Phase != v1alpha1.PhaseFailed {
		return requeueStarting
	}
	n := server.Status.AutoRestarts
	if n >= maxAutoRestarts || server.Status.StartRequestedAt == nil {
		return requeueFailed
	}
	wait := server.Status.StartRequestedAt.Add(timeout + autoRestartBaseBackoff<<n).Sub(r.now().Time)
	return max(wait, requeueStarting)
}

func (r *Reconciler) noteProbeFailure(key types.NamespacedName) int {
	r.probeMu.Lock()
	defer r.probeMu.Unlock()
	if r.probeFailures == nil {
		r.probeFailures = map[types.NamespacedName]int{}
	}
	r.probeFailures[key]++
	return r.probeFailures[key]
}

func (r *Reconciler) clearProbeFailures(key types.NamespacedName) {
	r.probeMu.Lock()
	defer r.probeMu.Unlock()
	delete(r.probeFailures, key)
}

func (r *Reconciler) forgetProbes(key types.NamespacedName) {
	r.clearProbeFailures(key)
	r.noteStall(key, "", false)
}

// recoverFailedStart uses bounded exponential backoff and reanchors timeouts; exhausted attempts wait for explicit recovery.
func (r *Reconciler) recoverFailedStart(ctx context.Context, server *v1alpha1.MinecraftServer, timeout time.Duration) error {
	n := server.Status.AutoRestarts
	if n >= maxAutoRestarts || server.Status.StartRequestedAt == nil {
		return nil
	}
	due := server.Status.StartRequestedAt.Add(timeout + autoRestartBaseBackoff<<n)
	if r.now().Time.Before(due) {
		return nil
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace}}
	if err := r.Delete(ctx, pod); client.IgnoreNotFound(err) != nil {
		return err
	}
	now := r.now()
	server.Status.AutoRestarts = n + 1
	server.Status.LastAutoRestartAt = &now
	server.Status.StartRequestedAt = nil
	r.markStarting(server, "AutoRestart", fmt.Sprintf("start timed out; recreated the pod (attempt %d of %d)", n+1, maxAutoRestarts))
	return nil
}

// liveBackupWait exceeds the API freeze cap so abandoned freezes cannot block shutdown indefinitely.
const liveBackupWait = 6 * time.Minute

const liveBackupPoll = 2 * time.Second

func liveBackupFreezing(server *v1alpha1.MinecraftServer, now time.Time) bool {
	raw := server.Annotations[v1alpha1.AnnotationLiveBackup]
	if raw == "" {
		return false
	}
	var f struct {
		Started time.Time `json:"started"`
	}
	if err := json.Unmarshal([]byte(raw), &f); err != nil || f.Started.IsZero() {
		return false
	}
	return now.Sub(f.Started).Abs() < liveBackupWait
}

func (r *Reconciler) floats(server *v1alpha1.MinecraftServer) bool {
	return r.ControllerHA && server.Labels[v1alpha1.LabelSystemRole] != "" && server.Spec.NodeName == ""
}
