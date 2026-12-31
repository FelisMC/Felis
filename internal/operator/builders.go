package operator

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/software"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Inject envServiceToken only into the setup-owned login system pod, sourced from a Secret.
const envServiceToken = "FELIS_SERVICE_TOKEN"

// envForwardingSecret goes to all backends because modern-forwarding mode is proxy-wide.
const envForwardingSecret = "FELIS_FORWARDING_SECRET"

const (
	GamePort int32 = 25565

	DefaultRconPort int32 = 25575

	containerName  = "minecraft"
	dataVolumeName = "world"
	dataMountPath  = "/data"

	felisBinaryPath = "/usr/local/bin/felis"

	ManagedByValue = "felis-operator"
	ComponentValue = "server"

	defaultGraceSeconds int64  = 300
	defaultStorageSize  string = v1alpha1.DefaultWorldStorageSize
)

// selectorFor contains only immutable server identity labels.
func selectorFor(server *v1alpha1.MinecraftServer) map[string]string {
	return map[string]string{v1alpha1.LabelServer: server.Name}
}

// gamePodSelector leaves out backup and file Jobs, whose Pods also carry the server label.
func gamePodSelector(server *v1alpha1.MinecraftServer) map[string]string {
	return map[string]string{v1alpha1.LabelServer: server.Name, v1alpha1.LabelComponent: ComponentValue}
}

func labelsFor(server *v1alpha1.MinecraftServer) map[string]string {
	return map[string]string{
		v1alpha1.LabelServer:    server.Name,
		v1alpha1.LabelManagedBy: ManagedByValue,
		v1alpha1.LabelComponent: ComponentValue,
	}
}

// podLabelsFor adds the setup-owned role only to the template; changing the StatefulSet selector is forbidden.
func podLabelsFor(server *v1alpha1.MinecraftServer) map[string]string {
	l := labelsFor(server)
	if role := server.Labels[v1alpha1.LabelSystemRole]; role != "" {
		l[v1alpha1.LabelSystemRole] = role
	}
	if server.IsProgram() {
		l[v1alpha1.LabelProgram] = "true"
		if server.Spec.Program.OpenToServers {
			l[v1alpha1.LabelOpenToServers] = "true"
		}
	}
	return l
}

func headlessServiceName(name string) string { return name + "-hl" }

func rconPort(server *v1alpha1.MinecraftServer) int32 {
	if server.Spec.Rcon.Port > 0 {
		return server.Spec.Rcon.Port
	}
	return DefaultRconPort
}

func graceSeconds(server *v1alpha1.MinecraftServer) int64 {
	if server.Spec.Lifecycle.TerminationGracePeriodSeconds > 0 {
		return server.Spec.Lifecycle.TerminationGracePeriodSeconds
	}
	if server.IsProgram() {
		return programGraceSeconds
	}
	return defaultGraceSeconds
}

// rconAddress prefers the pod's own address over the Service.
func rconAddress(server *v1alpha1.MinecraftServer, pod *corev1.Pod) string {
	host := fmt.Sprintf("%s.%s.svc.cluster.local", server.Name, server.Namespace)
	if pod != nil && pod.Status.PodIP != "" {
		host = pod.Status.PodIP
	}
	return net.JoinHostPort(host, strconv.Itoa(int(rconPort(server))))
}

func buildHeadlessService(server *v1alpha1.MinecraftServer) *corev1.Service {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      headlessServiceName(server.Name),
			Namespace: server.Namespace,
			Labels:    labelsFor(server),
		},
		Spec: corev1.ServiceSpec{
			ClusterIP: corev1.ClusterIPNone,
			Selector:  gamePodSelector(server),
			Ports:     servicePorts(server),
		},
	}
	return svc
}

func buildClientService(server *v1alpha1.MinecraftServer) *corev1.Service {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      server.Name,
			Namespace: server.Namespace,
			Labels:    labelsFor(server),
		},
		Spec: corev1.ServiceSpec{
			Selector: gamePodSelector(server),
			Ports:    append(servicePorts(server), extraServicePorts(server)...),
		},
	}
	if server.IsProgram() {
		// Without an address of its own, the name leads to every port the program listens on.
		svc.Spec.ClusterIP, svc.Spec.Ports = corev1.ClusterIPNone, nil
	}
	return svc
}

// extraServicePorts lets a program reach the extra ports under the server's name.
func extraServicePorts(server *v1alpha1.MinecraftServer) []corev1.ServicePort {
	if v1alpha1.ValidateExtraPorts(server.Spec) != nil {
		return nil
	}
	ports := make([]corev1.ServicePort, 0, len(server.Spec.ExtraPorts))
	for _, extra := range server.Spec.ExtraPorts {
		ports = append(ports, corev1.ServicePort{
			Name:       extraPortName(extra),
			Port:       extra.Port,
			TargetPort: intstr.FromInt32(extra.Port),
			Protocol:   extra.Protocol,
		})
	}
	return ports
}

func servicePorts(server *v1alpha1.MinecraftServer) []corev1.ServicePort {
	ports := []corev1.ServicePort{{
		Name:       "game",
		Port:       GamePort,
		TargetPort: intstr.FromInt32(GamePort),
		Protocol:   corev1.ProtocolTCP,
	}}
	if server.Spec.Rcon.Enabled {
		p := rconPort(server)
		ports = append(ports, corev1.ServicePort{
			Name:       "rcon",
			Port:       p,
			TargetPort: intstr.FromInt32(p),
			Protocol:   corev1.ProtocolTCP,
		})
	}
	return ports
}

// readinessProbe uses the declared HTTP health endpoint when present, otherwise TCP on the game port.
func readinessProbe(server *v1alpha1.MinecraftServer) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:        healthHandler(server),
		InitialDelaySeconds: 20,
		PeriodSeconds:       10,
		FailureThreshold:    6,
	}
}

// startupProbe outlasts any selectable start time limit, so only the operator restarts a slow start and saving a new limit keeps the pod.
func startupProbe(server *v1alpha1.MinecraftServer) *corev1.Probe {
	const period = 10
	budget := max(startupTimeout(server), time.Duration(v1alpha1.MaxStartTimeoutSeconds)*time.Second) + autoRestartBaseBackoff
	return &corev1.Probe{
		ProbeHandler:     healthHandler(server),
		PeriodSeconds:    period,
		FailureThreshold: int32((budget+period*time.Second-1)/(period*time.Second)) + 1,
	}
}

func livenessProbe(server *v1alpha1.MinecraftServer) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:     healthHandler(server),
		PeriodSeconds:    20,
		TimeoutSeconds:   5,
		FailureThreshold: 6,
	}
}

func healthHandler(server *v1alpha1.MinecraftServer) corev1.ProbeHandler {
	if hp := server.Spec.Startup.HealthHTTPPort; hp > 0 {
		path := server.Spec.Startup.HealthHTTPPath
		if path == "" {
			path = "/healthz"
		}
		return corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(hp)}}
	}
	return corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(GamePort)}}
}

var errNoFelisImage = errors.New("the operator has no FELIS_IMAGE, so the egress gate cannot be added to the game pod")

type podOptions struct {
	FelisImage string
	GateProbe  string
	// ArtifactCache empty downloads directly from upstream.
	ArtifactCache string
}

// buildStatefulSet supplies shutdown grace; the reconciler flushes over RCON before scaling down.
func buildStatefulSet(server *v1alpha1.MinecraftServer, replicas int32, o podOptions) (*appsv1.StatefulSet, error) {
	felisImage := o.FelisImage
	if felisImage == "" {
		return nil, errNoFelisImage
	}
	storageSize := server.Spec.Storage.Size
	if storageSize == "" {
		storageSize = defaultStorageSize
	}
	storageQty, err := resource.ParseQuantity(storageSize)
	if err != nil {
		return nil, fmt.Errorf("invalid storage size %q: %w", storageSize, err)
	}

	container := corev1.Container{
		Name:      containerName,
		Image:     server.Spec.Image,
		Stdin:     true,
		Resources: gameResources(server.Spec.Resources),
		Env:       buildEnv(server),
		Ports: []corev1.ContainerPort{
			{Name: "game", ContainerPort: GamePort, Protocol: corev1.ProtocolTCP},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: dataVolumeName, MountPath: dataMountPath},
		},
		ReadinessProbe:           readinessProbe(server),
		StartupProbe:             startupProbe(server),
		LivenessProbe:            livenessProbe(server),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		// The root filesystem remains writable because arbitrary server images may unpack runtimes or temporary files outside /data.
		SecurityContext: hardenedContainerSecurityContext(false),
	}
	if hp := server.Spec.Startup.HealthHTTPPort; hp > 0 {
		container.Ports = append(container.Ports, corev1.ContainerPort{
			Name: "health", ContainerPort: hp, Protocol: corev1.ProtocolTCP,
		})
	}
	if len(server.Spec.Args) > 0 {
		container.Args = jobpod.LiteralArgs(server.Spec.Args)
	}
	if server.Spec.Rcon.Enabled {
		container.Ports = append(container.Ports, corev1.ContainerPort{
			Name: "rcon", ContainerPort: rconPort(server), Protocol: corev1.ProtocolTCP,
		})
	}

	// Prepare volume ownership before forwarding config, then wait for egress policy before executing the server image.
	initContainers := []corev1.Container{prepareDataInitContainer(felisImage)}
	if server.Labels[v1alpha1.LabelSystemRole] != naming.SystemLoginServer {
		initContainers = append(initContainers, forwardingInitContainer(felisImage, server))
		if server.Labels[v1alpha1.LabelSystemRole] == naming.SystemLobbyServer {
			container.Env = append(container.Env, corev1.EnvVar{Name: "FELIS_MANAGED_FORWARDING", Value: "true"})
		}
	}
	initContainers = append(initContainers, egressGateInitContainer(felisImage, o.GateProbe))

	grace := graceSeconds(server)
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: dataVolumeName},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: storageQty},
			},
		},
	}
	if sc := server.Spec.Storage.StorageClassName; sc != "" {
		pvc.Spec.StorageClassName = &sc
	}

	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      server.Name,
			Namespace: server.Namespace,
			Labels:    labelsFor(server),
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas:    &replicas,
			ServiceName: headlessServiceName(server.Name),
			Selector:    &metav1.LabelSelector{MatchLabels: selectorFor(server)},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabelsFor(server)},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: &grace,
					Affinity:                      placement.ApprovedExecutionNodeAffinity(),
					InitContainers:                initContainers,
					Containers:                    []corev1.Container{container},
					// Disable service-account token automount because game plugins must not authenticate to Kubernetes.
					AutomountServiceAccountToken: new(false),
					SecurityContext:              gamePodSecurityContext(),
				},
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{pvc},
			// Retain world claims after StatefulSet deletion; only the reaper removes archived world volumes.
			PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
				WhenDeleted: appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
				WhenScaled:  appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
			},
		},
	}
	if server.Spec.Storage.ClaimName != "" {
		sts.Spec.VolumeClaimTemplates = nil
		sts.Spec.Template.Spec.Volumes = append(sts.Spec.Template.Spec.Volumes, corev1.Volume{Name: dataVolumeName, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: server.WorldPVC()}}})
	}
	if server.Spec.NodeName != "" {
		sts.Spec.Template.Spec.NodeSelector = map[string]string{placement.LabelIdentity: server.Spec.NodeName}
	}
	if server.Spec.Software != nil {
		if err := applySoftware(&sts.Spec.Template.Spec, server, o); err != nil {
			return nil, err
		}
	}
	if server.IsProgram() {
		if err := applyProgram(&sts.Spec.Template.Spec, server, o); err != nil {
			return nil, err
		}
	}
	return sts, nil
}

const (
	felisBinVolume = "felis-bin"
	felisBinDir    = "/felis/bin"
	felisBinCopy   = felisBinDir + "/felis"
	installTmp     = "install-tmp"
	envSoftware    = "FELIS_SOFTWARE"
	envWorldSeed   = "FELIS_WORLD_SEED"
	envArtifacts   = "FELIS_ARTIFACT_CACHE"
)

func SoftwareJSON(s *v1alpha1.SoftwareSpec) (string, error) {
	b, err := json.Marshal(software.Spec{
		Type:             software.Type(s.Type),
		MinecraftVersion: s.MinecraftVersion,
		Build:            s.Build,
		Java:             int(s.Java),
		Jar:              s.Jar,
		Forwarding:       s.Forwarding,
	})
	return string(b), err
}

// applySoftware runs install after the egress gate with server resources but without RCON or forwarding credentials.
func applySoftware(pod *corev1.PodSpec, server *v1alpha1.MinecraftServer, o podOptions) error {
	if o.FelisImage == "" {
		return fmt.Errorf("server %s runs server software from the runtime image, which needs the felis image (FELIS_IMAGE) for its install steps", server.Name)
	}
	spec, err := SoftwareJSON(server.Spec.Software)
	if err != nil {
		return err
	}
	spec = jobpod.Literal(spec)
	pod.Volumes = append(pod.Volumes,
		corev1.Volume{Name: felisBinVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(resource.MustParse("256Mi"))}}},
		corev1.Volume{Name: installTmp, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(resource.MustParse("2Gi"))}}},
	)
	binRO := corev1.VolumeMount{Name: felisBinVolume, MountPath: felisBinDir, ReadOnly: true}
	data := corev1.VolumeMount{Name: dataVolumeName, MountPath: dataMountPath}
	limits := server.Spec.Resources.Limits

	installSelf := corev1.Container{
		Name:                     "install-self",
		Image:                    o.FelisImage,
		Command:                  []string{felisBinaryPath, "install-self", "--to", felisBinDir},
		VolumeMounts:             []corev1.VolumeMount{{Name: felisBinVolume, MountPath: felisBinDir}},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Resources:                initContainerResources(),
		SecurityContext:          hardenedContainerSecurityContext(true),
	}
	install := corev1.Container{
		Name:    "install-server",
		Image:   server.Spec.Image,
		Command: []string{felisBinCopy, "install-server", "--data", dataMountPath},
		Env: []corev1.EnvVar{
			{Name: envSoftware, Value: spec},
			{Name: envArtifacts, Value: o.ArtifactCache},
			{Name: "HOME", Value: "/tmp"},
		},
		WorkingDir:               dataMountPath,
		VolumeMounts:             []corev1.VolumeMount{data, binRO, {Name: installTmp, MountPath: "/tmp"}},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		// A pod keeps the largest request of its init containers reserved, also while its game is hibernated.
		Resources:       corev1.ResourceRequirements{Limits: limits, Requests: jobpod.Requests(limits, frozenCPU, frozenMemory)},
		SecurityContext: hardenedContainerSecurityContext(true),
	}
	forwarding := forwardingInitContainer(o.FelisImage, server)
	forwarding.Env = append(forwarding.Env, corev1.EnvVar{Name: envSoftware, Value: spec})

	var inits []corev1.Container
	inits = append(inits, installSelf)
	for _, c := range pod.InitContainers {
		switch c.Name {
		case "prepare-data", "egress-gate":
			inits = append(inits, c)
		}
	}
	inits = append(inits, install, forwarding)
	pod.InitContainers = inits

	main := &pod.Containers[0]
	main.Command = []string{felisBinCopy, "launch", "--data", dataMountPath, "--"}
	main.WorkingDir = dataMountPath
	main.Env = append(main.Env, corev1.EnvVar{Name: envSoftware, Value: spec})
	if seed := server.Spec.WorldSeed; seed != "" {
		main.Env = append(main.Env, corev1.EnvVar{Name: envWorldSeed, Value: jobpod.Literal(seed)})
	}
	if hibernates(server) {
		main.Env = append(main.Env, corev1.EnvVar{Name: envHibernate, Value: "1"})
		// A frozen process cannot answer the kubelet, so the operator's RCON checks stand in for the liveness probe.
		main.LivenessProbe = nil
	}
	if software.HangsOnStop(server.Spec.Software.MinecraftVersion) {
		quit := &corev1.ExecAction{Command: []string{felisBinCopy, "quit-game"}}
		main.Lifecycle = &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Exec: quit}}
	}
	main.VolumeMounts = append(main.VolumeMounts, binRO)
	return nil
}

// gameScratchLimit bounds what a game writes outside its volume, which no disk quota counts.
const gameScratchLimit = "5Gi"

// gameResources asks for a small CPU share when only a limit is set, and bounds the files outside the volume.
func gameResources(spec corev1.ResourceRequirements) corev1.ResourceRequirements {
	out := *spec.DeepCopy()
	if out.Requests == nil {
		out.Requests = corev1.ResourceList{}
	}
	if out.Limits == nil {
		out.Limits = corev1.ResourceList{}
	}
	limit, limited := out.Limits[corev1.ResourceCPU]
	if _, asked := out.Requests[corev1.ResourceCPU]; limited && !asked {
		out.Requests[corev1.ResourceCPU] = limit
		if share := resource.MustParse("100m"); share.Cmp(limit) < 0 {
			out.Requests[corev1.ResourceCPU] = share
		}
	}
	_, asked := out.Requests[corev1.ResourceEphemeralStorage]
	if _, limited := out.Limits[corev1.ResourceEphemeralStorage]; !limited && !asked {
		out.Limits[corev1.ResourceEphemeralStorage] = resource.MustParse(gameScratchLimit)
		// Without a request of its own, the limit would be reserved on the node.
		out.Requests[corev1.ResourceEphemeralStorage] = resource.MustParse("0")
	}
	return out
}

func buildEnv(server *v1alpha1.MinecraftServer) []corev1.EnvVar {
	var env []corev1.EnvVar
	if mem := server.Spec.JavaMemory; mem != "" {
		env = append(env, corev1.EnvVar{Name: "JAVA_MEMORY", Value: mem})
	}
	if len(server.Spec.JavaFlags) > 0 {
		env = append(env, corev1.EnvVar{Name: "JAVA_FLAGS", Value: jobpod.Literal(strings.Join(server.Spec.JavaFlags, " "))})
	}
	for _, e := range server.Spec.Env {
		env = append(env, corev1.EnvVar{Name: e.Name, Value: jobpod.Literal(e.Value)})
	}
	if server.Spec.Rcon.Enabled && server.Spec.Rcon.SecretRef.Name != "" {
		env = append(env,
			corev1.EnvVar{Name: "RCON_PORT", Value: strconv.Itoa(int(rconPort(server)))},
			corev1.EnvVar{Name: "RCON_PASSWORD", ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: server.Spec.Rcon.SecretRef.Name},
					Key:                  server.Spec.Rcon.SecretRef.Key,
				},
			}},
		)
	}
	if isLoginSpace(server) {
		env = append(env, corev1.EnvVar{
			Name: envServiceToken,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: naming.LimboTokenSecretName},
					Key:                  naming.ServiceTokenSecretKey,
				},
			},
		})
	}
	if needsForwardingSecret(server) {
		env = append(env, forwardingSecretEnvVar())
	}
	return env
}

// isLoginSpace requires the setup-owned role label because a legacy user server may carry the reserved name.
func isLoginSpace(server *v1alpha1.MinecraftServer) bool {
	return server.Name == naming.SystemLoginServer && server.Labels[v1alpha1.LabelSystemRole] == naming.SystemLoginServer
}

func needsForwardingSecret(server *v1alpha1.MinecraftServer) bool {
	// The secret vouches for any player to every server, so a program never gets it.
	if server.IsProgram() || server.Labels[v1alpha1.LabelForwarding] == v1alpha1.ForwardingLegacy {
		return false
	}
	if server.Spec.Software != nil && server.Spec.Software.Forwarding != software.ForwardingVelocity {
		return false
	}
	return true
}

// forwardingSecretEnvVar is optional so non-modern-forwarding installs can start without a Secret.
func forwardingSecretEnvVar() corev1.EnvVar {
	return corev1.EnvVar{
		Name: envForwardingSecret,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: naming.ForwardingSecretName},
				Key:                  naming.ForwardingSecretKey,
				Optional:             new(true),
			},
		},
	}
}

// forwardingInitContainer merges Paper forwarding config as the game UID after prepare-data; Limbo handles its own format.
func forwardingInitContainer(felisImage string, server *v1alpha1.MinecraftServer) corev1.Container {
	var env []corev1.EnvVar
	// A custom jar may still read the forwarding config that managed software left, so this step gets the secret for it too.
	if server.Labels[v1alpha1.LabelForwarding] != v1alpha1.ForwardingLegacy {
		env = append(env, forwardingSecretEnvVar())
	}
	return corev1.Container{
		Name:    "init-forwarding",
		Image:   felisImage,
		Command: []string{felisBinaryPath, "init-forwarding"},
		Env:     env,
		VolumeMounts: []corev1.VolumeMount{
			{Name: dataVolumeName, MountPath: dataMountPath},
		},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Resources:                initContainerResources(),
		SecurityContext:          hardenedContainerSecurityContext(true),
	}
}

// egressGateWait bounds the policy-programming wait with margin for loaded nodes.
const egressGateWait = 30 * time.Second

// egressGateInitContainer always fails closed before executing untrusted server code.
func egressGateInitContainer(felisImage, gateProbe string, options ...string) corev1.Container {
	cmd := []string{
		felisBinaryPath, "egress-gate",
		"--wait", egressGateWait.String(),
		"--positive-probe", "kube-dns.kube-system.svc:53",
	}
	if gateProbe != "" {
		cmd = append(cmd, "--probe", gateProbe)
	}
	cmd = append(cmd, options...)
	return corev1.Container{
		Name:                     "egress-gate",
		Image:                    felisImage,
		Command:                  cmd,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Resources:                initContainerResources(),
		SecurityContext:          hardenedContainerSecurityContext(true),
	}
}

// prepareDataInitContainer needs CHOWN and DAC_OVERRIDE because hostPath ignores fsGroup and private directories require traversal rights.
func prepareDataInitContainer(felisImage string, options ...string) corev1.Container {
	return corev1.Container{
		Name:    "prepare-data",
		Image:   felisImage,
		Command: append([]string{felisBinaryPath, "init-volume", "--data", dataMountPath}, options...),
		VolumeMounts: []corev1.VolumeMount{
			{Name: dataVolumeName, MountPath: dataMountPath},
		},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Resources:                initContainerResources(),
		SecurityContext: &corev1.SecurityContext{
			RunAsUser:                new(int64(0)),
			RunAsGroup:               new(int64(0)),
			RunAsNonRoot:             new(false),
			Privileged:               new(false),
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  []corev1.Capability{"CHOWN", "DAC_OVERRIDE"},
			},
		},
	}
}

// gamePodSecurityContext enforces the game UID regardless of image USER; OnRootMismatch avoids repeated ownership walks.
func gamePodSecurityContext() *corev1.PodSecurityContext {
	onRootMismatch := corev1.FSGroupChangeOnRootMismatch
	return &corev1.PodSecurityContext{
		RunAsNonRoot:        new(true),
		RunAsUser:           new(naming.GameUID),
		RunAsGroup:          new(naming.GameGID),
		FSGroup:             new(naming.GameGID),
		FSGroupChangePolicy: &onRootMismatch,
		SeccompProfile:      &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// hardenedContainerSecurityContext drops capabilities and blocks privilege gain; read-only root applies to platform init containers.
func hardenedContainerSecurityContext(readOnlyRoot bool) *corev1.SecurityContext {
	sc := &corev1.SecurityContext{
		Privileged:               new(false),
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	if readOnlyRoot {
		sc.ReadOnlyRootFilesystem = new(true)
	}
	return sc
}

// Init containers cap memory but omit CPU limits so large ownership walks do not exhaust the startup budget.
func initContainerResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("32Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("128Mi"),
		},
	}
}
