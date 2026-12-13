package platform

import (
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	cloudflaredUID         int64 = 65532
	cloudflaredMetricsPort int32 = 2000
	cloudflaredEdgePort    int32 = 7844
	apiHTTPPort            int32 = 8080

	// APICloudflaredIngressPolicyName isolates felis-api HTTPS (8443) to cloudflared and internal (8081) to service-token callers.
	APICloudflaredIngressPolicyName = "felis-api-cloudflared-ingress"
	// APIInternalIngressPolicyName allows external 8443/8080 while isolating 8081 when cloudflared is disabled.
	APIInternalIngressPolicyName = "felis-api-internal-ingress"
)

// CloudflaredObjects renders the in-cluster connector with TUNNEL_TOKEN sourced from Secret felis-cloudflared.
func CloudflaredObjects(p Params) []Object {
	p = p.withDefaults()
	return []Object{
		cloudflaredDeployment(p),
		CloudflaredNetworkPolicy(p),
		APICloudflaredIngressPolicy(p),
	}
}

// Omit part-of=felis-control-plane so Postgres, Registry, RCON and game policies never admit cloudflared.
func cloudflaredLabels() map[string]string {
	return map[string]string{
		LabelName:      appName,
		LabelComponent: ComponentCloudflared,
	}
}

func cloudflaredDeployment(p Params) *appsv1.Deployment {
	labels := cloudflaredLabels()
	replicas := int32(1)
	if p.ControllerHA {
		replicas = 2
	}
	container := corev1.Container{
		Name:  ComponentCloudflared,
		Image: DefaultCloudflaredImage,
		// Read TUNNEL_TOKEN from env instead of --token argv to avoid exposing it in Pod specs.
		Args: []string{"tunnel", "--no-autoupdate", "run"},
		Env: []corev1.EnvVar{
			{
				Name: "TUNNEL_TOKEN",
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: CloudflaredSecretName},
					Key:                  CloudflaredTokenKey,
				}},
			},
			{Name: "TUNNEL_METRICS", Value: "127.0.0.1:2000"},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: tmpVolume, MountPath: "/tmp"},
		},
		// /ready returns 200 only after Cloudflare Edge connections are active.
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
				Path: "/ready",
				Port: intstr.FromInt32(cloudflaredMetricsPort),
			}},
			InitialDelaySeconds: 5,
			PeriodSeconds:       10,
			TimeoutSeconds:      3,
			FailureThreshold:    3,
		},
		LivenessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
				Path: "/ready",
				Port: intstr.FromInt32(cloudflaredMetricsPort),
			}},
			InitialDelaySeconds: 20,
			PeriodSeconds:       15,
			TimeoutSeconds:      3,
			FailureThreshold:    4,
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("20m"),
				corev1.ResourceMemory: resource.MustParse("32Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("256Mi"),
			},
		},
		SecurityContext: hardenedContainerSecurityContext(),
	}
	podSec := &corev1.PodSecurityContext{
		RunAsNonRoot:   boolPtr(true),
		RunAsUser:      int64Ptr(cloudflaredUID),
		RunAsGroup:     int64Ptr(cloudflaredUID),
		FSGroup:        int64Ptr(cloudflaredUID),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	podSpec := corev1.PodSpec{
		NodeSelector:                 controllerSelector(p),
		ServiceAccountName:           "default",
		AutomountServiceAccountToken: boolPtr(false),
		EnableServiceLinks:           boolPtr(false),
		PriorityClassName:            controlPlanePriorityName,
		SecurityContext:              podSec,
		Containers:                   []corev1.Container{container},
		Volumes: []corev1.Volume{
			{Name: tmpVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		},
	}
	haPlacement(p, &podSpec)
	if len(podSpec.NodeSelector) == 0 {
		if podSpec.Affinity == nil {
			podSpec.Affinity = &corev1.Affinity{}
		}
		podSpec.Affinity.NodeAffinity = placement.ControlPlaneNodeAffinity().NodeAffinity
	}
	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: CloudflaredName, Namespace: p.ControlNamespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(replicas),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
}

// CloudflaredNetworkPolicy denies all ingress and restricts egress to DNS, felis-api HTTPS (8443), and public Cloudflare Edge ports.
func CloudflaredNetworkPolicy(p Params) *networkingv1.NetworkPolicy {
	p = p.withDefaults()
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	dns := intstr.FromInt32(53)
	apiHTTPS := intstr.FromInt32(apiHTTPSPort)
	edgePort := intstr.FromInt32(cloudflaredEdgePort)
	httpsPort := intstr.FromInt32(443)
	publicPeers := []networkingv1.NetworkPolicyPeer{
		{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: serverEgressExceptV4}},
		{IPBlock: &networkingv1.IPBlock{CIDR: "::/0", Except: serverEgressExceptV6}},
	}
	return &networkingv1.NetworkPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: CloudflaredName + "-egress", Namespace: p.ControlNamespace, Labels: cloudflaredLabels()},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: cloudflaredLabels()},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{build.ClusterDNSPeer()},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &udp, Port: &dns},
						{Protocol: &tcp, Port: &dns},
					},
				},
				{
					To:    []networkingv1.NetworkPolicyPeer{controlPlaneAPIPeer(p.ControlNamespace)},
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &apiHTTPS}},
				},
				{
					To: publicPeers,
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &edgePort},
						{Protocol: &udp, Port: &edgePort},
						{Protocol: &tcp, Port: &httpsPort},
					},
				},
			},
		},
	}
}

func apiPodSelector() metav1.LabelSelector {
	return metav1.LabelSelector{MatchLabels: map[string]string{
		LabelName:      appName,
		LabelComponent: ComponentAPI,
	}}
}

func apiInternalPeers(p Params) []networkingv1.NetworkPolicyPeer {
	p = p.withDefaults()
	maintenanceSel := metav1.LabelSelector{
		MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key:      v1alpha1.LabelManagedBy,
			Operator: metav1.LabelSelectorOpIn,
			Values:   []string{"felis-files", "felis-export", "felis-restore", "felis-backup"},
		}},
	}
	loginSel := metav1.LabelSelector{
		MatchLabels: map[string]string{
			v1alpha1.LabelServer:     naming.SystemLoginServer,
			v1alpha1.LabelSystemRole: naming.SystemLoginServer,
		},
	}
	return []networkingv1.NetworkPolicyPeer{
		{
			NamespaceSelector: namespaceSelector(p.ControlNamespace),
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{LabelPartOf: controlPlanePartOf}},
		},
		{
			NamespaceSelector: namespaceSelector(p.ControlNamespace),
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
				LabelName:      appName,
				LabelComponent: ComponentVelocity,
			}},
		},
		{
			NamespaceSelector: namespaceSelector(p.BuildNamespace),
		},
		{
			NamespaceSelector: namespaceSelector(p.MinecraftNamespace),
			PodSelector:       &loginSel,
		},
		{
			NamespaceSelector: namespaceSelector(p.MinecraftNamespace),
			PodSelector:       &maintenanceSel,
		},
	}
}

// APICloudflaredIngressPolicy restricts felis-api:8443 to cloudflared pods and felis-api:8081 to control, build, login, and maintenance callers.
func APICloudflaredIngressPolicy(p Params) *networkingv1.NetworkPolicy {
	p = p.withDefaults()
	tcp := corev1.ProtocolTCP
	apiHTTPS := intstr.FromInt32(apiHTTPSPort)
	apiInternal := intstr.FromInt32(apiInternalPort)
	return netpol(APICloudflaredIngressPolicyName, p.ControlNamespace, apiPodSelector(),
		[]networkingv1.NetworkPolicyIngressRule{
			{
				From: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: namespaceSelector(p.ControlNamespace),
					PodSelector:       &metav1.LabelSelector{MatchLabels: cloudflaredLabels()},
				}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &apiHTTPS}},
			},
			{
				From:  apiInternalPeers(p),
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &apiInternal}},
			},
		},
	)
}

// APIInternalIngressPolicy allows external API traffic (8443/8080) while isolating internal routes (8081) when cloudflared is disabled.
func APIInternalIngressPolicy(p Params) *networkingv1.NetworkPolicy {
	p = p.withDefaults()
	tcp := corev1.ProtocolTCP
	apiHTTPS := intstr.FromInt32(apiHTTPSPort)
	apiHTTP := intstr.FromInt32(apiHTTPPort)
	apiInternal := intstr.FromInt32(apiInternalPort)
	return netpol(APIInternalIngressPolicyName, p.ControlNamespace, apiPodSelector(),
		[]networkingv1.NetworkPolicyIngressRule{
			{
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: &tcp, Port: &apiHTTPS},
					{Protocol: &tcp, Port: &apiHTTP},
				},
			},
			{
				From:  apiInternalPeers(p),
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &apiInternal}},
			},
		},
	)
}
