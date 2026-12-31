// Package api implements felis-api: an internal face (service tokens) and an external face (session cookies).
package api

import (
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
)

type API struct {
	Distribution Distribution
	WorldLoss    WorldLoss // nil: the deployment is not distributed
	NodeControl  NodeControl
	// NoLobby marks an install without the formal lobby, so players wait in and leave from the login space.
	NoLobby                 bool
	LobbyImage              string
	LobbyDisabledByDefault  bool
	LobbyEULAAccepted       bool
	DefaultMode             string
	CustomImagesByDefault   bool
	AllowSubmissionsDefault bool
	// Nano mounts only login control (nanoRoutes): sign-in, accounts, auth sources and the proxy plugin's calls.
	Nano bool
	// Version is the build that /mcp introduces itself with.
	Version  string
	Repo     Repo
	Cluster  Cluster
	Usage    *UsageSampler
	Internal InternalAuth
	External ExternalAuth

	Builder ImageBuilder // nil: /images routes answer 503
	// MirrorBuildTools starts copying the build tools into the platform registry without waiting; nil leaves it to the nightly copy.
	MirrorBuildTools func(context.Context) error

	// Images pins a whitelisted image ref to its digest on server create or image change; nil stores refs as given.
	Images ImagePinner
	// Software reads upstream server-software metadata; nil answers its routes 503.
	Software SoftwareCatalog
	// RuntimeRegistry is the registry host[:port] the Java runtime images are mirrored into.
	RuntimeRegistry string
	// TunnelEntry is the host:port of the proxy where programs hand in the players of a tunnel; empty offers no such tunnel.
	TunnelEntry string

	Console   Console
	Logs      LogStreamer
	BuildLogs LogStreamer

	Restorer Restorer

	// AuditExport writes JSON lines over [since,until); zero bounds are open and nil disables export.
	AuditExport func(ctx context.Context, since, until time.Time, w io.Writer) (int, error)

	Backuper  Backuper
	JobStatus JobStatusReader

	// RestoreChains requires both a snapshot-capable Backuper and a Restorer.
	RestoreChains RestoreChains

	Files      FileEditor
	FileOpJobs FileOpJobs
	// FileStage holds uploads until the landing Job fetches them from InternalBaseURL; uploads answer 503 unless both are set.
	FileStage          *fileedit.Stage
	FileBrowser        *fileedit.Browser
	FileDownloadClient *http.Client
	InternalBaseURL    string

	Exporter  Exporter // starts the Job behind world/backup downloads; the export routes answer 503 unless it and InternalBaseURL are set
	Schedules ServerSchedules

	Submissions SubmissionService

	// Mailer=nil disables OTP delivery and removes email as a usable login factor.
	Mailer OTPMailer

	Passkey PasskeyVerifier

	RootDomain string // deployment zone; hostnames are validated against it

	// AdminHostname defaults to op.console.<RootDomain>; non-staff sessions are refused on this host.
	AdminHostname string

	// PanelHostname is the player console host used for panel URLs; empty falls back to console.<RootDomain>.
	PanelHostname string

	// PasskeyDomain is the domain passkeys belong to; empty means the player console host.
	PasskeyDomain string

	// PanelPort goes into panel URLs when the console is not served on 443; zero leaves it out.
	PanelPort int

	// HostAddress is the node address console URLs use when neither a hostname nor RootDomain is set.
	HostAddress string

	// LookupHost resolves a console hostname before the admin console moves there; nil uses the system resolver.
	LookupHost func(ctx context.Context, host string) ([]string, error)

	// FreeMemory reports each schedulable node's unrequested memory for fleet usage; nil or a failure leaves it out.
	FreeMemory func(context.Context) ([]nodecontrol.NodeMemory, error)

	// InstalledAt is when this platform was installed; nil or a zero time gives the first daily backup no grace period.
	InstalledAt func(context.Context) time.Time

	WakeCooldown time.Duration

	// BackupCooldown and BackupStoreCap exempt staff and internal operations; zero disables the limit.
	BackupCooldown time.Duration
	BackupStoreCap int64
	// ArchivePolicy, when set, supersedes both with the retention in force and spaces scheduled restore points.
	ArchivePolicy *ArchivePolicy

	SubmitCreateCooldown time.Duration
	SubmitUploadCooldown time.Duration

	// MaxRunningServers and WakeCooldown are defaults overridden by the saved wake policy; zero disables the limit.
	MaxRunningServers int

	MaxStreamsPerPrincipal int

	// AuthSources is the upstream Yggdrasil list for hasJoined, in priority order; nil rejects every login (204).
	AuthSources        []AuthSource
	AuthSourceSettings *AuthSourceSettings
	// MailSettings=nil retains the static Mailer; otherwise it resolves the effective relay per send.
	MailSettings *MailSettings

	// MailLimit bounds all mail; UnauthMailLimit is the part open to anonymous sign-in codes and falls back to MailLimit when unset.
	AuthDoorLimit   RateLimit
	MailLimit       RateLimit
	UnauthMailLimit RateLimit
	// ClientIPHeader names the edge header carrying the client address; empty means the TCP peer.
	ClientIPHeader              string
	TrustedProxies              []netip.Prefix
	TrustedPeerCheck            func(netip.Addr) bool
	RequireTrustedProxyForAdmin bool
	AdminAccessVerifier         AccessJWTVerifier

	AccessLog *slog.Logger

	Now func() time.Time
	// ClockUnsynced reports a system clock without NTP synchronization; nil counts as synchronized.
	ClockUnsynced func() bool

	fileCommits   sync.Map
	fileChanges   sync.Map // server → when a deletion or a small upload last ended, or ends at the latest
	fileDownloads fileDownloads
	liveFailing   sync.Map // scheduleRun → when its live backup first failed
	liveConfirmed sync.Map // server → start of the freeze whose copy the game last confirmed
	liveConfirmMu sync.Mutex
	ticks         scheduleTicks
	failingChains sync.Map // snapshot Job → when its restore first failed to start
	panelUses     sync.Map // server → when its use in the panel was last noted
	gamePortsMu   sync.Mutex

	auditMu      sync.Mutex
	auditKept    []AuditEntry // entries the database has not taken yet, oldest first
	auditFlushMu sync.Mutex

	cooldownOnce sync.Once
	cooldown     *cooldownLimiter

	otpCooldownOnce sync.Once
	otpCooldown     *cooldownLimiter

	submitCooldownOnce sync.Once
	submitCooldown     *cooldownLimiter

	streamCapOnce sync.Once
	streamCap     *streamLimiter

	exportsOnce sync.Once
	exports     *exportRegistry

	mcpOnce sync.Once
	mcp     *mcpEndpoint
	mcpErr  error

	// FactorSecretKey is a dedicated 32-byte AES-256 key sourced outside Postgres for encrypting TOTP secrets at rest.
	FactorSecretKey []byte
	// LegacyFactorKeys are read-only fallback keys derived from legacy service tokens, used solely for decryption and startup re-encryption.
	LegacyFactorKeys [][]byte
	factorFails      factorFailGate
	identFails       factorFailGate

	authDoorOnce         sync.Once
	authDoorBuckets      *bucketSet
	mailOnce             sync.Once
	mailBuckets          *bucketSet
	unauthMailOnce       sync.Once
	unauthMailBuckets    *bucketSet
	ServerNoticeLimit    RateLimit
	serverNoticeOnce     sync.Once
	serverNoticeBuckets  *bucketSet
	linkVerifyOnce       sync.Once
	linkVerifyBuckets    *bucketSet
	BrandingImageLimit   RateLimit
	brandingImageOnce    sync.Once
	brandingImageBuckets *bucketSet

	unauthSourceMailOnce    sync.Once
	unauthSourceMailBuckets *bucketSet

	failover failoverState

	brandingCache brandingCache
	avatars       avatarCache

	ownerBound atomic.Bool

	drainInit  sync.Once
	drainClose sync.Once
	drain      chan struct{}

	asyncMailWG      sync.WaitGroup
	asyncMailSemOnce sync.Once
	asyncMailSem     chan struct{}

	recentJoinsMu sync.Mutex
	recentJoins   map[string]recentJoin
}

func (a *API) streamsClosing() <-chan struct{} {
	a.drainInit.Do(func() { a.drain = make(chan struct{}) })
	return a.drain
}

// CloseStreams must be registered with RegisterOnShutdown because http.Server.Shutdown does not cancel streaming handlers.
func (a *API) CloseStreams() {
	a.streamsClosing()
	a.drainClose.Do(func() { close(a.drain) })
}

func (a *API) panelURL() string {
	return a.consoleURL(a.PanelHostname, naming.PanelHostPrefix)
}

func (a *API) adminURL() string {
	return a.consoleURL(a.AdminHostname, naming.AdminHostPrefix)
}

// consoleURL falls back to prefix+RootDomain, then HostAddress, for an unset host and adds PanelPort unless it is 0 or 443.
func (a *API) consoleURL(host, prefix string) string {
	if host == "" && a.RootDomain != "" {
		host = prefix + a.RootDomain
	}
	if host == "" {
		host = a.HostAddress
	}
	if host == "" {
		return ""
	}
	if a.PanelPort != 0 && a.PanelPort != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(a.PanelPort))
	}
	return "https://" + host
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *API) limiter() *cooldownLimiter {
	a.cooldownOnce.Do(func() {
		a.cooldown = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	})
	return a.cooldown
}

func (a *API) otpLimiter() *cooldownLimiter {
	a.otpCooldownOnce.Do(func() {
		a.otpCooldown = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	})
	return a.otpCooldown
}

// submitLimiter is process-local, so cooldown spacing applies per replica.
func (a *API) submitLimiter() *cooldownLimiter {
	a.submitCooldownOnce.Do(func() {
		a.submitCooldown = &cooldownLimiter{now: a.now, last: map[string]time.Time{}}
	})
	return a.submitCooldown
}

func (a *API) streamGate() *streamLimiter {
	a.streamCapOnce.Do(func() {
		a.streamCap = newStreamLimiter(a.MaxStreamsPerPrincipal)
	})
	return a.streamCap
}

// streamKey uses user ID, then email, then a shared empty bucket.
func streamKey(p *Principal) string {
	if p == nil {
		return ""
	}
	if p.UserID != "" {
		return p.UserID
	}
	return p.Email
}

// Route tables also drive OpenAPI parity checks.
type apiRoute struct {
	Method  string
	Pattern string

	// Public routes are mounted on the outer mux without auth middleware.
	Public bool

	Admin bool

	Owner bool

	SetupAllowed bool

	AuthDoor bool

	Callers []Caller

	h http.HandlerFunc
}

func (a *API) internalAPIRoutes() []apiRoute {
	proxy := []Caller{CallerVelocity}
	gate := []Caller{CallerVelocity, CallerLimbo}
	linkers := []Caller{CallerVelocity, CallerLimbo, CallerMod}
	build := []Caller{CallerBuild}
	ops := []Caller{CallerOps}
	return []apiRoute{
		{Method: "GET", Pattern: "/healthz", Public: true, h: handleHealthz},
		{Method: "GET", Pattern: "/readyz", Public: true, h: a.handleReadyz},
		{Method: "GET", Pattern: "/metrics", Public: true, h: handleMetrics},

		{Method: "GET", Pattern: "/api/v1/servers", Callers: proxy, h: a.handleListServers},
		{Method: "GET", Pattern: "/api/v1/internal/submissions/{id}/context", Callers: build, h: a.handleInternalSubmissionContext},
		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/ready", Callers: proxy, h: a.handleReady},
		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/join-event", Callers: proxy, h: a.handleJoinEvent},
		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/wake", Callers: proxy, h: a.handleInternalWake},
		{Method: "GET", Pattern: "/api/v1/internal/servers/{name}/status", Callers: proxy, h: a.handleStatus},
		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/claim", Callers: proxy, h: a.handleInternalClaim},
		{Method: "GET", Pattern: "/api/v1/internal/servers/{name}/menu", Callers: proxy, h: a.handleInternalMenuStatus},
		{Method: "GET", Pattern: "/api/v1/internal/player/menu-access/{mc_uuid}", Callers: proxy, h: a.handleInternalMenuAccess},
		{Method: "POST", Pattern: "/api/v1/internal/account/link/code", Callers: linkers, h: a.handleCreateLinkCode},
		{Method: "GET", Pattern: "/api/v1/internal/account/link/status/{mc_uuid}", Callers: gate, h: a.handleLinkStatus},
		{Method: "GET", Pattern: "/api/v1/internal/settings/entry-policy", Callers: gate, h: a.handleInternalEntryPolicy},
		{Method: "GET", Pattern: "/api/v1/internal/console-urls", Callers: proxy, h: a.handleConsoleURLs},
		{Method: "GET", Pattern: "/api/v1/internal/mod-tags", Callers: proxy, h: a.handleModTags},
		{Method: "POST", Pattern: "/api/v1/internal/account/migrate/start", Callers: proxy, h: a.handleMigrateStart},
		{Method: "GET", Pattern: "/api/v1/internal/player/blacklist/{mc_uuid}", Callers: gate, h: a.handleCheckBlacklist},
		{Method: "GET", Pattern: "/session/minecraft/hasJoined", Public: true, h: a.handleHasJoined},
		{Method: "GET", Pattern: "/api/v1/internal/op-login/pending", Callers: proxy, h: a.handleOpLoginPending},
		{Method: "GET", Pattern: "/api/v1/internal/op-login/{id}", Callers: proxy, h: a.handleOpLoginShow},
		{Method: "POST", Pattern: "/api/v1/internal/op-login/{id}/approve", Callers: proxy, h: a.handleOpLoginApprove},

		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/backup", Callers: ops, h: a.handleInternalBackup},
		{Method: "POST", Pattern: "/api/v1/internal/servers/{name}/restore", Callers: ops, h: rebuildRequest(a.handleInternalRestore)},
		{Method: "GET", Pattern: "/api/v1/internal/host-tasks", Callers: ops, h: a.handleInternalNodeTasks},
		{Method: "POST", Pattern: "/api/v1/internal/host-tasks", Callers: ops, h: a.handleInternalStartNodeTask},

		// Upload Jobs authenticate with their single-use upload token rather than a service token.
		{Method: "GET", Pattern: "/api/v1/internal/file-uploads/{id}", Public: true, h: a.handleInternalFileUpload},
		{Method: "DELETE", Pattern: "/api/v1/internal/file-uploads/{id}", Public: true, h: a.handleInternalFileUploadLanded},
		{Method: "POST", Pattern: "/api/v1/internal/file-browser/{id}", Public: true, h: a.handleInternalFileBrowser},

		// Exports use a one-time token and replace the minimum-rate body deadline with a stall timeout.
		{Method: "PUT", Pattern: "/api/v1/internal/exports/{id}", Public: true, h: a.handleInternalExportUpload},
	}
}

func (a *API) externalAPIRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Pattern: "/healthz", Public: true, h: handleHealthz},

		{Method: "POST", Pattern: "/api/v1/auth/logout", Public: true, h: a.handleLogout},
		{Method: "POST", Pattern: "/api/v1/auth/options", Public: true, h: a.handleAuthOptions},
		{Method: "POST", Pattern: "/api/v1/auth/setup/redeem", Public: true, AuthDoor: true, h: a.handleSetupRedeem},
		{Method: "GET", Pattern: "/api/v1/auth/setup/status", SetupAllowed: true, h: a.handleSetupStatus},
		{Method: "GET", Pattern: "/api/v1/auth/owner-status", Public: true, h: a.handleOwnerStatus},
		{Method: "GET", Pattern: "/api/v1/panel/language", Public: true, h: a.handlePanelLanguage},
		{Method: "GET", Pattern: "/api/v1/branding", Public: true, h: a.handlePublicBranding},
		{Method: "GET", Pattern: "/api/v1/branding/logo", Public: true, h: a.handleBrandingImage(brandingLogo)},
		{Method: "GET", Pattern: "/api/v1/branding/background", Public: true, h: a.handleBrandingImage(brandingBackground)},
		{Method: "POST", Pattern: "/api/v1/auth/passkey/login/begin", Public: true, AuthDoor: true, h: a.handlePasskeyLoginBegin},
		{Method: "POST", Pattern: "/api/v1/auth/passkey/login/finish", Public: true, AuthDoor: true, h: a.handlePasskeyLoginFinish},
		{Method: "POST", Pattern: "/api/v1/auth/passkey/login/discoverable/begin", Public: true, AuthDoor: true, h: a.handlePasskeyLoginDiscoverableBegin},
		{Method: "POST", Pattern: "/api/v1/auth/passkey/login/discoverable/finish", Public: true, AuthDoor: true, h: a.handlePasskeyLoginDiscoverableFinish},
		{Method: "POST", Pattern: "/api/v1/auth/email/start", Public: true, AuthDoor: true, h: a.handleLoginEmailStart},
		{Method: "POST", Pattern: "/api/v1/auth/email/verify", Public: true, AuthDoor: true, h: a.handleLoginEmailVerify},
		{Method: "POST", Pattern: "/api/v1/auth/totp/login", Public: true, AuthDoor: true, h: a.handleTOTPLogin},
		{Method: "POST", Pattern: "/api/v1/auth/password/login", Public: true, AuthDoor: true, h: a.handlePasswordLogin},
		{Method: "POST", Pattern: "/api/v1/auth/op-login/start", Public: true, AuthDoor: true, h: a.handleOpLoginStart},
		{Method: "GET", Pattern: "/api/v1/auth/op-login/status/{id}", Public: true, h: a.handleOpLoginStatus},
		{Method: "POST", Pattern: "/api/v1/auth/op-login/finish", Public: true, AuthDoor: true, h: a.handleOpLoginFinish},
		{Method: "POST", Pattern: "/api/v1/auth/bind", Public: true, AuthDoor: true, h: a.handleBindRedeem},

		{Method: "POST", Pattern: mcpPath, h: a.handleMCP},
		{Method: "GET", Pattern: resourceMetadataPath, Public: true, h: a.handleProtectedResource},
		{Method: "GET", Pattern: resourceMetadataPath + mcpPath, Public: true, h: a.handleProtectedResource},
		{Method: "GET", Pattern: "/.well-known/oauth-authorization-server", Public: true, h: a.handleAuthorizationServer},
		{Method: "POST", Pattern: oauthRegisterPath, Public: true, AuthDoor: true, h: a.handleOAuthRegister},
		{Method: "POST", Pattern: oauthTokenPath, Public: true, AuthDoor: true, h: a.handleOAuthToken},
		{Method: "GET", Pattern: "/api/v1/oauth/request", h: a.handleOAuthRequest},
		{Method: "POST", Pattern: "/api/v1/oauth/authorize", h: a.handleOAuthAuthorize},

		{Method: "POST", Pattern: "/api/v1/servers/{name}/wake", h: a.handleWake},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/stop", h: a.handleStop},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/stop", h: a.handleCancelStop},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/kill", h: a.handleKill},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/emergency-stop", h: a.handleEmergencyStop, Admin: true, Owner: true},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/claim", h: a.handleClaim},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/assignment", Owner: true, Admin: true, h: a.handleAssignPreview},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/assignment", Owner: true, Admin: true, h: a.handleAssignServer},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/protection", Owner: true, Admin: true, h: a.handleSetServerProtection},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/collaborators", Admin: true, h: a.handleListCollaborators},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/collaborators/{user_id}", Admin: true, h: a.handleSetCollaborator},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/collaborators/{user_id}", Admin: true, h: a.handleRemoveCollaborator},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/command", h: a.handleCommand},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/console", h: a.handleServerConsole},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/console/recent", h: a.handleRecentConsole},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/console/history", h: a.handleConsoleHistory},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/access/whitelist", h: a.handleAccessWhitelist},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/access/whitelist", h: a.handleAccessWhitelistSwitch},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/access/whitelist", h: a.handleAccessWhitelistList},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/access/sources", h: a.handleAccessSources},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/access/players", h: a.handleAccessPlayers},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/access/kick", h: a.handleAccessKick},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/access/ban", h: a.handleAccessBan},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/access/ban", h: a.handleAccessBanList},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/access/permission", h: a.handleAccessPermission},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/access/group", h: a.handleAccessGroup},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/access/luckperms/{player}", h: a.handleAccessLuckPermsInfo},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/allowlist", h: a.handleAllowlistList},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/allowlist/{uuid}", h: a.handleAllowlistSetWake},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/retirement", h: a.handleRetire},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/retirement", h: a.handleCancelRetire},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/tags", h: a.handleSetServerTags},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/restart", h: a.handleRestart},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/restart", h: a.handleCancelRestart},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/status", h: a.handleStatus},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/startup-settings", h: a.handleStartupSettings},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/usage", h: a.handleUsage},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/extensions", h: a.handleExtensions},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/config/paper-global", h: a.handleReadPaperGlobal},
		{Method: "PATCH", Pattern: "/api/v1/servers/{name}/config/paper-global", h: a.handlePatchPaperGlobal},
		{Method: "GET", Pattern: "/api/v1/me", SetupAllowed: true, h: a.handleMe},
		{Method: "GET", Pattern: "/api/v1/players/{mc_uuid}/avatar", SetupAllowed: true, h: a.handlePlayerAvatar},
		{Method: "GET", Pattern: "/api/v1/me/servers", SetupAllowed: true, h: a.handleMyServers},
		{Method: "GET", Pattern: "/api/v1/software", h: a.handleSoftwareCatalog},
		{Method: "GET", Pattern: "/api/v1/software/{type}/versions", h: a.handleSoftwareVersions},
		{Method: "GET", Pattern: "/api/v1/software/{type}/versions/{version}", h: a.handleSoftwareVersion},
		{Method: "GET", Pattern: "/api/v1/me/server-quota", h: a.handleMyServerQuota},
		{Method: "POST", Pattern: "/api/v1/me/servers", h: a.handleSelfCreateServer},
		{Method: "PATCH", Pattern: "/api/v1/me/servers/{name}", h: a.handleOwnerPatchServer},
		{Method: "GET", Pattern: "/api/v1/programs", Admin: true, h: a.handleListPrograms},
		{Method: "POST", Pattern: "/api/v1/programs", Admin: true, h: a.handleCreateProgram},
		{Method: "PATCH", Pattern: "/api/v1/programs/{name}", Admin: true, h: a.handlePatchProgram},
		{Method: "GET", Pattern: "/api/v1/programs/{name}/frp", Admin: true, h: a.handleReadFrp},
		{Method: "PUT", Pattern: "/api/v1/programs/{name}/frp", Admin: true, h: a.handleWriteFrp},
		{Method: "GET", Pattern: "/api/v1/backups", h: a.handleListBackups},
		{Method: "DELETE", Pattern: "/api/v1/backups/{id}", h: a.handleDeleteBackup},
		{Method: "POST", Pattern: "/api/v1/backups/{id}/export", h: a.handleExportArchive},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/jobs", h: a.handleServerJobs},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/restore-backup", h: a.handleRestoreBackup},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/backup", h: a.handleBackupNow},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/backups/{id}/export", h: a.handleExportBackup},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/world/export", h: a.handleExportWorld},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/exports", h: a.handleEndExports},
		{Method: "GET", Pattern: "/api/v1/exports/{ticket}", h: a.handleExportStatus},
		{Method: "GET", Pattern: "/api/v1/exports/{ticket}/download", h: a.handleExportDownload},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/files", h: a.handleListFiles},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/files/search", h: a.handleSearchFiles},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/transfer", h: a.handleTransferFiles},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/zip", h: a.handleZipFiles},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/from-url", h: a.handleFileFromURL},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/file", h: a.handleReadFile},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/file", h: a.handleWriteFile},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/file", h: a.handleDeleteFile},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/mkdir", h: a.handleMkdir},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/rename", h: a.handleRenameFile},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/files/upload", h: a.handleUploadFile},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/uploads", h: a.handleBeginFileUpload},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/files/uploads/{id}", h: a.handleFileUploadStatus},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/files/uploads/{id}", h: a.handleFileUploadPart},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/files/uploads/{id}", h: a.handleDropFileUpload},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/uploads/{id}/commit", h: a.handleCommitFileUpload},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/unzip", h: a.handleUnzipFile},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/files/ops", h: a.handleListFileOps},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/files/ops/{id}", h: a.handleCancelFileOp},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/files/download", h: a.handleDownloadFile},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/schedules", h: a.handleListSchedules},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/schedules", h: a.handleCreateSchedule},
		{Method: "PUT", Pattern: "/api/v1/servers/{name}/schedules/{id}", h: a.handleUpdateSchedule},
		{Method: "DELETE", Pattern: "/api/v1/servers/{name}/schedules/{id}", h: a.handleDeleteSchedule},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/schedules/{id}/run", h: a.handleRunSchedule},
		{Method: "POST", Pattern: "/api/v1/account/link/start", SetupAllowed: true, h: a.handleLinkStart},
		{Method: "POST", Pattern: "/api/v1/account/link/verify", SetupAllowed: true, h: a.handleLinkVerify},
		{Method: "GET", Pattern: "/api/v1/account/links", SetupAllowed: true, h: a.handleListMyLinks},
		{Method: "DELETE", Pattern: "/api/v1/account/links/{mc_uuid}", SetupAllowed: true, h: a.handleUnlinkMyAccount},
		{Method: "GET", Pattern: "/api/v1/account/link/sources", Admin: true, h: a.handleLinkSources},
		{Method: "GET", Pattern: "/api/v1/settings/node-control", Owner: true, Admin: true, SetupAllowed: true, h: a.handleNodeTasks},
		{Method: "POST", Pattern: "/api/v1/settings/node-control/tasks", Owner: true, Admin: true, SetupAllowed: true, h: a.handleStartNodeTask},
		{Method: "GET", Pattern: "/api/v1/settings/node-control/tasks/{id}", Owner: true, Admin: true, SetupAllowed: true, h: a.handleNodeTask},
		{Method: "POST", Pattern: "/api/v1/settings/node-control/tasks/{id}/retry", Owner: true, Admin: true, SetupAllowed: true, h: a.handleRetryNodeTask},
		{Method: "GET", Pattern: "/api/v1/settings/node-control/tasks/{id}/artifact", Owner: true, Admin: true, SetupAllowed: true, h: a.handleNodeTaskArtifact},
		{Method: "GET", Pattern: "/api/v1/platform/host", Owner: true, Admin: true, SetupAllowed: true, h: a.handleHostOverview},
		{Method: "POST", Pattern: "/api/v1/platform/host/quiet", Owner: true, Admin: true, h: a.handleHostQuiet},
		{Method: "POST", Pattern: "/api/v1/platform/host/ignore", Owner: true, Admin: true, h: a.handleHostIgnore},
		{Method: "GET", Pattern: "/api/v1/platform/audit", Owner: true, Admin: true, h: a.handleListAudit},
		{Method: "GET", Pattern: "/api/v1/platform/audit-export", Owner: true, Admin: true, h: a.handleAuditExport},
		{Method: "POST", Pattern: "/api/v1/platform/offsite/key", Owner: true, Admin: true, h: a.handleOffsiteKey},
		{Method: "GET", Pattern: "/api/v1/settings/features", SetupAllowed: true, h: a.handleGetFeatures},
		{Method: "PUT", Pattern: "/api/v1/settings/features", Owner: true, Admin: true, SetupAllowed: true, h: a.handleSetFeatures},
		{Method: "GET", Pattern: "/api/v1/settings/entry-policy", Owner: true, Admin: true, h: a.handleGetEntryPolicy},
		{Method: "PUT", Pattern: "/api/v1/settings/entry-policy", Owner: true, Admin: true, h: a.handleSetEntryPolicy},
		{Method: "GET", Pattern: "/api/v1/settings/wake-policy", Owner: true, Admin: true, h: a.handleGetWakePolicy},
		{Method: "PUT", Pattern: "/api/v1/settings/wake-policy", Owner: true, Admin: true, h: a.handleSetWakePolicy},
		{Method: "GET", Pattern: "/api/v1/settings/api-tokens", Owner: true, Admin: true, h: a.handleGetAPITokenSettings},
		{Method: "PUT", Pattern: "/api/v1/settings/api-tokens", Owner: true, Admin: true, h: a.handleSetAPITokenSettings},
		{Method: "GET", Pattern: "/api/v1/settings/default-language", Owner: true, Admin: true, h: a.handleGetDefaultLanguage},
		{Method: "PUT", Pattern: "/api/v1/settings/default-language", Owner: true, Admin: true, h: a.handleSetDefaultLanguage},
		{Method: "GET", Pattern: "/api/v1/settings/branding", Owner: true, Admin: true, h: a.handleGetBranding},
		{Method: "PUT", Pattern: "/api/v1/settings/branding", Owner: true, Admin: true, h: a.handleSetBranding},
		{Method: "PUT", Pattern: "/api/v1/settings/branding/logo", Owner: true, Admin: true, h: a.handleSetBrandingImage(brandingLogo)},
		{Method: "DELETE", Pattern: "/api/v1/settings/branding/logo", Owner: true, Admin: true, h: a.handleClearBrandingImage(brandingLogo)},
		{Method: "PUT", Pattern: "/api/v1/settings/branding/background", Owner: true, Admin: true, h: a.handleSetBrandingImage(brandingBackground)},
		{Method: "DELETE", Pattern: "/api/v1/settings/branding/background", Owner: true, Admin: true, h: a.handleClearBrandingImage(brandingBackground)},
		{Method: "GET", Pattern: "/api/v1/settings/auth-sources", Owner: true, Admin: true, h: a.handleGetAuthSources},
		{Method: "PUT", Pattern: "/api/v1/settings/auth-sources", Owner: true, Admin: true, h: a.handleSetAuthSources},
		{Method: "POST", Pattern: "/api/v1/settings/auth-sources/test", Owner: true, Admin: true, h: a.handleTestAuthSource},
		{Method: "GET", Pattern: "/api/v1/settings/player-blacklist", Owner: true, Admin: true, h: a.handleListPlayerBlacklist},
		{Method: "POST", Pattern: "/api/v1/settings/player-blacklist", Owner: true, Admin: true, h: a.handleAddPlayerBlacklist},
		{Method: "DELETE", Pattern: "/api/v1/settings/player-blacklist/{mc_uuid}", Owner: true, Admin: true, h: a.handleRemovePlayerBlacklist},
		{Method: "GET", Pattern: "/api/v1/settings/smtp", Owner: true, Admin: true, SetupAllowed: true, h: a.handleGetMailSettings},
		{Method: "PUT", Pattern: "/api/v1/settings/smtp", Owner: true, Admin: true, SetupAllowed: true, h: a.handleSetMailSettings},
		{Method: "DELETE", Pattern: "/api/v1/settings/smtp", Owner: true, Admin: true, SetupAllowed: true, h: a.handleClearMailSettings},
		{Method: "POST", Pattern: "/api/v1/settings/smtp/test", Owner: true, Admin: true, SetupAllowed: true, h: a.handleTestMailSettings},
		{Method: "GET", Pattern: "/api/v1/settings/archive-policy", Owner: true, Admin: true, h: a.handleGetArchivePolicy},
		{Method: "PUT", Pattern: "/api/v1/settings/archive-policy", Owner: true, Admin: true, h: a.handleSetArchivePolicy},
		{Method: "DELETE", Pattern: "/api/v1/settings/archive-policy", Owner: true, Admin: true, h: a.handleClearArchivePolicy},
		{Method: "GET", Pattern: "/api/v1/settings/heartbeat", Owner: true, Admin: true, h: a.handleGetHeartbeat},
		{Method: "PUT", Pattern: "/api/v1/settings/heartbeat", Owner: true, Admin: true, h: a.handleSetHeartbeat},
		{Method: "DELETE", Pattern: "/api/v1/settings/heartbeat", Owner: true, Admin: true, h: a.handleClearHeartbeat},
		{Method: "GET", Pattern: "/api/v1/account/link/profile", Admin: true, h: a.handleLookupProfile},
		{Method: "POST", Pattern: "/api/v1/account/link/profile", Admin: true, h: a.handleLinkProfile},
		{Method: "POST", Pattern: "/api/v1/account/email/start", SetupAllowed: true, h: a.handleEmailOTPStart},
		{Method: "POST", Pattern: "/api/v1/account/email/verify", SetupAllowed: true, h: a.handleEmailOTPVerify},
		{Method: "POST", Pattern: "/api/v1/account/email", SetupAllowed: true, h: a.handleSetEmail},
		{Method: "POST", Pattern: "/api/v1/account/passkey/register/begin", SetupAllowed: true, h: a.handlePasskeyRegisterBegin},
		{Method: "POST", Pattern: "/api/v1/account/passkey/register/finish", SetupAllowed: true, h: a.handlePasskeyRegisterFinish},
		{Method: "GET", Pattern: "/api/v1/account/passkey/credentials", SetupAllowed: true, h: a.handlePasskeyList},
		{Method: "DELETE", Pattern: "/api/v1/account/passkey/credentials/{id}", SetupAllowed: true, h: a.handlePasskeyDelete},
		{Method: "GET", Pattern: "/api/v1/account/totp", SetupAllowed: true, h: a.handleTOTPStatus},
		{Method: "POST", Pattern: "/api/v1/account/totp/enroll/begin", SetupAllowed: true, h: a.handleTOTPEnrollBegin},
		{Method: "POST", Pattern: "/api/v1/account/totp/enroll/finish", SetupAllowed: true, h: a.handleTOTPEnrollFinish},
		{Method: "DELETE", Pattern: "/api/v1/account/totp", SetupAllowed: true, h: a.handleTOTPDelete},
		{Method: "GET", Pattern: "/api/v1/account/password", Owner: true, Admin: true, SetupAllowed: true, h: a.handleOwnerPasswordStatus},
		{Method: "POST", Pattern: "/api/v1/account/password", Owner: true, Admin: true, SetupAllowed: true, h: a.handleOwnerPasswordSet},
		{Method: "DELETE", Pattern: "/api/v1/account/password", Owner: true, Admin: true, SetupAllowed: true, h: a.handleOwnerPasswordDisable},
		{Method: "GET", Pattern: "/api/v1/account/sessions", h: a.handleListMySessions},
		{Method: "DELETE", Pattern: "/api/v1/account/sessions/{hash}", h: a.handleRevokeMySession},
		{Method: "POST", Pattern: "/api/v1/account/sessions/revoke-others", h: a.handleRevokeMyOtherSessions},
		{Method: "GET", Pattern: "/api/v1/account/api-tokens", h: a.handleListAPITokens},
		{Method: "POST", Pattern: "/api/v1/account/api-tokens", h: a.handleCreateAPIToken},
		{Method: "DELETE", Pattern: "/api/v1/account/api-tokens/{id}", h: a.handleRevokeAPIToken},
		{Method: "GET", Pattern: "/api/v1/account/approvals", Admin: true, h: a.handleListApprovals},
		{Method: "GET", Pattern: "/api/v1/account/approvals/{id}", Admin: true, h: a.handleGetApproval},
		{Method: "POST", Pattern: "/api/v1/account/approvals/{id}/approve", Admin: true, h: a.handleApprove},
		{Method: "POST", Pattern: "/api/v1/account/approvals/{id}/deny", Admin: true, h: a.handleDeny},
		{Method: "GET", Pattern: "/api/v1/account/migrate", h: a.handleMigrateStatus},
		{Method: "POST", Pattern: "/api/v1/account/migrate/confirm/otp/start", h: a.handleMigrateConfirmOTPStart},
		{Method: "POST", Pattern: "/api/v1/account/migrate/confirm/otp/verify", h: a.handleMigrateConfirmOTPVerify},
		{Method: "POST", Pattern: "/api/v1/account/migrate/confirm/passkey/begin", h: a.handleMigrateConfirmPasskeyBegin},
		{Method: "POST", Pattern: "/api/v1/account/migrate/confirm/passkey/finish", h: a.handleMigrateConfirmPasskeyFinish},
		{Method: "POST", Pattern: "/api/v1/account/migrate/confirm/totp", h: a.handleMigrateConfirmTOTP},
		{Method: "POST", Pattern: "/api/v1/account/migrate/issue-code", h: a.handleMigrateIssueCode},
		{Method: "POST", Pattern: "/api/v1/account/migrate/redeem", h: a.handleMigrateRedeem},
		{Method: "POST", Pattern: "/api/v1/me/submissions", h: a.handleCreateSubmission},
		{Method: "GET", Pattern: "/api/v1/me/submissions", h: a.handleMySubmissions},
		{Method: "GET", Pattern: "/api/v1/me/submissions/limits", h: a.handleSubmissionLimits},
		{Method: "POST", Pattern: "/api/v1/me/submissions/{id}/context", h: a.handleUploadSubmissionContext},
		{Method: "GET", Pattern: "/api/v1/me/submissions/{id}/context/upload", h: a.handleContextUploadStatus},
		{Method: "PUT", Pattern: "/api/v1/me/submissions/{id}/context/upload", h: a.handleContextUploadPart},
		{Method: "POST", Pattern: "/api/v1/me/submissions/{id}/context/upload/complete", h: a.handleContextUploadComplete},
		{Method: "DELETE", Pattern: "/api/v1/me/submissions/{id}", h: a.handleWithdrawSubmission},
		{Method: "POST", Pattern: "/api/v1/servers", Admin: true, h: a.handleCreateServer},
		{Method: "PATCH", Pattern: "/api/v1/servers/{name}", Admin: true, h: a.handlePatchServer},
		{Method: "GET", Pattern: "/api/v1/nodes", Admin: true, h: a.handleNodes},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/migrations", Admin: true, h: a.handleMigrationStatus},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/migrations", Admin: true, h: a.handleMigration},
		{Method: "GET", Pattern: "/api/v1/servers/{name}/migrations/{id}", Admin: true, h: a.handleMigrationStatus},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/migrations/{id}/retry", Admin: true, h: a.handleMigrationRetry},
		{Method: "POST", Pattern: "/api/v1/servers/{name}/migrations/{id}/abort", Admin: true, h: a.handleMigrationAbort},
		{Method: "GET", Pattern: "/api/v1/nodes/{node}/failover", Owner: true, Admin: true, h: a.handleFailoverPlan},
		{Method: "POST", Pattern: "/api/v1/nodes/{node}/failover", Owner: true, Admin: true, h: a.handleFailover},
		{Method: "GET", Pattern: "/api/v1/settings/failover", Owner: true, Admin: true, h: a.handleGetFailoverPolicy},
		{Method: "PUT", Pattern: "/api/v1/settings/failover", Owner: true, Admin: true, h: a.handleSetFailoverPolicy},
		{Method: "GET", Pattern: "/api/v1/settings/self-service", Owner: true, Admin: true, h: a.handleGetSelfServiceQuota},
		{Method: "PUT", Pattern: "/api/v1/settings/self-service", Owner: true, Admin: true, h: a.handleSetSelfServiceQuota},
		{Method: "GET", Pattern: "/api/v1/fleet", Admin: true, h: a.handleFleet},
		{Method: "GET", Pattern: "/api/v1/fleet/usage", Admin: true, h: a.handleFleetUsage},
		{Method: "POST", Pattern: "/api/v1/images/build", Admin: true, h: a.handleBuildImage},
		{Method: "GET", Pattern: "/api/v1/images/build", Admin: true, h: a.handleListBuilds},
		{Method: "GET", Pattern: "/api/v1/images/build/{id}", Admin: true, h: a.handleGetBuild},
		{Method: "GET", Pattern: "/api/v1/images/build/{id}/logs", Admin: true, h: a.handleBuildLogs},
		{Method: "POST", Pattern: "/api/v1/images/build/{id}/cancel", Admin: true, h: a.handleCancelBuild},
		{Method: "GET", Pattern: "/api/v1/images/build/{id}/scan", Admin: true, h: a.handleBuildScan},
		{Method: "GET", Pattern: "/api/v1/images/build/{id}/scan/report", Admin: true, h: a.handleBuildScanReport},
		{Method: "GET", Pattern: "/api/v1/images/build/{id}/sbom", Admin: true, h: a.handleBuildSBOM},
		{Method: "GET", Pattern: "/api/v1/images", Admin: true, h: a.handleListImages},
		{Method: "POST", Pattern: "/api/v1/images", Admin: true, h: a.handleAddImage},
		{Method: "DELETE", Pattern: "/api/v1/images", Admin: true, h: a.handleRemoveImage},
		{Method: "GET", Pattern: "/api/v1/submissions", Admin: true, h: a.handleListSubmissions},
		{Method: "POST", Pattern: "/api/v1/submissions/{id}/approve", Admin: true, h: a.handleApproveSubmission},
		{Method: "POST", Pattern: "/api/v1/submissions/{id}/reject", Admin: true, h: a.handleRejectSubmission},
		{Method: "DELETE", Pattern: "/api/v1/submissions/{id}", Admin: true, h: a.handleDeleteSubmission},
		{Method: "GET", Pattern: "/api/v1/submissions/{id}/context", Admin: true, h: a.handleAdminSubmissionContext},
		{Method: "GET", Pattern: "/api/v1/updates/window", Admin: true, Owner: true, h: a.handleGetUpdateWindow},
		{Method: "PUT", Pattern: "/api/v1/updates/window", Admin: true, Owner: true, h: a.handleSetUpdateWindow},
		{Method: "GET", Pattern: "/api/v1/updates/report", Admin: true, Owner: true, h: a.handleGetUpdateReport},
		{Method: "GET", Pattern: "/api/v1/platform/db-backup", Admin: true, Owner: true, h: a.handleGetDBBackup},

		{Method: "GET", Pattern: "/api/v1/users", Owner: true, h: a.handleListUsers},
		{Method: "POST", Pattern: "/api/v1/users", Owner: true, h: a.handleCreateUser},
		{Method: "GET", Pattern: "/api/v1/users/{id}", Owner: true, h: a.handleGetUser},
		{Method: "PATCH", Pattern: "/api/v1/users/{id}", Owner: true, h: a.handlePatchUser},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}", Owner: true, h: a.handleDeleteUser},
		{Method: "POST", Pattern: "/api/v1/users/{id}/disable", Owner: true, h: a.handleDisableUser},
		{Method: "GET", Pattern: "/api/v1/users/{id}/quotas", Owner: true, h: a.handleGetQuotas},
		{Method: "PUT", Pattern: "/api/v1/users/{id}/quotas", Owner: true, h: a.handleSetQuotas},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/quotas", Owner: true, h: a.handleClearQuotas},
		{Method: "GET", Pattern: "/api/v1/users/{id}/sessions", Owner: true, h: a.handleListUserSessions},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/sessions", Owner: true, h: a.handleRevokeUserSessions},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/sessions/{hash}", Owner: true, h: a.handleRevokeUserSession},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/passkeys", Owner: true, h: a.handleUnbindUserPasskeys},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/totp", Owner: true, h: a.handleRemoveUserTOTP},
		{Method: "POST", Pattern: "/api/v1/users/{id}/setup-link", Owner: true, h: a.handleUserSetupLink},
		{Method: "DELETE", Pattern: "/api/v1/users/{id}/links/{mc_uuid}", Owner: true, h: a.handleUnlinkAccount},
		{Method: "POST", Pattern: "/api/v1/users/{id}/links", Owner: true, h: a.handleLinkAccount},
	}
}

// apiFace names the listener a handler chain serves.
type apiFace string

const (
	faceInternal apiFace = "internal"
	faceExternal apiFace = "external"
)

func (a *API) InternalHandler() http.Handler {
	return a.buildFace(faceInternal, a.mounted(a.internalAPIRoutes()), a.requireInternal)
}

func (a *API) ExternalHandler() http.Handler {
	return a.buildFace(faceExternal, a.mounted(a.externalAPIRoutes()), a.requireExternal)
}

// nanoRoutes is everything a Felis-nano install serves, keyed "METHOD pattern"; nothing in it reaches servers or the cluster.
var nanoRoutes = routeSet(
	"GET /healthz", "GET /readyz", "GET /metrics",
	"GET /session/minecraft/hasJoined",
	"POST /api/v1/internal/account/link/code",
	"GET /api/v1/internal/account/link/status/{mc_uuid}",
	"GET /api/v1/internal/player/blacklist/{mc_uuid}",
	"GET /api/v1/internal/console-urls",
	"GET /api/v1/internal/op-login/pending",
	"GET /api/v1/internal/op-login/{id}",
	"POST /api/v1/internal/op-login/{id}/approve",

	"POST /api/v1/auth/logout", "POST /api/v1/auth/options",
	"POST /api/v1/auth/setup/redeem", "GET /api/v1/auth/setup/status", "GET /api/v1/auth/owner-status",
	"POST /api/v1/auth/passkey/login/begin", "POST /api/v1/auth/passkey/login/finish",
	"POST /api/v1/auth/passkey/login/discoverable/begin", "POST /api/v1/auth/passkey/login/discoverable/finish",
	"POST /api/v1/auth/email/start", "POST /api/v1/auth/email/verify",
	"POST /api/v1/auth/totp/login", "POST /api/v1/auth/password/login",
	"POST /api/v1/auth/op-login/start", "GET /api/v1/auth/op-login/status/{id}", "POST /api/v1/auth/op-login/finish",
	"POST /api/v1/auth/bind",
	"GET /api/v1/panel/language", "GET /api/v1/branding", "GET /api/v1/branding/logo", "GET /api/v1/branding/background",
	"GET /api/v1/me", "GET /api/v1/players/{mc_uuid}/avatar",
	"POST /api/v1/account/link/start", "POST /api/v1/account/link/verify", "GET /api/v1/account/links", "DELETE /api/v1/account/links/{mc_uuid}", "GET /api/v1/account/link/sources",
	"GET /api/v1/account/link/profile", "POST /api/v1/account/link/profile",
	"POST /api/v1/account/email/start", "POST /api/v1/account/email/verify", "POST /api/v1/account/email",
	"POST /api/v1/account/passkey/register/begin", "POST /api/v1/account/passkey/register/finish",
	"GET /api/v1/account/passkey/credentials", "DELETE /api/v1/account/passkey/credentials/{id}",
	"GET /api/v1/account/totp", "POST /api/v1/account/totp/enroll/begin", "POST /api/v1/account/totp/enroll/finish", "DELETE /api/v1/account/totp",
	"GET /api/v1/account/password", "POST /api/v1/account/password", "DELETE /api/v1/account/password",
	"GET /api/v1/account/sessions", "DELETE /api/v1/account/sessions/{hash}", "POST /api/v1/account/sessions/revoke-others",
	"GET /api/v1/account/api-tokens", "POST /api/v1/account/api-tokens", "DELETE /api/v1/account/api-tokens/{id}",
	"GET /api/v1/settings/api-tokens", "PUT /api/v1/settings/api-tokens",
	"GET /api/v1/account/approvals", "GET /api/v1/account/approvals/{id}",
	"POST /api/v1/account/approvals/{id}/approve", "POST /api/v1/account/approvals/{id}/deny",
	"POST "+mcpPath, "GET "+resourceMetadataPath, "GET "+resourceMetadataPath+mcpPath, "GET /.well-known/oauth-authorization-server",
	"POST "+oauthRegisterPath, "POST "+oauthTokenPath, "GET /api/v1/oauth/request", "POST /api/v1/oauth/authorize",
	"GET /api/v1/settings/auth-sources", "PUT /api/v1/settings/auth-sources", "POST /api/v1/settings/auth-sources/test",
	"GET /api/v1/settings/player-blacklist", "POST /api/v1/settings/player-blacklist", "DELETE /api/v1/settings/player-blacklist/{mc_uuid}",
	"GET /api/v1/settings/smtp", "PUT /api/v1/settings/smtp", "DELETE /api/v1/settings/smtp", "POST /api/v1/settings/smtp/test",
	"GET /api/v1/settings/default-language", "PUT /api/v1/settings/default-language",
	"GET /api/v1/settings/branding", "PUT /api/v1/settings/branding",
	"PUT /api/v1/settings/branding/logo", "DELETE /api/v1/settings/branding/logo",
	"PUT /api/v1/settings/branding/background", "DELETE /api/v1/settings/branding/background",
	"GET /api/v1/platform/audit", "GET /api/v1/platform/audit-export",
	"GET /api/v1/users", "POST /api/v1/users", "GET /api/v1/users/{id}", "PATCH /api/v1/users/{id}",
	"DELETE /api/v1/users/{id}", "POST /api/v1/users/{id}/disable", "POST /api/v1/users/{id}/setup-link",
	"GET /api/v1/users/{id}/sessions", "DELETE /api/v1/users/{id}/sessions", "DELETE /api/v1/users/{id}/sessions/{hash}",
	"DELETE /api/v1/users/{id}/passkeys", "DELETE /api/v1/users/{id}/totp", "DELETE /api/v1/users/{id}/links/{mc_uuid}", "POST /api/v1/users/{id}/links",
)

func routeSet(routes ...string) map[string]bool {
	set := make(map[string]bool, len(routes))
	for _, r := range routes {
		set[r] = true
	}
	return set
}

func (a *API) mounted(routes []apiRoute) []apiRoute {
	if !a.Nano {
		return routes
	}
	var kept []apiRoute
	for _, rt := range routes {
		if nanoRoutes[rt.Method+" "+rt.Pattern] {
			kept = append(kept, rt)
		}
	}
	return kept
}

func (a *API) buildFace(face apiFace, routes []apiRoute, guard func(http.Handler) http.Handler) http.Handler {
	mux := http.NewServeMux()
	auth := http.NewServeMux()
	for _, rt := range routes {
		pattern := rt.Method + " " + rt.Pattern
		if rt.Public {
			h := rt.h
			if rt.AuthDoor {
				h = a.throttleAuthDoor(h)
			}
			mux.HandleFunc(pattern, tagRoute(rt.Pattern, h))
			continue
		}
		h := rt.h
		if refusesPrograms(rt) {
			h = a.gamesOnly(h)
		}
		if isPanelUse(rt) {
			h = a.notesPanelUse(h)
		}
		if face == faceExternal {
			h = a.keyGate(rt, h)
		}
		if (face == faceInternal) != (len(rt.Callers) > 0) {
			panic(fmt.Sprintf("%s route %s %s: internal routes list their callers, external ones none", face, rt.Method, rt.Pattern))
		}
		if len(rt.Callers) > 0 {
			h = callersOnly(rt.Callers, h)
		}
		if rt.Owner {
			h = ownerOnly(h)
		}
		if rt.Admin {
			h = adminOnly(h)
		}
		if !rt.SetupAllowed {
			h = a.requireOnboarded(h)
		}
		auth.HandleFunc(pattern, tagRoute(rt.Pattern, h))
	}
	guarded := guard(auth)
	local := a.observe(face, withRecover(auth))
	signedIn := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := auth.Handler(r)
		if pattern == "" {
			writeNoRoute(w, r, mux, auth)
			return
		}
		// Record the route before authentication so refused requests retain the correct metric label.
		noteRoute(r, pattern)
		guarded.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyRoutes, local)))
	})
	mux.Handle("/api/v1/", signedIn)
	if face == faceExternal {
		mux.Handle(mcpPath, signedIn)
	}
	top := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if face == faceExternal && r.URL.Path != "/healthz" && !a.AdminEdgeAllowed(r) {
			writeError(w, r, newError(http.StatusForbidden, "access_denied",
				"operator console requests require the configured edge access path"))
			return
		}
		if _, pattern := mux.Handler(r); pattern == "" {
			writeNoRoute(w, r, mux, auth)
			return
		}
		mux.ServeHTTP(w, r)
	})
	return a.baseChain(face, top)
}

func (a *API) baseChain(face apiFace, h http.Handler) http.Handler {
	return withRequestID(a.observe(face, withSecurityHeaders(rejectCrossSiteWrites(withBodyDeadline(withRecover(h))))))
}

// writeNoRoute returns JSON 405 with Allow for known paths and JSON 404 otherwise.
func writeNoRoute(w http.ResponseWriter, r *http.Request, muxes ...*http.ServeMux) {
	var allow []string
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		probe := r.Clone(r.Context())
		probe.Method = m
		for _, mux := range muxes {
			if _, p := mux.Handler(probe); strings.Contains(p, " ") {
				allow = append(allow, m)
				break
			}
		}
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ", "))
		writeError(w, r, newError(http.StatusMethodNotAllowed, "method_not_allowed",
			"%s is not allowed here; use %s", r.Method, strings.Join(allow, ", ")))
		return
	}
	writeError(w, r, newError(http.StatusNotFound, "not_found", "no such endpoint"))
}

// requireOnboarded restricts unverified staff sessions until a verified email, passkey, TOTP, or enabled Owner password is enrolled.
func (a *API) requireOnboarded(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principalFromContext(r.Context())
		if p == nil || !staffRole(p.Role) || (!p.ViaSession && p.APIKey == "") || p.EmailVerified {
			h(w, r)
			return
		}
		hasAlt, err := a.hasNonEmailSignInFactor(r.Context(), p.UserID, p.Role)
		if err != nil {
			// Store outages are retryable.
			log.Printf("api: %s %s: onboarding check (request_id=%s): %v",
				r.Method, loggedPath(r), requestIDFromContext(r.Context()), err)
			writeError(w, r, errAuthUnavailable)
			return
		}
		if !hasAlt {
			writeError(w, r, newError(http.StatusForbidden, "setup_required",
				"owner sign-in enrollment is required before this action is available"))
			return
		}
		h(w, r)
	}
}

func hasVerifiedPasskey(creds []PasskeyCredential) bool {
	for _, c := range creds {
		if c.UserVerified {
			return true
		}
	}
	return false
}

// setupRequired must match requireOnboarded: staff need a verified email, passkey, TOTP, or (for Owner) enabled fallback password.
func setupRequired(role string, emailVerified, hasPasskey, hasTOTP, hasPassword bool) bool {
	return staffRole(role) && !emailVerified && !hasPasskey && !hasTOTP && !(isOwnerRole(role) && hasPassword)
}

type ctxKey int

const (
	ctxKeyRequestID ctxKey = iota
	ctxKeyPrincipal
	ctxKeyReqInfo
	ctxKeyCaller
	ctxKeyRoutes
)

func requestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyRequestID).(string); ok {
		return v
	}
	return ""
}

func principalFromContext(ctx context.Context) *Principal {
	if v, ok := ctx.Value(ctxKeyPrincipal).(*Principal); ok {
		return v
	}
	return nil
}

func callerFromContext(ctx context.Context) Caller {
	c, _ := ctx.Value(ctxKeyCaller).(Caller)
	return c
}

func internalSource(r *http.Request) string {
	if c := callerFromContext(r.Context()); c != "" {
		return "internal:" + string(c)
	}
	return "internal"
}

// cooldownLimiter is process-local, so replicas have independent cooldown windows.
type cooldownLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	last      map[string]time.Time
	maxWindow time.Duration
	swept     time.Time
}

// noteWindow requires mu and retains entries for the longest observed window.
func (c *cooldownLimiter) noteWindow(window time.Duration, now time.Time) {
	if window > c.maxWindow {
		c.maxWindow = window
	}
	if c.maxWindow <= 0 || now.Sub(c.swept) < bucketSweepEvery {
		return
	}
	c.swept = now
	for k, t := range c.last {
		if now.Sub(t) >= c.maxWindow {
			delete(c.last, k)
		}
	}
}

// allowed does not consume cooldown so capacity refusals can retry; nonpositive windows disable throttling.
func (c *cooldownLimiter) allowed(name string, window time.Duration) bool {
	return c.remaining(name, window) == 0
}

// remaining is how long name still has to wait; zero means it is allowed now.
func (c *cooldownLimiter) remaining(name string, window time.Duration) time.Duration {
	if window <= 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.noteWindow(window, now)
	last, ok := c.last[name]
	if !ok {
		return 0
	}
	return max(0, window-now.Sub(last))
}

// record is separate from allowed because wake writes are idempotent; the pair is not atomic.
func (c *cooldownLimiter) record(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last[name] = c.now()
}

// reserve checks and records atomically, returning the existing reservation time on refusal; nonpositive windows disable it.
func (c *cooldownLimiter) reserve(name string, window time.Duration) (time.Time, bool) {
	if window <= 0 {
		return time.Time{}, true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.now()
	c.noteWindow(window, t)
	if last, ok := c.last[name]; ok && t.Sub(last) < window {
		return last, false
	}
	c.last[name] = t
	return t, true
}

// release rolls back a reservation made at reservedAt unless a later reserve superseded it.
func (c *cooldownLimiter) release(name string, reservedAt time.Time) {
	if reservedAt.IsZero() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.last[name]; ok && last.Equal(reservedAt) {
		delete(c.last, name)
	}
}

func (c *cooldownLimiter) forget(names ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range names {
		delete(c.last, name)
	}
}

// streamLimiter bounds concurrent guarded sections per key; a non-positive max disables it.
type streamLimiter struct {
	mu  sync.Mutex
	n   map[string]int
	max int
}

func newStreamLimiter(max int) *streamLimiter {
	return &streamLimiter{n: map[string]int{}, max: max}
}

// acquire returns an idempotent release callback, or nil and false when all slots are held.
func (l *streamLimiter) acquire(key string) (release func(), ok bool) {
	if l.max <= 0 {
		return func() {}, true
	}
	l.mu.Lock()
	if l.n[key] >= l.max {
		l.mu.Unlock()
		return nil, false
	}
	l.n[key]++
	l.mu.Unlock()

	var once sync.Once
	return func() { once.Do(func() { l.release(key) }) }, true
}

func (l *streamLimiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n[key] <= 1 {
		delete(l.n, key)
		return
	}
	l.n[key]--
}

// withinRunningCap counts desired-Running servers; count-then-flip is non-atomic and may briefly overshoot during bursts.
func (a *API) withinRunningCap(ctx context.Context, info *ServerInfo, cap int) (bool, error) {
	if cap <= 0 || naming.IsSystemServer(info.Name) || info.Program != nil {
		return true, nil
	}
	if info.DesiredState == string(v1alpha1.DesiredRunning) {
		return true, nil
	}
	servers, err := a.gameServers(ctx)
	if err != nil {
		return false, err
	}
	running := 0
	for _, s := range servers {
		if s.DesiredState == string(v1alpha1.DesiredRunning) && !naming.IsSystemServer(s.Name) {
			running++
		}
	}
	return running < cap, nil
}

// requireRunningCap answers 503 at_capacity when starting the server would exceed the running-server cap.
func (a *API) requireRunningCap(w http.ResponseWriter, r *http.Request, info *ServerInfo, cap int) bool {
	ok, err := a.withinRunningCap(r.Context(), info, cap)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if !ok {
		writeError(w, r, newError(http.StatusServiceUnavailable, "at_capacity",
			"the cluster is at its running-server cap; retry once a server stops"))
	}
	return ok
}
