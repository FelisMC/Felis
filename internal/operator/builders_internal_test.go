package operator

import (
	"reflect"
	"slices"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/software"
	corev1 "k8s.io/api/core/v1"
)

func TestMigratedWorldPlacementAndFailClosedGate(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Spec.NodeName = "c"
	s.Spec.Storage.ClaimName = "world-alice-migrated"
	sts, err := buildStatefulSet(s, 1, "felis:test", "felis-api.felis.svc:443")
	if err != nil {
		t.Fatal(err)
	}
	if len(sts.Spec.VolumeClaimTemplates) != 0 || sts.Spec.Template.Spec.NodeSelector[placement.LabelIdentity] != "c" {
		t.Fatal("migration rebuilt or moved the wrong world")
	}
	found := false
	for _, v := range sts.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == s.Spec.Storage.ClaimName {
			found = true
		}
	}
	if !found {
		t.Fatal("active PVC not mounted")
	}
	inits := sts.Spec.Template.Spec.InitContainers
	i := slices.IndexFunc(inits, func(c corev1.Container) bool { return c.Name == "egress-gate" })
	if i < 0 {
		t.Fatal("egress-gate init container missing")
	}
	if slices.Contains(inits[i].Command, "--fail-open") || !slices.Contains(inits[i].Command, "--positive-probe") {
		t.Fatal("distributed gate can fail open")
	}
}

func TestGameContainerKeepsStdinOpenWithoutTTY(t *testing.T) {
	for _, role := range []string{"", naming.SystemLobbyServer, naming.SystemLoginServer} {
		server := &v1alpha1.MinecraftServer{}
		server.Labels = map[string]string{v1alpha1.LabelSystemRole: role}
		sts, err := buildStatefulSet(server, 1, "felis:test")
		if err != nil {
			t.Fatal(err)
		}
		game := sts.Spec.Template.Spec.Containers[0]
		if !game.Stdin || game.StdinOnce || game.TTY {
			t.Errorf("role %q: stdin=%v stdinOnce=%v tty=%v", role, game.Stdin, game.StdinOnce, game.TTY)
		}
		for _, init := range sts.Spec.Template.Spec.InitContainers {
			if init.Stdin || init.StdinOnce || init.TTY {
				t.Errorf("role %q: init container %s accepts terminal input", role, init.Name)
			}
		}
	}
}

// findEnv returns the env var with the given name, or nil.
func findEnv(env []corev1.EnvVar, name string) *corev1.EnvVar {
	for i := range env {
		if env[i].Name == name {
			return &env[i]
		}
	}
	return nil
}

func TestReadinessProbeDefaultsToTCP(t *testing.T) {
	p := readinessProbe(&v1alpha1.MinecraftServer{})
	if p.TCPSocket == nil || p.HTTPGet != nil {
		t.Fatalf("default probe should be TCPSocket, got %+v", p.ProbeHandler)
	}
	if p.TCPSocket.Port.IntVal != GamePort {
		t.Errorf("TCP probe port = %d, want %d", p.TCPSocket.Port.IntVal, GamePort)
	}
}

func TestReadinessProbeHTTPWhenHealthPortSet(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Spec.Startup.HealthHTTPPort = 8080
	p := readinessProbe(s)
	if p.HTTPGet == nil || p.TCPSocket != nil {
		t.Fatalf("expected HTTPGet probe, got %+v", p.ProbeHandler)
	}
	if p.HTTPGet.Port.IntVal != 8080 {
		t.Errorf("HTTP probe port = %d, want 8080", p.HTTPGet.Port.IntVal)
	}
	if p.HTTPGet.Path != "/healthz" {
		t.Errorf("HTTP probe path = %q, want default /healthz", p.HTTPGet.Path)
	}
}

func TestReadinessProbeHTTPCustomPath(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Spec.Startup.HealthHTTPPort = 9000
	s.Spec.Startup.HealthHTTPPath = "/ready"
	p := readinessProbe(s)
	if p.HTTPGet == nil || p.HTTPGet.Path != "/ready" || p.HTTPGet.Port.IntVal != 9000 {
		t.Fatalf("custom HTTP probe wrong: %+v", p.HTTPGet)
	}
}

func TestBuildStatefulSetForwardingInitContainer(t *testing.T) {
	user := &v1alpha1.MinecraftServer{}
	user.Spec.Storage.Size = "1Gi"

	sts, err := buildStatefulSet(user, 1, "felis:demo")
	if err != nil {
		t.Fatalf("buildStatefulSet: %v", err)
	}
	inits := sts.Spec.Template.Spec.InitContainers
	if len(inits) != 3 || inits[0].Name != "prepare-data" || inits[1].Name != "init-forwarding" || inits[2].Name != "egress-gate" {
		t.Fatalf("want [prepare-data init-forwarding egress-gate], got %+v", inits)
	}
	ic := inits[1]
	if ic.Image != "felis:demo" {
		t.Errorf("init image = %q, want felis:demo", ic.Image)
	}
	// It shares the server's uid (pod securityContext) and holds no privilege.
	if sc := ic.SecurityContext; sc == nil || sc.RunAsUser != nil ||
		sc.Capabilities == nil || len(sc.Capabilities.Add) != 0 || !dropsAll(sc) ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
		t.Errorf("init-forwarding must run unprivileged as the pod uid, got %+v", sc)
	}
	mounted := false
	for _, vm := range ic.VolumeMounts {
		if vm.Name == dataVolumeName && vm.MountPath == dataMountPath {
			mounted = true
		}
	}
	if !mounted {
		t.Errorf("init must mount the world volume at %s, got %+v", dataMountPath, ic.VolumeMounts)
	}
	// The init container must get the forwarding secret, or init-forwarding silently does nothing and the server is ready but unjoinable.
	fwd := findEnv(ic.Env, envForwardingSecret)
	if fwd == nil {
		t.Fatalf("init must carry %s or it writes no forwarding config", envForwardingSecret)
	}
	if fwd.ValueFrom == nil || fwd.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("%s on init must be a secretKeyRef, got %+v", envForwardingSecret, fwd)
	}
	if ref := fwd.ValueFrom.SecretKeyRef; ref.Name != naming.ForwardingSecretName || ref.Key != naming.ForwardingSecretKey {
		t.Errorf("init %s secretKeyRef = %s/%s, want %s/%s", envForwardingSecret, ref.Name, ref.Key, naming.ForwardingSecretName, naming.ForwardingSecretKey)
	}

	// No felis image name → nothing to run.
	noImg, _ := buildStatefulSet(user, 1, "")
	if len(noImg.Spec.Template.Spec.InitContainers) != 0 {
		t.Error("no felis image must yield no initContainer")
	}

	// The lobby shares the forwarding merge, preserving its custom Paper globals.
	sys := &v1alpha1.MinecraftServer{}
	sys.Spec.Storage.Size = "1Gi"
	sys.Labels = map[string]string{v1alpha1.LabelSystemRole: "lobby"}
	sysSts, _ := buildStatefulSet(sys, 1, "felis:demo")
	if got := sysSts.Spec.Template.Spec.InitContainers; len(got) != 3 || got[0].Name != "prepare-data" || got[1].Name != "init-forwarding" || got[2].Name != "egress-gate" {
		t.Errorf("lobby must get [prepare-data init-forwarding egress-gate], got %+v", got)
	}

	managed := false
	for _, env := range sysSts.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "FELIS_MANAGED_FORWARDING" && env.Value == "true" {
			managed = true
		}
	}
	if !managed {
		t.Fatal("lobby entrypoint would overwrite the merged forwarding config")
	}
}

func TestBuildStatefulSetGatesEgress(t *testing.T) {
	for _, role := range []string{"", naming.SystemLoginServer, "lobby"} {
		server := &v1alpha1.MinecraftServer{}
		server.Spec.Storage.Size = "1Gi"
		if role != "" {
			server.Labels = map[string]string{v1alpha1.LabelSystemRole: role}
		}
		sts, err := buildStatefulSet(server, 1, "felis:demo")
		if err != nil {
			t.Fatalf("buildStatefulSet: %v", err)
		}
		inits := sts.Spec.Template.Spec.InitContainers
		gate := inits[len(inits)-1]
		if gate.Name != "egress-gate" || gate.Image != "felis:demo" {
			t.Fatalf("role %q: last init container = %s (%s), want egress-gate on the felis image", role, gate.Name, gate.Image)
		}
		want := []string{felisBinaryPath, "egress-gate", "--wait", "30s", "--positive-probe", "kube-dns.kube-system.svc:53"}
		if slices.Contains(gate.Command, "--fail-open") || !slices.Equal(gate.Command, want) || len(gate.Args) != 0 {
			t.Errorf("role %q: gate runs %v %v, want %v", role, gate.Command, gate.Args, want)
		}
		if sc := gate.SecurityContext; sc == nil || sc.RunAsUser != nil || !dropsAll(sc) || len(sc.Capabilities.Add) != 0 ||
			sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
			sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
			t.Errorf("role %q: the gate must run unprivileged as the pod uid, got %+v", role, sc)
		}
		if len(gate.VolumeMounts) != 0 || len(gate.Env) != 0 || len(gate.EnvFrom) != 0 {
			t.Errorf("role %q: the gate needs no volume and no secret, got mounts %+v env %+v %+v", role, gate.VolumeMounts, gate.Env, gate.EnvFrom)
		}
		if gate.Resources.Limits.Memory().IsZero() {
			t.Errorf("role %q: the gate must carry a memory limit", role)
		}
	}
}

func dropsAll(sc *corev1.SecurityContext) bool {
	return sc.Capabilities != nil && len(sc.Capabilities.Drop) == 1 && sc.Capabilities.Drop[0] == "ALL"
}

func TestBuildStatefulSetRunsGameAsNonRoot(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Spec.Storage.Size = "1Gi"
	sts, err := buildStatefulSet(s, 1, "felis:demo")
	if err != nil {
		t.Fatalf("buildStatefulSet: %v", err)
	}
	pod := sts.Spec.Template.Spec.SecurityContext
	if pod == nil || pod.RunAsNonRoot == nil || !*pod.RunAsNonRoot ||
		pod.RunAsUser == nil || *pod.RunAsUser != naming.GameUID ||
		pod.RunAsGroup == nil || *pod.RunAsGroup != naming.GameGID ||
		pod.FSGroup == nil || *pod.FSGroup != naming.GameGID ||
		pod.SeccompProfile == nil || pod.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("pod securityContext = %+v, want non-root %d:%d with fsGroup and RuntimeDefault seccomp",
			pod, naming.GameUID, naming.GameGID)
	}
	game := sts.Spec.Template.Spec.Containers[0].SecurityContext
	if game == nil || game.AllowPrivilegeEscalation == nil || *game.AllowPrivilegeEscalation ||
		!dropsAll(game) || len(game.Capabilities.Add) != 0 || game.RunAsUser != nil {
		t.Errorf("game container securityContext = %+v, want no escalation and drop ALL", game)
	}

	prep := sts.Spec.Template.Spec.InitContainers[0]
	sc := prep.SecurityContext
	if sc == nil || sc.RunAsUser == nil || *sc.RunAsUser != 0 || sc.RunAsNonRoot == nil || *sc.RunAsNonRoot {
		t.Fatalf("prepare-data must run as root, got %+v", sc)
	}
	if !dropsAll(sc) || len(sc.Capabilities.Add) != 2 ||
		sc.Capabilities.Add[0] != "CHOWN" || sc.Capabilities.Add[1] != "DAC_OVERRIDE" {
		t.Errorf("prepare-data capabilities = %+v, want drop ALL + CHOWN, DAC_OVERRIDE", sc.Capabilities)
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Error("prepare-data must forbid privilege escalation")
	}
	if len(prep.Command) < 2 || prep.Command[1] != "init-volume" {
		t.Errorf("prepare-data command = %v, want felis init-volume", prep.Command)
	}
	if prep.Resources.Limits.Memory().IsZero() {
		t.Error("prepare-data must carry a memory limit")
	}
}

// The system-role label must reach the pod: the login NetworkPolicy selects on it.
func TestBuildStatefulSetCopiesSystemRoleOntoPods(t *testing.T) {
	login := &v1alpha1.MinecraftServer{}
	login.Name = naming.SystemLoginServer
	login.Labels = map[string]string{v1alpha1.LabelSystemRole: naming.SystemLoginServer}
	sts, err := buildStatefulSet(login, 1, "felis:demo")
	if err != nil {
		t.Fatalf("buildStatefulSet: %v", err)
	}
	pod := sts.Spec.Template.Labels
	if pod[v1alpha1.LabelSystemRole] != naming.SystemLoginServer {
		t.Errorf("pod labels = %v, want %s=%s", pod, v1alpha1.LabelSystemRole, naming.SystemLoginServer)
	}
	for k, v := range sts.Spec.Selector.MatchLabels {
		if pod[k] != v {
			t.Errorf("selector %s=%s does not match the pod template", k, v)
		}
	}
	if _, ok := sts.Spec.Selector.MatchLabels[v1alpha1.LabelSystemRole]; ok {
		t.Error("the system role must stay out of the (immutable) selector")
	}

	user := &v1alpha1.MinecraftServer{}
	user.Name = "survival"
	userSts, _ := buildStatefulSet(user, 1, "felis:demo")
	if _, ok := userSts.Spec.Template.Labels[v1alpha1.LabelSystemRole]; ok {
		t.Errorf("a user server pod must carry no system role, got %v", userSts.Spec.Template.Labels)
	}
}

func TestBuildStatefulSetAddsHealthPort(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Spec.Storage.Size = "1Gi"
	s.Spec.Startup.HealthHTTPPort = 8080
	sts, err := buildStatefulSet(s, 1, "")
	if err != nil {
		t.Fatalf("buildStatefulSet: %v", err)
	}
	found := false
	for _, port := range sts.Spec.Template.Spec.Containers[0].Ports {
		if port.Name == "health" && port.ContainerPort == 8080 {
			found = true
		}
	}
	if !found {
		t.Error("health container port 8080 not exposed")
	}
}

func TestBuildEnvInjectsServiceTokenForLogin(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Name = naming.SystemLoginServer
	s.Labels = map[string]string{v1alpha1.LabelSystemRole: naming.SystemLoginServer}
	tok := findEnv(buildEnv(s), envServiceToken)
	if tok == nil {
		t.Fatalf("%s not injected for the login server", envServiceToken)
	}
	if tok.Value != "" {
		t.Errorf("%s carries a literal value %q — it must be a secretKeyRef", envServiceToken, tok.Value)
	}
	if tok.ValueFrom == nil || tok.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("%s must be sourced from a secretKeyRef", envServiceToken)
	}
	ref := tok.ValueFrom.SecretKeyRef
	if ref.Name != "felis-limbo-token" || ref.Key != "token" {
		t.Errorf("secretKeyRef = %s/%s, want felis-limbo-token/token", ref.Name, ref.Key)
	}
}

func TestBuildEnvWithholdsServiceTokenFromUserServers(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
	}{
		{name: "survival"},
		{name: "creative"},
		{name: naming.SystemLobbyServer, labels: map[string]string{v1alpha1.LabelSystemRole: naming.SystemLobbyServer}},
		{name: naming.SystemLoginServer},
		{name: naming.SystemLoginServer, labels: map[string]string{v1alpha1.LabelSystemRole: naming.SystemLobbyServer}},
	}
	for _, tt := range tests {
		s := &v1alpha1.MinecraftServer{}
		s.Name = tt.name
		s.Labels = tt.labels
		if tok := findEnv(buildEnv(s), envServiceToken); tok != nil {
			t.Errorf("%s labels=%v: service token leaked into a non-system login server", tt.name, tt.labels)
		}
	}
}

func TestBuildEnvInjectsForwardingSecretIntoEveryBackend(t *testing.T) {
	for _, name := range []string{naming.SystemLoginServer, naming.SystemLobbyServer, "survival"} {
		s := &v1alpha1.MinecraftServer{}
		s.Name = name
		fwd := findEnv(buildEnv(s), envForwardingSecret)
		if fwd == nil {
			t.Errorf("%s: %s not injected — the backend would reject every proxied login", name, envForwardingSecret)
			continue
		}
		if fwd.Value != "" {
			t.Errorf("%s: %s carries a literal value %q — it must be a secretKeyRef", name, envForwardingSecret, fwd.Value)
			continue
		}
		if fwd.ValueFrom == nil || fwd.ValueFrom.SecretKeyRef == nil {
			t.Errorf("%s: %s must be sourced from a secretKeyRef", name, envForwardingSecret)
			continue
		}
		ref := fwd.ValueFrom.SecretKeyRef
		if ref.Name != naming.ForwardingSecretName || ref.Key != naming.ForwardingSecretKey {
			t.Errorf("%s: secretKeyRef = %s/%s, want %s/%s", name, ref.Name, ref.Key, naming.ForwardingSecretName, naming.ForwardingSecretKey)
		}
		if ref.Optional == nil || !*ref.Optional {
			t.Errorf("%s: secretKeyRef must be optional, or a cluster without the Secret wedges every pod in CreateContainerConfigError", name)
		}
	}
}

func TestForwardingSecretOmittedForNonVelocityBackends(t *testing.T) {
	legacy := &v1alpha1.MinecraftServer{}
	legacy.Name = "legacy"
	legacy.Labels = map[string]string{v1alpha1.LabelForwarding: v1alpha1.ForwardingLegacy}

	vanilla := &v1alpha1.MinecraftServer{}
	vanilla.Name = "vanilla"
	vanilla.Spec.Software = &v1alpha1.SoftwareSpec{Type: "vanilla", MinecraftVersion: "1.21.4", Forwarding: software.ForwardingNone}

	for _, s := range []*v1alpha1.MinecraftServer{legacy, vanilla} {
		if tok := findEnv(buildEnv(s), envForwardingSecret); tok != nil {
			t.Errorf("%s: %s leaked into non-velocity backend env", s.Name, envForwardingSecret)
		}
		sts, err := buildStatefulSet(s, 1, "felis:demo")
		if err != nil {
			t.Fatalf("%s: buildStatefulSet: %v", s.Name, err)
		}
		init := containerNamed(sts.Spec.Template.Spec.InitContainers, "init-forwarding")
		if init != nil && findEnv(init.Env, envForwardingSecret) != nil {
			t.Errorf("%s: %s leaked into init-forwarding container", s.Name, envForwardingSecret)
		}
	}

	modern := &v1alpha1.MinecraftServer{}
	modern.Name = "paper"
	modern.Spec.Software = &v1alpha1.SoftwareSpec{Type: "paper", MinecraftVersion: "1.21.4", Forwarding: software.ForwardingVelocity}
	if tok := findEnv(buildEnv(modern), envForwardingSecret); tok == nil {
		t.Errorf("velocity software server missing %s", envForwardingSecret)
	}
	sts, err := buildStatefulSet(modern, 1, "felis:demo")
	if err != nil {
		t.Fatal(err)
	}
	init := containerNamed(sts.Spec.Template.Spec.InitContainers, "init-forwarding")
	if init == nil || findEnv(init.Env, envForwardingSecret) == nil {
		t.Errorf("velocity software init-forwarding missing %s", envForwardingSecret)
	}
}

func TestBuildStatefulSetRequiresApprovedExecutionNode(t *testing.T) {
	s := &v1alpha1.MinecraftServer{}
	s.Name = "survival"
	s.Spec.Storage.Size = "1Gi"
	sts, err := buildStatefulSet(s, 1, "felis:demo")
	if err != nil {
		t.Fatalf("buildStatefulSet: %v", err)
	}
	want := placement.ApprovedExecutionNodeAffinity()
	if !reflect.DeepEqual(sts.Spec.Template.Spec.Affinity, want) {
		t.Fatalf("pod Affinity = %+v, want %+v", sts.Spec.Template.Spec.Affinity, want)
	}
}
