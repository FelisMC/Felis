package backupjob

import (
	"cmp"
	"fmt"
	"time"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelComponent = "app.kubernetes.io/component"
	LabelServer    = "felis.lolicon.best/server"

	managedByValue = "felis-backup"
	componentValue = "world-backup"

	labelThenRestore          = "felis.lolicon.best/then-restore"
	thenRestorePending        = "pending"
	annotationRestoreRef      = "felis.lolicon.best/restore-ref"
	annotationRestoreBackupID = "felis.lolicon.best/restore-backup-id"
	annotationRestoreSHA256   = "felis.lolicon.best/restore-sha256"

	ReasonManual     = "manual"
	ReasonPreRestore = "pre_restore"
	ReasonScheduled  = "scheduled"
	ReasonTask       = "task"
	ReasonReplica    = "replica"
	ReasonMigration  = "migration"
	// LabelReason is set only on the Jobs of background backups.
	LabelReason = "felis.lolicon.best/backup-reason"
	// LabelLive lets recovery observe copy completion and restore game saving.
	LabelLive      = "felis.lolicon.best/live-backup"
	StageContainer = "stage"

	worldVolume     = "world"
	backupVolume    = "backup"
	configVolume    = "config"
	tmpVolume       = "tmp"
	stageVolume     = "stage"
	liveMountPath   = "/live"
	felisBinaryPath = "/usr/local/bin/felis"
)

// SkipsEmptyWorld keeps copies without a world from pushing out the older backups that hold one.
func SkipsEmptyWorld(reason string) bool {
	return reason == ReasonManual || reason == ReasonScheduled || reason == ReasonTask
}

type JobParams struct {
	Server string
	// JobName empty uses the deterministic base; Backuper normally supplies a fresh suffix to avoid completed-Job collisions.
	JobName        string
	FormerOwner    string
	WorldPVC       string
	BackupPVC      string
	Namespace      string
	ServiceAccount string
	Image          string
	ConfigSecret   string
	ConfigMount    string
	BackupRoot     string
	WorldsRoot     string
	Deadline       time.Duration
	CPULimit       string
	MemLimit       string
	RunAsUser      int64
	RunAsGroup     int64
	FSGroup        int64

	// RestoreRef and RestoreBackupID mark a pending safety-snapshot chain and protect the archive needed by its follow-up restore.
	RestoreRef      string
	RestoreBackupID string
	RestoreSHA256   string
	// Live copies a read-only world to scratch before archival.
	Live bool
	// TakenAt dates the backup by the state it holds, which is older than the end of the copy.
	TakenAt time.Time

	// Background is the reason of a backup no user asked for just now (scheduled, task or replica); it cannot carry a restore.
	Background string

	TTLAfterFinished time.Duration
}

func BackupJobName(server string) string { return "backup-" + server }

// BackupID is the id under which the archive of a live backup Job or of an upload ticket is recorded.
func BackupID(source string) string { return "bk-" + source }

func PodSelector() map[string]string {
	return map[string]string{
		LabelManagedBy: managedByValue,
		LabelComponent: componentValue,
	}
}

func backupLabels(p JobParams) map[string]string {
	labels := PodSelector()
	labels[LabelServer] = p.Server
	return labels
}

func validateBackupJobParams(p JobParams) error {
	if p.Image == "" {
		return fmt.Errorf("backup: image is empty")
	}
	if p.WorldPVC == "" || p.BackupPVC == "" {
		return fmt.Errorf("backup: world and backup PVC names are required")
	}
	if p.ConfigSecret == "" {
		return fmt.Errorf("backup: config secret name is required")
	}
	if p.RestoreRef != "" && p.RestoreBackupID == "" {
		return fmt.Errorf("backup: a chained restore needs the backup id")
	}
	if p.RestoreRef != "" && p.Background != "" {
		return fmt.Errorf("backup: a %s backup carries no restore", p.Background)
	}
	return nil
}

func buildBackupArgs(p JobParams) []string {
	args := []string{
		"--config", p.ConfigMount + "/felis.toml",
		"--server", p.Server,
		"--worlds-root", p.WorldsRoot,
	}
	if !p.TakenAt.IsZero() {
		args = append(args, "--taken-at", p.TakenAt.UTC().Format(time.RFC3339Nano))
	}
	if p.Live && p.JobName != "" {
		args = append(args, "--id", BackupID(p.JobName), "--await-confirmation")
	}
	if p.FormerOwner != "" {
		args = append(args, "--former-owner", p.FormerOwner)
	}
	if p.RestoreRef != "" {
		args = append(args, "--reason", ReasonPreRestore, "--protect", p.RestoreBackupID)
	}
	if p.Background != "" {
		args = append(args, "--reason", p.Background)
	}
	return args
}

func buildBackupContainer(p JobParams, limits corev1.ResourceList) corev1.Container {
	return corev1.Container{
		Name:    "backup",
		Image:   p.Image,
		Command: []string{felisBinaryPath, "backup"},
		Args:    buildBackupArgs(p),
		VolumeMounts: []corev1.VolumeMount{
			// Read-only world mounts prevent backup processes from modifying the source.
			{Name: worldVolume, MountPath: p.WorldsRoot, ReadOnly: true},
			{Name: backupVolume, MountPath: p.BackupRoot},
			{Name: configVolume, MountPath: p.ConfigMount, ReadOnly: true},
			{Name: tmpVolume, MountPath: "/tmp"},
		},
		Resources: corev1.ResourceRequirements{Limits: limits, Requests: jobpod.Requests(limits, "10m", "128Mi")},
		SecurityContext: &corev1.SecurityContext{
			Privileged:               new(false),
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			// DAC_OVERRIDE permits reading mode-0600 world files regardless of the game UID.
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  []corev1.Capability{"DAC_OVERRIDE"},
			},
		},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

func buildBackupJobMeta(p JobParams) metav1.ObjectMeta {
	name := p.JobName
	if name == "" {
		name = BackupJobName(p.Server)
	}
	meta := metav1.ObjectMeta{
		Name:      name,
		Namespace: p.Namespace,
		Labels:    backupLabels(p),
	}
	if p.RestoreRef != "" {
		// Only the Job needs the chain label because the API patches it after settlement.
		meta.Labels[labelThenRestore] = thenRestorePending
		meta.Annotations = map[string]string{
			annotationRestoreRef:      p.RestoreRef,
			annotationRestoreBackupID: p.RestoreBackupID,
		}
		if p.RestoreSHA256 != "" {
			meta.Annotations[annotationRestoreSHA256] = p.RestoreSHA256
		}
	}
	if p.Background != "" {
		meta.Labels[LabelReason] = p.Background
	}
	return meta
}

func buildBackupVolumes(p JobParams) []corev1.Volume {
	return []corev1.Volume{
		{
			Name: worldVolume,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: p.WorldPVC, ReadOnly: true},
			},
		},
		{
			Name: backupVolume,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: p.BackupPVC},
			},
		},
		{
			Name:         configVolume,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: p.ConfigSecret}},
		},
		{Name: tmpVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	}
}

// Backup Jobs mount database config to record archives; restore Jobs remain credential-blind because they extract untrusted archives.
func BackupJob(p JobParams) (*batchv1.Job, error) {
	if err := validateBackupJobParams(p); err != nil {
		return nil, err
	}
	limits, err := jobpod.Limits(cmp.Or(p.CPULimit, defaultCPULimit), cmp.Or(p.MemLimit, defaultMemLimit))
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	deadline := int64(p.Deadline / time.Second)
	if deadline <= 0 {
		deadline = int64(backup.MaxJobDeadline / time.Second)
	}
	ttl := int32(p.TTLAfterFinished / time.Second)
	if ttl <= 0 {
		ttl = int32(defaultTTL / time.Second)
	}
	if p.Background == ReasonReplica {
		ttl = int32(maintenance.ReplicaHistory / time.Second)
	}
	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		Affinity:                     placement.ApprovedExecutionNodeAffinity(),
		ServiceAccountName:           p.ServiceAccount,
		AutomountServiceAccountToken: new(false),
		SecurityContext:              jobpod.SecurityContext(p.RunAsUser, p.RunAsGroup, p.FSGroup),
		Containers:                   []corev1.Container{buildBackupContainer(p, limits)},
		Volumes:                      buildBackupVolumes(p),
	}
	job := &batchv1.Job{
		ObjectMeta: buildBackupJobMeta(p),
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(deadline),
			TTLSecondsAfterFinished: new(ttl),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: backupLabels(p)},
				Spec:       podSpec,
			},
		},
	}
	if p.RestoreRef != "" {
		// SettleRestoreChain sets the lifetime once the restore behind the snapshot is settled.
		job.Spec.TTLSecondsAfterFinished = nil
	}
	if p.Live {
		if err := MakeLive(job, worldVolume, p.WorldsRoot, p.Image); err != nil {
			return nil, err
		}
	}
	return job, nil
}

// MakeLive replaces archival input with a staged copy and marks the Job so recovery knows when game saving can resume.
func MakeLive(job *batchv1.Job, worldVol, worldsRoot, image string) error {
	spec := &job.Spec.Template.Spec
	if len(spec.Containers) == 0 {
		return fmt.Errorf("backup: a live backup needs the archive container")
	}
	archive := &spec.Containers[0]
	found := false
	for i, m := range archive.VolumeMounts {
		if m.Name == worldVol {
			archive.VolumeMounts[i] = corev1.VolumeMount{Name: stageVolume, MountPath: worldsRoot, ReadOnly: true}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("backup: the archive container does not mount %s", worldVol)
	}
	spec.InitContainers = append(spec.InitContainers, corev1.Container{
		Name:    StageContainer,
		Image:   image,
		Command: []string{felisBinaryPath, "stage-world"},
		Args:    []string{"--from", liveMountPath, "--to", worldsRoot},
		VolumeMounts: []corev1.VolumeMount{
			{Name: worldVol, MountPath: liveMountPath, ReadOnly: true},
			{Name: stageVolume, MountPath: worldsRoot},
		},
		Resources:                archive.Resources,
		SecurityContext:          archive.SecurityContext,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	})
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: stageVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	if job.Labels == nil {
		job.Labels = map[string]string{}
	}
	if job.Spec.Template.Labels == nil {
		job.Spec.Template.Labels = map[string]string{}
	}
	job.Labels[LabelLive] = "true"
	job.Spec.Template.Labels[LabelLive] = "true"
	return nil
}
