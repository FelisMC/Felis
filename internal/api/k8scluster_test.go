package api

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestPersistentMigrationBlocksWakeAndWorldOperations(t *testing.T) {
	scheme := runtime.NewScheme()
	v1alpha1.AddToScheme(scheme)
	corev1.AddToScheme(scheme)
	batchv1.AddToScheme(scheme)
	s := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft", Annotations: map[string]string{maintenance.Annotation: maintenance.LockValue(maintenance.KindMigration, time.Now().Add(-24*time.Hour))}}, Spec: v1alpha1.MinecraftServerSpec{DesiredState: v1alpha1.DesiredStopped}, Status: v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped}}
	s.Spec.Storage.ClaimName = "world-survival-migrated"
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(s, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: s.WorldPVC(), Namespace: s.Namespace}}).Build()
	k := NewK8sCluster(c, s.Namespace)
	ctx := context.Background()
	if exists, err := k.WorldVolumeExists(ctx, s.Name); err != nil || !exists {
		t.Fatal("active volume ignored", err)
	}
	if err := k.SetDesiredState(ctx, s.Name, v1alpha1.DesiredRunning); !errors.Is(err, ErrMaintenanceInProgress) {
		t.Fatal("migration admitted wake", err)
	}
	for _, kind := range []string{maintenance.KindBackup, maintenance.KindFileWrite, maintenance.KindReap} {
		if err := k.AcquireMaintenance(ctx, s.Name, kind); !errors.Is(err, ErrMaintenanceInProgress) {
			t.Fatal("migration admitted", kind, err)
		}
	}
	if err := k.ReleaseMaintenance(ctx, s.Name); err != nil {
		t.Fatal(err)
	}
	var current v1alpha1.MinecraftServer
	c.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Name}, &current)
	if current.Annotations[maintenance.Annotation] == "" {
		t.Fatal("normal release cleared persistent migration lock")
	}
}

func TestCreateServerEnablesRcon(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	k := NewK8sCluster(c, "minecraft")

	if err := k.CreateServer(context.Background(), CreateServerInput{
		Name:        "survival",
		Subdomain:   "survival",
		DisplayName: "Survival",
		Image:       "reg/paper:1",
		JavaMemory:  "2G",
		StorageSize: "10Gi",
	}); err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	var ms v1alpha1.MinecraftServer
	if err := c.Get(context.Background(),
		types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &ms); err != nil {
		t.Fatalf("get created server: %v", err)
	}

	if !ms.Spec.Rcon.Enabled {
		t.Fatal("spec.rcon.enabled is false: the operator will skip the readiness probe and " +
			"never sample a player count, and every console write will fail with 503")
	}
	if ms.Spec.Rcon.Port != 0 {
		t.Fatalf("rcon port = %d, want 0 so the operator default is the only copy", ms.Spec.Rcon.Port)
	}
}

func TestCreateServerDefaultsIdleStop(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	corev1.AddToScheme(scheme)
	appsv1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	k := NewK8sCluster(c, "minecraft")
	if err := k.CreateServer(context.Background(), CreateServerInput{
		Name: "survival", Subdomain: "survival", Image: "reg/paper:1", JavaMemory: "2G", StorageSize: "10Gi",
	}); err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	info, err := k.GetServer(context.Background(), "survival")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if info.IdleStopSeconds != 600 {
		t.Fatalf("idleStopSeconds = %d, want 600", info.IdleStopSeconds)
	}
}

func TestPatchIdleStopKeepsTheChoiceVisible(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	legacy := &v1alpha1.MinecraftServer{}
	legacy.Name, legacy.Namespace = "survival", "minecraft"
	legacy.Spec.Rcon.Enabled = true
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(legacy).Build()
	k := NewK8sCluster(c, "minecraft")
	get := func() v1alpha1.IdleSpec {
		var ms v1alpha1.MinecraftServer
		if err := c.Get(context.Background(), types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &ms); err != nil {
			t.Fatalf("get: %v", err)
		}
		return ms.Spec.Idle
	}

	off := int32(0)
	if err := k.PatchServerSpec(context.Background(), "survival", ServerSpecPatch{IdleStopSeconds: &off}); err != nil {
		t.Fatalf("patch off: %v", err)
	}
	if got := get(); got.AutoStopEnabled || got.EmptySecondsBeforeStop <= 0 {
		t.Fatalf("idle after off = %+v, want disabled with a duration kept", got)
	}

	thirty := int32(1800)
	if err := k.PatchServerSpec(context.Background(), "survival", ServerSpecPatch{IdleStopSeconds: &thirty}); err != nil {
		t.Fatalf("patch on: %v", err)
	}
	if got := get(); !got.AutoStopEnabled || got.EmptySecondsBeforeStop != 1800 {
		t.Fatalf("idle after 1800 = %+v, want enabled at 1800", got)
	}
	info, err := k.GetServer(context.Background(), "survival")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if info.IdleStopSeconds != 1800 {
		t.Fatalf("view idleStopSeconds = %d, want 1800", info.IdleStopSeconds)
	}
}

func TestIdleActionDefaultsToHibernate(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	ms := &v1alpha1.MinecraftServer{}
	ms.Name, ms.Namespace = "survival", "minecraft"
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ms).Build()
	k := NewK8sCluster(c, "minecraft")
	action := func() string {
		info, err := k.GetServer(context.Background(), "survival")
		if err != nil {
			t.Fatalf("GetServer: %v", err)
		}
		return info.IdleAction
	}
	if got := action(); got != "hibernate" {
		t.Fatalf("unset idleAction = %q, want hibernate", got)
	}
	stop := v1alpha1.IdleStop
	if err := k.PatchServerSpec(context.Background(), "survival", ServerSpecPatch{IdleAction: &stop}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if got := action(); got != "stop" {
		t.Fatalf("idleAction after patch = %q, want stop", got)
	}
	minutes := int32(900)
	if err := k.PatchServerSpec(context.Background(), "survival", ServerSpecPatch{IdleStopSeconds: &minutes}); err != nil {
		t.Fatalf("patch duration: %v", err)
	}
	if got := action(); got != "stop" {
		t.Fatalf("a new idle duration reset the action to %q", got)
	}
}

// spyReader records the options of every List it serves.
type spyReader struct {
	client.Reader
	lists []*client.ListOptions
}

func (s *spyReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	lo := &client.ListOptions{}
	lo.ApplyOptions(opts)
	s.lists = append(s.lists, lo)
	return s.Reader.List(ctx, list, opts...)
}

func testServer(name, subdomain string) *v1alpha1.MinecraftServer {
	return &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "minecraft"},
		Spec:       v1alpha1.MinecraftServerSpec{Subdomain: subdomain, DesiredState: v1alpha1.DesiredRunning},
	}
}

func TestFleetReadsComeFromTheServerCache(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	direct := fake.NewClientBuilder().WithScheme(scheme).WithObjects(testServer("fresh", "fresh")).Build()
	cached := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(testServer("alpha", "alpha"), testServer("beta", "beta")).
		WithIndex(&v1alpha1.MinecraftServer{}, SubdomainIndex, SubdomainOf).Build()
	spy := &spyReader{Reader: cached}
	synced := false
	k := NewK8sCluster(direct, "minecraft").WithServerCache(spy, func() bool { return synced })

	if err := k.Ping(ctx); err == nil || err.Error() != "MinecraftServer cache has not synced" {
		t.Fatalf("Ping before the cache synced = %v, want the not-synced error", err)
	}
	synced = true
	if err := k.Ping(ctx); err != nil {
		t.Fatalf("Ping once synced: %v", err)
	}

	infos, err := k.ListServers(ctx)
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	var names []string
	for _, i := range infos {
		names = append(names, i.Name)
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != "alpha,beta" {
		t.Fatalf("ListServers = %s, want alpha,beta (the cache's fleet)", got)
	}
	info, err := k.GetBySubdomain(ctx, "beta")
	if err != nil || info.Name != "beta" {
		t.Fatalf("GetBySubdomain(beta) = %+v, %v; want beta", info, err)
	}
	if got := spy.lists[len(spy.lists)-1].FieldSelector.String(); got != "spec.subdomain=beta" {
		t.Fatalf("subdomain lookup selector = %q, want spec.subdomain=beta (served by the index)", got)
	}
	if _, err := k.GetBySubdomain(ctx, "fresh"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBySubdomain(fresh) = %v, want ErrNotFound (only the apiserver has it)", err)
	}

	if info, err := k.GetServer(ctx, "fresh"); err != nil || info.Name != "fresh" {
		t.Fatalf("GetServer(fresh) = %+v, %v; want it from the apiserver", info, err)
	}
	if _, err := k.GetServer(ctx, "alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetServer(alpha) = %v, want ErrNotFound (a single read never trusts the cache)", err)
	}
	if err := k.SetDesiredState(ctx, "fresh", v1alpha1.DesiredStopped); err != nil {
		t.Fatalf("SetDesiredState(fresh): %v", err)
	}
	var ms v1alpha1.MinecraftServer
	if err := direct.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: "fresh"}, &ms); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if ms.Spec.DesiredState != v1alpha1.DesiredStopped {
		t.Fatalf("desiredState = %s, want Stopped", ms.Spec.DesiredState)
	}
	if err := k.SetDesiredState(ctx, "alpha", v1alpha1.DesiredStopped); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetDesiredState(alpha) = %v, want ErrNotFound (writes read the apiserver)", err)
	}
}

func TestGetBySubdomainWithoutCache(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	k := NewK8sCluster(fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(testServer("alpha", "alpha"), testServer("beta", "survival")).Build(), "minecraft")
	info, err := k.GetBySubdomain(context.Background(), "survival")
	if err != nil || info.Name != "beta" {
		t.Fatalf("GetBySubdomain(survival) = %+v, %v; want beta", info, err)
	}
	if err := k.Ping(context.Background()); err != nil {
		t.Fatalf("Ping with no cache: %v", err)
	}
}

func TestSubdomainOf(t *testing.T) {
	if got := SubdomainOf(testServer("a", "survival")); len(got) != 1 || got[0] != "survival" {
		t.Fatalf("SubdomainOf = %v, want [survival]", got)
	}
	if got := SubdomainOf(testServer("a", "")); got != nil {
		t.Fatalf("SubdomainOf(no subdomain) = %v, want nil", got)
	}
}

func TestServerListCarriesLegacyForwarding(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	labeled := func(name, value string) *v1alpha1.MinecraftServer {
		ms := testServer(name, name)
		ms.Labels = map[string]string{v1alpha1.LabelForwarding: value}
		return ms
	}
	k := NewK8sCluster(fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		labeled("legacy18", "legacy"), labeled("shouty", "LEGACY"), labeled("modern", "modern"),
		testServer("plain", "plain"),
	).Build(), "minecraft")
	infos, err := k.ListServers(context.Background())
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	for _, i := range infos {
		b, err := json.Marshal(i)
		if err != nil {
			t.Fatal(err)
		}
		want := i.Name == "legacy18"
		if i.LegacyForwarding != want || strings.Contains(string(b), `"legacyForwarding":true`) != want {
			t.Errorf("%s: legacyForwarding = %v, JSON %s; want %v", i.Name, i.LegacyForwarding, b, want)
		}
		if !want && strings.Contains(string(b), "legacyForwarding") {
			t.Errorf("%s: JSON carries legacyForwarding although it is off: %s", i.Name, b)
		}
	}
}

func TestServerInfoCarriesStartGaveUp(t *testing.T) {
	failed := func(name string, restarts int32) *v1alpha1.MinecraftServer {
		ms := testServer(name, name)
		now := metav1.Now()
		ms.Status = v1alpha1.MinecraftServerStatus{
			Phase:            v1alpha1.PhaseFailed,
			AutoRestarts:     restarts,
			StartRequestedAt: &now,
			Conditions: []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse,
				Reason: v1alpha1.ReasonStartupTimeout}},
		}
		return ms
	}
	retrying := serverInfo(failed("retrying", 1), time.Now())
	if retrying.StartGaveUp || retrying.AutoRestarts != 1 {
		t.Fatalf("retrying: startGaveUp=%v autoRestarts=%d, want false 1", retrying.StartGaveUp, retrying.AutoRestarts)
	}
	spent := serverInfo(failed("spent", v1alpha1.MaxAutoRestarts), time.Now())
	b, err := json.Marshal(spent)
	if err != nil {
		t.Fatal(err)
	}
	if !spent.StartGaveUp || !strings.Contains(string(b), `"startGaveUp":true`) {
		t.Fatalf("spent: startGaveUp=%v JSON %s, want true", spent.StartGaveUp, b)
	}
}

func TestServerInfoCarriesReaperExempt(t *testing.T) {
	lobby := testServer("lobby", "lobby")
	lobby.Spec.ReaperExempt = true
	for _, tc := range []struct {
		ms   *v1alpha1.MinecraftServer
		want bool
	}{{lobby, true}, {testServer("plain", "plain"), false}} {
		info := serverInfo(tc.ms, time.Now())
		b, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		if info.ReaperExempt != tc.want || strings.Contains(string(b), `"reaperExempt":true`) != tc.want ||
			(!tc.want && strings.Contains(string(b), "reaperExempt")) {
			t.Errorf("%s: reaperExempt = %v, JSON %s; want %v", tc.ms.Name, info.ReaperExempt, b, tc.want)
		}
	}
}

func TestResourcePatchesKeepWhatTheyLeaveOut(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	ms := testServer("survival", "survival")
	ms.Spec.JavaMemory = "3072M"
	ms.Spec.Resources = corev1.ResourceRequirements{
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi"), corev1.ResourceCPU: resource.MustParse("2")},
		Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi"), corev1.ResourceCPU: resource.MustParse("500m")},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ms).Build()
	k := NewK8sCluster(c, "minecraft")
	ctx := context.Background()
	str := func(s string) *string { return &s }
	edit := func(memory *string, rr *patchResourceRequest) *ServerInfo {
		t.Helper()
		info, err := k.GetServer(ctx, "survival")
		if err != nil {
			t.Fatalf("GetServer: %v", err)
		}
		heap, moved, res, err := mergeResources(info.Resources, memory, rr)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		p := ServerSpecPatch{Resources: &res}
		if memory != nil || moved {
			p.JavaMemory = &heap
		}
		if err := k.PatchServerSpec(ctx, "survival", p); err != nil {
			t.Fatalf("patch: %v", err)
		}
		after, err := k.GetServer(ctx, "survival")
		if err != nil {
			t.Fatalf("GetServer: %v", err)
		}
		return after
	}

	info, err := k.GetServer(ctx, "survival")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if info.Memory != "4Gi" || info.CPU != "2" || info.JavaMemory != "3072M" {
		t.Fatalf("view = memory %q cpu %q heap %q, want 4Gi 2 3072M", info.Memory, info.CPU, info.JavaMemory)
	}
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "requests") || strings.Contains(string(b), "Resources") {
		t.Fatalf("the pod block reached the wire: %s", b)
	}

	after := edit(str("8Gi"), nil)
	cpuReq := after.Resources.Requests[corev1.ResourceCPU]
	if after.Memory != "8Gi" || after.CPU != "2" || cpuReq.String() != "500m" || after.JavaMemory != "6144M" {
		t.Fatalf("memory-only: memory %q cpu %q cpuRequest %s heap %q, want 8Gi 2 500m 6144M",
			after.Memory, after.CPU, cpuReq.String(), after.JavaMemory)
	}

	after = edit(nil, &patchResourceRequest{CPU: str("3")})
	memReq := after.Resources.Requests[corev1.ResourceMemory]
	if after.CPU != "3" || after.Memory != "8Gi" || memReq.String() != "8Gi" || after.JavaMemory != "6144M" {
		t.Fatalf("cpu-only: cpu %q memory %q memoryRequest %s heap %q, want 3 8Gi 8Gi 6144M",
			after.CPU, after.Memory, memReq.String(), after.JavaMemory)
	}

	after = edit(nil, &patchResourceRequest{CPU: str("")})
	if _, has := after.Resources.Limits[corev1.ResourceCPU]; has || after.CPU != "" || after.Memory != "8Gi" {
		t.Fatalf("cleared cpu: limits %v, want the CPU limit gone and memory 8Gi kept", after.Resources.Limits)
	}
}

func TestHostNodeMaintenanceBlocksStartsAndWorldJobs(t *testing.T) {
	scheme := runtime.NewScheme()
	v1alpha1.AddToScheme(scheme)
	server := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"}, Spec: v1alpha1.MinecraftServerSpec{DesiredState: v1alpha1.DesiredStopped}, Status: v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server).Build()
	k := NewK8sCluster(c, server.Namespace)
	blocked := newError(409, "node_operation_busy", "host task running")
	k.NodeMaintenanceGuard = func(context.Context) error { return blocked }
	ctx := context.Background()
	for _, operation := range []func() error{func() error { return k.SetDesiredState(ctx, server.Name, v1alpha1.DesiredRunning) }, func() error { return k.RetryStart(ctx, server.Name) }, func() error { return k.AcquireMaintenance(ctx, server.Name, maintenance.KindBackup) }} {
		if err := operation(); err != blocked {
			t.Fatal("host maintenance bypassed", err)
		}
	}
	if err := k.SetDesiredState(ctx, server.Name, v1alpha1.DesiredStopped); err != nil {
		t.Fatal("stop entry blocked", err)
	}
	var got v1alpha1.MinecraftServer
	if err := c.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name}, &got); err != nil || got.Spec.DesiredState != v1alpha1.DesiredStopped || len(got.Annotations) != 0 {
		t.Fatal("state changed during host maintenance", got, err)
	}
}

func TestEnsureSystemLobby(t *testing.T) {
	scheme := runtime.NewScheme()
	v1alpha1.AddToScheme(scheme)
	corev1.AddToScheme(scheme)
	batchv1.AddToScheme(scheme)
	ctx := context.Background()

	t.Run("creates missing system lobby running", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		k := NewK8sCluster(c, "minecraft")
		if err := k.EnsureSystemLobby(ctx, "reg/lobby:1"); err != nil {
			t.Fatalf("EnsureSystemLobby: %v", err)
		}
		var lobby v1alpha1.MinecraftServer
		if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: naming.SystemLobbyServer}, &lobby); err != nil {
			t.Fatalf("get lobby: %v", err)
		}
		if lobby.Spec.DesiredState != v1alpha1.DesiredRunning || !lobby.Spec.ReaperExempt || !lobby.Spec.Rcon.Enabled || lobby.Labels[v1alpha1.LabelSystemRole] != naming.SystemLobbyServer {
			t.Fatalf("unexpected lobby spec/labels: %+v %+v", lobby.Labels, lobby.Spec)
		}
		if len(lobby.Spec.Env) != 1 || lobby.Spec.Env[0].Name != "EULA" || lobby.Spec.Env[0].Value != "TRUE" {
			t.Fatalf("lobby Env = %+v, want [EULA=TRUE]", lobby.Spec.Env)
		}
	})

	t.Run("starts stopped lobby and retries failed lobby", func(t *testing.T) {
		lobby := &v1alpha1.MinecraftServer{
			ObjectMeta: metav1.ObjectMeta{
				Name:      naming.SystemLobbyServer,
				Namespace: "minecraft",
				Labels:    map[string]string{v1alpha1.LabelSystemRole: naming.SystemLobbyServer},
			},
			Spec:   v1alpha1.MinecraftServerSpec{DesiredState: v1alpha1.DesiredStopped},
			Status: v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha1.MinecraftServer{}).WithObjects(lobby).Build()
		k := NewK8sCluster(c, "minecraft")
		if err := k.EnsureSystemLobby(ctx, "reg/lobby:1"); err != nil {
			t.Fatalf("start stopped lobby: %v", err)
		}
		var got v1alpha1.MinecraftServer
		if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: naming.SystemLobbyServer}, &got); err != nil || got.Spec.DesiredState != v1alpha1.DesiredRunning {
			t.Fatalf("got = %+v, err = %v", got.Spec, err)
		}
		if len(got.Spec.Env) != 1 || got.Spec.Env[0].Name != "EULA" || got.Spec.Env[0].Value != "TRUE" {
			t.Fatalf("started lobby Env = %+v, want [EULA=TRUE]", got.Spec.Env)
		}

		got.Status.Phase = v1alpha1.PhaseFailed
		if err := c.Status().Update(ctx, &got); err != nil {
			t.Fatalf("mark failed: %v", err)
		}
		if err := k.EnsureSystemLobby(ctx, "reg/lobby:1"); err != nil {
			t.Fatalf("retry failed lobby: %v", err)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: naming.SystemLobbyServer}, &got); err != nil || got.Annotations[v1alpha1.AnnotationStartRetry] == "" {
			t.Fatalf("missing start-retry annotation: %+v, err = %v", got.Annotations, err)
		}
	})

	t.Run("refuses unmarked lobby collision", func(t *testing.T) {
		collision := &v1alpha1.MinecraftServer{
			ObjectMeta: metav1.ObjectMeta{Name: naming.SystemLobbyServer, Namespace: "minecraft"},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(collision).Build()
		k := NewK8sCluster(c, "minecraft")
		if err := k.EnsureSystemLobby(ctx, "reg/lobby:1"); err == nil {
			t.Fatal("expected conflict on unmarked lobby")
		}
	})
}
