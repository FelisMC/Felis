package reaper

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func WorldPVCName(server string) string {
	return naming.WorldPVCName(server)
}

// gamePodComponent must match internal/operator.ComponentValue.
const gamePodComponent = "server"

type K8sCluster struct {
	c         client.Client
	namespace string
	now       func() time.Time
	// beat defaults to maintenance.Grace/4.
	beat time.Duration
}

func NewK8sCluster(c client.Client, namespace string) *K8sCluster {
	return &K8sCluster{c: c, namespace: namespace}
}

// worldClaims lists the server's claims that are not being deleted, newest first.
func (k *K8sCluster) worldClaims(ctx context.Context, server string) ([]corev1.PersistentVolumeClaim, error) {
	var list corev1.PersistentVolumeClaimList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace), client.MatchingLabels{maintenance.LabelServer: server}); err != nil {
		return nil, err
	}
	claims, first := list.Items, WorldPVCName(server)
	if !slices.ContainsFunc(claims, func(c corev1.PersistentVolumeClaim) bool { return c.Name == first }) {
		var claim corev1.PersistentVolumeClaim
		err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: first}, &claim)
		if client.IgnoreNotFound(err) != nil {
			return nil, err
		}
		if err == nil {
			claims = append(claims, claim)
		}
	}
	claims = slices.DeleteFunc(claims, func(c corev1.PersistentVolumeClaim) bool { return c.DeletionTimestamp != nil })
	slices.SortStableFunc(claims, func(a, b corev1.PersistentVolumeClaim) int {
		return b.CreationTimestamp.Compare(a.CreationTimestamp.Time)
	})
	return claims, nil
}

func (k *K8sCluster) WorldVolumes(ctx context.Context, server string) ([]string, error) {
	claims, err := k.worldClaims(ctx, server)
	return claimNames(claims), err
}

func claimNames(claims []corev1.PersistentVolumeClaim) []string {
	names := make([]string, 0, len(claims))
	for _, c := range claims {
		names = append(names, c.Name)
	}
	return names
}

// OldCopies leaves out the volume a failover replaced, and everything older, because it may hold progress that no backup has.
func (k *K8sCluster) OldCopies(ctx context.Context, server string, age time.Duration) ([]string, time.Time, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.get(ctx, server, &ms); err != nil {
		return nil, time.Time{}, err
	}
	current := ms.Spec.Storage.ClaimName
	fromFailover := func(claim string) bool { return strings.HasPrefix(claim, "world-"+server+"-f") }
	migrating := maintenance.LockKind(ms.Annotations[maintenance.Annotation]) == maintenance.KindMigration
	if current == "" || fromFailover(current) || migrating {
		return nil, time.Time{}, nil
	}
	claims, err := k.worldClaims(ctx, server)
	if err != nil {
		return nil, time.Time{}, err
	}
	at := slices.IndexFunc(claims, func(c corev1.PersistentVolumeClaim) bool { return c.Name == current })
	if at < 0 || k.clock().Sub(claims[at].CreationTimestamp.Time) < age {
		return nil, time.Time{}, nil
	}
	created := claims[at].CreationTimestamp.Time
	started := slices.IndexFunc(ms.Status.Events, func(e v1alpha1.ServerEvent) bool {
		return e.Type == v1alpha1.EventStarted && e.At.After(created)
	})
	if started < 0 {
		return nil, time.Time{}, nil
	}
	copies := claims[at+1:]
	failover := slices.IndexFunc(copies, func(c corev1.PersistentVolumeClaim) bool { return fromFailover(c.Name) })
	if failover >= 0 && failover < len(copies)-1 {
		copies = copies[:failover]
	}
	return claimNames(copies), ms.Status.Events[started].At.Time, nil
}

func (k *K8sCluster) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

func (k *K8sCluster) Inspect(ctx context.Context, name string) (ServerCRD, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.get(ctx, name, &ms); err != nil {
		return ServerCRD{}, err
	}
	return ServerCRD{
		Exempt: ms.Spec.ReaperExempt, Program: ms.IsProgram(), PVC: ms.WorldPVC(), UID: string(ms.UID), Software: SoftwareOf(ms.Spec.Software),
		Revision: fmt.Sprintf("%s/%d", ms.UID, ms.Generation), Moved: ms.Spec.Storage.ClaimName != "",
		WorldLost: ms.Annotations[v1alpha1.AnnotationWorldLost],
	}, nil
}

// HoldWorld renews the lock every beat and cancels its context after Grace/2 without a successful renewal, before lock expiry.
func (k *K8sCluster) HoldWorld(ctx context.Context, name string) (context.Context, func(), error) {
	if err := k.lock(ctx, name); err != nil {
		return nil, nil, err
	}
	held, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go k.keep(held, cancel, name, done)
	release := func() {
		cancel(nil)
		<-done
		rctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		_ = k.unlock(rctx, name)
	}
	return held, release, nil
}

func (k *K8sCluster) lock(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.get(ctx, name, &ms); err != nil {
			return err
		}
		if ms.Spec.DesiredState != "" && ms.Spec.DesiredState != v1alpha1.DesiredStopped {
			patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
			ms.Spec.DesiredState = v1alpha1.DesiredStopped
			if err := k.c.Patch(ctx, &ms, patch); err != nil {
				return err
			}
			return fmt.Errorf("%w: it was still up and has been told to stop", ErrNotQuiet)
		}
		if ms.Status.Ready || (ms.Status.Phase != "" && ms.Status.Phase != v1alpha1.PhaseStopped) {
			return fmt.Errorf("%w: it is still stopping (phase %s)", ErrNotQuiet, ms.Status.Phase)
		}
		var pods corev1.PodList
		if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{
			v1alpha1.LabelServer: name, v1alpha1.LabelComponent: gamePodComponent,
		}); err != nil {
			return err
		}
		if len(pods.Items) > 0 {
			return fmt.Errorf("%w: its game pod is still shutting down", ErrNotQuiet)
		}
		var jobs batchv1.JobList
		if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace),
			client.MatchingLabels{maintenance.LabelServer: name}); err != nil {
			return err
		}
		if kind, held := maintenance.Holder(name, ms.Annotations, jobs.Items, k.clock()); held {
			return fmt.Errorf("%w: a %s holds its world", ErrNotQuiet, kind)
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if ms.Annotations == nil {
			ms.Annotations = map[string]string{}
		}
		ms.Annotations[maintenance.Annotation] = maintenance.LockValue(maintenance.KindReap, k.clock())
		return k.c.Patch(ctx, &ms, patch)
	})
}

var errLockLost = errors.New("the reap lock is gone from the server")

func (k *K8sCluster) keep(held context.Context, cancel context.CancelCauseFunc, name string, done chan<- struct{}) {
	defer close(done)
	beat := k.beat
	if beat <= 0 {
		beat = maintenance.Grace / 4
	}
	t := time.NewTicker(beat)
	defer t.Stop()
	last := k.clock()
	for {
		select {
		case <-held.Done():
			return
		case <-t.C:
		}
		err := k.refresh(held, name)
		if err == nil {
			last = k.clock()
			continue
		}
		if held.Err() != nil {
			return
		}
		if errors.Is(err, errLockLost) || k.clock().Sub(last) >= maintenance.Grace/2 {
			cancel(fmt.Errorf("reaper: lost the world lock on %s: %w", name, err))
			return
		}
	}
}

func (k *K8sCluster) refresh(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.get(ctx, name, &ms); err != nil {
			return err
		}
		if !reapLock(ms.Annotations) {
			return errLockLost
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		ms.Annotations[maintenance.Annotation] = maintenance.LockValue(maintenance.KindReap, k.clock())
		return k.c.Patch(ctx, &ms, patch)
	})
}

func (k *K8sCluster) unlock(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.get(ctx, name, &ms); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		if !reapLock(ms.Annotations) {
			return nil
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		delete(ms.Annotations, maintenance.Annotation)
		return k.c.Patch(ctx, &ms, patch)
	})
}

func reapLock(annotations map[string]string) bool {
	return strings.HasPrefix(annotations[maintenance.Annotation], maintenance.KindReap+"@")
}

func (k *K8sCluster) WorldExists(ctx context.Context, pvc string) (bool, error) {
	var claim corev1.PersistentVolumeClaim
	err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: pvc}, &claim)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// DeletePVC treats missing volumes as success so partial reaps are idempotent.
func (k *K8sCluster) DeletePVC(ctx context.Context, pvc string) error {
	if err := k.deleteJobsMounting(ctx, pvc); err != nil {
		return err
	}
	if err := k.forgetDiskUsage(ctx, pvc); err != nil {
		return err
	}
	obj := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: k.namespace, Name: pvc},
	}
	if err := k.c.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// forgetDiskUsage drops the usage measured on a world volume, which would mark its server as full without a world.
func (k *K8sCluster) forgetDiskUsage(ctx context.Context, pvc string) error {
	var servers v1alpha1.MinecraftServerList
	if err := k.c.List(ctx, &servers, client.InNamespace(k.namespace)); err != nil {
		return err
	}
	patch := client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"annotations":{%q:null}}}`, v1alpha1.AnnotationDiskUsage))
	for i := range servers.Items {
		server := &servers.Items[i]
		if server.Annotations[v1alpha1.AnnotationDiskUsage] == "" || server.WorldPVC() != pvc {
			continue
		}
		if err := k.c.Patch(ctx, server, patch); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("drop the disk usage of %s: %w", server.Name, err)
		}
	}
	return nil
}

// deleteJobsMounting removes the Jobs whose pods would keep the volume from being freed, except a write, backup or restore still running.
func (k *K8sCluster) deleteJobsMounting(ctx context.Context, pvc string) error {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace)); err != nil {
		return err
	}
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if !mountsClaim(j.Spec.Template.Spec.Volumes, pvc) {
			continue
		}
		if _, holds := maintenance.JobKind(j); holds && !maintenance.JobFinished(j) {
			continue
		}
		uid := j.UID
		err := k.c.Delete(ctx, j, client.PropagationPolicy(metav1.DeletePropagationBackground), client.Preconditions{UID: &uid})
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete job %s: %w", j.Name, err)
		}
	}
	return nil
}

func mountsClaim(volumes []corev1.Volume, pvc string) bool {
	return slices.ContainsFunc(volumes, func(v corev1.Volume) bool {
		return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == pvc
	})
}

// DeleteServer carries the checked resourceVersion and UID so a recreated same-name object cannot be deleted.
func (k *K8sCluster) DeleteServer(ctx context.Context, name, uid string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		switch err := k.get(ctx, name, &ms); {
		case errors.Is(err, ErrNotFound):
			return nil
		case err != nil:
			return err
		}
		if string(ms.UID) != uid {
			return fmt.Errorf("MinecraftServer %s is another server now (uid %s, inspected %s)", name, ms.UID, uid)
		}
		rv, u := ms.ResourceVersion, ms.UID
		err := k.c.Delete(ctx, &ms, client.Preconditions{UID: &u, ResourceVersion: &rv})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	})
}

func (k *K8sCluster) ClearOwnerSettings(ctx context.Context, name, uid string) error {
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		var ms v1alpha1.MinecraftServer
		if err := k.get(ctx, name, &ms); err != nil {
			if errors.Is(err, ErrNotFound) {
				return true, nil
			}
			return false, err
		}
		if uid == "" || string(ms.UID) != uid {
			return false, fmt.Errorf("%w: server identity changed before owner setting cleanup", ErrNotQuiet)
		}
		base := ms.DeepCopy()
		if v1alpha1.ClearOwnerSettings(&ms.Spec) {
			patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
			err := k.c.Patch(ctx, &ms, patch)
			if apierrors.IsConflict(err) {
				return false, nil
			}
			return false, err
		}
		condition := meta.FindStatusCondition(ms.Status.Conditions, v1alpha1.ConditionExtraPortsReady)
		return condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration >= ms.Generation && len(ms.Status.ExtraPorts) == 0, nil
	})
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return fmt.Errorf("%w: owner setting cleanup is pending", ErrNotQuiet)
	}
	return err
}

func (k *K8sCluster) get(ctx context.Context, name string, ms *v1alpha1.MinecraftServer) error {
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, ms); err != nil {
		if apierrors.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}
