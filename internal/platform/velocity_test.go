package platform

import (
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
)

func TestVelocityObjects_SingleAndHA(t *testing.T) {
	objs := VelocityObjects(Params{
		VelocityGamePort:      25577,
		VelocityXmx:           "768M",
		VelocityLegacyServers: "classic",
		VelocityUID:           991,
		VelocityGID:           991,
	})
	if len(objs) != 1 {
		t.Fatalf("VelocityObjects len = %d, want 1", len(objs))
	}
	dep, ok := objs[0].(*appsv1.Deployment)
	if !ok {
		t.Fatalf("single-controller Velocity object = %T, want *appsv1.Deployment", objs[0])
	}
	if dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("Deployment strategy = %q, want Recreate", dep.Spec.Strategy.Type)
	}
	pod := dep.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatal("Velocity must disable service account token automount")
	}
	if pod.SecurityContext == nil || *pod.SecurityContext.RunAsUser != 991 || !*pod.SecurityContext.RunAsNonRoot {
		t.Fatalf("unexpected pod SecurityContext: %+v", pod.SecurityContext)
	}
	c := pod.Containers[0]
	if c.Image != DefaultVelocityImage {
		t.Fatalf("Velocity image = %q, want %q", c.Image, DefaultVelocityImage)
	}
	if c.Ports[0].HostPort != 25577 || c.Ports[0].ContainerPort != 25577 {
		t.Fatalf("unexpected ports: %+v", c.Ports)
	}
	if !slices.Contains(c.Args, "-XX:+UseSerialGC") || !slices.Contains(c.Args, "-Xmx768M") {
		t.Fatalf("expected SerialGC + -Xmx768M for <=1G heap, got %v", c.Args)
	}
	if !slices.Contains(c.Args, "-Dfelis.legacy-forwarding.servers=classic") {
		t.Fatalf("missing legacy forwarding property: %v", c.Args)
	}

	// Verify >1G switches to G1GC and HA renders a DaemonSet.
	haObjs := VelocityObjects(Params{
		Distributed:    true,
		ControllerHA:   true,
		ControllerNode: "ctl-a",
		VelocityXmx:    "2G",
	})
	ds, ok := haObjs[0].(*appsv1.DaemonSet)
	if !ok {
		t.Fatalf("HA Velocity object = %T, want *appsv1.DaemonSet", haObjs[0])
	}
	if !slices.Contains(ds.Spec.Template.Spec.Containers[0].Args, "-XX:+UseG1GC") {
		t.Fatalf("expected G1GC for 2G heap, got %v", ds.Spec.Template.Spec.Containers[0].Args)
	}
	// Verify Velocity is NOT admitted to Postgres or Registry or RCON.
	p := Params{VelocityCIDRs: []string{"10.0.0.5/32"}}.withDefaults()
	vLabels := controlPlanePodLabels(ComponentVelocity)
	if admits(t, PostgresIngressPolicy(p), DefaultControlNamespace, vLabels, PostgresPort) {
		t.Fatal("Velocity pod must NOT be admitted to Postgres")
	}
	if admits(t, RegistryIngressPolicy(p), DefaultControlNamespace, vLabels, 5000) {
		t.Fatal("Velocity pod must NOT be admitted to Registry")
	}
	if admits(t, allowRConFromControlPlane(p), DefaultControlNamespace, vLabels, rconPort) {
		t.Fatal("Velocity pod must NOT be admitted to game server RCON")
	}
	if !admits(t, allowGameFromVelocity(p), DefaultControlNamespace, vLabels, gamePort) {
		t.Fatal("Velocity pod must be admitted to game server port 25565")
	}
}
