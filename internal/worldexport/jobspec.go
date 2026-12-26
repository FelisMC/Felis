package worldexport

import (
	"cmp"
	"fmt"
	"time"

	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelComponent = "app.kubernetes.io/component"
	LabelServer    = "felis.lolicon.best/server"
	// LabelMode distinguishes exports that hold the world volume from backup exports.
	LabelMode = "felis.lolicon.best/export-mode"
	// AnnotationBackupRef names the archive of a backup export; internal/api reads it under the same key.
	AnnotationBackupRef = "felis.lolicon.best/backup-ref"

	managedByValue = "felis-export"
	componentValue = "world-export"

	worldVolume     = "world"
	backupVolume    = "backup"
	containerName   = "export"
	felisBinaryPath = "/usr/local/bin/felis"
)

const (
	ModeWorld  = "world"
	ModeBackup = "backup"
	ModeFiles  = "files"
)

// TokenEnv keeps the one-time upload token out of argv.
const (
	TokenEnv       = "FELIS_EXPORT_TOKEN"
	TokenSecretKey = "token"
)

func TokenSecretName(id string) string { return "export-tok-" + id }

// DigestTrailer carries the streamed SHA-256 (RFC 9530); LengthHeader supplies a known content length.
const (
	DigestTrailer = "Content-Digest"
	LengthHeader  = "X-Felis-Export-Length"
	// DeclinedHeader settles an archive transfer without an archive.
	DeclinedHeader = "X-Felis-Archive-Declined"
)

// HalfRestored says what an archive transfer does with a world whose last restore never finished.
type HalfRestored string

const (
	HalfRestoredRefuse HalfRestored = "refuse"
	HalfRestoredSkip   HalfRestored = "skip"
	HalfRestoredKeep   HalfRestored = "keep"
)

type JobParams struct {
	NodeName string
	Server   string
	ID       string
	Mode     string
	// WorldPVC serves world/files exports; BackupPVC and BackupRef serve backup exports.
	WorldPVC  string
	BackupPVC string
	BackupRef string
	// BackupSHA256 validates the source archive before secrets are removed for export.
	BackupSHA256    string
	Path            string
	Paths           []string
	Dir             bool
	TargetURL       string
	TokenSecretName string

	Namespace      string
	ServiceAccount string
	Image          string
	BackupRoot     string
	WorldsRoot     string
	BesideArchive  bool
	Deadline       time.Duration
	CPULimit       string
	MemLimit       string
	RunAsUser      int64
	RunAsGroup     int64
	FSGroup        int64

	TTLAfterFinished time.Duration
}

func JobName(server, id string) string { return "export-" + server + "-" + id }

func exportLabels(p JobParams) map[string]string {
	return map[string]string{
		LabelManagedBy: managedByValue,
		LabelComponent: componentValue,
		LabelServer:    p.Server,
		LabelMode:      p.Mode,
	}
}

func exportAnnotations(p JobParams) map[string]string {
	if p.Mode != ModeBackup {
		return nil
	}
	return map[string]string{AnnotationBackupRef: p.BackupRef}
}

func buildExportModeSpec(p JobParams) ([]string, corev1.Volume, corev1.VolumeMount, error) {
	args := []string{"--mode", p.Mode, "--server", p.Server, "--target-url", p.TargetURL}
	switch p.Mode {
	case ModeWorld, ModeFiles:
		if p.WorldPVC == "" {
			return nil, corev1.Volume{}, corev1.VolumeMount{}, fmt.Errorf("worldexport: world PVC name is required")
		}
		args = append(args, "--worlds-root", p.WorldsRoot)
		if p.Mode == ModeFiles {
			if p.Path == "" && len(p.Paths) == 0 {
				return nil, corev1.Volume{}, corev1.VolumeMount{}, fmt.Errorf("worldexport: a files export needs a path")
			}
			if len(p.Paths) > 0 {
				for _, name := range p.Paths {
					args = append(args, "--select", name)
				}
			} else {
				args = append(args, "--path", p.Path)
			}
			if p.Dir {
				args = append(args, "--dir")
			}
		}
		return args, readOnlyClaim(worldVolume, p.WorldPVC), corev1.VolumeMount{Name: worldVolume, MountPath: p.WorldsRoot, ReadOnly: true}, nil
	case ModeBackup:
		if p.BackupPVC == "" || p.BackupRef == "" {
			return nil, corev1.Volume{}, corev1.VolumeMount{}, fmt.Errorf("worldexport: backup PVC name and archive ref are required")
		}
		args = append(args, "--ref", p.BackupRef, "--backup-root", p.BackupRoot)
		if p.BackupSHA256 != "" {
			args = append(args, "--sha256", p.BackupSHA256)
		}
		return args, readOnlyClaim(backupVolume, p.BackupPVC), corev1.VolumeMount{Name: backupVolume, MountPath: p.BackupRoot, ReadOnly: true}, nil
	default:
		return nil, corev1.Volume{}, corev1.VolumeMount{}, fmt.Errorf("worldexport: unknown mode %q", p.Mode)
	}
}

func buildExportContainer(p JobParams, args []string, mount corev1.VolumeMount, limits corev1.ResourceList) corev1.Container {
	tokenEnv := corev1.EnvVar{
		Name: TokenEnv,
		ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: p.TokenSecretName},
			Key:                  TokenSecretKey,
		}},
	}
	return corev1.Container{
		Name:         containerName,
		Image:        p.Image,
		Command:      []string{felisBinaryPath, "export"},
		Args:         jobpod.LiteralArgs(args),
		Env:          []corev1.EnvVar{tokenEnv},
		VolumeMounts: []corev1.VolumeMount{mount},
		Resources:    corev1.ResourceRequirements{Limits: limits, Requests: jobpod.Requests(limits, "100m", "128Mi")},
		SecurityContext: &corev1.SecurityContext{
			Privileged:               new(false),
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  []corev1.Capability{"DAC_OVERRIDE"},
			},
		},
		// The terminated state exposes failures through the export status and server jobs API.
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

// ExportJob mounts one volume read-only, disables API credentials, and permits no retry of the single-use token.
func ExportJob(p JobParams) (*batchv1.Job, error) {
	if p.Image == "" {
		return nil, fmt.Errorf("worldexport: image is empty")
	}
	if p.ID == "" || p.TargetURL == "" || p.TokenSecretName == "" {
		return nil, fmt.Errorf("worldexport: an export needs an id, a target URL and a token secret")
	}
	args, volume, mount, err := buildExportModeSpec(p)
	if err != nil {
		return nil, err
	}
	limits, err := jobpod.Limits(cmp.Or(p.CPULimit, defaultCPULimit), cmp.Or(p.MemLimit, defaultMemLimit))
	if err != nil {
		return nil, fmt.Errorf("worldexport: %w", err)
	}
	deadline := int64(p.Deadline / time.Second)
	if deadline <= 0 {
		deadline = int64(defaultDeadline / time.Second)
	}
	ttl := int32(p.TTLAfterFinished / time.Second)
	if ttl <= 0 {
		ttl = int32(defaultTTL / time.Second)
	}
	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		NodeSelector:                 placement.NodeSelector(p.NodeName),
		Affinity:                     exportAffinity(p),
		ServiceAccountName:           p.ServiceAccount,
		AutomountServiceAccountToken: new(false),
		SecurityContext:              jobpod.SecurityContext(p.RunAsUser, p.RunAsGroup, p.FSGroup),
		Containers:                   []corev1.Container{buildExportContainer(p, args, mount, limits)},
		Volumes:                      []corev1.Volume{volume},
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName(p.Server, p.ID),
			Namespace:   p.Namespace,
			Labels:      exportLabels(p),
			Annotations: exportAnnotations(p),
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(deadline),
			TTLSecondsAfterFinished: new(ttl),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: exportLabels(p)},
				Spec:       podSpec,
			},
		},
	}, nil
}

func exportAffinity(p JobParams) *corev1.Affinity {
	affinity := placement.ApprovedExecutionNodeAffinity()
	if p.Mode != ModeBackup || !p.BesideArchive {
		return affinity
	}
	affinity.PodAffinity = &corev1.PodAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
			LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
				"app.kubernetes.io/name": "felis",
				LabelComponent:           "archive",
			}},
			TopologyKey: corev1.LabelHostname,
		}},
	}
	return affinity
}

func readOnlyClaim(name, claim string) corev1.Volume {
	return corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: true},
		},
	}
}
