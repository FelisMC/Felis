package fileedit

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"syscall"
	"time"

	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/safeopen"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// maxAbandoned bounds how many ended Jobs one new Job cleans up after.
const maxAbandoned = 20

// stagingPath is where an operation on target keeps its temporary files; the ID in the name lets them be found after its Job died.
func stagingPath(op, target, opID string) string {
	suffix := stagingSuffix(opID)
	if !hasRandomSuffix(suffix, "") {
		suffix = randid.Hex(stagingSuffixLen / 2)
	}
	switch op {
	case OpUnzip:
		return path.Join(path.Dir(target), unzipTempPrefix+suffix)
	case OpCopy:
		return path.Join(target, unzipTempPrefix+suffix)
	case OpMove:
		return path.Join(target, moveTempPrefix+suffix)
	case OpDelete:
		return path.Join(path.Dir(target), deleteTempPrefix+suffix)
	default:
		return path.Join(path.Dir(target), editTempPrefix+suffix)
	}
}

// stagingSuffix is the part of an operation's ID that the names of its temporary entries end with.
func stagingSuffix(opID string) string { return opID[:min(len(opID), stagingSuffixLen)] }

// Deleting lists the IDs of a server's deletions that may still run; a pod can outlive its Job.
func (k *K8sRunner) Deleting(ctx context.Context, namespace, server string) ([]string, error) {
	sel := metav1.ListOptions{LabelSelector: LabelManagedBy + "=" + managedByValue + "," +
		LabelServer + "=" + server + "," + LabelMode + "=" + OpDelete}
	jobs, err := k.cs.BatchV1().Jobs(namespace).List(ctx, sel)
	if err != nil {
		return nil, fmt.Errorf("fileedit: list deletion jobs: %w", err)
	}
	pods, err := k.cs.CoreV1().Pods(namespace).List(ctx, sel)
	if err != nil {
		return nil, fmt.Errorf("fileedit: list deletion job pods: %w", err)
	}
	var ids []string
	for i := range jobs.Items {
		if jobUnfinished(jobs.Items[i]) {
			ids = append(ids, jobs.Items[i].Labels[LabelOpID])
		}
	}
	for i := range pods.Items {
		if !podEnded(pods.Items[i]) {
			ids = append(ids, pods.Items[i].Labels[LabelOpID])
		}
	}
	return ids, nil
}

// Abandoned lists where background Jobs of a server that ended without a result kept their temporary files; what a deletion left is swept after the next disk scan instead.
func (k *K8sRunner) Abandoned(ctx context.Context, namespace, server string) ([]string, error) {
	jobs, err := k.cs.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelManagedBy + "=" + managedByValue + "," +
		LabelServer + "=" + server + "," + LabelAsync + "=true," + LabelMode + "!=" + OpDelete})
	if err != nil {
		return nil, fmt.Errorf("fileedit: list ended file jobs: %w", err)
	}
	var names []string
	for _, job := range jobs.Items {
		if jobUnfinished(job) || !jobFailed(job) || len(names) >= maxAbandoned {
			continue
		}
		names = append(names, stagingPath(job.Labels[LabelMode], job.Annotations[AnnotationPath], job.Labels[LabelOpID]))
	}
	return names, nil
}

func jobFailed(job batchv1.Job) bool {
	return slices.ContainsFunc(job.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue
	})
}

// reclaimAbandoned removes what ended operations left behind and returns the storage left plus the removed bytes that the disk scan at sampledAt had counted.
func reclaimAbandoned(r *os.Root, names []string, storageLeft *int64, sampledAt time.Time) *int64 {
	var freed int64
	for _, name := range names {
		name = path.Clean(actualPath(name))
		if !releasable(r, name) {
			continue
		}
		var size int64
		if storageLeft != nil {
			size = allocatedBefore(r, name, sampledAt)
		}
		if releaseTemporary(r, path.Dir(name), path.Base(name)) {
			freed += size
		}
	}
	if storageLeft == nil {
		return nil
	}
	return new(*storageLeft + freed)
}

// addAbandoned adds the folders in which ended operations left temporary entries, however recent those are, and reports whether there are any.
func addAbandoned(r *os.Root, folders, names []string) ([]string, bool) {
	found := false
	for _, name := range names {
		if !releasable(r, path.Clean(actualPath(name))) {
			continue
		}
		found = true
		if dir := path.Dir(name); !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
	}
	return folders, found
}

// releasable reports whether an ended operation's temporary entry is still there and does not wait for an administrator.
func releasable(r *os.Root, name string) bool {
	dir := path.Dir(name)
	if !IsTemporary(path.Base(name)) || InternalPath(dir) || noLinks(r, dir).Code != "" {
		return false
	}
	if _, err := r.Lstat(name); err != nil {
		return false
	}
	// A deleted folder may hold a file of the marker's name.
	if isBeingDeleted(path.Base(name)) {
		return true
	}
	_, err := r.Lstat(path.Join(name, recoveryMarker))
	return err != nil
}

// allocatedBefore counts the disk space of the entries below name that were last written before at.
func allocatedBefore(r *os.Root, name string, at time.Time) int64 {
	var total int64
	_ = safeopen.Walk(r, name, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(at) {
			return nil
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			total += stat.Blocks * 512
		}
		return nil
	})
	return total
}
