package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The panel reads these texts and the usage diskRefusal adds in diskRefusal.ts.
const (
	diskFullDetail       = "the server's world volume reached its disk quota; remove files and wait for a successful usage sample before starting"
	diskUnmeasuredDetail = "the usage of the server's world volume could not be measured; reduce its number of files and wait for a successful usage sample before starting"
)

func diskRefusal(detail string, disk *ServerDiskUsage) string {
	if disk == nil || disk.Coverage == v1alpha1.DiskCoverageNone {
		return detail
	}
	return fmt.Sprintf("%s (last measured usage: %d of %d bytes)", detail, disk.UsedBytes, disk.LimitBytes)
}

type DiskUsageTarget struct {
	Name      string
	ServerUID types.UID
	PVCName   string
	PVCUID    types.UID
	Node      string
}

type ServerDiskUsage struct {
	UsedBytes  int64                 `json:"usedBytes"`
	LimitBytes int64                 `json:"limitBytes"`
	Coverage   v1alpha1.DiskCoverage `json:"coverage"`
	SampledAt  time.Time             `json:"sampledAt"`
	Stale      bool                  `json:"stale"`
	Unmeasured bool                  `json:"unmeasured,omitempty"`
}

func serverDiskUsage(server *v1alpha1.MinecraftServer, now time.Time) (*ServerDiskUsage, bool) {
	sample, ok := v1alpha1.ServerDiskSample(server)
	limit := v1alpha1.DiskQuotaBytes(server)
	latched := v1alpha1.DiskQuotaReason(server, "", now) == v1alpha1.StopDiskFull
	if !ok || limit <= 0 {
		return nil, latched
	}
	fresh := sample.FailedScans == 0 && v1alpha1.DiskSampleFresh(sample, now)
	reason := v1alpha1.DiskQuotaReason(server, sample.PVCUID, now)
	view := &ServerDiskUsage{UsedBytes: sample.UsedBytes, LimitBytes: limit, Coverage: sample.Coverage, SampledAt: sample.SampledAt,
		Stale: !fresh || (latched && sample.UsedBytes < limit), Unmeasured: reason == v1alpha1.DiskUnmeasured}
	return view, latched || reason == v1alpha1.StopDiskFull || reason == v1alpha1.DiskUnmeasured
}

func (k *K8sCluster) DiskUsageTarget(ctx context.Context, name string) (DiskUsageTarget, error) {
	if err := k.CheckFileAccess(ctx, name); err != nil {
		return DiskUsageTarget{}, err
	}
	var server v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &server); err != nil {
		return DiskUsageTarget{}, err
	}
	resolve := k.DiskWorldResolver
	if resolve == nil {
		resolve = placement.Resolve(k.c, k.namespace)
	}
	world, err := resolve(ctx, name)
	if err != nil {
		return DiskUsageTarget{}, err
	}
	if world.Claim != server.WorldPVC() || server.UID == "" {
		return DiskUsageTarget{}, ErrConflict
	}
	var claim corev1.PersistentVolumeClaim
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: world.Claim}, &claim); err != nil {
		if apierrors.IsNotFound(err) {
			return DiskUsageTarget{}, ErrNotFound
		}
		return DiskUsageTarget{}, err
	}
	if claim.Status.Phase != corev1.ClaimBound || claim.UID == "" || claim.DeletionTimestamp != nil {
		return DiskUsageTarget{}, ErrConflict
	}
	return DiskUsageTarget{Name: name, ServerUID: server.UID, PVCName: world.Claim, PVCUID: claim.UID, Node: world.Node}, nil
}

func (k *K8sCluster) PublishDiskUsage(ctx context.Context, target DiskUsageTarget, scan fileedit.DiskScan, sampledAt time.Time) error {
	if scan.UsedBytes < 0 || sampledAt.IsZero() || sampledAt.After(k.clock()) {
		return errors.New("invalid disk usage sample")
	}
	return k.patchDiskUsage(ctx, target, func(old v1alpha1.DiskUsageSample, ok bool) (v1alpha1.DiskUsageSample, error) {
		if ok && old.FailedScans == 0 && !sampledAt.After(old.SampledAt) {
			return old, ErrConflict
		}
		return v1alpha1.DiskUsageSample{UsedBytes: scan.UsedBytes, Staged: scan.Staged, Coverage: v1alpha1.DiskCoverageComplete, SampledAt: sampledAt.UTC()}, nil
	})
}

// RecordDiskUsageFailure counts a failed scan and raises the stored usage to the bytes that scan had counted.
func (k *K8sCluster) RecordDiskUsageFailure(ctx context.Context, target DiskUsageTarget, scan fileedit.DiskScan, failedAt time.Time) error {
	if failedAt.IsZero() || failedAt.After(k.clock()) {
		return errors.New("invalid disk usage failure timestamp")
	}
	return k.patchDiskUsage(ctx, target, func(old v1alpha1.DiskUsageSample, ok bool) (v1alpha1.DiskUsageSample, error) {
		if !ok {
			old = v1alpha1.DiskUsageSample{Coverage: v1alpha1.DiskCoverageNone, SampledAt: failedAt.UTC()}
		}
		old.FailedScans++
		if scan.UsedBytes > old.UsedBytes {
			old.UsedBytes, old.Staged, old.Coverage = scan.UsedBytes, scan.Staged, v1alpha1.DiskCoveragePartial
		}
		return old, nil
	})
}

// patchDiskUsage writes only an annotation because the operator owns status; next receives the last valid sample of the same volume.
func (k *K8sCluster) patchDiskUsage(ctx context.Context, target DiskUsageTarget, next func(old v1alpha1.DiskUsageSample, ok bool) (v1alpha1.DiskUsageSample, error)) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var server v1alpha1.MinecraftServer
		if err := k.getServer(ctx, target.Name, &server); err != nil {
			return err
		}
		current, err := k.DiskUsageTarget(ctx, target.Name)
		if err != nil {
			return err
		}
		if current != target {
			return ErrConflict
		}
		old, ok := v1alpha1.ParseDiskUsage(server.Annotations[v1alpha1.AnnotationDiskUsage])
		ok = ok && old.ServerUID == target.ServerUID && old.PVCName == target.PVCName && old.PVCUID == target.PVCUID && !old.SampledAt.After(k.clock())
		sample, err := next(old, ok)
		if err != nil {
			return err
		}
		sample.ServerUID, sample.PVCName, sample.PVCUID = target.ServerUID, target.PVCName, target.PVCUID
		raw, err := json.Marshal(sample)
		if err != nil {
			return err
		}
		patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if server.Annotations == nil {
			server.Annotations = map[string]string{}
		}
		server.Annotations[v1alpha1.AnnotationDiskUsage] = string(raw)
		return k.c.Patch(ctx, &server, patch)
	})
}

// diskQuotaReason judges the last sample of the world volume that is bound now.
func (k *K8sCluster) diskQuotaReason(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	_, sampled := v1alpha1.ServerDiskSample(server)
	if !sampled && v1alpha1.DiskQuotaReason(server, "", k.clock()) != v1alpha1.StopDiskFull {
		return "", nil
	}
	var claim corev1.PersistentVolumeClaim
	err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: server.WorldPVC()}, &claim)
	if apierrors.IsNotFound(err) || err == nil && claim.DeletionTimestamp != nil {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if claim.Status.Phase != corev1.ClaimBound {
		claim.UID = ""
	}
	return v1alpha1.DiskQuotaReason(server, claim.UID, k.clock()), nil
}

func (k *K8sCluster) checkDiskQuota(ctx context.Context, server *v1alpha1.MinecraftServer) error {
	reason, err := k.diskQuotaReason(ctx, server)
	if err != nil {
		return err
	}
	disk, _ := serverDiskUsage(server, k.clock())
	switch reason {
	case v1alpha1.StopDiskFull:
		return newError(http.StatusConflict, "disk_full", "%s", diskRefusal(diskFullDetail, disk))
	case v1alpha1.DiskUnmeasured:
		return newError(http.StatusConflict, "disk_full", "%s", diskRefusal(diskUnmeasuredDetail, disk))
	}
	return nil
}
