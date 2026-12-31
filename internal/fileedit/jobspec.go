package fileedit

import (
	"cmp"
	"fmt"
	"strconv"
	"time"

	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelComponent = "app.kubernetes.io/component"
	LabelServer    = "felis.lolicon.best/server"
	LabelOpID      = "felis.lolicon.best/files-op"
	LabelMode      = "felis.lolicon.best/files-mode"
	LabelAsync     = "felis.lolicon.best/files-async"
	AnnotationPath = "felis.lolicon.best/files-path"

	managedByValue = "felis-files"
	componentValue = "world-files"

	worldVolume     = "world"
	felisBinaryPath = "/usr/local/bin/felis"
	containerName   = "files"
)

type JobParams struct {
	NodeName string
	Server   string
	OpID     string
	Op       string
	Path     string
	Query    string
	Cursor   string
	Paths    []string
	Content  []byte
	// Expect empty writes unconditionally; CreateOnly refuses existing paths.
	Expect     string
	CreateOnly bool
	To         string
	// UploadSize and UploadSHA256 must match fetched bytes; Overwrite permits replacing an existing file.
	SourceURL    string
	UploadToken  string
	UploadSize   int64
	UploadSHA256 string
	Overwrite    bool
	// StorageLeft was measured by the disk scan that ended at StorageSampledAt.
	StorageLeft      *int64
	StorageSampledAt time.Time
	// Abandoned lists temporary entries whose operations have ended.
	Abandoned []string
	// Async marks uploads or unzips whose completion is read later through Ops.
	Async        bool
	WorldPVC     string
	BrowserURL   string
	BrowserToken string

	Namespace      string
	ServiceAccount string
	Image          string
	WorldsRoot     string
	Deadline       time.Duration
	CPULimit       string
	MemLimit       string
	RunAsUser      int64
	RunAsGroup     int64
	FSGroup        int64

	TTLAfterFinished time.Duration
}

// FilesJobName includes OpID so a new Job never collides with an earlier one still awaiting TTL cleanup.
func FilesJobName(server, opID string) string { return "files-" + server + "-" + opID }

func filesLabels(p JobParams) map[string]string {
	l := map[string]string{
		LabelManagedBy: managedByValue,
		LabelComponent: componentValue,
		LabelServer:    p.Server,
		LabelOpID:      p.OpID,
		LabelMode:      p.Op,
	}
	if p.Async {
		l[LabelAsync] = "true"
	}
	return l
}

func validateFilesJobParams(p *JobParams) error {
	if p.Op == OpDiskUsage {
		if p.BrowserURL != "" || p.Path != "" || p.To != "" {
			return fmt.Errorf("fileedit: disk usage requires a one-shot world-root Job")
		}
		if p.Deadline <= 0 || p.Deadline > diskUsageJobDeadline {
			p.Deadline = diskUsageJobDeadline
		}
		p.CPULimit, p.MemLimit = diskUsageCPU, diskUsageMemory
	}
	if p.BrowserURL != "" && (mutates(p.Op) || p.BrowserToken == "" || p.Async) {
		return fmt.Errorf("fileedit: a browser must be read-only and have a token")
	}
	if p.Image == "" {
		return fmt.Errorf("fileedit: image is empty")
	}
	if p.WorldPVC == "" {
		return fmt.Errorf("fileedit: world PVC name is required")
	}
	if p.OpID == "" {
		return fmt.Errorf("fileedit: op id is required")
	}
	if !validOp(p.Op) {
		return fmt.Errorf("fileedit: unknown op %q", p.Op)
	}
	if len(p.Content) > MaxInlineWriteBytes {
		return fmt.Errorf("fileedit: content is %d bytes, over the %d limit", len(p.Content), MaxInlineWriteBytes)
	}
	if (p.Op == OpPaperGlobalRead || p.Op == OpPaperGlobalPatch) && (p.Path != "" || p.To != "" || p.SourceURL != "" || len(p.Content) > MaxPaperGlobalPatchBytes) {
		return fmt.Errorf("fileedit: invalid protected configuration operation")
	}
	if (p.Op == OpUpload || p.Op == OpWrite && p.SourceURL != "") && (p.SourceURL == "" || p.UploadToken == "") {
		return fmt.Errorf("fileedit: an upload needs a source URL and a token")
	}
	if p.Async && p.Op != OpUpload && p.Op != OpUnzip && p.Op != OpCopy && p.Op != OpMove && p.Op != OpZip {
		return fmt.Errorf("fileedit: this operation cannot run in the background, not %s", p.Op)
	}
	return nil
}

func buildFilesJobArgs(p JobParams) []string {
	args := []string{"--op", p.Op, "--path", p.Path, "--worlds-root", p.WorldsRoot}
	// Expected hashes may travel in argv; file content uses the environment channel.
	switch p.Op {
	case OpWrite, OpPaperGlobalPatch:
		sum := digest(p.Content)
		if p.SourceURL != "" {
			sum = p.UploadSHA256
			args = append(args, "--source-url", p.SourceURL, "--size", strconv.FormatInt(p.UploadSize, 10))
		}
		args = append(args, "--sha256", sum)
		if p.Expect != "" {
			args = append(args, "--expect-sha256", p.Expect)
		}
		if p.CreateOnly {
			args = append(args, "--create-only")
		}
	case OpSearch:
		args = append(args, "--query", p.Query)
	case OpLogTail:
		if p.Cursor != "" {
			args = append(args, "--cursor", p.Cursor)
		}
	case OpCopy, OpMove, OpZip:
		args = append(args, "--to", p.To)
		for _, name := range p.Paths {
			args = append(args, "--select", name)
		}
		if p.Overwrite {
			args = append(args, "--overwrite")
		}
	case OpSweep:
		for _, dir := range p.Paths {
			args = append(args, "--select", dir)
		}
	case OpRename:
		args = append(args, "--to", p.To)
	case OpUpload:
		// Only the upload token is secret and goes in the environment, unlike URL, size and digest.
		args = append(args, "--source-url", p.SourceURL,
			"--size", strconv.FormatInt(p.UploadSize, 10), "--sha256", p.UploadSHA256)
		if p.Overwrite {
			args = append(args, "--overwrite")
		}
	case OpUnzip:
		if p.Overwrite {
			args = append(args, "--overwrite")
		}
	}
	if p.StorageLeft != nil {
		args = append(args, "--storage-left", strconv.FormatInt(*p.StorageLeft, 10),
			"--storage-sampled-at", p.StorageSampledAt.Format(time.RFC3339Nano))
	}
	if mutates(p.Op) {
		args = append(args, "--op-id", p.OpID)
	}
	for _, name := range p.Abandoned {
		args = append(args, "--abandoned", name)
	}
	return args
}

func buildFilesJobEnv(p JobParams) []corev1.EnvVar {
	// Split base64 content across environment variables; write content and upload or browser tokens appear only in Jobs that need them.
	switch p.Op {
	case OpWrite, OpPaperGlobalPatch:
		if p.SourceURL != "" {
			return []corev1.EnvVar{{Name: UploadTokenEnv, Value: p.UploadToken}}
		}
		parts := splitContent(p.Content)
		env := make([]corev1.EnvVar, 0, len(parts)+1)
		env = append(env, corev1.EnvVar{Name: ContentPartsEnv, Value: strconv.Itoa(len(parts))})
		for i, part := range parts {
			env = append(env, corev1.EnvVar{Name: contentPartEnv(i), Value: part})
		}
		return env
	case OpUpload:
		return []corev1.EnvVar{{Name: UploadTokenEnv, Value: p.UploadToken}}
	default:
		return nil
	}
}

func buildFilesContainer(p JobParams, limits corev1.ResourceList, readOnlyWorld bool) corev1.Container {
	container := corev1.Container{
		Name:    containerName,
		Image:   p.Image,
		Command: []string{felisBinaryPath, "files"},
		Args:    jobpod.LiteralArgs(buildFilesJobArgs(p)),
		Env:     buildFilesJobEnv(p),
		VolumeMounts: []corev1.VolumeMount{
			{Name: worldVolume, MountPath: p.WorldsRoot, ReadOnly: readOnlyWorld},
		},
		Resources: corev1.ResourceRequirements{Limits: limits, Requests: jobpod.Requests(limits, "10m", "64Mi")},
		SecurityContext: &corev1.SecurityContext{
			Privileged:               new(false),
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  filesCapabilities(p.Op),
			},
		},
	}
	if p.BrowserURL != "" {
		container.Args = []string{"--browse-url", p.BrowserURL, "--worlds-root", p.WorldsRoot}
		container.Env = []corev1.EnvVar{{Name: BrowserTokenEnv, Value: p.BrowserToken}}
		container.Resources.Requests = corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("32Mi"),
		}
	}
	return container
}

func FilesJob(p JobParams) (*batchv1.Job, error) {
	if err := validateFilesJobParams(&p); err != nil {
		return nil, err
	}
	limits, err := jobpod.Limits(cmp.Or(p.CPULimit, defaultCPULimit), cmp.Or(p.MemLimit, defaultMemLimit))
	if err != nil {
		return nil, fmt.Errorf("fileedit: %w", err)
	}
	deadline := int64(p.Deadline / time.Second)
	if deadline <= 0 {
		deadline = int64(defaultDeadline / time.Second)
	}
	ttl := int32(p.TTLAfterFinished / time.Second)
	if ttl <= 0 {
		ttl = int32(defaultTTL / time.Second)
	}
	// Mount read operations read-only so the kernel enforces their inability to alter the world.
	readOnlyWorld := !mutates(p.Op)
	volume := corev1.Volume{
		Name: worldVolume,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: p.WorldPVC,
				ReadOnly:  readOnlyWorld,
			},
		},
	}
	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		ActiveDeadlineSeconds:        new(deadline),
		NodeSelector:                 placement.NodeSelector(p.NodeName),
		Affinity:                     placement.ApprovedExecutionNodeAffinity(),
		ServiceAccountName:           p.ServiceAccount,
		AutomountServiceAccountToken: new(false),
		SecurityContext:              jobpod.SecurityContext(p.RunAsUser, p.RunAsGroup, p.FSGroup),
		Containers:                   []corev1.Container{buildFilesContainer(p, limits, readOnlyWorld)},
		Volumes:                      []corev1.Volume{volume},
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        FilesJobName(p.Server, p.OpID),
			Namespace:   p.Namespace,
			Labels:      filesLabels(p),
			Annotations: filesAnnotations(p),
		},
		Spec: batchv1.JobSpec{
			// Disable retries so a failed write is not repeated behind the caller's request.
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(deadline),
			TTLSecondsAfterFinished: new(ttl),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: filesLabels(p)},
				Spec:       podSpec,
			},
		},
	}, nil
}

// filesCapabilities lets root work with files of any owner; only operations that create files may give them away.
func filesCapabilities(op string) []corev1.Capability {
	switch op {
	case OpWrite, OpPaperGlobalPatch, OpMkdir, OpUpload, OpUnzip, OpCopy, OpMove, OpZip:
		return []corev1.Capability{"CHOWN", "DAC_OVERRIDE", "FOWNER"}
	case OpDelete, OpRename:
		return []corev1.Capability{"DAC_OVERRIDE", "FOWNER"}
	default:
		return []corev1.Capability{"DAC_OVERRIDE"}
	}
}

func filesAnnotations(p JobParams) map[string]string {
	if !p.Async && p.Op != OpDelete {
		return nil
	}
	return map[string]string{AnnotationPath: p.Path}
}
