package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// offsiteStatusConfigMap keeps a Helm install's sync record and writer id, which a pod's disk would lose.
const offsiteStatusConfigMap = "felis-offsite-status"

var (
	offsiteStatusKey  = filepath.Base(offsite.DefaultStatusFile)
	offsiteStatusKeys = []string{offsiteStatusKey, offsite.HostIDFile}
)

// offsiteStatusPath is file, or with configMap named, a scratch copy of what that ConfigMap keeps; finish(true) puts what the run left back, and finish drops the copy.
func offsiteStatusPath(file, configMap string) (string, func(save bool) error, error) {
	if configMap == "" {
		return file, func(bool) error { return nil }, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl, err := buildSystemServerClient()
	if err != nil {
		return "", nil, fmt.Errorf("reach the cluster for the %s ConfigMap: %w", configMap, err)
	}
	dir, err := os.MkdirTemp("", "felis-offsite-")
	if err != nil {
		return "", nil, err
	}
	path, finish, err := pullOffsiteStatus(ctx, cl, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: configMap}, dir)
	if err != nil {
		os.RemoveAll(dir)
	}
	return path, finish, err
}

// pullOffsiteStatus copies the ConfigMap's keys into dir; finish(true) writes what dir then holds back, creating the ConfigMap on the first run.
func pullOffsiteStatus(ctx context.Context, cl client.Client, key client.ObjectKey, dir string) (string, func(save bool) error, error) {
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, key, &cm); err != nil && !apierrors.IsNotFound(err) {
		return "", nil, fmt.Errorf("read ConfigMap %s: %w", key.Name, err)
	}
	for _, k := range offsiteStatusKeys {
		if v := cm.Data[k]; v != "" {
			if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o600); err != nil {
				return "", nil, err
			}
		}
	}
	finish := func(save bool) error {
		defer os.RemoveAll(dir)
		if save {
			return pushOffsiteStatus(cl, key, dir)
		}
		return nil
	}
	return filepath.Join(dir, offsiteStatusKey), finish, nil
}

func pushOffsiteStatus(cl client.Client, key client.ObjectKey, dir string) error {
	data := map[string]string{}
	for _, k := range offsiteStatusKeys {
		raw, err := os.ReadFile(filepath.Join(dir, k))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		data[k] = string(raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cm corev1.ConfigMap
		err := cl.Get(ctx, key, &cm)
		if apierrors.IsNotFound(err) {
			return cl.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Data: data})
		}
		if err != nil {
			return err
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		// The first id kept is the one the bucket names.
		if cm.Data[offsite.HostIDFile] != "" {
			delete(data, offsite.HostIDFile)
		}
		maps.Copy(cm.Data, data)
		return cl.Update(ctx, &cm)
	})
}

// hostIDKeeper keeps a new writer id in the ConfigMap, or is nil when none is named.
func hostIDKeeper(configMap string) func(context.Context, string) (string, error) {
	if configMap == "" {
		return nil
	}
	return func(ctx context.Context, id string) (string, error) {
		cl, err := buildSystemServerClient()
		if err != nil {
			return "", err
		}
		return keepHostID(ctx, cl, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: configMap}, id)
	}
}

// keepHostID stores id in the ConfigMap unless it holds one already, and returns the one it holds then.
func keepHostID(ctx context.Context, cl client.Client, key client.ObjectKey, id string) (string, error) {
	kept := id
	raced := func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }
	err := retry.OnError(retry.DefaultRetry, raced, func() error {
		var cm corev1.ConfigMap
		err := cl.Get(ctx, key, &cm)
		if apierrors.IsNotFound(err) {
			return cl.Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
				Data:       map[string]string{offsite.HostIDFile: id + "\n"},
			})
		}
		if err != nil {
			return err
		}
		if stored := cm.Data[offsite.HostIDFile]; stored != "" {
			kept = stored
			return nil
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[offsite.HostIDFile] = id + "\n"
		return cl.Update(ctx, &cm)
	})
	return kept, err
}

// otherOffsiteSync names a sync Job that was copying before this pod's own Job started, or "".
func otherOffsiteSync(ctx context.Context) (string, error) {
	pod, err := os.Hostname()
	if err != nil {
		return "", err
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var jobs batchv1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace(platform.ControlNamespace())); err != nil {
		return "", fmt.Errorf("list Jobs: %w", err)
	}
	return earlierOffsiteSync(jobs.Items, pod), nil
}

// earlierOffsiteSync passes over a Job without a running pod, which may never start one.
func earlierOffsiteSync(jobs []batchv1.Job, pod string) string {
	own := slices.IndexFunc(jobs, func(j batchv1.Job) bool { return j.Name == pod[:max(strings.LastIndexByte(pod, '-'), 0)] })
	if own < 0 {
		return ""
	}
	for i := range jobs {
		j := &jobs[i]
		older := cmp.Or(j.CreationTimestamp.Time.Compare(jobs[own].CreationTimestamp.Time), strings.Compare(j.Name, jobs[own].Name)) < 0
		copying := j.Status.Ready != nil && *j.Status.Ready > 0 && !maintenance.JobFinished(j)
		if older && copying && isOffsiteSync(j) {
			return j.Name
		}
	}
	return ""
}

// readOffsiteStatus reads the ConfigMap when one is named, and by default in a pod.
func readOffsiteStatus(file, configMap string) (*offsite.Status, error) {
	if configMap == "" && file == offsite.DefaultStatusFile && inClusterPod() {
		configMap = offsiteStatusConfigMap
	}
	if configMap == "" {
		return offsite.ReadStatus(file)
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		return nil, fmt.Errorf("reach the cluster for the %s ConfigMap: %w", configMap, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return readOffsiteStatusConfigMap(ctx, cl, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: configMap})
}

// readOffsiteStatusConfigMap is the record the last sync left in the ConfigMap, nil before the first.
func readOffsiteStatusConfigMap(ctx context.Context, cl client.Client, key client.ObjectKey) (*offsite.Status, error) {
	var cm corev1.ConfigMap
	err := cl.Get(ctx, key, &cm)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw := cm.Data[offsiteStatusKey]
	if raw == "" {
		return nil, nil
	}
	var st offsite.Status
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, fmt.Errorf("the %s ConfigMap holds no sync record: %w", key.Name, err)
	}
	return &st, nil
}
