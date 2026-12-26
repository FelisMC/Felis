package v1alpha1

import (
	"encoding/json"
	"math"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	AnnotationDiskUsage         = GroupName + "/disk-usage"
	ConditionDiskSpaceAvailable = "DiskSpaceAvailable"
	DiskHealthy                 = "Healthy"
	DiskLow                     = "Low"
	StopDiskFull                = "DiskFull"
	EventDiskWarning            = "DiskWarning"
	EventDiskFull               = "DiskFull"
	DiskUnmeasured              = "Unmeasured"
	DiskUsageMaxAge             = 15 * time.Minute // covers the longest rest, tick and scan of the disk sampler
	DiskSampleFailureLimit      = 3
	DefaultWorldStorageSize     = "8Gi"
)

// DiskCoverage says how much of the volume the byte count of a sample covers.
type DiskCoverage string

const (
	DiskCoverageComplete DiskCoverage = "complete"
	// DiskCoveragePartial marks a lower bound from a scan that stopped at a limit.
	DiskCoveragePartial DiskCoverage = "partial"
	// DiskCoverageNone marks a volume that no scan has measured yet.
	DiskCoverageNone DiskCoverage = "none"
)

// DiskUsageSample holds the last known usage of one claim; SampledAt is the last complete scan, or the first failed one before that.
type DiskUsageSample struct {
	ServerUID   types.UID    `json:"serverUID"`
	PVCName     string       `json:"pvcName"`
	PVCUID      types.UID    `json:"pvcUID"`
	UsedBytes   int64        `json:"usedBytes"`
	Coverage    DiskCoverage `json:"coverage,omitempty"`
	SampledAt   time.Time    `json:"sampledAt"`
	FailedScans int          `json:"failedScans,omitempty"`
	// Staged is how much of UsedBytes lies in the temporary files of each file operation, by the start of its ID.
	Staged map[string]int64 `json:"staged,omitempty"`
}

func ParseDiskUsage(raw string) (DiskUsageSample, bool) {
	var decoded struct {
		DiskUsageSample
		UsedBytes *int64 `json:"usedBytes"`
	}
	if len(raw) > 2048 || json.Unmarshal([]byte(raw), &decoded) != nil || decoded.UsedBytes == nil {
		return DiskUsageSample{}, false
	}
	sample := decoded.DiskUsageSample
	sample.UsedBytes = *decoded.UsedBytes
	if sample.ServerUID == "" || len(sample.ServerUID) > 128 ||
		sample.PVCName == "" || len(sample.PVCName) > 253 || sample.PVCUID == "" || len(sample.PVCUID) > 128 || sample.UsedBytes < 0 || sample.FailedScans < 0 || sample.SampledAt.IsZero() {
		return DiskUsageSample{}, false
	}
	switch sample.Coverage {
	case DiskCoverageComplete, DiskCoveragePartial, DiskCoverageNone:
	case "":
		// Samples written by v0.1.0 lack the field and hold zero bytes until a first scan succeeds.
		sample.Coverage = DiskCoverageComplete
		if sample.UsedBytes == 0 && sample.FailedScans > 0 {
			sample.Coverage = DiskCoverageNone
		}
	default:
		return DiskUsageSample{}, false
	}
	return sample, true
}

func ServerDiskSample(server *MinecraftServer) (DiskUsageSample, bool) {
	sample, ok := ParseDiskUsage(server.Annotations[AnnotationDiskUsage])
	return sample, ok && sample.ServerUID == server.UID && sample.PVCName == server.WorldPVC()
}

func DiskQuotaBytes(server *MinecraftServer) int64 {
	size := server.Spec.Storage.Size
	if size == "" {
		size = DefaultWorldStorageSize
	}
	q, err := resource.ParseQuantity(size)
	if err != nil || q.Sign() <= 0 || q.Cmp(*resource.NewQuantity(math.MaxInt64, resource.BinarySI)) > 0 {
		return 0
	}
	return q.Value()
}

func DiskSampleFresh(sample DiskUsageSample, now time.Time) bool {
	return !sample.SampledAt.After(now) && !sample.SampledAt.Before(now.Add(-DiskUsageMaxAge))
}

// diskSampleReason returns "" while the sample is too old or too few scans have failed to decide anything.
func diskSampleReason(sample DiskUsageSample, limit int64, now time.Time) string {
	low := sample.UsedBytes >= limit-limit/10
	failing := sample.FailedScans >= DiskSampleFailureLimit
	current := sample.FailedScans == 0 && DiskSampleFresh(sample, now)
	switch {
	case sample.UsedBytes >= limit:
		return StopDiskFull
	case failing && (low || sample.Coverage == DiskCoverageNone):
		return DiskUnmeasured
	case current && low:
		return DiskLow
	case current, failing:
		return DiskHealthy
	}
	return ""
}

// DiskQuotaReason holds DiskFull until a sample of the current claim clears it; DiskFull stops a server and Unmeasured only refuses a start.
func DiskQuotaReason(server *MinecraftServer, pvcUID types.UID, now time.Time) string {
	sample, ok := ServerDiskSample(server)
	limit := DiskQuotaBytes(server)
	if ok && pvcUID != "" && sample.PVCUID == pvcUID && limit > 0 && !sample.SampledAt.After(now) {
		if reason := diskSampleReason(sample, limit, now); reason != "" {
			return reason
		}
	}
	if c := meta.FindStatusCondition(server.Status.Conditions, ConditionDiskSpaceAvailable); c != nil && c.Reason == StopDiskFull && c.Status == metav1.ConditionFalse {
		return StopDiskFull
	}
	return ""
}
