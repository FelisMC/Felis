package worldexport

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	secretToken     = "5ecret5ecret5ecret5ecret5ecret5ecret5ecret5ecret5ecret5ecret5ecr"
	tokenSecretName = "export-tok-0011223344556677"
)

func params(mode string) JobParams {
	return JobParams{
		Server: "survival", ID: "0011223344556677", Mode: mode,
		WorldPVC: "world-survival-0", BackupPVC: "felis-backups",
		BackupRef: "/backups/survival-1.tar.gz", BackupSHA256: strings.Repeat("ab", 32),
		Path: "plugins/Essentials", Dir: true,
		TargetURL:       "http://felis-api-internal.felis.svc.cluster.local:8081/api/v1/internal/exports/0011223344556677",
		TokenSecretName: tokenSecretName,
		Namespace:       "minecraft", ServiceAccount: "felis-restore", Image: "felis:1",
		BackupRoot: "/backups", WorldsRoot: "/world", Deadline: time.Hour,
		CPULimit: "1", MemLimit: "256Mi", TTLAfterFinished: 5 * time.Minute,
	}
}

func TestExportJobIsolation(t *testing.T) {
	for _, tc := range []struct {
		mode, volume, claim, mountPath string
		args                           []string
	}{
		{ModeWorld, worldVolume, "world-survival-0", "/world", []string{"--worlds-root", "/world"}},
		{ModeBackup, backupVolume, "felis-backups", "/backups", []string{"--ref", "/backups/survival-1.tar.gz", "--backup-root", "/backups", "--sha256", strings.Repeat("ab", 32)}},
		{ModeFiles, worldVolume, "world-survival-0", "/world", []string{"--worlds-root", "/world", "--path", "plugins/Essentials", "--dir"}},
	} {
		job, err := ExportJob(params(tc.mode))
		if err != nil {
			t.Fatalf("%s: ExportJob: %v", tc.mode, err)
		}
		if job.Name != "export-survival-0011223344556677" || job.Namespace != "minecraft" {
			t.Errorf("%s: job = %s/%s", tc.mode, job.Namespace, job.Name)
		}
		for _, labels := range []map[string]string{job.Labels, job.Spec.Template.Labels} {
			if labels[LabelManagedBy] != "felis-export" || labels[LabelServer] != "survival" || labels[LabelMode] != tc.mode {
				t.Errorf("%s: labels = %v", tc.mode, labels)
			}
		}
		spec := job.Spec.Template.Spec
		if spec.ServiceAccountName != "felis-restore" {
			t.Errorf("%s: service account = %q", tc.mode, spec.ServiceAccountName)
		}
		if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
			t.Errorf("%s: the SA token is mounted", tc.mode)
		}
		if spec.RestartPolicy != corev1.RestartPolicyNever {
			t.Errorf("%s: restart policy = %q", tc.mode, spec.RestartPolicy)
		}
		if len(spec.Volumes) != 1 {
			t.Fatalf("%s: volumes = %+v, want exactly one", tc.mode, spec.Volumes)
		}
		v := spec.Volumes[0]
		if v.Name != tc.volume || v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != tc.claim || !v.PersistentVolumeClaim.ReadOnly {
			t.Errorf("%s: volume = %+v, want %s read-only", tc.mode, v, tc.claim)
		}
		if len(spec.Containers) != 1 || len(spec.InitContainers) != 0 {
			t.Fatalf("%s: containers = %d, init = %d", tc.mode, len(spec.Containers), len(spec.InitContainers))
		}
		c := spec.Containers[0]
		if !reflect.DeepEqual(c.VolumeMounts, []corev1.VolumeMount{{Name: tc.volume, MountPath: tc.mountPath, ReadOnly: true}}) {
			t.Errorf("%s: mounts = %+v", tc.mode, c.VolumeMounts)
		}
		if len(c.EnvFrom) != 0 || len(c.Env) != 1 || c.Env[0].Name != TokenEnv || c.Env[0].Value != "" ||
			c.Env[0].ValueFrom == nil || c.Env[0].ValueFrom.SecretKeyRef == nil ||
			c.Env[0].ValueFrom.SecretKeyRef.Name != tokenSecretName || c.Env[0].ValueFrom.SecretKeyRef.Key != TokenSecretKey {
			t.Errorf("%s: env = %+v, envFrom = %+v; want SecretKeyRef %s/%s", tc.mode, c.Env, c.EnvFrom, tokenSecretName, TokenSecretKey)
		}
		if strings.Contains(strings.Join(c.Args, " "), secretToken) {
			t.Errorf("%s: the token rides argv: %v", tc.mode, c.Args)
		}
		wantArgs := append([]string{"--mode", tc.mode, "--server", "survival", "--target-url", params(tc.mode).TargetURL}, tc.args...)
		if !slices.Equal(c.Command, []string{felisBinaryPath, "export"}) || !slices.Equal(c.Args, wantArgs) {
			t.Errorf("%s: command = %v %v", tc.mode, c.Command, c.Args)
		}
		sc := c.SecurityContext
		if sc == nil || sc.Privileged == nil || *sc.Privileged || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
			sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Errorf("%s: container security context = %+v", tc.mode, sc)
		}
		if sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
			!slices.Equal(sc.Capabilities.Add, []corev1.Capability{"DAC_OVERRIDE"}) {
			t.Errorf("%s: capabilities = %+v", tc.mode, sc.Capabilities)
		}
		if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
			t.Errorf("%s: termination message policy = %q", tc.mode, c.TerminationMessagePolicy)
		}
		if psc := spec.SecurityContext; psc == nil || psc.RunAsUser == nil || *psc.RunAsUser != 0 || psc.FSGroup != nil {
			t.Errorf("%s: pod security context = %+v", tc.mode, psc)
		}
		if b := job.Spec.BackoffLimit; b == nil || *b != 0 {
			t.Errorf("%s: backoffLimit = %v, want 0", tc.mode, b)
		}
		if d := job.Spec.ActiveDeadlineSeconds; d == nil || *d != 3600 {
			t.Errorf("%s: activeDeadlineSeconds = %v, want 3600", tc.mode, d)
		}
		if ttl := job.Spec.TTLSecondsAfterFinished; ttl == nil || *ttl != 300 {
			t.Errorf("%s: ttlSecondsAfterFinished = %v, want 300", tc.mode, ttl)
		}
	}
}

func TestSelectedFilesExportUsesOneReadOnlyJob(t *testing.T) {
	p := params(ModeFiles)
	p.Path = ""
	p.Paths = []string{"plugins/One.jar", "config"}
	job, err := ExportJob(p)
	if err != nil {
		t.Fatal(err)
	}
	c := job.Spec.Template.Spec.Containers[0]
	args := strings.Join(c.Args, " ")
	if !strings.Contains(args, "--select plugins/One.jar --select config") || strings.Contains(args, "--path") || !c.VolumeMounts[0].ReadOnly {
		t.Fatalf("selected export args=%v mounts=%v", c.Args, c.VolumeMounts)
	}
}
