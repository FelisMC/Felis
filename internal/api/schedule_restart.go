package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const restartNoticeText = "[Felis] 服务器将在 30 秒后重启，请尽快找安全的地方 / This server restarts in 30 seconds"

// startChecker is the part of the cluster that a run asks before it takes a server down.
type startChecker interface {
	// CheckStart reports what would refuse a start of the server now.
	CheckStart(ctx context.Context, name string) error
	// RestartPending reports a requested restart, or a new start after a failed one, whose old process has not ended.
	RestartPending(ctx context.Context, name string) (bool, error)
}

type backupLister interface {
	// BackingUp lists the servers with an unfinished backup Job.
	BackingUp(ctx context.Context) ([]string, error)
}

var (
	_ startChecker = (*K8sCluster)(nil)
	_ backupLister = (*K8sJobStatus)(nil)
)

func (k *K8sCluster) CheckStart(ctx context.Context, name string) error {
	if err := k.checkNodeMaintenance(ctx); err != nil {
		return err
	}
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	if _, killing := ms.Annotations[v1alpha1.AnnotationKill]; killing {
		return newError(http.StatusConflict, "conflict", "wait for force stop to finish before starting")
	}
	if err := k.checkTargetNodeReady(ctx, &ms); err != nil {
		return err
	}
	kind, held, err := k.maintenanceHolder(ctx, &ms)
	if err != nil {
		return err
	}
	if held {
		return &MaintenanceBusyError{Kind: kind}
	}
	return k.checkDiskQuota(ctx, &ms)
}

func (k *K8sCluster) RestartPending(ctx context.Context, name string) (bool, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return false, err
	}
	return ms.Annotations[v1alpha1.AnnotationRestart] != "" || ms.Annotations[v1alpha1.AnnotationStartRetry] != "", nil
}

func (k *K8sJobStatus) BackingUp(ctx context.Context) ([]string, error) {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace),
		client.MatchingLabels{jobManagedByLabel: jobManagedByBackup}); err != nil {
		return nil, err
	}
	var servers []string
	for i := range jobs.Items {
		if j := &jobs.Items[i]; !maintenance.JobFinished(j) {
			servers = append(servers, j.Labels[jobServerLabel])
		}
	}
	return servers, nil
}

// waitUntilStartable keeps the step queued, with the server running, while a start of the server would be refused.
func (a *API) waitUntilStartable(ctx context.Context, s *Schedule, pos RunPos) (waiting bool, err error) {
	checker, ok := a.Cluster.(startChecker)
	if !ok {
		return false, nil
	}
	err = checker.CheckStart(ctx, s.Server)
	if err == nil {
		return false, nil
	}
	return true, a.startHeldUp(ctx, s, pos, err)
}

// startHeldUp waits out a failed lookup and a refusal that may clear by itself, and ends the run on any other refusal.
func (a *API) startHeldUp(ctx context.Context, s *Schedule, pos RunPos, err error) error {
	var refused *apiError
	switch {
	case errors.Is(err, ErrNotFound):
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	case errors.Is(err, ErrMaintenanceInProgress):
		return a.waitTurn(ctx, s, pos)
	case errors.As(err, &refused) && refused.code == "disk_full":
		return a.failRun(ctx, s, pos, refused.msg)
	case errors.As(err, &refused):
		return a.waitTurn(ctx, s, pos)
	}
	return a.retryLookup(ctx, s, pos, "check whether the server may start", err)
}

// beginRestart restarts a running server in one request, so that it keeps its running slot and its players return to it.
func (a *API) beginRestart(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo) error {
	empty := info.PlayersOnline == 0 && !info.PlayerCountUnknown
	if !info.Ready || a.Console == nil || empty {
		return a.restartNow(ctx, s, pos)
	}
	if err := a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseRestartNotice}, "", ""); err != nil || s.RunState != phaseRestartNotice {
		return err
	}
	if _, err := a.Console.RunCommand(ctx, s.Server, "say "+restartNoticeText); err != nil {
		log.Printf("api: schedule %d: warn the players of %s before the restart: %v", s.ID, s.Server, err)
	}
	return nil
}

func (a *API) advanceRestartNotice(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	if waited < v1alpha1.StopNoticeWindow {
		return nil
	}
	return a.restartNow(ctx, s, pos)
}

func (a *API) restartNow(ctx context.Context, s *Schedule, pos RunPos) error {
	pos, ok, err := a.claimStep(ctx, s, pos)
	if err != nil || !ok {
		return err
	}
	err = a.Cluster.RestartServer(ctx, s.Server)
	var refused *apiError
	switch {
	case err == nil:
		return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseRestarting}, "", "")
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrMaintenanceInProgress), errors.As(err, &refused):
		return a.startHeldUp(ctx, s, pos, err)
	}
	// The restart may have been sent, so the step is not begun again.
	return a.failRun(ctx, s, pos, "could not restart the server: "+err.Error())
}

func (a *API) advanceRestarting(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return err
	}
	if info.DesiredState != string(v1alpha1.DesiredRunning) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, stoppedByHandDetail)
	}
	pending, err := a.restartPending(ctx, s.Server)
	if err != nil {
		return err
	}
	if !pending {
		return a.serverStarted(ctx, s, pos)
	}
	if waited < stopWait {
		return nil
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, "the server did not stop within 15 minutes")
}

func (a *API) restartPending(ctx context.Context, server string) (bool, error) {
	checker, ok := a.Cluster.(startChecker)
	if !ok {
		return false, nil
	}
	return checker.RestartPending(ctx, server)
}
