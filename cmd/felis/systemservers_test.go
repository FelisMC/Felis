package main

import (
	"context"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBuildSystemServerShape(t *testing.T) {
	ms, err := buildSystemServer(systemServerSpec{
		name:      "login",
		subdomain: "login",
		image:     "reg/limbo:1",
		memory:    "512Mi",
		storage:   "1Gi",
	}, "minecraft")
	if err != nil {
		t.Fatalf("buildSystemServer: %v", err)
	}
	if ms.Spec.DesiredState != v1alpha1.DesiredRunning {
		t.Errorf("DesiredState = %q, want Running", ms.Spec.DesiredState)
	}
	if !ms.Spec.ReaperExempt {
		t.Error("ReaperExempt = false, want true")
	}
	if ms.Spec.AutostartPolicy != v1alpha1.AutostartPublic {
		t.Errorf("AutostartPolicy = %q, want public", ms.Spec.AutostartPolicy)
	}
	if ms.Spec.Rcon.Enabled {
		t.Error("Rcon.Enabled = true, want false (LOOHP/Limbo has no RCON)")
	}
	if ms.Spec.OnlineMode {
		t.Error("OnlineMode = true, want false (backend behind the proxy)")
	}
	if _, ok := ms.Spec.Resources.Limits[corev1.ResourceMemory]; !ok {
		t.Error("missing memory limit (§22 ceiling)")
	}
	if ms.Namespace != "minecraft" {
		t.Errorf("namespace = %q, want minecraft", ms.Namespace)
	}
}

func TestSystemServerFallbackPolicy(t *testing.T) {
	login, err := loginSystemServer("reg/limbo:1", "minecraft", "http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	if err != nil {
		t.Fatalf("loginSystemServer: %v", err)
	}
	if login.Spec.FallbackServer != "" {
		t.Errorf("login FallbackServer = %q, want empty (refuse when down)", login.Spec.FallbackServer)
	}

	lobby, err := lobbySystemServer("reg/lobby:1", "minecraft")
	if err != nil {
		t.Fatalf("lobbySystemServer: %v", err)
	}
	if lobby.Spec.FallbackServer != naming.SystemLoginServer {
		t.Errorf("lobby FallbackServer = %q, want %q", lobby.Spec.FallbackServer, naming.SystemLoginServer)
	}
	if len(lobby.Spec.Env) != 1 || lobby.Spec.Env[0].Name != "EULA" || lobby.Spec.Env[0].Value != "TRUE" {
		t.Errorf("lobby Env = %+v, want [EULA=TRUE] when DesiredRunning", lobby.Spec.Env)
	}
}

func TestBuildSystemServerRejectsLobbyFallback(t *testing.T) {
	_, err := buildSystemServer(systemServerSpec{
		name:           "survival",
		subdomain:      "survival",
		image:          "reg/paper:1",
		memory:         "1Gi",
		storage:        "1Gi",
		fallbackServer: naming.SystemLobbyServer,
	}, "minecraft")
	if err == nil {
		t.Fatal("expected error for fallback=lobby, got nil")
	}
}

func TestBuildSystemServerRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		in   systemServerSpec
	}{
		{"empty image", systemServerSpec{name: "login", subdomain: "login", memory: "512Mi", storage: "1Gi"}},
		{"bad name", systemServerSpec{name: "ab", subdomain: "login", image: "x", memory: "512Mi", storage: "1Gi"}},
		{"zero memory", systemServerSpec{name: "login", subdomain: "login", image: "x", memory: "0", storage: "1Gi"}},
		{"bad storage", systemServerSpec{name: "login", subdomain: "login", image: "x", memory: "512Mi", storage: "nonsense"}},
	}
	for _, tc := range cases {
		if _, err := buildSystemServer(tc.in, "minecraft"); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestLoginSystemServerEnv(t *testing.T) {
	login, err := loginSystemServer("reg/limbo:1", "minecraft",
		"http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	if err != nil {
		t.Fatalf("loginSystemServer: %v", err)
	}
	got := map[string]string{}
	for _, e := range login.Spec.Env {
		got[e.Name] = e.Value
	}
	want := map[string]string{
		"FELIS_API_BASE_URL":   "http://felis-api.felis.svc.cluster.local:8081",
		"FELIS_ROOT_DOMAIN":    "mc.example.net",
		"FELIS_PANEL_HOSTNAME": "console.mc.example.net",
		"FELIS_LOBBY_SERVER":   naming.SystemLobbyServer,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("env %s = %q, want %q", k, got[k], v)
		}
	}
	// The CRD's EnvVar has no valueFrom, so the token must never appear here as a plaintext value.
	if _, leaked := got["FELIS_SERVICE_TOKEN"]; leaked {
		t.Error("FELIS_SERVICE_TOKEN must not be baked into the CRD (operator injects it via secretKeyRef)")
	}
}

func TestEnsureSecretReplica(t *testing.T) {
	scheme := newSystemServerScheme(t)
	ctx := context.Background()

	srcSecret := func() *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: naming.ForwardingSecretName, Namespace: "felis"},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{naming.ForwardingSecretKey: []byte("s3cr3t")},
		}
	}
	replicate := func(cl client.Client, controlNS, mcNS string) systemServerOutcome {
		return ensureSecretReplica(ctx, cl, controlNS, mcNS,
			naming.ForwardingSecretName, naming.ForwardingSecretKey, "forwarding-secret", "minecraft ns", false)
	}

	t.Run("replicates when absent", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(srcSecret()).Build()
		out := replicate(cl, "felis", "minecraft")
		if out.err != nil || !out.created || !out.available {
			t.Fatalf("outcome = %+v, want created", out)
		}
		var replica corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.ForwardingSecretName}, &replica); err != nil {
			t.Fatalf("get replica: %v", err)
		}
		if string(replica.Data[naming.ForwardingSecretKey]) != "s3cr3t" {
			t.Errorf("replica token = %q, want s3cr3t", replica.Data[naming.ForwardingSecretKey])
		}
	})

	t.Run("does not overwrite existing replica", func(t *testing.T) {
		existing := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: naming.ForwardingSecretName, Namespace: "minecraft"},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{naming.ForwardingSecretKey: []byte("rotated")},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(srcSecret(), existing).Build()
		out := replicate(cl, "felis", "minecraft")
		if out.created || !out.available || out.skipped == "" {
			t.Fatalf("outcome = %+v, want skipped (not clobbered)", out)
		}
		var replica corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.ForwardingSecretName}, &replica); err != nil {
			t.Fatalf("get replica: %v", err)
		}
		if string(replica.Data[naming.ForwardingSecretKey]) != "rotated" {
			t.Error("existing replica was overwritten — a hand-set value must survive")
		}
	})

	t.Run("skips when source missing", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		out := replicate(cl, "felis", "minecraft")
		if out.err != nil || out.created || out.available || out.skipped == "" {
			t.Fatalf("outcome = %+v, want skipped (source absent)", out)
		}
	})

	t.Run("rejects a source with an empty required key", func(t *testing.T) {
		bad := srcSecret()
		bad.Data[naming.ForwardingSecretKey] = nil
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(bad).Build()
		out := replicate(cl, "felis", "minecraft")
		if out.err != nil || out.created || out.available || !strings.Contains(out.skipped, naming.ForwardingSecretKey) {
			t.Fatalf("outcome = %+v, want unavailable required key", out)
		}
	})

	t.Run("rejects an existing replica with an empty required key", func(t *testing.T) {
		bad := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: naming.ForwardingSecretName, Namespace: "minecraft"},
			Data:       map[string][]byte{},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(srcSecret(), bad).Build()
		out := replicate(cl, "felis", "minecraft")
		if out.err != nil || out.created || out.available || !strings.Contains(out.skipped, naming.ForwardingSecretKey) {
			t.Fatalf("outcome = %+v, want unavailable existing replica", out)
		}
	})

	t.Run("no-op when namespaces coincide", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(srcSecret()).Build()
		out := replicate(cl, "felis", "felis")
		if out.err != nil || out.created || !out.available {
			t.Fatalf("outcome = %+v, want skipped no-op", out)
		}
	})

	t.Run("same namespace still requires source", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		out := replicate(cl, "felis", "felis")
		if out.err != nil || out.available || out.skipped == "" {
			t.Fatalf("outcome = %+v, want unavailable source", out)
		}
	})

	t.Run("same namespace still requires the key", func(t *testing.T) {
		bad := srcSecret()
		bad.Data = nil
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(bad).Build()
		out := replicate(cl, "felis", "felis")
		if out.err != nil || out.available || !strings.Contains(out.skipped, naming.ForwardingSecretKey) {
			t.Fatalf("outcome = %+v, want unavailable required key", out)
		}
	})
}

func TestEnsureSecretReplicaRefresh(t *testing.T) {
	scheme := newSystemServerScheme(t)
	ctx := context.Background()
	configSecret := func(ns, body string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "felis-config", Namespace: ns},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{"felis.toml": []byte(body)},
		}
	}
	refresh := func(cl client.Client) systemServerOutcome {
		return ensureSecretReplica(ctx, cl, "felis", "minecraft",
			"felis-config", "felis.toml", "config", "minecraft ns", true)
	}
	replicaBody := func(t *testing.T, cl client.Client) string {
		t.Helper()
		var got corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: "felis-config"}, &got); err != nil {
			t.Fatalf("get replica: %v", err)
		}
		return string(got.Data["felis.toml"])
	}

	t.Run("refreshes a stale config replica", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			configSecret("felis", "current"),
			configSecret("minecraft", "stale"),
		).Build()
		out := refresh(cl)
		if out.err != nil || !out.updated || !out.available {
			t.Fatalf("outcome = %+v, want refreshed", out)
		}
		if got := replicaBody(t, cl); got != "current" {
			t.Errorf("replica = %q, want current", got)
		}
	})

	t.Run("leaves a current config replica alone", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			configSecret("felis", "same"),
			configSecret("minecraft", "same"),
		).Build()
		out := refresh(cl)
		if out.err != nil || out.updated || !out.available || out.skipped != "already current" {
			t.Fatalf("outcome = %+v, want already current", out)
		}
	})

	t.Run("fills an empty-key replica", func(t *testing.T) {
		empty := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "felis-config", Namespace: "minecraft"},
			Data:       map[string][]byte{},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			configSecret("felis", "current"), empty).Build()
		out := refresh(cl)
		if out.err != nil || !out.updated {
			t.Fatalf("outcome = %+v, want refreshed", out)
		}
		if got := replicaBody(t, cl); got != "current" {
			t.Errorf("replica = %q, want current", got)
		}
	})

	t.Run("missing source degrades to a skip", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			configSecret("minecraft", "stale")).Build()
		out := refresh(cl)
		if out.err != nil || out.updated || out.available || out.skipped == "" {
			t.Fatalf("outcome = %+v, want skipped (source missing)", out)
		}
		if got := replicaBody(t, cl); got != "stale" {
			t.Errorf("replica = %q, want untouched stale", got)
		}
	})
}

func newSystemServerScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("clientgo scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("v1alpha1 scheme: %v", err)
	}
	return scheme
}

func TestEnsureSystemServersIdempotent(t *testing.T) {
	scheme := newSystemServerScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	ctx := context.Background()

	first := ensureSystemServers(ctx, cl, "minecraft", systemImages{login: "reg/limbo:1", lobby: "reg/lobby:1"}, "http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	if len(first) != 2 {
		t.Fatalf("first run outcomes = %d, want 2", len(first))
	}
	for _, o := range first {
		if o.err != nil {
			t.Fatalf("%s: unexpected error: %v", o.name, o.err)
		}
		if !o.created || !o.available {
			t.Errorf("%s: created = false on fresh cluster (skipped=%q)", o.name, o.skipped)
		}
	}

	// The created login CRD must carry the always-on system-service shape.
	var login v1alpha1.MinecraftServer
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: "login"}, &login); err != nil {
		t.Fatalf("get login after create: %v", err)
	}
	if login.Spec.DesiredState != v1alpha1.DesiredRunning || !login.Spec.ReaperExempt {
		t.Errorf("login spec = {desired=%q exempt=%v}, want {Running true}", login.Spec.DesiredState, login.Spec.ReaperExempt)
	}
	if got := login.Labels[v1alpha1.LabelSystemRole]; got != naming.SystemLoginServer {
		t.Errorf("login system-role label = %q, want %q", got, naming.SystemLoginServer)
	}

	// Re-run: both already exist → skipped, nothing created, no error.
	second := ensureSystemServers(ctx, cl, "minecraft", systemImages{login: "reg/limbo:1", lobby: "reg/lobby:1"}, "http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	for _, o := range second {
		if o.err != nil {
			t.Fatalf("%s: unexpected error on re-run: %v", o.name, o.err)
		}
		if o.created {
			t.Errorf("%s: created = true on re-run, want skipped", o.name)
		}
		if !o.available {
			t.Errorf("%s: available = false on re-run", o.name)
		}
		if o.skipped == "" {
			t.Errorf("%s: skipped reason empty on re-run", o.name)
		}
	}
}

func TestEnsureSystemServersRejectsLegacyLoginNameCollision(t *testing.T) {
	scheme := newSystemServerScheme(t)
	legacy := &v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{
		Name:      naming.SystemLoginServer,
		Namespace: "minecraft",
	}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(legacy).Build()

	out := ensureSystemServers(
		context.Background(), cl, "minecraft", systemImages{login: "reg/limbo:1"},
		"http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net",
	)
	if len(out) != 2 {
		t.Fatalf("outcomes = %d, want 2", len(out))
	}
	login := out[0]
	if login.err == nil || !strings.Contains(login.err.Error(), "not marked") {
		t.Fatalf("login error = %v, want an unmarked-name collision error", login.err)
	}
	if login.available || login.created {
		t.Fatalf("login outcome = %+v, want unavailable and not created", login)
	}
}

func TestEnsureSystemServersSkipsUnsetImage(t *testing.T) {
	scheme := newSystemServerScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	ctx := context.Background()

	// login image set, lobby image empty → login created, lobby skipped.
	out := ensureSystemServers(ctx, cl, "minecraft", systemImages{login: "reg/limbo:1", loginMemory: "320Mi"}, "http://felis-api.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	byName := map[string]systemServerOutcome{}
	for _, o := range out {
		byName[o.name] = o
	}
	if !byName[naming.SystemLoginServer].created {
		t.Errorf("login: created = false, want true")
	}
	if byName[naming.SystemLobbyServer].skipped != "image not configured" {
		t.Errorf("lobby: skipped = %q, want %q", byName[naming.SystemLobbyServer].skipped, "image not configured")
	}
	var login v1alpha1.MinecraftServer
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLoginServer}, &login); err != nil {
		t.Fatal(err)
	}
	for _, e := range login.Spec.Env {
		if e.Name == envLobbyServer && e.Value != "" {
			t.Errorf("login space told of lobby %q on an install without one", e.Value)
		}
	}
	if got := login.Spec.Resources.Limits.Memory().String(); got != "320Mi" || login.Spec.JavaMemory != "160M" {
		t.Errorf("login memory %s heap %s, want the configured 320Mi with a 160M heap", got, login.Spec.JavaMemory)
	}
}

func TestSystemServerRconPolicy(t *testing.T) {
	login, err := loginSystemServer("reg/limbo:1", "minecraft", "http://api:8081", "mc.example.net", "console.mc.example.net")
	if err != nil {
		t.Fatalf("loginSystemServer: %v", err)
	}
	if login.Spec.Rcon.Enabled {
		t.Fatal("the login limbo must not enable RCON: it serves no RCON listener, so the " +
			"operator's readiness probe would never succeed and the login gate would be marked Failed")
	}

	lobby, err := lobbySystemServer("reg/lobby:1", "minecraft")
	if err != nil {
		t.Fatalf("lobbySystemServer: %v", err)
	}
	if !lobby.Spec.Rcon.Enabled {
		t.Fatal("the lobby runs Paper and is administered through the panel; without RCON its " +
			"console, online-player list and permission changes are all unavailable")
	}
	if got, want := lobby.Spec.Rcon.SecretRef.Name, naming.RconSecretName("lobby"); got != want {
		t.Fatalf("lobby rcon secret = %q, want %q — the operator provisions against this name", got, want)
	}
	if got, want := lobby.Spec.Rcon.SecretRef.Key, naming.RconSecretKey; got != want {
		t.Fatalf("lobby rcon secret key = %q, want %q", got, want)
	}
	// Port stays unset so the operator's DefaultRconPort is the only place the
	// number is written down.
	if lobby.Spec.Rcon.Port != 0 {
		t.Fatalf("lobby rcon port = %d, want 0 (operator default)", lobby.Spec.Rcon.Port)
	}
}

func TestEnsureSystemServersRefreshesDerivedEnv(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}

	// The login gate as a pre-re-domain install left it, plus one env nobody but a
	// human would have added and a memory bump off the built-in default.
	stale := func() *v1alpha1.MinecraftServer {
		ms, err := loginSystemServer("felis-limbo:demo", "minecraft",
			"http://old.internal:8081", "203.0.113.10.nip.io", "console.203.0.113.10.nip.io")
		if err != nil {
			t.Fatalf("build stale login server: %v", err)
		}
		ms.Spec.Env = append(ms.Spec.Env, v1alpha1.EnvVar{Name: "OPERATOR_TUNING", Value: "keep-me"})
		ms.Spec.JavaMemory = "768Mi"
		return ms
	}

	run := func(cl client.Client) []systemServerOutcome {
		return ensureSystemServers(ctx, cl, "minecraft", systemImages{login: "felis-limbo:demo", lobby: "felis-lobby:demo"},
			"http://felis-api-internal.felis.svc.cluster.local:8081",
			"mc.example.net", "console.mc.example.net")
	}

	envOf := func(t *testing.T, cl client.Client) map[string]string {
		t.Helper()
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLoginServer}, &ms); err != nil {
			t.Fatalf("get login server: %v", err)
		}
		got := make(map[string]string, len(ms.Spec.Env))
		for _, e := range ms.Spec.Env {
			got[e.Name] = e.Value
		}
		return got
	}

	t.Run("converges the console hostnames after a re-domain", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(stale()).Build()
		for _, out := range run(cl) {
			if out.err != nil {
				t.Fatalf("%s: %v", out.name, out.err)
			}
			if out.name == naming.SystemLoginServer && !strings.Contains(out.skipped, "refreshed") {
				t.Errorf("login outcome = %+v, want the refresh reported so setup's output "+
					"does not read as if nothing happened", out)
			}
		}
		env := envOf(t, cl)
		if env[envPanelHostname] != "console.mc.example.net" {
			t.Errorf("%s = %q — players are still being sent to the old console",
				envPanelHostname, env[envPanelHostname])
		}
		if env[envRootDomain] != "mc.example.net" {
			t.Errorf("%s = %q, want the new root domain", envRootDomain, env[envRootDomain])
		}
	})

	t.Run("leaves operator edits alone", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(stale()).Build()
		run(cl)

		env := envOf(t, cl)
		if env["OPERATOR_TUNING"] != "keep-me" {
			t.Error("an env var the operator added by hand was dropped; create-if-absent " +
				"exists so hand edits survive a re-run, and only config-derived names are ours")
		}
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLoginServer}, &ms); err != nil {
			t.Fatalf("get login server: %v", err)
		}
		if ms.Spec.JavaMemory != "768Mi" {
			t.Errorf("javaMemory = %q, want 768Mi — only env is converged, never the "+
				"rest of the spec", ms.Spec.JavaMemory)
		}
	})

	t.Run("reports no refresh when config already matches", func(t *testing.T) {
		fresh, err := loginSystemServer("felis-limbo:demo", "minecraft",
			"http://felis-api-internal.felis.svc.cluster.local:8081",
			"mc.example.net", "console.mc.example.net")
		if err != nil {
			t.Fatalf("build fresh login server: %v", err)
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(fresh).Build()
		for _, out := range run(cl) {
			if out.name == naming.SystemLoginServer && strings.Contains(out.skipped, "refreshed") {
				t.Errorf("outcome = %+v — an unchanged install must not claim it rewrote "+
					"anything, or every setup run looks like a re-domain", out)
			}
		}
	})
}

func TestProvisionSecretReplicasCarryCallerTokens(t *testing.T) {
	scheme := newSystemServerScheme(t)
	ctx := context.Background()
	secret := func(ns, name, key, val string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{key: []byte(val)},
		}
	}
	const controlToml = "[database]\nurl = \"postgres://felis:control-pass@felis-postgres.felis.svc.cluster.local:5432/felis?sslmode=disable\"\n"
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		secret("felis", "felis-service-token", "token", "proxy-tok"),
		secret("felis", "felis-limbo-token", "token", "limbo-new"),
		secret("felis", "felis-build-token", "token", "build-tok"),
		secret("felis", "felis-ops-token", "token", "ops-tok"),
		secret("felis", naming.ForwardingSecretName, naming.ForwardingSecretKey, "fwd"),
		secret("felis", platform.ConfigSecretName, platform.ConfigSecretKey, controlToml),
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: jobsDBSecret, Namespace: "felis"},
			Data:       map[string][]byte{"username": []byte("felis_jobs"), "password": []byte("jobs-pass")},
		},
		// What a rotation leaves behind before setup runs again.
		secret("minecraft", "felis-limbo-token", "token", "limbo-old"),
		secret("minecraft", platform.ConfigSecretName, platform.ConfigSecretKey, controlToml),
	).Build()

	outcomes := provisionSecretReplicas(ctx, cl, "felis", "minecraft", "felis-build")
	for _, o := range outcomes {
		if o.err != nil {
			t.Fatalf("%s: %v", o.name, o.err)
		}
	}

	read := func(ns, name string) (string, bool) {
		var s corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			return "", false
		}
		return string(s.Data["token"]), true
	}
	if got, _ := read("minecraft", "felis-limbo-token"); got != "limbo-new" {
		t.Errorf("minecraft/felis-limbo-token = %q, want the rotated limbo-new", got)
	}
	if got, _ := read("felis-build", "felis-build-token"); got != "build-tok" {
		t.Errorf("felis-build/felis-build-token = %q, want build-tok", got)
	}
	for _, ns := range []string{"minecraft", "felis-build"} {
		for _, name := range []string{"felis-service-token", "felis-ops-token"} {
			if _, ok := read(ns, name); ok {
				t.Errorf("%s/%s was replicated; only the control namespace holds it", ns, name)
			}
		}
	}
	if _, ok := read("minecraft", "felis-build-token"); ok {
		t.Error("the build token was copied into the minecraft namespace")
	}
	if _, ok := read("felis-build", "felis-limbo-token"); ok {
		t.Error("the limbo token was copied into the build namespace")
	}
	var mcConfig corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: platform.ConfigSecretName}, &mcConfig); err != nil {
		t.Fatal(err)
	}
	if got := string(mcConfig.Data[platform.ConfigSecretKey]); !strings.Contains(got, "postgres://felis_jobs:jobs-pass@felis-postgres") || strings.Contains(got, "control-pass") {
		t.Errorf("minecraft/felis-config = %q; want the database login of felis_jobs and no trace of the control password", got)
	}
}

func TestEnsureSystemServersCreatesLobbyStoppedWhenDisabled(t *testing.T) {
	scheme := newSystemServerScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	ctx := context.Background()
	imgs := systemImages{login: "reg/limbo:1", lobby: "reg/lobby:1", lobbyDisabled: true}

	out := ensureSystemServers(ctx, cl, "minecraft", imgs,
		"http://felis-api-internal.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	for _, o := range out {
		if o.err != nil {
			t.Fatalf("%s: %v", o.name, o.err)
		}
	}

	var lobby, login v1alpha1.MinecraftServer
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLobbyServer}, &lobby); err != nil {
		t.Fatalf("get lobby: %v", err)
	}
	if lobby.Spec.DesiredState != v1alpha1.DesiredStopped {
		t.Fatalf("lobby DesiredState = %q, want Stopped", lobby.Spec.DesiredState)
	}
	if len(lobby.Spec.Env) != 0 {
		t.Fatalf("disabled lobby Env = %+v, want empty until EULA is accepted", lobby.Spec.Env)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLoginServer}, &login); err != nil {
		t.Fatalf("get login: %v", err)
	}
	foundLobbyEnv := false
	for _, e := range login.Spec.Env {
		if e.Name == envLobbyServer && e.Value == naming.SystemLobbyServer {
			foundLobbyEnv = true
		}
	}
	if !foundLobbyEnv {
		t.Fatalf("login env = %+v, want FELIS_LOBBY_SERVER=lobby preserved for later panel enablement", login.Spec.Env)
	}

	lobby.Spec.DesiredState = v1alpha1.DesiredRunning
	if err := cl.Update(ctx, &lobby); err != nil {
		t.Fatalf("start lobby: %v", err)
	}
	ensureSystemServers(ctx, cl, "minecraft", imgs,
		"http://felis-api-internal.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	convergeSystemServers(ctx, cl, "minecraft", imgs,
		"http://felis-api-internal.felis.svc.cluster.local:8081", "mc.example.net", "console.mc.example.net")
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: naming.SystemLobbyServer}, &lobby); err != nil {
		t.Fatalf("get lobby after rerun: %v", err)
	}
	if lobby.Spec.DesiredState != v1alpha1.DesiredRunning {
		t.Fatalf("lobby DesiredState = %q after rerun, want Running preserved", lobby.Spec.DesiredState)
	}
}
