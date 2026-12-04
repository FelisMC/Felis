package platform

import (
	"slices"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/placement"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestCloudflaredObjects_SecurityBoundaries(t *testing.T) {
	p := Params{VelocityCIDRs: []string{"10.0.0.5/32"}}.withDefaults()
	objs := CloudflaredObjects(p)
	if len(objs) != 3 {
		t.Fatalf("CloudflaredObjects len = %d, want 3", len(objs))
	}
	dep, ok := objs[0].(*appsv1.Deployment)
	if !ok {
		t.Fatalf("obj[0] = %T, want *appsv1.Deployment", objs[0])
	}
	np, ok := objs[1].(*networkingv1.NetworkPolicy)
	if !ok {
		t.Fatalf("obj[1] = %T, want *networkingv1.NetworkPolicy", objs[1])
	}
	apiNP, ok := objs[2].(*networkingv1.NetworkPolicy)
	if !ok {
		t.Fatalf("obj[2] = %T, want *networkingv1.NetworkPolicy", objs[2])
	}

	pod := dep.Spec.Template.Spec
	if pod.Affinity == nil || pod.Affinity.NodeAffinity == nil ||
		pod.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil ||
		len(pod.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms) != 2 {
		t.Fatalf("cloudflared must require control-plane node affinity when unpinned, got %+v", pod.Affinity)
	}
	terms := pod.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if terms[0].MatchExpressions[0].Key != placement.LabelK8sControlPlane ||
		terms[0].MatchExpressions[0].Operator != corev1.NodeSelectorOpExists {
		t.Fatalf("unexpected cloudflared control-plane affinity term: %+v", terms)
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatal("cloudflared must disable service account token automount")
	}
	if pod.EnableServiceLinks == nil || *pod.EnableServiceLinks {
		t.Fatal("cloudflared must disable service links")
	}
	if pod.SecurityContext == nil || !*pod.SecurityContext.RunAsNonRoot || *pod.SecurityContext.RunAsUser != cloudflaredUID {
		t.Fatalf("unexpected pod SecurityContext: %+v", pod.SecurityContext)
	}
	for _, v := range pod.Volumes {
		if v.HostPath != nil {
			t.Fatalf("cloudflared must not mount any hostPath volume: %+v", v)
		}
	}
	c := pod.Containers[0]
	if c.Image != DefaultCloudflaredImage {
		t.Fatalf("image = %q, want %q", c.Image, DefaultCloudflaredImage)
	}
	if slices.Contains(c.Args, "--token") {
		t.Fatal("cloudflared must pass TUNNEL_TOKEN via SecretKeyRef env, never --token argv")
	}
	if c.Env[0].Name != "TUNNEL_TOKEN" || c.Env[0].ValueFrom == nil ||
		c.Env[0].ValueFrom.SecretKeyRef == nil ||
		c.Env[0].ValueFrom.SecretKeyRef.Name != CloudflaredSecretName ||
		c.Env[0].ValueFrom.SecretKeyRef.Key != CloudflaredTokenKey {
		t.Fatalf("unexpected TUNNEL_TOKEN env: %+v", c.Env)
	}
	if c.SecurityContext == nil || !*c.SecurityContext.ReadOnlyRootFilesystem || *c.SecurityContext.AllowPrivilegeEscalation {
		t.Fatalf("unexpected container SecurityContext: %+v", c.SecurityContext)
	}

	// Verify cloudflared labels are excluded from Postgres, Registry, RCON, and Minecraft game ingress.
	cfLabels := cloudflaredLabels()
	if admits(t, PostgresIngressPolicy(p), DefaultControlNamespace, cfLabels, PostgresPort) {
		t.Fatal("cloudflared must NOT be admitted to Postgres")
	}
	if admits(t, RegistryIngressPolicy(p), DefaultControlNamespace, cfLabels, 5000) {
		t.Fatal("cloudflared must NOT be admitted to Registry")
	}
	if admits(t, allowRConFromControlPlane(p), DefaultControlNamespace, cfLabels, rconPort) {
		t.Fatal("cloudflared must NOT be admitted to game server RCON")
	}
	if admits(t, allowGameFromVelocity(p), DefaultControlNamespace, cfLabels, gamePort) {
		t.Fatal("cloudflared must NOT be admitted to game servers")
	}
	if len(np.Spec.Ingress) != 0 {
		t.Fatalf("cloudflared NetworkPolicy must deny all ingress, got %+v", np.Spec.Ingress)
	}
	if len(np.Spec.Egress) != 3 {
		t.Fatalf("cloudflared NetworkPolicy egress rules = %d, want 3 (DNS, felis-api:8443, public edge)", len(np.Spec.Egress))
	}
	if len(np.Spec.Egress[1].Ports) != 1 || np.Spec.Egress[1].Ports[0].Port.IntVal != apiHTTPSPort {
		t.Fatalf("cloudflared API egress must be restricted to HTTPS port %d, got %+v", apiHTTPSPort, np.Spec.Egress[1].Ports)
	}

	// Verify API ingress policy isolates HTTPS (8443) to cloudflared and internal (8081) to service callers.
	if !admits(t, apiNP, DefaultControlNamespace, cfLabels, apiHTTPSPort) {
		t.Fatal("API policy must admit cloudflared on 8443")
	}
	if admits(t, apiNP, DefaultControlNamespace, cfLabels, apiInternalPort) || admits(t, apiNP, DefaultControlNamespace, cfLabels, 8080) {
		t.Fatal("cloudflared must NOT reach internal port 8081 or external HTTP 8080")
	}
	tenantLabels := map[string]string{v1alpha1.LabelManagedBy: "felis-operator", v1alpha1.LabelComponent: "server"}
	for _, port := range []int32{apiHTTPSPort, apiInternalPort, 8080} {
		if admits(t, apiNP, DefaultMinecraftNamespace, tenantLabels, port) {
			t.Fatalf("tenant game server must NOT reach felis-api port %d", port)
		}
	}
	velLabels := map[string]string{LabelName: appName, LabelComponent: ComponentVelocity}
	if !admits(t, apiNP, DefaultControlNamespace, velLabels, apiInternalPort) {
		t.Fatal("velocity must reach internal port 8081")
	}
	if !admits(t, apiNP, DefaultControlNamespace, controlPlanePodLabels(ComponentOperator), apiInternalPort) {
		t.Fatal("control plane operator must reach internal port 8081")
	}
	if !admits(t, apiNP, DefaultBuildNamespace, map[string]string{"job-name": "kaniko-1"}, apiInternalPort) {
		t.Fatal("build pods must reach internal port 8081")
	}
	loginLabels := map[string]string{v1alpha1.LabelServer: "login", v1alpha1.LabelSystemRole: "login"}
	if !admits(t, apiNP, DefaultMinecraftNamespace, loginLabels, apiInternalPort) {
		t.Fatal("login system server must reach internal port 8081")
	}
	maintLabels := map[string]string{v1alpha1.LabelManagedBy: "felis-files"}
	if !admits(t, apiNP, DefaultMinecraftNamespace, maintLabels, apiInternalPort) {
		t.Fatal("maintenance job must reach internal port 8081")
	}
}

func TestAPIInternalIngressPolicy(t *testing.T) {
	p := Params{FelisImage: "ghcr.io/felismc/felis:test"}
	np := APIInternalIngressPolicy(p)

	tenantLabels := map[string]string{v1alpha1.LabelManagedBy: "felis-operator", v1alpha1.LabelComponent: "server"}
	for _, port := range []int32{apiHTTPSPort, apiHTTPPort} {
		if !admits(t, np, DefaultMinecraftNamespace, tenantLabels, port) {
			t.Fatalf("APIInternalIngressPolicy must allow external port %d when cloudflared is disabled", port)
		}
	}
	if admits(t, np, DefaultMinecraftNamespace, tenantLabels, apiInternalPort) {
		t.Fatal("tenant game server must NOT reach internal port 8081")
	}
	if admits(t, np, DefaultControlNamespace, cloudflaredLabels(), apiInternalPort) {
		t.Fatal("cloudflared must NOT reach internal port 8081")
	}
	internalCallers := []struct {
		name   string
		ns     string
		labels map[string]string
	}{
		{"velocity", DefaultControlNamespace, map[string]string{LabelName: appName, LabelComponent: ComponentVelocity}},
		{"operator", DefaultControlNamespace, controlPlanePodLabels(ComponentOperator)},
		{"build", DefaultBuildNamespace, map[string]string{"job-name": "kaniko-1"}},
		{"login", DefaultMinecraftNamespace, map[string]string{v1alpha1.LabelServer: "login", v1alpha1.LabelSystemRole: "login"}},
		{"maintenance", DefaultMinecraftNamespace, map[string]string{v1alpha1.LabelManagedBy: "felis-files"}},
	}
	for _, caller := range internalCallers {
		if !admits(t, np, caller.ns, caller.labels, apiInternalPort) {
			t.Fatalf("%s caller must reach internal port 8081", caller.name)
		}
	}
}
