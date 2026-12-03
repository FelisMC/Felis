package platform

import (
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	DBBackupCronJobName    = "felis-db-backup"
	WatchdogCronJobName    = "felis-watchdog"
	UpdateCheckCronJobName = "felis-update-check"

	defaultDBBackupSchedule    = "0 3 * * *"
	defaultWatchdogSchedule    = "*/5 * * * *"
	defaultUpdateCheckSchedule = "15 4 * * *"
)

// InClusterMaintenanceCronJobs renders the containerized CronJobs that replace host-level
// systemd timers and node-control schedulers for pure Kubernetes / Helm deployments.
func InClusterMaintenanceCronJobs(p Params) []client.Object {
	p = p.withDefaults()
	return []client.Object{
		DBBackupCronJob(p),
		WatchdogCronJob(p),
		UpdateCheckCronJob(p),
	}
}

func maintenanceCronBase(p Params, name, component, schedule string, args []string, sa string, automount bool, extraEnv []corev1.EnvVar, extraMounts []corev1.VolumeMount, extraVols []corev1.Volume) *batchv1.CronJob {
	labels := controlPlanePodLabels(component)
	mounts := []corev1.VolumeMount{
		{Name: "config", MountPath: configMountPath, ReadOnly: true},
		{Name: "tmp", MountPath: "/tmp"},
	}
	mounts = append(mounts, extraMounts...)
	vols := []corev1.Volume{
		{
			Name: "config",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: ConfigSecretName},
			},
		},
		{
			Name:         "tmp",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		},
	}
	vols = append(vols, extraVols...)

	return &batchv1.CronJob{
		TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.ControlNamespace, Labels: labels},
		Spec: batchv1.CronJobSpec{
			Schedule:                   schedule,
			ConcurrencyPolicy:          batchv1.ForbidConcurrent,
			SuccessfulJobsHistoryLimit: int32Ptr(3),
			FailedJobsHistoryLimit:     int32Ptr(3),
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					BackoffLimit: int32Ptr(1),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: labels},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							ServiceAccountName:           sa,
							AutomountServiceAccountToken: boolPtr(automount),
							SecurityContext:              hardenedPodSecurityContext(),
							Containers: []corev1.Container{{
								Name:            component,
								Image:           p.FelisImage,
								ImagePullPolicy: corev1.PullIfNotPresent,
								Command:         []string{felisBinaryPath},
								Args:            args,
								Env:             extraEnv,
								SecurityContext: hardenedContainerSecurityContext(),
								VolumeMounts:    mounts,
								Resources: corev1.ResourceRequirements{
									Requests: corev1.ResourceList{
										corev1.ResourceCPU:    resource.MustParse("25m"),
										corev1.ResourceMemory: resource.MustParse("64Mi"),
									},
									Limits: corev1.ResourceList{
										corev1.ResourceCPU:    resource.MustParse("500m"),
										corev1.ResourceMemory: resource.MustParse("256Mi"),
									},
								},
							}},
							Volumes: vols,
						},
					},
				},
			},
		},
	}
}

func DBBackupCronJob(p Params) *batchv1.CronJob {
	p = p.withDefaults()
	args := []string{"db", "backup", "-config", configFilePath, "-state-dir", "", "-no-servers", "-dir", "/var/backups/felis"}
	var mounts []corev1.VolumeMount
	var vols []corev1.Volume
	if p.BackupPVC != "" {
		mounts = append(mounts, corev1.VolumeMount{Name: "backups", MountPath: "/var/backups/felis"})
		vols = append(vols, corev1.Volume{
			Name:         "backups",
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName(p, p.BackupPVC)}},
		})
	} else {
		mounts = append(mounts, corev1.VolumeMount{Name: "backups", MountPath: "/var/backups/felis"})
		vols = append(vols, corev1.Volume{Name: "backups", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	}
	return maintenanceCronBase(p, DBBackupCronJobName, "db-backup", defaultDBBackupSchedule, args, SAAPI, true, nil, mounts, vols)
}

func WatchdogCronJob(p Params) *batchv1.CronJob {
	p = p.withDefaults()
	optional := boolPtr(true)
	env := []corev1.EnvVar{
		{
			Name: SMTPPasswordEnv,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: SMTPSecretName},
					Key:                  SMTPSecretPasswordKey,
					Optional:             optional,
				},
			},
		},
	}
	args := []string{"watchdog", "-config", configFilePath, "-state", "/tmp/watchdog-state.json", "-backup-dir", ""}
	return maintenanceCronBase(p, WatchdogCronJobName, "watchdog", defaultWatchdogSchedule, args, SAAPI, true, env, nil, nil)
}

func UpdateCheckCronJob(p Params) *batchv1.CronJob {
	p = p.withDefaults()
	args := []string{"update", "--check"}
	return maintenanceCronBase(p, UpdateCheckCronJobName, "update-check", defaultUpdateCheckSchedule, args, "", false, nil, nil, nil)
}
