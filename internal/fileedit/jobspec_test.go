package fileedit

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/maintenance"
	corev1 "k8s.io/api/core/v1"
)

func opParams(op string) JobParams {
	p := testParams(op)
	switch op {
	case OpRename:
		p.To = "server.properties.bak"
	case OpUpload:
		p.SourceURL, p.UploadToken = "http://felis-api-internal.felis.svc:8081/api/v1/internal/file-uploads/0a", "tok"
	case OpPaperGlobalRead, OpPaperGlobalPatch, OpDiskUsage:
		p.Path = ""
	}
	return p
}

func testParams(op string) JobParams {
	return JobParams{
		Server:           "survival",
		OpID:             "deadbeefcafe0001",
		Op:               op,
		Path:             "server.properties",
		WorldPVC:         "world-survival-0",
		Namespace:        "minecraft",
		ServiceAccount:   "felis-restore",
		Image:            "registry.example/felis:v1",
		WorldsRoot:       "/data",
		Deadline:         2 * time.Minute,
		CPULimit:         "500m",
		MemLimit:         "256Mi",
		RunAsUser:        0,
		RunAsGroup:       0,
		FSGroup:          0,
		TTLAfterFinished: 2 * time.Minute,
	}
}

func TestFilesJobIsolation(t *testing.T) {
	job, err := FilesJob(testParams(OpRead))
	if err != nil {
		t.Fatalf("FilesJob: %v", err)
	}
	spec := job.Spec.Template.Spec

	t.Run("runs under the weak SA with its token un-mounted", func(t *testing.T) {
		if spec.ServiceAccountName != "felis-restore" {
			t.Fatalf("SA = %q, want the weak felis-restore", spec.ServiceAccountName)
		}
		if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
			t.Fatal("the SA token MUST NOT be auto-mounted — the Pod must not reach the K8s API")
		}
	})

	// A file-editor Pod holds no credential of any kind, unlike the backup Pod with its config Secret.
	t.Run("mounts exactly one volume and no credential", func(t *testing.T) {
		if len(spec.Volumes) != 1 {
			t.Fatalf("volumes = %d, want exactly 1 (the world PVC)", len(spec.Volumes))
		}
		v := spec.Volumes[0]
		if v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "world-survival-0" {
			t.Fatalf("the sole volume must be the world PVC, got %+v", v)
		}
		if v.Secret != nil || v.ConfigMap != nil || v.Projected != nil {
			t.Fatalf("no Secret/ConfigMap/Projected volume may be mounted, got %+v", v)
		}
	})

	t.Run("runs as root, the owner-matching identity for game-image worlds", func(t *testing.T) {
		sc := spec.SecurityContext
		if sc == nil || sc.RunAsNonRoot == nil || *sc.RunAsNonRoot {
			t.Fatal("RunAsNonRoot must be false: root is the owner-matching default for game-image worlds")
		}
		// Root, because Paper saves mode-0600 files as the game uid.
		if sc.RunAsUser == nil || *sc.RunAsUser != 0 ||
			sc.RunAsGroup == nil || *sc.RunAsGroup != 0 {
			t.Fatalf("uid/gid must be 0:0 by default, got %+v", sc)
		}
		if sc.FSGroup != nil {
			t.Fatalf("fsGroup must stay unset when zero, got %+v", sc.FSGroup)
		}
	})

	t.Run("container drops every privilege", func(t *testing.T) {
		if len(spec.Containers) != 1 {
			t.Fatalf("containers = %d, want 1", len(spec.Containers))
		}
		sc := spec.Containers[0].SecurityContext
		if sc == nil {
			t.Fatal("the container needs a SecurityContext")
		}
		if sc.Privileged == nil || *sc.Privileged {
			t.Fatal("Privileged must be false")
		}
		if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
			t.Fatal("AllowPrivilegeEscalation must be false")
		}
		if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Fatal("ReadOnlyRootFilesystem must be true")
		}
		if sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
			t.Fatalf("capabilities must drop ALL, got %+v", sc.Capabilities)
		}
		if len(sc.Capabilities.Add) != 1 || sc.Capabilities.Add[0] != "DAC_OVERRIDE" {
			t.Fatalf("capabilities must add exactly DAC_OVERRIDE, got %+v", sc.Capabilities.Add)
		}
	})

	t.Run("only the creating ops keep CHOWN and only the changing ones FOWNER", func(t *testing.T) {
		reads, changes, creates := "[DAC_OVERRIDE]", "[DAC_OVERRIDE FOWNER]", "[CHOWN DAC_OVERRIDE FOWNER]"
		for _, tc := range []struct{ op, want string }{
			{OpList, reads}, {OpRead, reads}, {OpExtensions, reads}, {OpDelete, changes}, {OpRename, changes},
			{OpWrite, creates}, {OpMkdir, creates}, {OpUpload, creates}, {OpUnzip, creates},
		} {
			j, err := FilesJob(opParams(tc.op))
			if err != nil {
				t.Fatalf("%s: FilesJob: %v", tc.op, err)
			}
			if add := j.Spec.Template.Spec.Containers[0].SecurityContext.Capabilities.Add; fmt.Sprint(add) != tc.want {
				t.Errorf("%s capabilities = %v, want %s", tc.op, add, tc.want)
			}
		}
	})

	t.Run("is one-shot, deadlined, and self-collecting", func(t *testing.T) {
		if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 0 {
			t.Fatal("BackoffLimit must be 0 — a retried write is a second write")
		}
		if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds != 120 {
			t.Fatalf("ActiveDeadlineSeconds = %v, want 120", job.Spec.ActiveDeadlineSeconds)
		}
		// The TTL is the only cleanup: felis-api holds no jobs:delete.
		if job.Spec.TTLSecondsAfterFinished == nil || *job.Spec.TTLSecondsAfterFinished != 120 {
			t.Fatalf("TTLSecondsAfterFinished = %v, want 120", job.Spec.TTLSecondsAfterFinished)
		}
		if spec.RestartPolicy != corev1.RestartPolicyNever {
			t.Fatalf("RestartPolicy = %q, want Never", spec.RestartPolicy)
		}
	})
}

func TestReadingFilesJobsNeitherWriteNorHoldTheWorld(t *testing.T) {
	cases := []struct {
		op           string
		wantReadOnly bool
	}{
		{OpList, true},
		{OpRead, true},
		{OpSearch, true},
		{OpExtensions, true},
		{OpModTags, true},
		{OpPaperGlobalRead, true},
		{OpPaperGlobalPatch, false},
		{OpLogTail, true},
		{OpDiskUsage, true},
		{OpWrite, false},
		{OpMkdir, false},
		{OpDelete, false},
		{OpRename, false},
		{OpUpload, false},
		{OpUnzip, false},
		{OpSweep, false},
	}
	for _, tc := range cases {
		t.Run(tc.op, func(t *testing.T) {
			job, err := FilesJob(opParams(tc.op))
			if err != nil {
				t.Fatalf("FilesJob: %v", err)
			}
			spec := job.Spec.Template.Spec
			gotMount := spec.Containers[0].VolumeMounts[0].ReadOnly
			gotVol := spec.Volumes[0].PersistentVolumeClaim.ReadOnly
			if gotMount != tc.wantReadOnly || gotVol != tc.wantReadOnly {
				t.Fatalf("op %s: mount.readOnly=%v volume.readOnly=%v, want %v",
					tc.op, gotMount, gotVol, tc.wantReadOnly)
			}
			if _, holds := maintenance.JobKind(job); holds == tc.wantReadOnly {
				t.Fatalf("op %s: holds the world = %v, want %v", tc.op, holds, !tc.wantReadOnly)
			}
		})
	}
}

// Kubernetes turns $$ into $ in container arguments, so an unescaped name would delete another file.
func TestFilesJobNamesTheExactFile(t *testing.T) {
	params := testParams(OpDelete)
	params.Path = "backup$$old.txt"
	job, err := FilesJob(params)
	if err != nil {
		t.Fatalf("FilesJob: %v", err)
	}
	args := job.Spec.Template.Spec.Containers[0].Args
	if !slices.Contains(args, "backup$$$$old.txt") {
		t.Fatalf("args = %q, want backup$$$$old.txt, which Kubernetes hands over as %s", args, params.Path)
	}
}
