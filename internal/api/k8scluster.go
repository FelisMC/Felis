package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// K8sCluster caches fleet reads but uses direct reads before mutations so writes do not act on stale informer state.
type K8sCluster struct {
	NodeMaintenanceGuard func(context.Context) error
	DiskWorldResolver    placement.Resolver
	ExtraPortsPublicIP   string
	ControllerHA         bool
	NoNetworkPolicies    bool
	distributed          bool
	controller           string
	c                    client.Client
	namespace            string
	// nil uses the direct client
	servers client.Reader
	// nil means no cache
	synced func() bool
	// nil uses time.Now
	now func() time.Time
}

// SubdomainIndex must be registered in the cache with SubdomainOf.
const SubdomainIndex = "spec.subdomain"

func SubdomainOf(o client.Object) []string {
	ms, ok := o.(*v1alpha1.MinecraftServer)
	if !ok || ms.Spec.Subdomain == "" {
		return nil
	}
	return []string{ms.Spec.Subdomain}
}

func NewK8sCluster(c client.Client, namespace string) *K8sCluster {
	return &K8sCluster{c: c, namespace: namespace}
}

// WithServerCache requires SubdomainIndex; Ping refuses readiness until synced reports the initial list.
func (k *K8sCluster) WithServerCache(servers client.Reader, synced func() bool) *K8sCluster {
	k.servers, k.synced = servers, synced
	return k
}

func (k *K8sCluster) fleet() client.Reader {
	if k.servers != nil {
		return k.servers
	}
	return k.c
}

func (k *K8sCluster) Ping(ctx context.Context) error {
	if k.synced != nil && !k.synced() {
		return errors.New("MinecraftServer cache has not synced")
	}
	var list v1alpha1.MinecraftServerList
	return k.c.List(ctx, &list, client.InNamespace(k.namespace), client.Limit(1))
}

func (k *K8sCluster) GetServer(ctx context.Context, name string) (*ServerInfo, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return nil, err
	}
	info := serverInfo(&ms, k.clock())
	k.extraPortAddresses(ctx, &ms, info)
	info.Events = serverEvents(ms.Status.Events)
	if ms.Spec.DesiredState != v1alpha1.DesiredStopped && ms.Status.Phase != v1alpha1.PhaseStarting && ms.Status.Phase != v1alpha1.PhaseFailed && ms.Status.Phase != v1alpha1.PhaseRunning {
		return info, nil
	}
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{v1alpha1.LabelServer: name, v1alpha1.LabelComponent: gamePodComponent}); err != nil {
		return nil, err
	}
	if ms.Spec.DesiredState == v1alpha1.DesiredStopped {
		info.Phase, info.Ready = string(v1alpha1.PhaseStopped), false
		var sts appsv1.StatefulSet
		err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, &sts)
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		// Stopped waits for the operator too, because world maintenance only proceeds once its status says Stopped.
		if len(pods.Items) > 0 || (err == nil && (sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0)) || !settledStopped(&ms) {
			info.Phase = string(v1alpha1.PhaseStopping)
		}
		return info, nil
	}
	diagnostic := startupStatus(&ms, pods.Items)
	if ms.Status.Phase != v1alpha1.PhaseRunning || diagnostic.Stage == "failed" || diagnostic.Stage == "scheduling" || diagnostic.Stage == "creating" {
		info.Startup = diagnostic
		if ms.Status.Phase == v1alpha1.PhaseRunning {
			info.Ready, info.Phase = false, string(v1alpha1.PhaseFailed)
		}
	}
	if ms.Status.Phase == v1alpha1.PhaseRunning {
		info.RunningCPU, info.RunningMemory = runningLimits(ms.Spec.Resources.Limits, latestActivePod(pods.Items))
	}
	return info, nil
}

func (k *K8sCluster) GetStartupSettings(ctx context.Context, name string) (*ServerStartupSettings, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return nil, err
	}
	return serverStartupSettings(&ms.Spec), nil
}

// WorldVolumeExists returns (false, nil) for a missing PVC.
func (k *K8sCluster) WorldVolumeExists(ctx context.Context, name string) (bool, error) {
	var ms v1alpha1.MinecraftServer
	err := k.getServer(ctx, name, &ms)
	claim := naming.WorldPVCName(name)
	if err == nil {
		claim = ms.WorldPVC()
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	var pvc corev1.PersistentVolumeClaim
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: claim}, &pvc); err == nil {
		return true, nil
	} else if !apierrors.IsNotFound(err) {
		return false, err
	}
	if ms.Name == "" {
		var retained corev1.PersistentVolumeClaimList
		if err := k.c.List(ctx, &retained, client.InNamespace(k.namespace), client.MatchingLabels{v1alpha1.LabelServer: name}); err != nil {
			return false, err
		}
		return len(retained.Items) > 0, nil
	}
	return false, nil
}

func (k *K8sCluster) PodImages(ctx context.Context) ([]string, error) {
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace)); err != nil {
		return nil, err
	}
	var images []string
	for _, p := range pods.Items {
		for _, c := range p.Spec.InitContainers {
			images = append(images, c.Image)
		}
		for _, c := range p.Spec.Containers {
			images = append(images, c.Image)
		}
	}
	return images, nil
}

// GetBySubdomain uses the cache index or lists the namespace because Kubernetes cannot select this CRD field directly.
func (k *K8sCluster) GetBySubdomain(ctx context.Context, subdomain string) (*ServerInfo, error) {
	var list v1alpha1.MinecraftServerList
	opts := []client.ListOption{client.InNamespace(k.namespace)}
	if k.servers != nil {
		opts = append(opts, client.MatchingFields{SubdomainIndex: subdomain})
	}
	if err := k.fleet().List(ctx, &list, opts...); err != nil {
		return nil, err
	}
	for i := range list.Items {
		if list.Items[i].Spec.Subdomain == subdomain {
			return serverInfo(&list.Items[i], k.clock()), nil
		}
	}
	return nil, ErrNotFound
}

func (k *K8sCluster) ListServers(ctx context.Context) ([]ServerInfo, error) {
	var list v1alpha1.MinecraftServerList
	if err := k.fleet().List(ctx, &list, client.InNamespace(k.namespace)); err != nil {
		return nil, err
	}
	out := make([]ServerInfo, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, *serverInfo(&list.Items[i], k.clock()))
	}
	return out, nil
}

// CreateServer routes stopped or starting servers through login, never directly to the lobby, to preserve authentication.
func (k *K8sCluster) CreateServer(ctx context.Context, in CreateServerInput) error {
	ms := &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      in.Name,
			Namespace: k.namespace,
		},
		Spec: v1alpha1.MinecraftServerSpec{
			NodeName:        in.NodeName,
			Subdomain:       in.Subdomain,
			DisplayName:     in.DisplayName,
			Image:           in.Image,
			JavaMemory:      in.JavaMemory,
			DesiredState:    v1alpha1.DesiredStopped,
			AutostartPolicy: in.AutostartPolicy,
			FallbackServer:  naming.SystemLoginServer,
			Storage:         v1alpha1.StorageSpec{Size: in.StorageSize},
			Resources:       in.Resources,
			Software:        in.Software,
			WorldSeed:       in.WorldSeed,
			Idle:            v1alpha1.DefaultIdle(),
			// Enable RCON for readiness and commands; the operator supplies the default port and creates the password Secret.
			Rcon: v1alpha1.RconSpec{
				Enabled: true,
				SecretRef: v1alpha1.SecretKeyRef{
					Name: naming.RconSecretName(in.Name),
					Key:  naming.RconSecretKey,
				},
			},
		},
	}
	if in.Program != nil {
		ms.Spec.Program, ms.Spec.FallbackServer = in.Program, ""
		ms.Spec.Args, ms.Spec.Env, ms.Spec.ExtraPorts = in.Args, in.Env, in.ExtraPorts
		ms.Spec.Idle, ms.Spec.Rcon = v1alpha1.IdleSpec{}, v1alpha1.RconSpec{}
	}
	if err := k.c.Create(ctx, ms); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

func systemLobbyServerObject(namespace, image string) *v1alpha1.MinecraftServer {
	memQ := resource.MustParse("1Gi")
	return &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      naming.SystemLobbyServer,
			Namespace: namespace,
			Labels:    map[string]string{v1alpha1.LabelSystemRole: naming.SystemLobbyServer},
		},
		Spec: v1alpha1.MinecraftServerSpec{
			Subdomain:       naming.SystemLobbyServer,
			DisplayName:     "Lobby",
			Image:           image,
			JavaMemory:      "512M",
			DesiredState:    v1alpha1.DesiredRunning,
			AutostartPolicy: v1alpha1.AutostartPublic,
			ReaperExempt:    true,
			FallbackServer:  naming.SystemLoginServer,
			OnlineMode:      false,
			Rcon: v1alpha1.RconSpec{
				Enabled: true,
				SecretRef: v1alpha1.SecretKeyRef{
					Name: naming.RconSecretName(naming.SystemLobbyServer),
					Key:  naming.RconSecretKey,
				},
			},
			Storage: v1alpha1.StorageSpec{Size: "2Gi"},
			Resources: corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceMemory: memQ},
				Requests: corev1.ResourceList{corev1.ResourceMemory: memQ},
			},
			Env: []v1alpha1.EnvVar{{Name: "EULA", Value: "TRUE"}},
		},
	}
}

func ensureLobbyEULAEnv(env []v1alpha1.EnvVar) ([]v1alpha1.EnvVar, bool) {
	for i := range env {
		if env[i].Name != "EULA" {
			continue
		}
		if env[i].Value == "TRUE" {
			return env, false
		}
		out := append([]v1alpha1.EnvVar(nil), env...)
		out[i].Value = "TRUE"
		return out, true
	}
	return append(append([]v1alpha1.EnvVar(nil), env...), v1alpha1.EnvVar{Name: "EULA", Value: "TRUE"}), true
}

func (k *K8sCluster) EnsureSystemLobby(ctx context.Context, image string) error {
	var ms v1alpha1.MinecraftServer
	err := k.getServer(ctx, naming.SystemLobbyServer, &ms)
	if errors.Is(err, ErrNotFound) {
		if image == "" {
			return ErrNotFound
		}
		if err := k.checkNodeMaintenance(ctx); err != nil {
			return err
		}
		createErr := k.c.Create(ctx, systemLobbyServerObject(k.namespace, image))
		if createErr == nil {
			return nil
		}
		if !apierrors.IsAlreadyExists(createErr) {
			return createErr
		}
		err = k.getServer(ctx, naming.SystemLobbyServer, &ms)
	}
	if err != nil {
		return err
	}
	if ms.Labels[v1alpha1.LabelSystemRole] != naming.SystemLobbyServer {
		return newError(http.StatusConflict, "conflict", "existing lobby server is not marked as the system lobby")
	}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur v1alpha1.MinecraftServer
		if err := k.getServer(ctx, naming.SystemLobbyServer, &cur); err != nil {
			return err
		}
		if cur.Labels[v1alpha1.LabelSystemRole] != naming.SystemLobbyServer {
			return newError(http.StatusConflict, "conflict", "existing lobby server is not marked as the system lobby")
		}
		env, changed := ensureLobbyEULAEnv(cur.Spec.Env)
		if !changed {
			return nil
		}
		patch := client.MergeFromWithOptions(cur.DeepCopy(), client.MergeFromWithOptimisticLock{})
		cur.Spec.Env = env
		return k.c.Patch(ctx, &cur, patch)
	}); err != nil {
		return err
	}
	if ms.Status.Phase == v1alpha1.PhaseFailed && ms.Spec.DesiredState == v1alpha1.DesiredRunning {
		return k.RetryStart(ctx, naming.SystemLobbyServer)
	}
	return k.SetDesiredState(ctx, naming.SystemLobbyServer, v1alpha1.DesiredRunning)
}

func (k *K8sCluster) SetDesiredState(ctx context.Context, name string, state v1alpha1.DesiredState) error {
	if state == v1alpha1.DesiredRunning {
		return k.start(ctx, name)
	}
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	patch := client.MergeFrom(ms.DeepCopy())
	ms.Spec.DesiredState = state
	return k.c.Patch(ctx, &ms, patch)
}

// start patches with the checked resourceVersion so a racing maintenance admission conflicts and is re-read.
func (k *K8sCluster) start(ctx context.Context, name string) error {
	return k.startWith(ctx, name, "")
}

func (k *K8sCluster) RetryStart(ctx context.Context, name string) error {
	return k.startWith(ctx, name, v1alpha1.AnnotationStartRetry)
}

func (k *K8sCluster) RestartServer(ctx context.Context, name string) error {
	return k.startWith(ctx, name, v1alpha1.AnnotationRestart)
}

func (k *K8sCluster) AnnounceRestart(ctx context.Context, name string) error {
	return k.startWith(ctx, name, v1alpha1.AnnotationRestartNotice)
}

func (k *K8sCluster) CancelRestart(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		if !restartRequested(&ms) && ms.Status.Phase == v1alpha1.PhaseRunning {
			return nil
		}
		if _, asked := ms.Annotations[v1alpha1.AnnotationRestartNotice]; !asked {
			return errRestartUnderway
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		delete(ms.Annotations, v1alpha1.AnnotationRestartNotice)
		return k.c.Patch(ctx, &ms, patch)
	})
}

// restartRequested includes a restart whose countdown is still running.
func restartRequested(ms *v1alpha1.MinecraftServer) bool {
	return ms.Annotations[v1alpha1.AnnotationRestart] != "" || ms.Annotations[v1alpha1.AnnotationRestartNotice] != ""
}

func (k *K8sCluster) CancelStop(ctx context.Context, name string) error {
	if err := k.checkNodeMaintenance(ctx); err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		if ms.Spec.DesiredState == v1alpha1.DesiredRunning {
			return nil
		}
		if _, killing := ms.Annotations[v1alpha1.AnnotationKill]; killing || !v1alpha1.StopCancelable(&ms) {
			return errStopUnderway
		}
		reason, err := k.diskQuotaReason(ctx, &ms)
		if err != nil {
			return err
		}
		if reason == v1alpha1.StopDiskFull {
			disk, _ := serverDiskUsage(&ms, k.clock())
			return newError(http.StatusConflict, "disk_full", "%s", diskRefusal(diskFullDetail, disk))
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		ms.Spec.DesiredState = v1alpha1.DesiredRunning
		return k.c.Patch(ctx, &ms, patch)
	})
}

func (k *K8sCluster) KillServer(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		ms.Spec.DesiredState = v1alpha1.DesiredStopped
		if ms.Annotations == nil {
			ms.Annotations = map[string]string{}
		}
		if _, pending := ms.Annotations[v1alpha1.AnnotationKill]; !pending {
			ms.Annotations[v1alpha1.AnnotationKill] = k.clock().UTC().Format(time.RFC3339Nano)
		}
		delete(ms.Annotations, v1alpha1.AnnotationRestart)
		delete(ms.Annotations, v1alpha1.AnnotationRestartNotice)
		delete(ms.Annotations, v1alpha1.AnnotationStartRetry)
		return k.c.Patch(ctx, &ms, patch)
	})
}

// The panel reads these texts in errorMessages.ts and scheduleDetail.utils.ts.
const (
	nodeOfflineDetail  = "execution node is offline"
	nodeWithheldDetail = "execution node is waiting for an administrator to approve it or return it to service"
)

func (k *K8sCluster) checkTargetNodeReady(ctx context.Context, ms *v1alpha1.MinecraftServer) error {
	// Under controller HA the operator places a system server on any controller that is available.
	if k.ControllerHA && ms.Labels[v1alpha1.LabelSystemRole] != "" && ms.Spec.NodeName == "" {
		return nil
	}
	node := ms.Spec.NodeName
	if node == "" {
		node = ms.Status.NodeName
	}
	if node == "" {
		node = k.controller
	}
	if !k.distributed || node == "" {
		return nil
	}
	var n corev1.Node
	if err := k.c.Get(ctx, types.NamespacedName{Name: node}, &n); client.IgnoreNotFound(err) != nil {
		return err
	}
	if !placement.Online(&n) {
		return newError(http.StatusServiceUnavailable, "node_unavailable", nodeOfflineDetail)
	}
	if !placement.Admitted(&n, k.controller) || n.Spec.Unschedulable {
		return newError(http.StatusServiceUnavailable, "node_unavailable", nodeWithheldDetail)
	}
	return nil
}

func (k *K8sCluster) startAttempt(ctx context.Context, name, annotation string) error {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	if _, pending := ms.Annotations[v1alpha1.AnnotationKill]; pending {
		return newError(http.StatusConflict, "conflict", "wait for force stop to finish before starting")
	}
	restarts := annotation == v1alpha1.AnnotationRestart || annotation == v1alpha1.AnnotationRestartNotice
	if restarts && (ms.Spec.DesiredState != v1alpha1.DesiredRunning || ms.Status.Phase != v1alpha1.PhaseRunning) {
		return newError(http.StatusConflict, "not_running", "start the server before restarting it")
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
	if err := k.checkDiskQuota(ctx, &ms); err != nil {
		return err
	}
	pending := ms.Annotations[v1alpha1.AnnotationRestart] != "" || ms.Annotations[v1alpha1.AnnotationStartRetry] != "" ||
		annotation == v1alpha1.AnnotationRestartNotice && ms.Annotations[annotation] != ""
	if pending && ms.Spec.DesiredState == v1alpha1.DesiredRunning {
		return nil
	}
	patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
	ms.Spec.DesiredState = v1alpha1.DesiredRunning
	delete(ms.Annotations, maintenance.Annotation)
	if annotation != "" {
		if ms.Annotations == nil {
			ms.Annotations = map[string]string{}
		}
		delete(ms.Annotations, v1alpha1.AnnotationRestartNotice)
		ms.Annotations[annotation] = k.clock().UTC().Format(time.RFC3339Nano)
	}
	if err := k.checkNodeMaintenance(ctx); err != nil {
		return err
	}
	if ms.Spec.Storage.ClaimName != "" {
		if err := k.EnsureWorldVolume(ctx, name); err != nil {
			return err
		}
	}
	return k.c.Patch(ctx, &ms, patch)
}

func (k *K8sCluster) startWith(ctx context.Context, name, annotation string) error {
	if err := k.checkNodeMaintenance(ctx); err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		return k.startAttempt(ctx, name, annotation)
	})
}

// settledStopped includes a server without a phase: the operator has not seen it yet, so it has never run.
func settledStopped(ms *v1alpha1.MinecraftServer) bool {
	return ms.Status.Phase == v1alpha1.PhaseStopped || ms.Status.Phase == ""
}

// AcquireMaintenance persists the admission lock; after Job creation and ReleaseMaintenance, the Job holds the volume.
func (k *K8sCluster) AcquireMaintenance(ctx context.Context, name, kind string) (string, error) {
	assigning := kind == maintenance.KindAssignment
	if !assigning {
		if err := k.checkNodeMaintenance(ctx); err != nil {
			return "", err
		}
	}

	var lock string
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		desired := ms.Spec.DesiredState
		if desired == "" {
			desired = v1alpha1.DesiredStopped
		}
		whileUp := assigning || kind == maintenance.KindBackup && ms.Frozen()
		if !whileUp && (kind != maintenance.KindConfigWrite || !naming.IsSystemServer(name)) {
			if desired != v1alpha1.DesiredStopped || ms.Status.Ready || !settledStopped(&ms) {
				return ErrNotStopped
			}
			if up, err := k.gamePodExists(ctx, name); err != nil {
				return err
			} else if up {
				return ErrNotStopped
			}
		}
		// A frozen server restarts only after it wakes, which the lock holds back.
		if restartRequested(&ms) && !whileUp {
			return ErrMaintenanceInProgress
		}
		holder, held, err := k.maintenanceHolder(ctx, &ms)
		if err != nil {
			return err
		}
		if held {
			return &MaintenanceBusyError{Kind: holder}
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if ms.Annotations == nil {
			ms.Annotations = map[string]string{}
		}
		lock = maintenance.LockValue(kind, k.clock())
		ms.Annotations[maintenance.Annotation] = lock
		return k.c.Patch(ctx, &ms, patch)
	})
	if err != nil {
		return "", err
	}
	return lock, nil
}

// ReleaseMaintenance leaves a lock that replaced the caller's own after maintenance.Grace.
func (k *K8sCluster) ReleaseMaintenance(ctx context.Context, name, lock string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); errors.Is(err, ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		if held, ok := ms.Annotations[maintenance.Annotation]; !ok || held != lock {
			return nil
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		delete(ms.Annotations, maintenance.Annotation)
		return k.c.Patch(ctx, &ms, patch)
	})
}

func (k *K8sCluster) CheckFileAccess(ctx context.Context, name string) error {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace), client.MatchingLabels{maintenance.LabelServer: name}); err != nil {
		return err
	}
	blocksFiles := func(kind string) bool {
		return kind != maintenance.KindFileWrite && kind != maintenance.KindConfigWrite && kind != maintenance.KindExport
	}
	for i := range jobs.Items {
		if kind, held := maintenance.Holder(name, nil, jobs.Items[i:i+1], k.clock()); held && blocksFiles(kind) {
			return &MaintenanceBusyError{Kind: kind}
		}
	}
	if kind, held := maintenance.Holder(name, ms.Annotations, nil, k.clock()); held && blocksFiles(kind) {
		return &MaintenanceBusyError{Kind: kind}
	}
	return nil
}

// maintenanceHolder uses direct Job reads so a Job created before lock release is visible.
func (k *K8sCluster) maintenanceHolder(ctx context.Context, ms *v1alpha1.MinecraftServer) (string, bool, error) {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace),
		client.MatchingLabels{maintenance.LabelServer: ms.Name}); err != nil {
		return "", false, err
	}
	kind, held := maintenance.Holder(ms.Name, ms.Annotations, jobs.Items, k.clock())
	return kind, held, nil
}

// gamePodComponent must match internal/operator.ComponentValue.
const gamePodComponent = "server"

// gamePodExists includes terminating pods because preStop may still be saving after the CR phase becomes Stopped.
func (k *K8sCluster) gamePodExists(ctx context.Context, name string) (bool, error) {
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{
		v1alpha1.LabelServer: name, v1alpha1.LabelComponent: gamePodComponent,
	}); err != nil {
		return false, err
	}
	return len(pods.Items) > 0, nil
}

func (k *K8sCluster) getServer(ctx context.Context, name string, ms *v1alpha1.MinecraftServer) error {
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, ms); err != nil {
		if apierrors.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (k *K8sCluster) checkNodeMaintenance(ctx context.Context) error {
	if k.NodeMaintenanceGuard == nil {
		return nil
	}
	return k.NodeMaintenanceGuard(ctx)
}

func (k *K8sCluster) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

func applyServerSpecPatch(spec *v1alpha1.MinecraftServerSpec, p ServerSpecPatch) error {
	if p.setsStartupSettings() {
		if err := applyStartupSettings(spec, p); err != nil {
			return err
		}
	}
	if p.DisplayName != nil {
		spec.DisplayName = *p.DisplayName
	}
	if p.AutostartPolicy != nil {
		spec.AutostartPolicy = *p.AutostartPolicy
	}
	if p.Image != nil {
		spec.Image = *p.Image
	}
	if p.Software != nil {
		s := *p.Software
		spec.Software = &s
	} else if p.ClearSoftware {
		spec.Software = nil
	}
	if p.Program != nil {
		spec.Program = p.Program.DeepCopy()
	}
	if p.JavaMemory != nil {
		spec.JavaMemory = *p.JavaMemory
	}
	if p.StorageSize != nil {
		spec.Storage.Size = *p.StorageSize
	}
	if p.Resources != nil {
		spec.Resources = *p.Resources
	}
	if p.ResumeAfterHostRestart != nil {
		spec.Recovery.ResumeAfterHostRestart = p.ResumeAfterHostRestart
	}
	if p.RestartOnCrash != nil {
		spec.Recovery.RestartOnCrash = p.RestartOnCrash
	}
	if p.MaxCrashRestarts != nil {
		spec.Recovery.MaxCrashRestarts = *p.MaxCrashRestarts
	}
	if p.NotifyStarted != nil {
		spec.Notify.Started = *p.NotifyStarted
	}
	if p.NotifyStopped != nil {
		spec.Notify.Stopped = *p.NotifyStopped
	}
	if p.NotifyProblems != nil {
		spec.Notify.Problems = p.NotifyProblems
	}
	if p.IdleAction != nil {
		spec.Idle.Action = *p.IdleAction
	}
	if p.StartTimeoutSeconds != nil {
		spec.Startup.TimeoutSeconds, spec.Startup.ReadinessTimeoutSeconds = *p.StartTimeoutSeconds, *p.StartTimeoutSeconds
	}
	if p.IdleStopSeconds != nil {
		// Keep a duration when disabling so an explicit off differs from unset.
		if *p.IdleStopSeconds == 0 {
			spec.Idle.AutoStopEnabled = false
			if spec.Idle.EmptySecondsBeforeStop <= 0 {
				spec.Idle.EmptySecondsBeforeStop = v1alpha1.DefaultEmptySecondsBeforeStop
			}
		} else {
			spec.Idle.AutoStopEnabled, spec.Idle.EmptySecondsBeforeStop = true, *p.IdleStopSeconds
		}
	}
	if p.ExtraPorts != nil {
		spec.ExtraPorts = append([]v1alpha1.ExtraPort(nil), (*p.ExtraPorts)...)
		if err := v1alpha1.ValidateExtraPorts(*spec); err != nil {
			return newError(http.StatusBadRequest, "bad_extra_ports", "%s", err)
		}
	}
	return nil
}

func (k *K8sCluster) PatchServerSpec(ctx context.Context, name string, p ServerSpecPatch) error {
	sized := p.Resources != nil || p.StorageSize != nil
	swapped := p.Image != nil || p.Software != nil || p.ClearSoftware
	checked := p.setsStartupSettings() || p.ExtraPorts != nil || p.Program != nil || sized || swapped
	apply := func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		stored := serverSize{resources: ms.Spec.Resources, storage: ms.Spec.Storage.Size}
		if sized && p.SizeBase != nil && !p.SizeBase.equal(stored) {
			return ErrConflict
		}
		running := softwareBase{image: ms.Spec.Image, software: serverSoftware(ms.Spec.Software)}
		if swapped && p.SoftwareBase != nil && !p.SoftwareBase.equal(running) {
			return ErrConflict
		}
		if !p.Base.matches(&ms.Spec, p) {
			return ErrConflict
		}
		if p.Program != nil && !equality.Semantic.DeepEqual(ms.Spec.Program, p.ProgramBase) {
			return ErrConflict
		}
		original := ms.DeepCopy()
		patch := client.MergeFrom(original)
		if checked {
			patch = client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{})
		}
		if err := applyServerSpecPatch(&ms.Spec, p); err != nil {
			return err
		}
		return k.c.Patch(ctx, &ms, patch)
	}
	if !checked {
		return apply()
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, apply)
	if apierrors.IsConflict(err) {
		return ErrConflict
	}
	return err
}

func serverInfo(ms *v1alpha1.MinecraftServer, now time.Time) *ServerInfo {
	var cpuStr, memStr string
	if limit, ok := ms.Spec.Resources.Limits[corev1.ResourceCPU]; ok {
		cpuStr = limit.String()
	}
	if limit, ok := ms.Spec.Resources.Limits[corev1.ResourceMemory]; ok {
		memStr = limit.String()
	}

	node := ms.Spec.NodeName
	if node == "" {
		node = ms.Status.NodeName
	}
	disk, diskFull := serverDiskUsage(ms, now)
	extraPorts, extraPortsPending := serverExtraPorts(ms)
	return &ServerInfo{
		UID:               string(ms.UID),
		CreatedAt:         ms.CreationTimestamp.Time,
		Name:              ms.Name,
		NodeName:          node,
		Subdomain:         ms.Spec.Subdomain,
		Phase:             string(ms.Status.Phase),
		Ready:             ms.Status.Ready,
		AutostartPolicy:   string(ms.Spec.AutostartPolicy),
		DesiredState:      string(ms.Spec.DesiredState),
		EndpointMode:      string(ms.Status.Endpoint.Mode),
		EndpointAddress:   ms.Status.Endpoint.Address,
		PlayersOnline:     ms.Status.Players.Online,
		PlayersMax:        ms.Status.Players.Max,
		DisplayName:       ms.Spec.DisplayName,
		Image:             ms.Spec.Image,
		JavaMemory:        ms.Spec.JavaMemory,
		Memory:            memStr,
		StorageSize:       ms.Spec.Storage.Size,
		Disk:              disk,
		DiskFull:          diskFull,
		ExtraPorts:        extraPorts,
		ExtraPortsPending: extraPortsPending,
		CPU:               cpuStr,
		IdleStopSeconds:   idleStopSeconds(ms),
		IdleAction:        string(idleAction(ms.Spec.Idle)),
		Hibernation:       serverHibernation(ms.Status.Hibernation),
		PlayerCountUnknown: ms.Status.Phase == v1alpha1.PhaseRunning &&
			meta.IsStatusConditionFalse(ms.Status.Conditions, v1alpha1.ConditionPlayersCounted),
		LegacyForwarding: ms.Labels[v1alpha1.LabelForwarding] == v1alpha1.ForwardingLegacy,
		AutoRestarts:     ms.Status.AutoRestarts,
		StartGaveUp:      v1alpha1.StartGaveUp(&ms.Status),
		ReaperExempt:     ms.Spec.ReaperExempt,
		Resources:        *ms.Spec.Resources.DeepCopy(),
		Software:         serverSoftware(ms.Spec.Software),
		Program:          ms.Spec.Program.DeepCopy(),

		ResumeAfterHostRestart: ms.Spec.Recovery.ResumesAfterHostRestart(),
		RestartOnCrash:         ms.Spec.Recovery.RestartsOnCrash(),
		MaxCrashRestarts:       maxCrashRestarts(ms.Spec.Recovery),
		Notify:                 serverNotify(ms.Spec.Notify),
		StartTimeoutSeconds:    ms.Spec.Startup.StartTimeoutSeconds(),
		RecentCrashes:          recentCrashes(&ms.Status),
		LastCrash:              crashInfo(ms.Status.LastCrash),
		AutoStop:               autoStopInfo(ms.Status.AutoStop),
		CrashStopped:           v1alpha1.CrashStopped(&ms.Status),
		StopsInSeconds:         stopsInSeconds(ms, now),
		RestartsInSeconds:      restartsInSeconds(ms, now),
	}
}

func stopsInSeconds(ms *v1alpha1.MinecraftServer, now time.Time) int {
	if !v1alpha1.StopCancelable(ms) {
		return 0
	}
	return noticeSecondsLeft(ms.Status.StopNoticeAt, now)
}

func restartsInSeconds(ms *v1alpha1.MinecraftServer, now time.Time) int {
	if !v1alpha1.RestartCancelable(ms) {
		return 0
	}
	return noticeSecondsLeft(ms.Status.RestartNoticeAt, now)
}

func noticeSecondsLeft(at *metav1.Time, now time.Time) int {
	left := at.Add(v1alpha1.StopNoticeWindow).Sub(now)
	return max(0, int(math.Ceil(left.Seconds())))
}

func idleAction(idle v1alpha1.IdleSpec) v1alpha1.IdleAction {
	if idle.Hibernates() {
		return v1alpha1.IdleHibernate
	}
	return v1alpha1.IdleStop
}

func serverHibernation(h *v1alpha1.HibernationStatus) *ServerHibernation {
	if h == nil {
		return nil
	}
	return &ServerHibernation{Stage: string(h.Stage), Since: h.Since.Time, SwappedBytes: h.SwappedBytes, Message: h.Message}
}

// maxCrashRestarts reports the limit even while restarts are off.
func maxCrashRestarts(r v1alpha1.RecoverySpec) int32 {
	if r.MaxCrashRestarts > 0 {
		return r.MaxCrashRestarts
	}
	return v1alpha1.DefaultMaxCrashRestarts
}

func serverNotify(n v1alpha1.NotifySpec) ServerNotify {
	return ServerNotify{Started: n.Started, Stopped: n.Stopped, Problems: n.ProblemsOn()}
}

func recentCrashes(s *v1alpha1.MinecraftServerStatus) int32 {
	if s.LastCrash == nil || time.Since(s.LastCrash.At.Time).Abs() > v1alpha1.CrashWindow {
		return 0
	}
	return s.Crashes
}

func crashInfo(c *v1alpha1.CrashRecord) *CrashInfo {
	if c == nil {
		return nil
	}
	return &CrashInfo{At: c.At.Time, Reason: c.Reason, ExitCode: c.ExitCode, Message: c.Message}
}

func autoStopInfo(a *v1alpha1.AutoStop) *AutoStopInfo {
	if a == nil {
		return nil
	}
	return &AutoStopInfo{Reason: a.Reason, At: a.At.Time}
}

func serverEvents(in []v1alpha1.ServerEvent) []ServerEvent {
	if len(in) == 0 {
		return nil
	}
	out := make([]ServerEvent, len(in))
	for i, e := range in {
		out[i] = ServerEvent{Seq: e.Seq, Type: e.Type, At: e.At.Time, Reason: e.Reason, ExitCode: e.ExitCode, Crashes: e.Crashes, Limit: e.Limit, Stopping: e.Stopping}
	}
	return out
}

const AnnotationEventsMailed = v1alpha1.GroupName + "/events-mailed"

func (k *K8sCluster) ServerEventFeeds(ctx context.Context) ([]ServerEventFeed, error) {
	var list v1alpha1.MinecraftServerList
	if err := k.fleet().List(ctx, &list, client.InNamespace(k.namespace)); err != nil {
		return nil, err
	}
	out := make([]ServerEventFeed, 0, len(list.Items))
	for i := range list.Items {
		ms := &list.Items[i]
		if len(ms.Status.Events) == 0 {
			continue
		}
		mailed, _ := strconv.ParseInt(ms.Annotations[AnnotationEventsMailed], 10, 64)
		out = append(out, ServerEventFeed{
			Name: ms.Name, DisplayName: ms.Spec.DisplayName, System: ms.Labels[v1alpha1.LabelSystemRole] != "",
			Notify: serverNotify(ms.Spec.Notify), Mailed: mailed, Events: serverEvents(ms.Status.Events),
		})
	}
	return out, nil
}

func (k *K8sCluster) MarkEventsMailed(ctx context.Context, name string, seq int64) error {
	return k.annotate(ctx, name, AnnotationEventsMailed, strconv.FormatInt(seq, 10))
}

func (k *K8sCluster) NotePanelUse(ctx context.Context, name string, at time.Time) error {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	if ms.Status.Phase != v1alpha1.PhaseRunning || idleStopSeconds(&ms) == 0 {
		return nil
	}
	return k.annotate(ctx, name, v1alpha1.AnnotationPanelUsed, at.UTC().Format(time.RFC3339))
}

func (k *K8sCluster) annotate(ctx context.Context, name, key, value string) error {
	body, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{key: value}}})
	if err != nil {
		return err
	}
	ms := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Namespace: k.namespace, Name: name}}
	if err := k.c.Patch(ctx, ms, client.RawPatch(types.MergePatchType, body)); err != nil {
		if apierrors.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func idleStopSeconds(ms *v1alpha1.MinecraftServer) int32 {
	if !ms.Spec.Rcon.Enabled || ms.Labels[v1alpha1.LabelSystemRole] != "" ||
		!ms.Spec.Idle.AutoStopEnabled || ms.Spec.Idle.EmptySecondsBeforeStop <= 0 {
		return 0
	}
	return ms.Spec.Idle.EmptySecondsBeforeStop
}

func (k *K8sCluster) WithDistributed(enabled bool, controller ...string) *K8sCluster {
	k.distributed = enabled
	if len(controller) > 0 {
		k.controller = controller[0]
	}
	return k
}

func (k *K8sCluster) EnsureWorldVolume(ctx context.Context, name string) error {
	var ms v1alpha1.MinecraftServer
	if err := k.getServer(ctx, name, &ms); err != nil {
		return err
	}
	var pvc corev1.PersistentVolumeClaim
	err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: ms.WorldPVC()}, &pvc)
	if err == nil && pvc.DeletionTimestamp != nil {
		return fmt.Errorf("volume %s is still being removed: %w", pvc.Name, ErrNotStopped)
	}
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	size := ms.Spec.Storage.Size
	if size == "" {
		size = defaultWorldSize
	}
	qty, err := resource.ParseQuantity(size)
	if err != nil {
		return fmt.Errorf("world size %q: %w", size, err)
	}
	pvc = corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: ms.WorldPVC(), Namespace: k.namespace, Labels: map[string]string{v1alpha1.LabelServer: name}},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: qty}},
		},
	}
	if sc := ms.Spec.Storage.StorageClassName; sc != "" {
		pvc.Spec.StorageClassName = &sc
	}
	return client.IgnoreAlreadyExists(k.c.Create(ctx, &pvc))
}

// defaultWorldSize must match the operator's defaultStorageSize.
const defaultWorldSize = v1alpha1.DefaultWorldStorageSize
