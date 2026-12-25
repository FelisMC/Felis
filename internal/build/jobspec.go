package build

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LabelManagedBy is also the NetworkPolicy pod selector, so every build Pod falls under the egress lock.
const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelComponent = "app.kubernetes.io/component"
	LabelBuildID   = "felis.lolicon.best/build-id"

	managedByValue = "felis-build"
	componentValue = "image-build"
)

// Container names of the build Pod; the build-log streamer and the outcome reader use the same names.
const (
	ContainerGate     = "egress-gate"
	ContainerFetch    = "context-fetch"
	ContainerBuild    = "build"
	ContainerTrivy    = "trivy"
	ContainerSBOM     = "sbom"
	ContainerScanGate = "scan-gate"
	ContainerPush     = "push"

	// The fetch container writes the extracted context here; the build container reads it read-only.
	contextVolume    = "context"
	contextMountPath = "/context"

	// The image tarball goes from the build container to trivy to push.
	imageVolume    = "image"
	imageMountPath = "/image"
	imageTarPath   = imageMountPath + "/image.tar"

	// BuildKit unpacks here; the volume its image declares would escape the Pod's disk limit.
	stateVolume            = "buildkit"
	stateMountPath         = "/var/lib/buildkit"
	rootlessStateMountPath = "/home/user/.local/share/buildkit"

	// The build container never mounts reports, so a Dockerfile cannot write its own scan verdict.
	reportsVolume    = "reports"
	reportsMountPath = "/reports"
	trivyReportPath  = reportsMountPath + "/trivy.json"
	sbomPath         = reportsMountPath + "/sbom.cdx.json"

	// trivyCacheVolume holds Trivy's databases for the life of the Pod.
	trivyCacheVolume    = "trivy-cache"
	trivyCacheMountPath = "/trivy-cache"
)

var reportsSizeLimit = resource.MustParse("512Mi")

var imageSizeLimit = resource.MustParse("10Gi")

// contextSizeLimit bounds the extracted, attacker-controlled context; the compressed upload is capped at 1 GiB.
var contextSizeLimit = resource.MustParse("4Gi")

// The build container's disk limit determines the Pod cap; Trivy also needs room for unpacked databases and downloads.
var (
	gateDisk         = diskBounds{request: resource.MustParse("16Mi"), limit: resource.MustParse("64Mi")}
	fetchDisk        = diskBounds{request: resource.MustParse("64Mi"), limit: resource.MustParse("256Mi")}
	buildDiskRequest = resource.MustParse("1Gi")
	trivyDisk        = diskBounds{request: resource.MustParse("3Gi"), limit: resource.MustParse("8Gi")}
	sbomDisk         = diskBounds{request: resource.MustParse("16Mi"), limit: resource.MustParse("256Mi")}
	scanGateDisk     = diskBounds{request: resource.MustParse("16Mi"), limit: resource.MustParse("64Mi")}
	pushDisk         = diskBounds{request: resource.MustParse("16Mi"), limit: resource.MustParse("256Mi")}
)

type diskBounds struct{ request, limit resource.Quantity }

// buildJobTTL keeps a finished Job, whose Pod log is the failure-triage surface, for a week; Sync tolerates a vanished Job.
const buildJobTTL = 7 * 24 * time.Hour

type JobParams struct {
	BuildID    string
	ImageRef   string
	ContextRef string
	// ContextDigest, when set, makes the fetch container refuse a context with a different sha256.
	ContextDigest     string
	Namespace         string
	ServiceAccount    string
	RegistryURL       string
	FelisImage        string
	TrivyDBRepository string
	// Empty TrivyJavaDBRepository keeps Trivy's default, which the egress lock denies, so an image with jars fails the scan.
	TrivyJavaDBRepository string
	BuildKitImage         string // the rootless variant unless UserNamespaces is set
	TrivyImage            string
	// ScanFailOn, ScanFailUnfixed and ScanAccept are the scan-gate policy; empty ScanFailOn applies DefaultScanFailOn.
	ScanFailOn      []string
	ScanFailUnfixed bool
	ScanAccept      []string
	Deadline        time.Duration
	CPULimit        string
	MemLimit        string
	DiskLimit       string // build container ephemeral storage and the pod cap; empty applies defaultDiskLimit
	UserNamespaces  bool   // hostUsers: false; needs idmapped mounts
	RuntimeClass    string
	NodeSelector    map[string]string
	Tolerations     []corev1.Toleration
	PushSecretName  string
}

func BuildJobName(buildID string) string        { return "build-" + buildID }
func BuildPushSecretName(buildID string) string { return "build-push-" + buildID }

func buildLabels(p JobParams) map[string]string {
	return map[string]string{
		LabelManagedBy: managedByValue,
		LabelComponent: componentValue,
		LabelBuildID:   p.BuildID,
	}
}

func buildSecurityContexts() (base, gate, push *corev1.SecurityContext) {
	base = &corev1.SecurityContext{
		Privileged:               new(false),
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	gate = base.DeepCopy()
	gate.ReadOnlyRootFilesystem = new(true)
	gate.RunAsNonRoot = new(true)
	gate.RunAsUser = new(int64(nonRootUID))

	push = base.DeepCopy()
	push.ReadOnlyRootFilesystem = new(true)
	return base, gate, push
}

// buildKitSecurityContext grants what BuildKit needs to nest containers; the chart's felis-build-pods policy admits exactly these two shapes.
func buildKitSecurityContext(userNamespaces bool) *corev1.SecurityContext {
	if userNamespaces {
		// Privileged reaches only the Pod's own user namespace.
		return &corev1.SecurityContext{Privileged: new(true)}
	}
	return &corev1.SecurityContext{
		Privileged:   new(false),
		RunAsNonRoot: new(true),
		RunAsUser:    new(int64(rootlessUID)),
		RunAsGroup:   new(int64(rootlessUID)),
		// newuidmap and newgidmap raise these two to map the build's own user namespace.
		AllowPrivilegeEscalation: new(true),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
			Add:  []corev1.Capability{"SETUID", "SETGID"},
		},
		SeccompProfile:  &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
		AppArmorProfile: &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined},
	}
}

func emptyDirVolume(name string, size resource.Quantity) corev1.Volume {
	return corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(size)},
		},
	}
}

func buildGateContainer(p JobParams, gateSec *corev1.SecurityContext) corev1.Container {
	// A new pod's NetworkPolicy is programmed asynchronously (~0.7 s on k3s); the gate blocks until a denied destination stops answering.
	return corev1.Container{
		Name:  ContainerGate,
		Image: p.FelisImage,
		Args:  []string{"egress-gate"},
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:              resource.MustParse("100m"),
				corev1.ResourceMemory:           resource.MustParse("64Mi"),
				corev1.ResourceEphemeralStorage: gateDisk.limit,
			},
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:              resource.MustParse("10m"),
				corev1.ResourceMemory:           resource.MustParse("16Mi"),
				corev1.ResourceEphemeralStorage: gateDisk.request,
			},
		},
		SecurityContext: gateSec,
		// A failed step's last log lines become the build error recorded by Sync.
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

func buildFetchContainer(p JobParams, limits corev1.ResourceList, gateSec *corev1.SecurityContext) corev1.Container {
	tokenEnv := corev1.EnvVar{
		Name: "FELIS_SERVICE_TOKEN",
		ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: naming.BuildTokenSecretName},
			Key:                  naming.ServiceTokenSecretKey,
		}},
	}
	return corev1.Container{
		Name:  ContainerFetch,
		Image: p.FelisImage,
		Args:  fetchArgs(p),
		// Only this container gets the context-read token; the build container runs the untrusted Dockerfile.
		Env:                      []corev1.EnvVar{tokenEnv},
		VolumeMounts:             []corev1.VolumeMount{{Name: contextVolume, MountPath: contextMountPath}},
		Resources:                withDisk(limits, fetchDisk),
		SecurityContext:          gateSec,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

// buildKitLauncher writes the daemon config, which buildkitd reads only from a file, and runs the image's one-shot daemon script.
const buildKitLauncher = `printf '%s' "$BUILDKITD_CONFIG" >/tmp/buildkitd.toml && exec buildctl-daemonless.sh "$@"`

func buildBuildKitContainer(p JobParams, limits corev1.ResourceList, disk diskBounds) corev1.Container {
	stateMount, daemonFlags := stateMountPath, "--config=/tmp/buildkitd.toml"
	if !p.UserNamespaces {
		stateMount = rootlessStateMountPath
		// Without a user namespace the runtime masks parts of /proc, so RUN steps cannot mount their own.
		daemonFlags += " --oci-worker-no-process-sandbox"
	}
	return corev1.Container{
		Name:    ContainerBuild,
		Image:   p.BuildKitImage,
		Command: []string{"sh", "-c", buildKitLauncher, "sh"},
		Args: []string{
			"build",
			"--progress", "plain",
			"--frontend", "dockerfile.v0",
			// An empty cmdline makes the built-in frontend ignore "# syntax=" lines, whose image the egress lock denies.
			"--opt", "cmdline=",
			"--local", "context=" + contextMountPath,
			"--local", "dockerfile=" + contextMountPath,
			// name= only labels the image inside the tarball; the push container publishes it.
			"--output", "type=docker,name=" + p.ImageRef + ",dest=" + imageTarPath,
		},
		Env: []corev1.EnvVar{
			// The in-cluster registry serves plain HTTP; without this, FROM a platform image fails.
			{Name: "BUILDKITD_CONFIG", Value: fmt.Sprintf("[registry.%q]\nhttp = true\n", registryHost(p.RegistryURL))},
			{Name: "BUILDKITD_FLAGS", Value: daemonFlags},
			{Name: "BUILDCTL_CONNECT_RETRIES_MAX", Value: "60"},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: contextVolume, MountPath: contextMountPath, ReadOnly: true},
			{Name: imageVolume, MountPath: imageMountPath},
			{Name: stateVolume, MountPath: stateMount},
		},
		Resources:                withDisk(limits, disk),
		SecurityContext:          buildKitSecurityContext(p.UserNamespaces),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

func buildScanContainers(p JobParams, limits corev1.ResourceList, baseSec, gateSec *corev1.SecurityContext) []corev1.Container {
	// The full report (no severity filter) is also the SBOM source; trivy exits 0 on findings and scan-gate applies the policy.
	trivyArgs := []string{"image", "--input", imageTarPath, "--format", "json", "--output", trivyReportPath,
		"--cache-dir", trivyCacheMountPath, "--no-progress", "--insecure"}
	// The default DB source is denied by the build egress lock, so an install must mirror the DB; the scan fails closed otherwise.
	if p.TrivyDBRepository != "" {
		trivyArgs = append(trivyArgs, "--db-repository", p.TrivyDBRepository)
	}
	if p.TrivyJavaDBRepository != "" {
		trivyArgs = append(trivyArgs, "--java-db-repository", p.TrivyJavaDBRepository)
	}
	reportsMount := corev1.VolumeMount{Name: reportsVolume, MountPath: reportsMountPath}
	trivy := corev1.Container{
		Name:  ContainerTrivy,
		Image: p.TrivyImage,
		Args:  trivyArgs,
		VolumeMounts: []corev1.VolumeMount{
			{Name: imageVolume, MountPath: imageMountPath, ReadOnly: true},
			{Name: trivyCacheVolume, MountPath: trivyCacheMountPath},
			reportsMount,
		},
		Resources:                withDisk(limits, trivyDisk),
		SecurityContext:          baseSec,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
	sbom := corev1.Container{
		Name:                     ContainerSBOM,
		Image:                    p.TrivyImage,
		Args:                     []string{"convert", "--format", "cyclonedx", "--output", sbomPath, trivyReportPath},
		VolumeMounts:             []corev1.VolumeMount{reportsMount},
		Resources:                withDisk(limits, sbomDisk),
		SecurityContext:          baseSec,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
	failOn := p.ScanFailOn
	if len(failOn) == 0 {
		failOn = DefaultScanFailOn
	}
	gateArgs := []string{"scan-gate", "--report=" + trivyReportPath, "--sbom=" + sbomPath, "--fail-on=" + strings.Join(failOn, ",")}
	if p.ScanFailUnfixed {
		gateArgs = append(gateArgs, "--fail-unfixed")
	}
	if len(p.ScanAccept) > 0 {
		gateArgs = append(gateArgs, "--accept="+strings.Join(p.ScanAccept, ","))
	}
	// scan-gate writes its own verdict to the termination log, so no log-tail fallback.
	scanGate := corev1.Container{
		Name:            ContainerScanGate,
		Image:           p.FelisImage,
		Args:            gateArgs,
		VolumeMounts:    []corev1.VolumeMount{{Name: reportsVolume, MountPath: reportsMountPath, ReadOnly: true}},
		Resources:       withDisk(limits, scanGateDisk),
		SecurityContext: gateSec,
	}
	return []corev1.Container{trivy, sbom, scanGate}
}

func buildPushContainer(p JobParams, limits corev1.ResourceList, pushSec *corev1.SecurityContext) corev1.Container {
	pushSecret := p.PushSecretName
	if pushSecret == "" {
		pushSecret = naming.RegistryPushSecretName
	}
	secretEnv := func(name, key string) corev1.EnvVar {
		return corev1.EnvVar{
			Name: name,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: pushSecret},
				Key:                  key,
			}},
		}
	}
	return corev1.Container{
		Name:  ContainerPush,
		Image: p.FelisImage,
		Args:  []string{"push-image", "--tar=" + imageTarPath, "--ref=" + p.ImageRef, "--scheme=http"},
		Env: []corev1.EnvVar{
			secretEnv("FELIS_REGISTRY_USERNAME", naming.RegistryPushUsernameKey),
			secretEnv("FELIS_REGISTRY_PASSWORD", naming.RegistryPushPasswordKey),
		},
		VolumeMounts:             []corev1.VolumeMount{{Name: imageVolume, MountPath: imageMountPath, ReadOnly: true}},
		Resources:                withDisk(limits, pushDisk),
		SecurityContext:          pushSec,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
}

// Publish only after scanning passes; registry credentials belong exclusively to the push container.
func BuildJob(p JobParams) (*batchv1.Job, error) {
	limits, err := jobpod.Limits(cmp.Or(p.CPULimit, defaultCPULimit), cmp.Or(p.MemLimit, defaultMemLimit))
	if err != nil {
		return nil, fmt.Errorf("build: %w", err)
	}
	diskCap := p.DiskLimit
	if diskCap == "" {
		diskCap = defaultDiskLimit
	}
	diskLimit, err := resource.ParseQuantity(diskCap)
	if err != nil {
		return nil, fmt.Errorf("build: invalid disk limit %q: %w", diskCap, err)
	}
	diskRequest := buildDiskRequest.DeepCopy()
	if diskLimit.Cmp(diskRequest) < 0 {
		diskRequest = diskLimit.DeepCopy()
	}
	if p.FelisImage == "" {
		return nil, fmt.Errorf("build: FelisImage is required: the push container runs it")
	}
	deadline := int64(p.Deadline / time.Second)
	if deadline <= 0 {
		deadline = int64(defaultDeadline / time.Second)
	}

	sec, gateSec, pushSec := buildSecurityContexts()
	initContainers := []corev1.Container{
		buildGateContainer(p, gateSec),
		buildFetchContainer(p, limits, gateSec),
		buildBuildKitContainer(p, limits, diskBounds{request: diskRequest, limit: diskLimit}),
	}
	initContainers = append(initContainers, buildScanContainers(p, limits, sec, gateSec)...)

	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		ServiceAccountName:           p.ServiceAccount,
		AutomountServiceAccountToken: new(false),
		SecurityContext: &corev1.PodSecurityContext{
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		InitContainers: initContainers,
		Containers:     []corev1.Container{buildPushContainer(p, limits, pushSec)},
		Volumes: []corev1.Volume{
			emptyDirVolume(contextVolume, contextSizeLimit),
			emptyDirVolume(stateVolume, diskLimit),
			emptyDirVolume(imageVolume, imageSizeLimit),
			emptyDirVolume(reportsVolume, reportsSizeLimit),
			emptyDirVolume(trivyCacheVolume, trivyDisk.limit),
		},
	}
	placePod(&podSpec, p.NodeSelector, p.Tolerations)
	if p.UserNamespaces {
		podSpec.HostUsers = new(false)
	}
	if p.RuntimeClass != "" {
		podSpec.RuntimeClassName = new(p.RuntimeClass)
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BuildJobName(p.BuildID),
			Namespace: p.Namespace,
			Labels:    buildLabels(p),
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(deadline),
			TTLSecondsAfterFinished: new(int32(buildJobTTL / time.Second)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: buildLabels(p)},
				Spec:       podSpec,
			},
		},
	}, nil
}

const (
	nonRootUID  = 65532 // the distroless nonroot user of the platform image
	rootlessUID = 1000  // the user of the rootless BuildKit image
)

// placePod runs the Pod on the control plane unless the config selects other nodes.
func placePod(spec *corev1.PodSpec, selector map[string]string, tolerations []corev1.Toleration) {
	if len(selector) > 0 {
		spec.NodeSelector = maps.Clone(selector)
	} else {
		spec.Affinity = placement.ControlPlaneNodeAffinity()
	}
	spec.Tolerations = slices.Clone(tolerations)
}

func withDisk(limits corev1.ResourceList, d diskBounds) corev1.ResourceRequirements {
	lim := limits.DeepCopy()
	lim[corev1.ResourceEphemeralStorage] = d.limit
	req := jobpod.Requests(limits, "250m", "512Mi")
	req[corev1.ResourceEphemeralStorage] = d.request
	return corev1.ResourceRequirements{Limits: lim, Requests: req}
}

func fetchArgs(p JobParams) []string {
	args := []string{"fetch-context", "--url=" + p.ContextRef, "--out=" + contextMountPath}
	if p.ContextDigest != "" {
		args = append(args, "--sha256="+p.ContextDigest)
	}
	return args
}

func ClusterDNSPeer() networkingv1.NetworkPolicyPeer {
	return networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"},
		},
		PodSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"k8s-app": "kube-dns"},
		},
	}
}
