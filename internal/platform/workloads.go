package platform

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	configSecretName = "felis-config"
	configSecretKey  = "felis.toml"
	felisBinaryPath  = "/usr/local/bin/felis"

	apiHTTPSPort     int32 = 8443
	apiTLSSecretName       = "felis-api-tls"

	tmpVolume = "tmp"

	uploadsPVCName   = "felis-uploads"
	UploadsLocalPath = "/var/lib/felis/uploads"
	// The S3 Secret is optional and never rendered.
	UploadsS3SecretName      = "felis-uploads-s3"
	UploadsS3SecretAccessKey = "access_key_id"
	UploadsS3SecretSecretKey = "secret_access_key"
	UploadsS3AccessKeyEnv    = "FELIS_UPLOADS_S3_ACCESS_KEY"
	UploadsS3SecretKeyEnv    = "FELIS_UPLOADS_S3_SECRET_KEY"

	// The SMTP Secret is optional and never rendered.
	SMTPSecretName        = "felis-smtp"
	SMTPSecretPasswordKey = "password"
	SMTPPasswordEnv       = "FELIS_SMTP_PASSWORD"

	RegistryPruneTokenEnv = "FELIS_REGISTRY_PRUNE_TOKEN"
	RegistryBuildTokenEnv = "FELIS_REGISTRY_BUILD_TOKEN"

	BuildToolsCronJobName = "felis-build-tools"

	nonRootUID int64 = 1000 // must match internal/restore.defaultRunAsID
)

const UploadsPVCName = uploadsPVCName

const (
	ConfigSecretName = configSecretName
	ConfigSecretKey  = configSecretKey
	APITLSSecretName = apiTLSSecretName
)

// ControlPlaneUID is the user and group the chart runs felis-api as, who owns the uploads.
const ControlPlaneUID = 65532

const APIInternalServiceName = SAAPI + "-internal"

const APIInternalPort int32 = 8081

func InternalAPIBaseURL(controlNamespace string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", APIInternalServiceName, controlNamespace, APIInternalPort)
}

// The kubelet evicts pods of this built-in class last and shields them from the kernel's OOM killer.
const controlPlanePriorityName = "system-node-critical"

func VolumeBinderPod(ns, pvc, image string) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "felis-bind-" + pvc + "-",
			Namespace:    ns,
			Labels:       map[string]string{LabelName: appName, LabelComponent: "volume-binder"},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: new(false),
			SecurityContext:              hardenedPodSecurityContext(),
			Containers: []corev1.Container{{
				Name:            "bind",
				Image:           image,
				Command:         []string{felisBinaryPath, "version"},
				SecurityContext: hardenedContainerSecurityContext(),
				VolumeMounts:    []corev1.VolumeMount{{Name: "archives", MountPath: "/archives"}},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
				},
			}},
			Volumes: []corev1.Volume{{
				Name:         "archives",
				VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvc}},
			}},
		},
	}
}

func hardenedPodSecurityContext() *corev1.PodSecurityContext {
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   new(true),
		RunAsUser:      new(nonRootUID),
		RunAsGroup:     new(nonRootUID),
		FSGroup:        new(nonRootUID),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

func hardenedContainerSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		Privileged:               new(false),
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

func controllerSelector(p Params) map[string]string {
	if p.ControllerHA {
		return controllerRoleSelector()
	}
	return nil
}
