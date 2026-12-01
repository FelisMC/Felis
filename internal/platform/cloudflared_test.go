package platform

import (
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestCloudflaredObjects_SecurityBoundaries(t *testing.T) {
	p := Params{VelocityCIDRs: []string{"10.0.0.5/32"}}.withDefaults()
	objs := CloudflaredObjects(p)
	if len(objs) != 2 {
		t.Fatalf("CloudflaredObjects len = %d, want 2", len(objs))
	}
	dep, ok := objs[0].(*appsv1.Deployment)
	if !ok {
		t.Fatalf("obj[0] = %T, want *appsv1.Deployment", objs[0])
	}
	np, ok := objs[1].(*networkingv1.NetworkPolicy)
	if !ok {
		t.Fatalf("obj[1] = %T, want *networkingv1.NetworkPolicy", objs[1])
	}

	pod := dep.Spec.Template.Spec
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
}
