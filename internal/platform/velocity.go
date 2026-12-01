package platform

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const velocityDirVolume = "velocity-dir"

// VelocityObjects renders the containerized Velocity proxy workload in the control namespace.
// Single-controller installs use a Recreate Deployment; controller-HA installs use a DaemonSet
// so every controller exposes the game port locally via hostPort without SNAT.
func VelocityObjects(p Params) []Object {
	p = p.withDefaults()
	if p.ControllerHA {
		return []Object{velocityDaemonSet(p)}
	}
	return []Object{velocityDeployment(p)}
}

func velocityDeployment(p Params) *appsv1.Deployment {
	labels := controlPlanePodLabels(ComponentVelocity)
	podSpec := velocityPodSpec(p)
	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: VelocityName, Namespace: p.ControlNamespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(1),
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
}

func velocityDaemonSet(p Params) *appsv1.DaemonSet {
	labels := controlPlanePodLabels(ComponentVelocity)
	podSpec := velocityPodSpec(p)
	return &appsv1.DaemonSet{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSet"},
		ObjectMeta: metav1.ObjectMeta{Name: VelocityName, Namespace: p.ControlNamespace, Labels: labels},
		Spec: appsv1.DaemonSetSpec{
			UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: appsv1.RollingUpdateDaemonSetStrategyType},
			Selector:       &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
}

func velocityPodSpec(p Params) corev1.PodSpec {
	hostDir := corev1.HostPathDirectory
	sessionURL := InternalAPIBaseURL(p.ControlNamespace) + "/session/minecraft/hasJoined"
	args := append(velocityJVMArgs(p.VelocityXmx),
		"-Dmojang.sessionserver="+sessionURL,
		"-Dfelis.legacy-forwarding.servers="+p.VelocityLegacyServers,
		"-jar", filepath.Join(p.VelocityDir, "velocity.jar"),
	)
	container := corev1.Container{
		Name:       ComponentVelocity,
		Image:      p.VelocityImage,
		Command:    []string{"java"},
		Args:       args,
		WorkingDir: p.VelocityDir,
		Ports: []corev1.ContainerPort{{
			Name:          "game",
			ContainerPort: p.VelocityGamePort,
			HostPort:      p.VelocityGamePort,
			Protocol:      corev1.ProtocolTCP,
		}},
		VolumeMounts: []corev1.VolumeMount{
			{Name: velocityDirVolume, MountPath: p.VelocityDir},
			{Name: tmpVolume, MountPath: "/tmp"},
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{
				Port: intstr.FromInt32(p.VelocityGamePort),
			}},
			InitialDelaySeconds: 5,
			PeriodSeconds:       10,
			TimeoutSeconds:      3,
			FailureThreshold:    3,
		},
		LivenessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{
				Port: intstr.FromInt32(p.VelocityGamePort),
			}},
			InitialDelaySeconds: 15,
			PeriodSeconds:       15,
			TimeoutSeconds:      3,
			FailureThreshold:    3,
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("256Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: velocityMemoryLimit(p.VelocityXmx),
			},
		},
		SecurityContext: hardenedContainerSecurityContext(),
	}
	podSec := &corev1.PodSecurityContext{
		RunAsNonRoot:   boolPtr(true),
		RunAsUser:      int64Ptr(p.VelocityUID),
		RunAsGroup:     int64Ptr(p.VelocityGID),
		FSGroup:        int64Ptr(p.VelocityGID),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	spec := corev1.PodSpec{
		NodeSelector:                 controllerSelector(p),
		ServiceAccountName:           "default",
		AutomountServiceAccountToken: boolPtr(false),
		PriorityClassName:            controlPlanePriorityName,
		SecurityContext:              podSec,
		Containers:                   []corev1.Container{container},
		Volumes: []corev1.Volume{
			{
				Name: velocityDirVolume,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: p.VelocityDir, Type: &hostDir},
				},
			},
			{Name: tmpVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		},
	}
	haPlacement(p, &spec)
	return spec
}

func velocityJVMArgs(xmx string) []string {
	mb := parseHeapMegabytes(xmx)
	if mb <= 1024 {
		return []string{"-Xms16M", "-Xmx" + xmx, "-XX:+UseSerialGC", "-XX:TieredStopAtLevel=1"}
	}
	return []string{"-Xms64M", "-Xmx" + xmx, "-XX:+UseG1GC", "-XX:+ParallelRefProcEnabled", "-XX:G1PeriodicGCInterval=60000"}
}

func velocityMemoryLimit(xmx string) resource.Quantity {
	mb := parseHeapMegabytes(xmx)
	if mb < 256 {
		mb = 1024
	}
	// Reserve 512Mi headroom for JVM metaspace, code cache, and Netty direct buffers.
	return resource.MustParse(fmt.Sprintf("%dMi", mb+512))
}

func parseHeapMegabytes(xmx string) int64 {
	s := strings.ToUpper(strings.TrimSpace(xmx))
	switch {
	case strings.HasSuffix(s, "G"):
		if n, err := strconv.ParseInt(strings.TrimSuffix(s, "G"), 10, 64); err == nil && n > 0 {
			return n * 1024
		}
	case strings.HasSuffix(s, "M"):
		if n, err := strconv.ParseInt(strings.TrimSuffix(s, "M"), 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 1024
}
