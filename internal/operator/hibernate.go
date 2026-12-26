package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/hibernate"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	// envHibernate tells `felis launch` to switch off the game's own watchdog, which a long freeze would trip.
	envHibernate = "FELIS_HIBERNATE"
	// LabelHibernateJob marks the node Jobs that freeze and thaw a server.
	LabelHibernateJob = v1alpha1.GroupName + "/hibernate"
	// frozenMemory is what a hibernated pod keeps reserved once its process sits in swap.
	frozenMemory = "128Mi"
	frozenCPU    = "10m"
	// stallLimit is how long RCON may go unanswered before a server whose own watchdog is off counts as hung.
	stallLimit = 90 * time.Second
	// hungGraceSeconds is how long a hung process may come back to life and save its world before it is killed.
	hungGraceSeconds int64 = 60
	// minClosedPortLimit is how long the kubelet's liveness probe gives servers that do not hibernate.
	minClosedPortLimit   = 2 * time.Minute
	requeueHibernateStep = 2 * time.Second
	requeueWakeBlocked   = 15 * time.Second
	requeueHibernated    = 5 * time.Minute
)

// hibernates reports whether the server is set up to hibernate when idle: managed software, RCON, not a system server.
func hibernates(server *v1alpha1.MinecraftServer) bool {
	return server.Spec.Idle.Hibernates() && server.Spec.Software != nil && server.Spec.Rcon.Enabled &&
		server.Labels[v1alpha1.LabelSystemRole] == ""
}

// podHibernates reports whether the running pod was started ready to freeze: watchdog off and no kubelet liveness probe.
func podHibernates(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	for _, c := range pod.Spec.Containers {
		if c.Name != containerName {
			continue
		}
		if c.LivenessProbe != nil {
			return false
		}
		for _, e := range c.Env {
			if e.Name == envHibernate && e.Value == "1" {
				return true
			}
		}
	}
	return false
}

func gameContainerID(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	for _, s := range pod.Status.ContainerStatuses {
		if s.Name == containerName && s.State.Running != nil {
			if _, id, ok := strings.Cut(s.ContainerID, "://"); ok {
				return id
			}
		}
	}
	return ""
}

func (r *Reconciler) canHibernate(server *v1alpha1.MinecraftServer, pod *corev1.Pod) bool {
	return r.HibernateNamespace != "" && r.FelisImage != "" && hibernates(server) && podHibernates(pod) &&
		pod.Spec.NodeName != "" && gameContainerID(pod) != ""
}

// beginHibernate stops world saving, flushes the world and records the freeze; any failure before that stops the server instead.
func (r *Reconciler) beginHibernate(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (ctrl.Result, error) {
	server.Status.SavingOff = true
	if err := r.patchStatus(ctx, server); err != nil {
		return ctrl.Result{}, err
	}
	addr := rconAddress(server, pod)
	password, err := r.rconPassword(ctx, server)
	if err == nil {
		if err = r.prober(server).Commands(ctx, addr, password, []string{"save-off"}); err == nil {
			err = r.prober(server).Save(ctx, addr, password)
		}
	}
	if err != nil {
		r.event(server, corev1.EventTypeWarning, "HibernateSkipped", "could not save the world before freezing; stopping instead: "+err.Error())
		return ctrl.Result{}, r.stopFor(ctx, server, v1alpha1.StopIdle)
	}
	// Flushing a large world takes long enough for somebody to join.
	players, err := r.prober(server).Probe(ctx, addr, password)
	if err != nil || !players.Known {
		return ctrl.Result{RequeueAfter: requeueProbeRetry}, nil
	}
	if players.Online > 0 {
		server.Status.EmptySince = nil
		return ctrl.Result{RequeueAfter: requeueHibernateStep}, r.patchStatus(ctx, server)
	}
	var game corev1.Container
	for _, c := range pod.Spec.Containers {
		if c.Name == containerName {
			game = c
		}
	}
	job := hibernateJobName("freeze", server.Name, r.now().Time)
	server.Status.Hibernation = &v1alpha1.HibernationStatus{
		Stage:         v1alpha1.HibernationFreezing,
		Job:           job,
		Since:         r.now(),
		Node:          pod.Spec.NodeName,
		Container:     gameContainerID(pod),
		MemoryRequest: quantityString(game.Resources.Requests, corev1.ResourceMemory),
		MemoryLimit:   quantityString(game.Resources.Limits, corev1.ResourceMemory),
		CPURequest:    quantityString(game.Resources.Requests, corev1.ResourceCPU),
	}
	r.markHibernating(server, "Freezing", "saving is off and the world is flushed; freezing the process")
	if err := r.patchStatus(ctx, server); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.setDesiredState(ctx, server, v1alpha1.DesiredHibernated); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("idle hibernate", "emptySeconds", server.Spec.Idle.EmptySecondsBeforeStop, "job", job)
	return ctrl.Result{RequeueAfter: requeueHibernateStep}, nil
}

func (r *Reconciler) reconcileHibernationFreezing(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod, desired v1alpha1.DesiredState) (ctrl.Result, error) {
	h := server.Status.Hibernation
	done, result, err := r.runHibernateJob(ctx, server, "freeze")
	if err != nil || !done {
		return ctrl.Result{RequeueAfter: requeueHibernateStep}, err
	}
	if !result.OK {
		return r.freezeFailed(ctx, server, desired, result)
	}
	if err := r.resize(ctx, pod, frozenResources(h)); err != nil {
		return ctrl.Result{}, err
	}
	h.Stage, h.Job, h.SwappedBytes = v1alpha1.HibernationFrozen, "", result.SwappedBytes
	r.markHibernated(server)
	r.event(server, corev1.EventTypeNormal, "Hibernated", fmt.Sprintf("froze the process and moved %d MiB to swap", result.SwappedBytes>>20))
	return ctrl.Result{RequeueAfter: hibernatedRequeue(desired)}, r.patchStatus(ctx, server)
}

// freezeFailed stops the server instead, unless somebody woke it meanwhile.
func (r *Reconciler) freezeFailed(ctx context.Context, server *v1alpha1.MinecraftServer, desired v1alpha1.DesiredState, result hibernate.Result) (ctrl.Result, error) {
	what := "could not hibernate (" + string(result.Code) + ": " + result.Message + ")"
	if !result.Code.Resumed() && desired == v1alpha1.DesiredRunning {
		r.event(server, corev1.EventTypeWarning, "HibernateFailed", what+"; resuming the process")
		r.recordHibernateJob(server, v1alpha1.HibernationThawing, "thaw")
		return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, server)
	}
	if result.Code.Resumed() {
		server.Status.Hibernation = nil
		server.Status.SavingOff = true
	}
	if desired == v1alpha1.DesiredRunning {
		r.event(server, corev1.EventTypeWarning, "HibernateFailed", what+"; the server runs on")
		r.markStarting(server, "HibernateFailed", what)
		return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, server)
	}
	// A record that stays makes the stop end the possibly frozen process from the node.
	r.event(server, corev1.EventTypeWarning, "HibernateFailed", what+"; stopping instead")
	return ctrl.Result{}, r.stopFor(ctx, server, v1alpha1.StopIdle)
}

func (r *Reconciler) reconcileHibernationGrowing(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (ctrl.Result, error) {
	h := server.Status.Hibernation
	if blocked, msg := resizeBlocked(pod); blocked {
		if h.Message != msg {
			h.Message = msg
			r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "WakeWaitingForResources", msg)
			if err := r.patchStatus(ctx, server); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{RequeueAfter: requeueWakeBlocked}, nil
	}
	if !resized(pod, originalResources(h)) {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	r.recordHibernateJob(server, v1alpha1.HibernationThawing, "thaw")
	return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, server)
}

func (r *Reconciler) reconcileHibernationThawing(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (ctrl.Result, error) {
	h := server.Status.Hibernation
	done, result, err := r.runHibernateJob(ctx, server, "thaw")
	if err != nil || !done {
		return ctrl.Result{RequeueAfter: time.Second}, err
	}
	if !result.OK && result.Code == hibernate.CodeInsufficientMemory {
		h.Stage, h.Job, h.Message = v1alpha1.HibernationGrowing, "", result.Message
		r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, "WakeWaitingForMemory", result.Message)
		return ctrl.Result{RequeueAfter: requeueWakeBlocked}, r.patchStatus(ctx, server)
	}
	if !result.OK {
		// The world was flushed before the freeze, so a cold start loses nothing that was saved.
		r.event(server, corev1.EventTypeWarning, "WakeFailed", "could not resume the frozen process ("+result.Message+"); starting the server afresh")
		r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventStopped, Reason: v1alpha1.ReasonWakeFailed})
		_, err := r.killFrozen(ctx, server, pod)
		return ctrl.Result{RequeueAfter: time.Second}, err
	}
	server.Status.Hibernation = nil
	server.Status.SavingOff = true
	r.event(server, corev1.EventTypeNormal, "Woke", "resumed the frozen process where it stopped")
	r.markStarting(server, "Woke", "resumed from hibernation")
	return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, server)
}

// reconcileHibernation drives a freeze, holds a frozen server and wakes it when desiredState goes back to Running.
func (r *Reconciler) reconcileHibernation(ctx context.Context, server *v1alpha1.MinecraftServer, desired v1alpha1.DesiredState) (ctrl.Result, error) {
	h := server.Status.Hibernation
	if h.Stage == v1alpha1.HibernationKilling {
		done, err := r.killFrozen(ctx, server, nil)
		if err != nil || !done {
			return ctrl.Result{RequeueAfter: time.Second}, err
		}
		server.Status.Hibernation = nil
		r.markStarting(server, "WakeFailed", "starting afresh from the world saved before the freeze")
		return ctrl.Result{RequeueAfter: requeueStarting}, r.patchStatus(ctx, server)
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil {
		return ctrl.Result{}, err
	}
	if pod == nil || pod.DeletionTimestamp != nil || gameContainerID(pod) != h.Container {
		return r.hibernationLost(ctx, server, pod, desired)
	}
	switch h.Stage {
	case v1alpha1.HibernationFreezing:
		return r.reconcileHibernationFreezing(ctx, server, pod, desired)
	case v1alpha1.HibernationFrozen:
		if desired != v1alpha1.DesiredRunning {
			return ctrl.Result{RequeueAfter: requeueHibernated}, nil
		}
		if err := r.resize(ctx, pod, originalResources(h)); err != nil {
			return ctrl.Result{}, err
		}
		h.Stage = v1alpha1.HibernationGrowing
		r.markHibernating(server, "Waking", "asking the node for the server's memory back")
		server.Status.Phase = v1alpha1.PhaseStarting
		return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, server)
	case v1alpha1.HibernationGrowing:
		return r.reconcileHibernationGrowing(ctx, server, pod)
	case v1alpha1.HibernationThawing:
		return r.reconcileHibernationThawing(ctx, server, pod)
	default:
		return ctrl.Result{}, fmt.Errorf("operator: unknown hibernation stage %q", h.Stage)
	}
}

// killFrozen ends a frozen pod from the node, since its preStop hook freezes too; done reports the kill over.
func (r *Reconciler) killFrozen(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) (bool, error) {
	if server.Status.Hibernation.Stage != v1alpha1.HibernationKilling {
		// Deleting first leaves the pod terminating, so the kubelet does not restart the container the kill ends.
		if err := r.Delete(ctx, pod); client.IgnoreNotFound(err) != nil {
			return false, err
		}
		r.recordHibernateJob(server, v1alpha1.HibernationKilling, "kill")
		return false, r.patchStatus(ctx, server)
	}
	done, result, err := r.runHibernateJob(ctx, server, "kill")
	if err != nil || !done {
		return false, err
	}
	if !result.OK && result.Code != hibernate.CodeNotFound {
		r.event(server, corev1.EventTypeWarning, "KillFailed", "could not end the frozen process ("+result.Message+"); its pod ends after the usual grace period")
	}
	return true, nil
}

func hibernatedRequeue(desired v1alpha1.DesiredState) time.Duration {
	if desired == v1alpha1.DesiredRunning {
		return time.Second
	}
	return requeueHibernated
}

// hibernationLost handles a frozen pod that is gone, as after a node restart: the flushed world is what remains.
func (r *Reconciler) hibernationLost(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod, desired v1alpha1.DesiredState) (ctrl.Result, error) {
	// A container restarted in the same pod runs with the little memory the freeze left it.
	if desired == v1alpha1.DesiredRunning && pod != nil && pod.DeletionTimestamp == nil {
		if err := r.Delete(ctx, pod); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
	}
	server.Status.Hibernation = nil
	r.event(server, corev1.EventTypeWarning, "HibernationLost", "the frozen process is gone; the world saved before the freeze is kept")
	r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventStopped, Reason: v1alpha1.ReasonHibernationLost})
	if desired == v1alpha1.DesiredRunning {
		server.Status.Run = v1alpha1.RunStatus{}
		r.markStarting(server, "HibernationLost", "the frozen process is gone; starting afresh")
		return ctrl.Result{RequeueAfter: requeueStarting}, r.patchStatus(ctx, server)
	}
	return ctrl.Result{}, r.stopFor(ctx, server, v1alpha1.StopIdle)
}

// resumeSaving turns world saving back on after a freeze; SavingOff stays set until the server took the command.
func (r *Reconciler) resumeSaving(ctx context.Context, server *v1alpha1.MinecraftServer, addr, password string) {
	if err := r.prober(server).Commands(ctx, addr, password, []string{"save-on"}); err != nil {
		log.FromContext(ctx).Info("could not turn world saving back on; trying again at the next probe", "error", err.Error())
		return
	}
	server.Status.SavingOff = false
}

func (r *Reconciler) markHibernating(server *v1alpha1.MinecraftServer, reason, msg string) {
	server.Status.Phase = v1alpha1.PhaseHibernating
	server.Status.Ready = false
	server.Status.ObservedGeneration = server.Generation
	server.Status.EmptySince = nil
	server.Status.Endpoint = v1alpha1.EndpointStatus{Mode: v1alpha1.EndpointFallback, Address: server.Spec.FallbackServer}
	server.Status.LiveMotd = server.Spec.Motd.Stopped
	r.setCondition(server, v1alpha1.ConditionReady, metav1.ConditionFalse, reason, msg)
}

func (r *Reconciler) markHibernated(server *v1alpha1.MinecraftServer) {
	r.markHibernating(server, "Hibernated", "the process is frozen and its memory is in swap")
	server.Status.Phase = v1alpha1.PhaseHibernated
	server.Status.ReadySignalAt = nil
	server.Status.StartRequestedAt = nil
	server.Status.Players = v1alpha1.PlayersStatus{}
}

// originalResources is what the pod ran with before the freeze shrank it.
func originalResources(h *v1alpha1.HibernationStatus) corev1.ResourceRequirements {
	res := corev1.ResourceRequirements{Requests: corev1.ResourceList{}, Limits: corev1.ResourceList{}}
	set := func(list corev1.ResourceList, name corev1.ResourceName, value string) {
		if q, err := resource.ParseQuantity(value); err == nil && value != "" {
			list[name] = q
		}
	}
	set(res.Requests, corev1.ResourceMemory, h.MemoryRequest)
	set(res.Limits, corev1.ResourceMemory, h.MemoryLimit)
	set(res.Requests, corev1.ResourceCPU, h.CPURequest)
	return res
}

func quantityString(list corev1.ResourceList, name corev1.ResourceName) string {
	if q, ok := list[name]; ok {
		return q.String()
	}
	return ""
}

// frozenResources shrinks only what the pod set, since a request cannot be removed again in place.
func frozenResources(h *v1alpha1.HibernationStatus) corev1.ResourceRequirements {
	res := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(frozenMemory)},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(frozenMemory)},
	}
	if h.CPURequest != "" {
		res.Requests[corev1.ResourceCPU] = resource.MustParse(frozenCPU)
	}
	return res
}

// resize changes the game container's resources in place, which frees or reclaims its share of the node.
func (r *Reconciler) resize(ctx context.Context, pod *corev1.Pod, res corev1.ResourceRequirements) error {
	if r.Resize != nil {
		return r.Resize(ctx, pod, res)
	}
	body, err := json.Marshal(map[string]any{"spec": map[string]any{"containers": []map[string]any{{"name": containerName, "resources": res}}}})
	if err != nil {
		return err
	}
	return r.SubResource("resize").Patch(ctx, pod, client.RawPatch(types.StrategicMergePatchType, body))
}

// podResizePending is the condition Kubernetes 1.33 and later set on a resize the node has not granted; the vendored API predates its constant.
const podResizePending corev1.PodConditionType = "PodResizePending"

// resizeBlocked reports a resize the node cannot grant yet.
func resizeBlocked(pod *corev1.Pod) (bool, string) {
	for _, c := range pod.Status.Conditions {
		if c.Type == podResizePending && c.Status == corev1.ConditionTrue {
			return true, strings.TrimSpace("the node cannot give the server its resources back yet: " + c.Reason + " " + c.Message)
		}
	}
	return false, ""
}

// resized reports whether the container now runs with the requested memory limit.
func resized(pod *corev1.Pod, want corev1.ResourceRequirements) bool {
	limit, ok := want.Limits[corev1.ResourceMemory]
	if !ok {
		return true
	}
	for _, s := range pod.Status.ContainerStatuses {
		if s.Name == containerName && s.Resources != nil {
			got, ok := s.Resources.Limits[corev1.ResourceMemory]
			return ok && got.Cmp(limit) == 0
		}
	}
	return false
}

// recordHibernateJob names the node Job of the next stage; runHibernateJob creates it once the record is stored.
func (r *Reconciler) recordHibernateJob(server *v1alpha1.MinecraftServer, stage v1alpha1.HibernationStage, action string) {
	h := server.Status.Hibernation
	h.Stage, h.Job, h.Message = stage, hibernateJobName(action, server.Name, r.now().Time), ""
}

func hibernateJobName(action, server string, at time.Time) string {
	name := fmt.Sprintf("%s-%s-%s", action, server, strconv.FormatInt(at.Unix(), 36))
	return name[:min(len(name), 63)]
}

func hibernateContainer(image, action, containerID string, expect int64) corev1.Container {
	root, no := int64(0), false
	// Root writes the host's cgroup files; SYS_PTRACE and SYS_NICE let it advise the game's memory back in.
	sec := &corev1.SecurityContext{
		RunAsUser:                &root,
		RunAsNonRoot:             &no,
		AllowPrivilegeEscalation: &no,
		ReadOnlyRootFilesystem:   new(true),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
			Add:  []corev1.Capability{"SYS_PTRACE", "SYS_NICE"},
		},
	}
	// The kubelet of a full node rejects a pod that asks for anything, and a limit without a request counts as one.
	res := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0"), corev1.ResourceMemory: resource.MustParse("0")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
	}
	return corev1.Container{
		Name:                     "hibernate",
		Image:                    image,
		Command:                  []string{felisBinaryPath, "hibernate", action, "--container", containerID, "--expect", strconv.FormatInt(expect, 10)},
		SecurityContext:          sec,
		Resources:                res,
		VolumeMounts:             []corev1.VolumeMount{{Name: "cgroup", MountPath: "/host/cgroup"}},
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
	}
}

func hibernateJob(namespace, image, server string, h *v1alpha1.HibernationStatus, action string) *batchv1.Job {
	zero, deadline, ttl, no := int32(0), int64(300), int32(600), false
	labels := map[string]string{LabelHibernateJob: action, v1alpha1.LabelServer: server}
	cgroupVol := corev1.Volume{
		Name:         "cgroup",
		VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/sys/fs/cgroup"}},
	}
	podSpec := corev1.PodSpec{
		NodeName:                     h.Node,
		HostPID:                      true,
		RestartPolicy:                corev1.RestartPolicyNever,
		AutomountServiceAccountToken: &no,
		Tolerations:                  []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
		Containers:                   []corev1.Container{hibernateContainer(image, action, h.Container, h.SwappedBytes)},
		Volumes:                      []corev1.Volume{cgroupVol},
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: h.Job, Namespace: namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &zero,
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
}

// runHibernateJob creates the recorded node Job when it is missing and reads its verdict from its pod's termination message.
func (r *Reconciler) runHibernateJob(ctx context.Context, server *v1alpha1.MinecraftServer, action string) (bool, hibernate.Result, error) {
	h := server.Status.Hibernation
	name := h.Job
	var job batchv1.Job
	err := r.jobReader().Get(ctx, types.NamespacedName{Namespace: r.HibernateNamespace, Name: name}, &job)
	if apierrors.IsNotFound(err) {
		err = r.Create(ctx, hibernateJob(r.HibernateNamespace, r.FelisImage, server.Name, h, action))
		return false, hibernate.Result{}, client.IgnoreAlreadyExists(err)
	}
	if err != nil {
		return false, hibernate.Result{}, err
	}
	if job.Status.Succeeded == 0 && job.Status.Failed == 0 {
		return false, hibernate.Result{}, nil
	}
	var pods corev1.PodList
	if err := r.jobReader().List(ctx, &pods, client.InNamespace(r.HibernateNamespace), client.MatchingLabels{"job-name": name}); err != nil {
		return false, hibernate.Result{}, err
	}
	for _, p := range pods.Items {
		for _, s := range p.Status.ContainerStatuses {
			if t := s.State.Terminated; t != nil && t.Message != "" {
				var result hibernate.Result
				if err := json.Unmarshal([]byte(t.Message), &result); err == nil {
					return true, result, nil
				}
			}
		}
	}
	return true, hibernate.Result{Code: hibernate.CodeFailed, Message: "the node job ended without a result"}, nil
}

func (r *Reconciler) jobReader() client.Reader {
	if r.Jobs != nil {
		return r.Jobs
	}
	return r.Client
}

// stall is a run of unanswered probes of one game process.
type stall struct {
	container   string
	since, seen time.Time
}

// noteStall reports how long the server's process has gone without an answer, or zero once it answers.
func (r *Reconciler) noteStall(key types.NamespacedName, container string, stalled bool) time.Duration {
	r.probeMu.Lock()
	defer r.probeMu.Unlock()
	if !stalled {
		delete(r.stalls, key)
		return 0
	}
	now := r.now().Time
	s, ok := r.stalls[key]
	// Another process, or a while in which nobody looked, starts the run over.
	if !ok || s.container != container || now.Sub(s.seen) > stallLimit {
		s = stall{container: container, since: now}
	}
	s.seen = now
	if r.stalls == nil {
		r.stalls = map[types.NamespacedName]stall{}
	}
	r.stalls[key] = s
	return now.Sub(s.since)
}

// portClosed reports a process that served players and still runs although its pod is not ready, which the kubelet leaves alone.
func portClosed(server *v1alpha1.MinecraftServer, pod *corev1.Pod, now time.Time) bool {
	return server.Status.Run.Ready && podHibernates(pod) && pod.DeletionTimestamp == nil &&
		gameContainerID(pod) != "" && !liveBackupFreezing(server, now)
}

// closedPortLimit leaves an in-game stop, which closes the port first, the grace period for saving.
func closedPortLimit(server *v1alpha1.MinecraftServer) time.Duration {
	return max(minClosedPortLimit, time.Duration(graceSeconds(server))*time.Second)
}

// restartHung counts a server silent for limit as a crash and restarts or stops it by the crash policy.
func (r *Reconciler) restartHung(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod, limit time.Duration) error {
	if err := r.noteHung(ctx, server, limit); err != nil {
		return err
	}
	if !stoppedHung(&server.Status) {
		if err := r.endHung(ctx, server, pod); err != nil {
			return err
		}
	}
	r.noteStall(client.ObjectKeyFromObject(server), "", false)
	return nil
}

// noteHung stores the crash of a server silent for limit, once per hang even when ending its pod takes several passes.
func (r *Reconciler) noteHung(ctx context.Context, server *v1alpha1.MinecraftServer, limit time.Duration) error {
	ready := meta.FindStatusCondition(server.Status.Conditions, v1alpha1.ConditionReady)
	if server.Status.Phase == v1alpha1.PhaseStarting && ready != nil && ready.Reason == v1alpha1.CrashUnresponsive {
		return nil
	}
	msg := fmt.Sprintf("the server answered nothing for %s", limit)
	if reason := r.noteCrash(server, v1alpha1.CrashRecord{At: r.now(), Reason: v1alpha1.CrashUnresponsive}, 1, msg); reason != "" {
		return r.stopFor(ctx, server, reason)
	}
	server.Status.StartRequestedAt = nil
	r.markStarting(server, v1alpha1.CrashUnresponsive, msg)
	return r.patchStatus(ctx, server)
}

// stoppedHung reports a server that the crash policy stops because it hung.
func stoppedHung(status *v1alpha1.MinecraftServerStatus) bool {
	return v1alpha1.CrashStopped(status) && status.LastCrash != nil && status.LastCrash.Reason == v1alpha1.CrashUnresponsive
}

// hungPod returns the pod whose process still hangs in a server stopped for it, or nil once a newer process replaced that one.
func (r *Reconciler) hungPod(ctx context.Context, server *v1alpha1.MinecraftServer) (*corev1.Pod, error) {
	if !stoppedHung(&server.Status) {
		return nil, nil
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil || pod == nil {
		return nil, err
	}
	for _, s := range pod.Status.ContainerStatuses {
		if s.Name == containerName && s.State.Running != nil && s.State.Running.StartedAt.Before(&server.Status.LastCrash.At) {
			return pod, nil
		}
	}
	return nil, nil
}

// endHung deletes the pod of a hung process, or shortens the grace period of a deletion under way.
func (r *Reconciler) endHung(ctx context.Context, server *v1alpha1.MinecraftServer, pod *corev1.Pod) error {
	// A grace period above zero keeps the replacement from starting while the hung process still holds the world lock.
	grace := min(graceSeconds(server), hungGraceSeconds)
	if pod == nil || pod.DeletionGracePeriodSeconds != nil && *pod.DeletionGracePeriodSeconds <= grace {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, pod, client.GracePeriodSeconds(grace), client.Preconditions{UID: &pod.UID}))
}

// stopFrozen ends a hibernated server without a shutdown save: a frozen process cannot act on SIGTERM, and its world was flushed before the freeze.
func (r *Reconciler) stopFrozen(ctx context.Context, server *v1alpha1.MinecraftServer, sts *appsv1.StatefulSet) (ctrl.Result, error) {
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		zero := int32(0)
		sts.Spec.Replicas = &zero
		if err := r.Update(ctx, sts); err != nil {
			return ctrl.Result{}, err
		}
	}
	r.markStopping(server)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace}}
	done, err := r.killFrozen(ctx, server, pod)
	if err != nil || !done {
		return ctrl.Result{RequeueAfter: time.Second}, err
	}
	server.Status.Hibernation = nil
	return ctrl.Result{RequeueAfter: requeueStopping}, r.patchStatus(ctx, server)
}
