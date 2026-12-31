package api

import (
	"context"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

// ServerInfo projects CRD lifecycle state; business ownership and quotas remain in Postgres.
type ServerInfo struct {
	UID             string `json:"-"`
	NodeName        string `json:"nodeName,omitempty"`
	Name            string `json:"name"`
	Subdomain       string `json:"subdomain"`
	Phase           string `json:"phase"`
	Ready           bool   `json:"ready"`
	AutostartPolicy string `json:"autostartPolicy,omitempty"`
	DesiredState    string `json:"desiredState,omitempty"`
	EndpointMode    string `json:"endpointMode,omitempty"`
	EndpointAddress string `json:"endpointAddress,omitempty"`
	PlayersOnline   int32  `json:"playersOnline"`
	PlayersMax      int32  `json:"playersMax"`
	DisplayName     string `json:"displayName,omitempty"`
	Image           string `json:"image,omitempty"`
	JavaMemory      string `json:"javaMemory,omitempty"`
	// Memory is the pod limit; JavaMemory is the heap derived from it.
	Memory      string `json:"memory,omitempty"`
	StorageSize string `json:"storageSize,omitempty"`
	CPU         string `json:"cpu,omitempty"`
	CPUMilli    *int64 `json:"cpuMilli,omitempty"`
	MemoryBytes *int64 `json:"memoryBytes,omitempty"`
	// RunningCPU and RunningMemory are the running Pod's limits while they differ from CPU and Memory.
	RunningCPU        string            `json:"runningCpu,omitempty"`
	RunningMemory     string            `json:"runningMemory,omitempty"`
	Disk              *ServerDiskUsage  `json:"disk,omitempty"`
	DiskFull          bool              `json:"diskFull,omitempty"`
	ExtraPorts        []ServerExtraPort `json:"extraPorts,omitempty"`
	ExtraPortsPending bool              `json:"extraPortsPending,omitempty"`
	// Entry is filled in for signed-in viewers; the cluster does not set it.
	Entry *ServerEntry `json:"entry,omitempty"`
	// IdleStopSeconds=0 disables idle shutdown.
	IdleStopSeconds int32 `json:"idleStopSeconds"`
	// IdleAction is hibernate or stop; the public projection leaves it out.
	IdleAction string `json:"idleAction,omitempty"`
	// Hibernation is set while the server's process is frozen, being frozen or waking.
	Hibernation *ServerHibernation `json:"hibernation,omitempty"`
	// PlayerCountUnknown suspends idle shutdown until RCON can read the count.
	PlayerCountUnknown bool `json:"playerCountUnknown,omitempty"`
	// LegacyForwarding enables player-identity forwarding in the handshake address.
	LegacyForwarding bool `json:"legacyForwarding,omitempty"`
	// StartGaveUp means no automatic retry remains; Failed without it may still be in restart backoff.
	AutoRestarts int32 `json:"autoRestarts,omitempty"`
	StartGaveUp  bool  `json:"startGaveUp,omitempty"`
	// ReaperExempt system servers cannot be released or deleted.
	ReaperExempt bool `json:"reaperExempt,omitempty"`
	// Retiring is joined from Postgres; the cluster does not set it.
	Retiring *RetireState `json:"retiring,omitempty"`
	// Tags are joined from Postgres for the owner and staff; the cluster does not set them.
	Tags []string `json:"tags,omitempty"`
	// Protected and AccessRole are joined from Postgres on external views.
	Protected  bool   `json:"protected,omitempty"`
	AccessRole string `json:"accessRole,omitempty"`
	// Resources stays off the wire and supplies unchanged values when patching the spec.
	Resources corev1.ResourceRequirements `json:"-"`
	CreatedAt time.Time                   `json:"-"`
	// Software is nil for a server image.
	Software *ServerSoftware `json:"software,omitempty"`
	// Program is nil for a game server.
	Program *v1alpha1.ProgramSpec `json:"program,omitempty"`
	Startup *StartupStatus        `json:"startup,omitempty"`
	// System servers always resume and restart, whatever these say.
	ResumeAfterHostRestart bool         `json:"resumeAfterHostRestart"`
	RestartOnCrash         bool         `json:"restartOnCrash"`
	MaxCrashRestarts       int32        `json:"maxCrashRestarts"`
	Notify                 ServerNotify `json:"notify"`
	StartTimeoutSeconds    int32        `json:"startTimeoutSeconds"`
	// RecentCrashes counts crashes in a row, the latest within the last hour.
	RecentCrashes int32      `json:"recentCrashes,omitempty"`
	LastCrash     *CrashInfo `json:"lastCrash,omitempty"`
	// AutoStop says why the platform stopped the server and clears on start.
	AutoStop *AutoStopInfo `json:"autoStop,omitempty"`
	// CrashStopped servers start only by their owner or an admin, never by a join.
	CrashStopped bool `json:"crashStopped,omitempty"`
	// StopsInSeconds is set while an announced stop can still be cancelled.
	StopsInSeconds int `json:"stopsInSeconds,omitempty"`
	// RestartsInSeconds is set while an announced restart can still be cancelled.
	RestartsInSeconds int `json:"restartsInSeconds,omitempty"`
	// Events, oldest first, are filled in for a single server only.
	Events []ServerEvent `json:"events,omitempty"`
}

type ServerNotify struct {
	Started  bool `json:"started"`
	Stopped  bool `json:"stopped"`
	Problems bool `json:"problems"`
}

type CrashInfo struct {
	At       time.Time `json:"at"`
	Reason   string    `json:"reason,omitempty"`
	ExitCode int32     `json:"exitCode"`
	Message  string    `json:"message,omitempty"`
}

type AutoStopInfo struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

type ServerEvent struct {
	Seq      int64     `json:"seq"`
	Type     string    `json:"type"`
	At       time.Time `json:"at"`
	Reason   string    `json:"reason,omitempty"`
	ExitCode int32     `json:"exitCode,omitempty"`
	Crashes  int32     `json:"crashes,omitempty"`
	Limit    int32     `json:"limit,omitempty"`
	Stopping bool      `json:"stopping,omitempty"`
}

// ServerEventFeed.Mailed is the last event seq already mailed or skipped.
type ServerEventFeed struct {
	Name        string
	DisplayName string
	System      bool
	Notify      ServerNotify
	Mailed      int64
	Events      []ServerEvent
}

// CreateServerInput is already validated; new servers start stopped and unowned.
type CreateServerInput struct {
	NodeName        string
	Name            string
	Subdomain       string
	DisplayName     string
	Image           string
	JavaMemory      string
	StorageSize     string
	AutostartPolicy v1alpha1.AutostartPolicy
	// Resources must include a nonzero pod memory limit; the operator does not derive one from JavaMemory.
	Resources corev1.ResourceRequirements
	// Software makes Image the Java runtime image, with server software stored on the world volume.
	Software *v1alpha1.SoftwareSpec
	// WorldSeed needs Software, which writes it at the first start; empty leaves the seed to the game.
	WorldSeed string
	// Program makes the server a program, without RCON and idle stop; the fields below are for programs only.
	Program    *v1alpha1.ProgramSpec
	Args       []string
	Env        []v1alpha1.EnvVar
	ExtraPorts []v1alpha1.ExtraPort
}

type serverSize struct {
	resources corev1.ResourceRequirements
	storage   string
}

func sizeOf(info *ServerInfo) *serverSize {
	return &serverSize{resources: info.Resources, storage: info.StorageSize}
}

func (s serverSize) equal(other serverSize) bool {
	return s.storage == other.storage && equality.Semantic.DeepEqual(s.resources, other.resources)
}

type softwareBase struct {
	image    string
	software *ServerSoftware
}

func softwareOf(info *ServerInfo) *softwareBase {
	return &softwareBase{image: info.Image, software: info.Software}
}

func (s softwareBase) equal(other softwareBase) bool {
	return s.image == other.image && equality.Semantic.DeepEqual(s.software, other.software)
}

// ServerSpecPatch uses nil for unchanged fields and excludes routing identity to avoid cross-store drift.
type ServerSpecPatch struct {
	DisplayName     *string
	AutostartPolicy *v1alpha1.AutostartPolicy
	Image           *string
	// Resources is the merged pod block; JavaMemory changes only when the memory limit changes.
	JavaMemory      *string
	Resources       *corev1.ResourceRequirements
	IdleStopSeconds *int32
	JavaFlags       *[]string
	Args            *[]string
	Env             *[]v1alpha1.EnvVar
	StopCommands    *[]string
	ExtraPorts      *[]v1alpha1.ExtraPort
	Base            *settingsBase
	// ClearSoftware removes the runtime-software selection when moving to a server image.
	Software      *v1alpha1.SoftwareSpec
	ClearSoftware bool
	// SoftwareBase is what the server ran when Image, Software and ClearSoftware were decided.
	SoftwareBase *softwareBase
	// StorageSize moves only the world quota; the claim keeps the size it was created with.
	StorageSize *string
	// SizeBase is the size that Resources and StorageSize were worked out from.
	SizeBase *serverSize

	ResumeAfterHostRestart *bool
	RestartOnCrash         *bool
	MaxCrashRestarts       *int32
	NotifyStarted          *bool
	NotifyStopped          *bool
	NotifyProblems         *bool
	IdleAction             *v1alpha1.IdleAction
	StartTimeoutSeconds    *int32

	Program *v1alpha1.ProgramSpec
	// ProgramBase is what Program was worked out from.
	ProgramBase *v1alpha1.ProgramSpec
}

func (s *ServerInfo) hibernated() bool {
	return s.DesiredState == string(v1alpha1.DesiredHibernated)
}

// frozen reports a fully frozen process, whose world was saved before the freeze and can be backed up in place.
func (s *ServerInfo) frozen() bool {
	return s.hibernated() && s.Phase == string(v1alpha1.PhaseHibernated) &&
		s.Hibernation != nil && s.Hibernation.Stage == string(v1alpha1.HibernationFrozen)
}

// ServerHibernation describes a frozen server process.
type ServerHibernation struct {
	Stage        string    `json:"stage"`
	Since        time.Time `json:"since"`
	SwappedBytes int64     `json:"swappedBytes,omitempty"`
	// Message explains why a wake is waiting.
	Message string `json:"message,omitempty"`
}

type Cluster interface {
	// Ping requires both Kubernetes reachability and a fully synced MinecraftServer cache.
	Ping(ctx context.Context) error

	GetServer(ctx context.Context, name string) (*ServerInfo, error)
	GetStartupSettings(ctx context.Context, name string) (*ServerStartupSettings, error)
	WorldVolumeExists(ctx context.Context, name string) (bool, error)
	// EnsureWorldVolume creates a missing PVC with the operator's size and class so its StatefulSet can adopt it.
	EnsureWorldVolume(ctx context.Context, name string) error
	GetBySubdomain(ctx context.Context, subdomain string) (*ServerInfo, error)
	ListServers(ctx context.Context) ([]ServerInfo, error)
	// PublicIP is the configured public address of the host, empty when it is unknown or not an IP.
	PublicIP() string
	// SetDesiredState is idempotent and refuses Running with MaintenanceBusyError while the volume is held.
	SetDesiredState(ctx context.Context, name string, state v1alpha1.DesiredState) error
	// RetryStart also resets the automatic restart budget; maintenance still blocks startup.
	RetryStart(ctx context.Context, name string) error
	RestartServer(ctx context.Context, name string) error
	// AnnounceRestart warns the players first and restarts after v1alpha1.StopNoticeWindow, at once when nobody can be warned.
	AnnounceRestart(ctx context.Context, name string) error
	// CancelRestart calls off an announced restart until it begins.
	CancelRestart(ctx context.Context, name string) error
	// CancelStop keeps a server running while players are still being warned of its stop.
	CancelStop(ctx context.Context, name string) error
	KillServer(ctx context.Context, name string) error
	CheckFileAccess(ctx context.Context, name string) error
	// AcquireMaintenance atomically checks the stopped state and locks against wakes; only system-config writes may run live.
	AcquireMaintenance(ctx context.Context, name, kind string) (lock string, err error)
	// ReleaseMaintenance drops only the lock AcquireMaintenance returned; it is idempotent and runs after Job creation succeeds or fails.
	ReleaseMaintenance(ctx context.Context, name, lock string) error
	CreateServer(ctx context.Context, in CreateServerInput) error
	EnsureSystemLobby(ctx context.Context, image string) error
	// PatchServerSpec merge-patches non-nil fields so concurrent operator status updates survive.
	PatchServerSpec(ctx context.Context, name string, patch ServerSpecPatch) error
	ClearOwnerSettings(ctx context.Context, name, uid string) error
	ServerEventFeeds(ctx context.Context) ([]ServerEventFeed, error)
	MarkEventsMailed(ctx context.Context, name string, seq int64) error
	// NotePanelUse restarts the idle timer of a running server at the given time.
	NotePanelUse(ctx context.Context, name string, at time.Time) error
	// OpenGamePorts lets programs connect to the game port of every server not in except.
	OpenGamePorts(ctx context.Context, except []string) error
}

type ServerSoftware struct {
	Type             string `json:"type"`
	MinecraftVersion string `json:"minecraftVersion,omitempty"`
	Build            string `json:"build,omitempty"`
	Java             int32  `json:"java"`
	Jar              string `json:"jar,omitempty"`
	// Forwarding=none gives direct players offline-mode UUIDs; velocity preserves proxy-authenticated identity.
	Forwarding string `json:"forwarding"`
}

func serverSoftware(s *v1alpha1.SoftwareSpec) *ServerSoftware {
	if s == nil {
		return nil
	}
	fwd := s.Forwarding
	if fwd == "" {
		fwd = "none"
	}
	return &ServerSoftware{Type: s.Type, MinecraftVersion: s.MinecraftVersion, Build: s.Build, Java: s.Java, Jar: s.Jar, Forwarding: fwd}
}
