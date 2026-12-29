package operator

import (
	"context"
	"fmt"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const restartCalledOffText = "[Felis] 重启已取消 / The restart was called off"

// announceRestart returns the time left until a requested restart, which it hands to takeRestartRequest once that is zero.
func (r *Reconciler) announceRestart(ctx context.Context, server *v1alpha1.MinecraftServer, desired v1alpha1.DesiredState) (time.Duration, error) {
	request, asked := server.Annotations[v1alpha1.AnnotationRestartNotice]
	at := server.Status.RestartNoticeAt
	if !asked && at == nil {
		return 0, nil
	}
	_, restarting := server.Annotations[v1alpha1.AnnotationRestart]
	up := desired == v1alpha1.DesiredRunning && server.Status.Phase == v1alpha1.PhaseRunning && server.Status.Hibernation == nil
	switch {
	case restarting || !up:
		return 0, r.endRestartNotice(ctx, server, "")
	case !asked:
		if err := r.endRestartNotice(ctx, server, ""); err != nil {
			return 0, err
		}
		r.broadcast(ctx, server, restartCalledOffText)
		return 0, nil
	case at != nil:
		if left := at.Add(v1alpha1.StopNoticeWindow).Sub(r.now().Time); left > 0 {
			return left, nil
		}
	case r.warnPlayers(ctx, server, v1alpha1.RestartNoticeText):
		now := r.now()
		server.Status.RestartNoticeAt = &now
		if err := r.patchStatus(ctx, server); err != nil {
			return 0, err
		}
		r.event(server, corev1.EventTypeNormal, "RestartNotice",
			fmt.Sprintf("players warned; restarting in %s", v1alpha1.StopNoticeWindow))
		return v1alpha1.StopNoticeWindow, nil
	}
	return 0, r.endRestartNotice(ctx, server, request)
}

// endRestartNotice drops the announced request and asks for the restart itself unless restart is empty.
func (r *Reconciler) endRestartNotice(ctx context.Context, server *v1alpha1.MinecraftServer, restart string) error {
	if _, asked := server.Annotations[v1alpha1.AnnotationRestartNotice]; asked {
		patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
		delete(server.Annotations, v1alpha1.AnnotationRestartNotice)
		if restart != "" {
			server.Annotations[v1alpha1.AnnotationRestart] = restart
		}
		if err := r.Patch(ctx, server, patch); err != nil {
			return err
		}
	}
	if server.Status.RestartNoticeAt == nil {
		return nil
	}
	server.Status.RestartNoticeAt = nil
	return r.patchStatus(ctx, server)
}
