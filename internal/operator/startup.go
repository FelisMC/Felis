package operator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/placement"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

func (r *Reconciler) desiredStatefulSet(server *v1alpha1.MinecraftServer, passwordStamp string) (*appsv1.StatefulSet, error) {
	placed := server.DeepCopy()
	if placed.Spec.NodeName == "" {
		placed.Spec.NodeName = r.ControllerNode
	}
	desired, err := buildStatefulSet(placed, 1, podOptions{FelisImage: r.FelisImage, GateProbe: r.EgressProbe, ArtifactCache: r.ArtifactCache})
	if err != nil {
		return nil, err
	}
	if r.floats(server) {
		desired.Spec.Template.Spec.NodeSelector = map[string]string{placement.LabelRole: placement.RoleController}
	}
	if passwordStamp != "" {
		if desired.Spec.Template.Annotations == nil {
			desired.Spec.Template.Annotations = map[string]string{}
		}
		desired.Spec.Template.Annotations[RconSecretAnnotation] = passwordStamp
	}
	return desired, nil
}

type restartTarget struct {
	Request       string    `json:"request"`
	PodUID        types.UID `json:"pod_uid"`
	StopAttempted bool      `json:"stop_attempted,omitempty"`
}

func (r *Reconciler) resolveRestartTarget(ctx context.Context, server *v1alpha1.MinecraftServer, annotation, raw string, explicit bool) (restartTarget, bool, error) {
	var target restartTarget
	if strings.HasPrefix(raw, "{") {
		if len(raw) > 4096 || json.Unmarshal([]byte(raw), &target) != nil || target.Request == "" || len(target.Request) > 256 || len(target.PodUID) > 128 {
			return restartTarget{}, false, errors.New("invalid pinned restart request")
		}
		return target, true, nil
	}
	if server.Status.Phase != v1alpha1.PhaseFailed && (!explicit || server.Status.Phase != v1alpha1.PhaseRunning) {
		return restartTarget{}, false, r.clearRestartRequest(ctx, server, annotation)
	}
	target, err := r.pinRestart(ctx, server, annotation, raw)
	if err != nil {
		return restartTarget{}, false, err
	}
	return target, true, nil
}

// pinRestart binds a restart request to the current pod, so it holds in every phase and never ends a later pod.
func (r *Reconciler) pinRestart(ctx context.Context, server *v1alpha1.MinecraftServer, annotation, raw string) (restartTarget, error) {
	if len(raw) > 256 {
		return restartTarget{}, errors.New("restart request is too large")
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil {
		return restartTarget{}, err
	}
	target := restartTarget{Request: raw}
	if pod != nil {
		target.PodUID = pod.UID
	}
	return target, r.persistRestartTarget(ctx, server, annotation, target)
}

// pinFrozenRestart keeps a restart asked for during hibernation until the server is awake again.
func (r *Reconciler) pinFrozenRestart(ctx context.Context, server *v1alpha1.MinecraftServer) error {
	raw := server.Annotations[v1alpha1.AnnotationRestart]
	if server.Status.Hibernation == nil || raw == "" || strings.HasPrefix(raw, "{") {
		return nil
	}
	_, err := r.pinRestart(ctx, server, v1alpha1.AnnotationRestart, raw)
	return err
}

func (r *Reconciler) syncRestartStatefulSet(ctx context.Context, server *v1alpha1.MinecraftServer, workload *appsv1.StatefulSet, stamp, annotation string, explicit bool, target *restartTarget) (appsv1.StatefulSet, error) {
	var current appsv1.StatefulSet
	err := r.Get(ctx, client.ObjectKeyFromObject(server), &current)
	if err != nil && !apierrors.IsNotFound(err) {
		return appsv1.StatefulSet{}, err
	}
	if apierrors.IsNotFound(err) {
		workload.Annotations = map[string]string{PodTemplateAnnotation: stamp}
		if err := r.Create(ctx, workload); err != nil {
			return appsv1.StatefulSet{}, err
		}
		return *workload, nil
	}
	if !target.StopAttempted && explicit && len(server.Spec.Lifecycle.StopCommands) > 0 && target.PodUID != "" {
		pod, err := r.gamePod(ctx, server)
		if err != nil {
			return appsv1.StatefulSet{}, err
		}
		if pod != nil && pod.UID == target.PodUID && pod.DeletionTimestamp == nil {
			// Persist the attempt before saving so a conflict does not repeat the save.
			target.StopAttempted = true
			if err := r.persistRestartTarget(ctx, server, annotation, *target); err != nil {
				return appsv1.StatefulSet{}, err
			}
			r.saveBeforeStop(ctx, server, &current)
		}
	}
	current.Labels = workload.Labels
	current.Spec.Replicas = workload.Spec.Replicas
	current.Spec.Template = workload.Spec.Template
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations[PodTemplateAnnotation] = stamp
	if err := r.Update(ctx, &current); err != nil {
		return appsv1.StatefulSet{}, err
	}
	return current, nil
}

func (r *Reconciler) takeRestartRequest(ctx context.Context, server *v1alpha1.MinecraftServer, desired v1alpha1.DesiredState, annotation string) (bool, error) {
	raw := server.Annotations[annotation]
	if desired != v1alpha1.DesiredRunning || raw == "" {
		return false, r.clearRestartRequest(ctx, server, annotation)
	}
	explicit := annotation == v1alpha1.AnnotationRestart
	target, proceed, err := r.resolveRestartTarget(ctx, server, annotation, raw, explicit)
	if err != nil || !proceed {
		return false, err
	}
	passwordStamp, err := r.ensureRconSecret(ctx, server)
	if err != nil {
		return false, err
	}
	workload, err := r.desiredStatefulSet(server, passwordStamp)
	if err != nil {
		return false, err
	}
	if err := controllerutil.SetControllerReference(server, workload, r.Scheme); err != nil {
		return false, err
	}
	stamp, err := podTemplateStamp(&workload.Spec.Template, r.FelisImage)
	if err != nil {
		return false, err
	}
	current, err := r.syncRestartStatefulSet(ctx, server, workload, stamp, annotation, explicit, &target)
	if err != nil {
		return false, err
	}
	if current.Status.ObservedGeneration < current.Generation {
		return true, nil
	}
	if err := r.deleteRestartTarget(ctx, server, target.PodUID); err != nil {
		return false, err
	}
	if server.Status.Phase != v1alpha1.PhaseStarting {
		server.Status.AutoRestarts = 0
		server.Status.StartRequestedAt = nil
		reason, message := "StartRetried", "start requested again after it failed; recreated the pod"
		if explicit {
			reason, message = "RestartRequested", "restart requested; recreated the pod"
			r.addEvent(server, v1alpha1.ServerEvent{Type: v1alpha1.EventRestarted})
		}
		r.markStarting(server, reason, message)
		if err := r.patchStatus(ctx, server); err != nil {
			return false, err
		}
		log.FromContext(ctx).Info(message)
		r.event(server, corev1.EventTypeNormal, reason, message)
	}
	if err := r.clearRestartRequest(ctx, server, annotation); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Reconciler) persistRestartTarget(ctx context.Context, server *v1alpha1.MinecraftServer, annotation string, target restartTarget) error {
	encoded, err := json.Marshal(target)
	if err != nil {
		return err
	}
	patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
	server.Annotations[annotation] = string(encoded)
	return r.Patch(ctx, server, patch)
}

func (r *Reconciler) clearRestartRequest(ctx context.Context, server *v1alpha1.MinecraftServer, annotation string) error {
	patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
	delete(server.Annotations, annotation)
	return r.Patch(ctx, server, patch)
}

func (r *Reconciler) deleteRestartTarget(ctx context.Context, server *v1alpha1.MinecraftServer, uid types.UID) error {
	if uid == "" {
		return nil
	}
	pod, err := r.gamePod(ctx, server)
	if err != nil || pod == nil || pod.UID != uid || pod.DeletionTimestamp != nil {
		return err
	}
	err = r.Delete(ctx, pod, client.Preconditions{UID: &uid})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if !apierrors.IsConflict(err) {
		return err
	}
	current, readErr := r.gamePod(ctx, server)
	if readErr != nil {
		return readErr
	}
	if current == nil || current.UID != uid {
		return nil
	}
	return err
}
