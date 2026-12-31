package api

import (
	"context"
	"encoding/json"
	"time"
)

type ServerRecord struct {
	Name        string
	Subdomain   string
	OwnerID     string // "" when unclaimed
	Protected   bool
	ClaimedAt   *time.Time
	CachedPhase string       // non-authoritative
	Retire      *RetireState // nil when no retirement is pending
	Tags        []string     // set by ServerByName only
	HeldSince   time.Time    // when the current ownership began; set by ServerByName only
	Idle        *IdleNotice  // nil when no idle removal is announced; set by ServerByName only
	// RemovalStarted means the reaper has begun to archive and delete the world; set by ServerByName only.
	RemovalStarted bool
	Program        bool // set by ServerByName only
}

// IdleNotice is the reaper's announcement that an idle server will be removed.
type IdleNotice struct {
	LastActiveAt time.Time
	NoticeAt     time.Time
}

// leaving reports a server that must not start because its world is being removed.
func (r *ServerRecord) leaving() bool {
	return r != nil && (r.Retire != nil || r.RemovalStarted)
}

type CollaboratorRecord struct {
	ServerName string    `json:"server_name"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	PlayerName string    `json:"player_name,omitempty"`
	Email      string    `json:"email,omitempty"`
	UserRole   string    `json:"user_role"`
	Role       string    `json:"role"`
	GrantedBy  string    `json:"granted_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type CollaboratorCandidate struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	PlayerName string `json:"player_name,omitempty"`
	Email      string `json:"email,omitempty"`
	Role       string `json:"role"`
}

type RetireState struct {
	RequestedAt time.Time `json:"requested_at"`
	Delete      bool      `json:"delete"`
	// AwaitingOffsite means the world is archived without an off-site copy yet; set by ServerByName only.
	AwaitingOffsite bool `json:"awaiting_offsite,omitempty"`
	// WorldLost means this deletion removes the world without an archive; set by the status route only.
	WorldLost bool `json:"world_lost,omitempty"`
}

// MyServerView exposes detailed lifecycle fields only for owned rows; other status fields are best effort.
type MyServerView struct {
	Name               string            `json:"name"`
	Subdomain          string            `json:"subdomain"`
	Owned              bool              `json:"owned"`
	Claimable          bool              `json:"claimable"`
	Protected          bool              `json:"protected,omitempty"`
	AccessRole         string            `json:"accessRole,omitempty"`
	Phase              string            `json:"phase,omitempty"`
	PlayersOnline      int32             `json:"playersOnline"`
	PlayersMax         int32             `json:"playersMax"`
	DisplayName        string            `json:"displayName,omitempty"`
	DesiredState       string            `json:"desiredState,omitempty"`
	AutostartPolicy    string            `json:"autostartPolicy,omitempty"`
	PlayerCountUnknown bool              `json:"playerCountUnknown,omitempty"`
	StopsInSeconds     int               `json:"stopsInSeconds,omitempty"`
	RestartsInSeconds  int               `json:"restartsInSeconds,omitempty"`
	AutoRestarts       int32             `json:"autoRestarts,omitempty"`
	StartGaveUp        bool              `json:"startGaveUp,omitempty"`
	CPU                string            `json:"cpu,omitempty"`
	Memory             string            `json:"memory,omitempty"`
	CPUMilli           *int64            `json:"cpuMilli,omitempty"`
	MemoryBytes        *int64            `json:"memoryBytes,omitempty"`
	Disk               *ServerDiskUsage  `json:"disk,omitempty"`
	DiskFull           bool              `json:"diskFull,omitempty"`
	ExtraPorts         []ServerExtraPort `json:"extraPorts,omitempty"`
	ExtraPortsPending  bool              `json:"extraPortsPending,omitempty"`
	Entry              *ServerEntry      `json:"entry,omitempty"`
	Retiring           *RetireState      `json:"retiring,omitempty"`
	Idle               *IdleNotice       `json:"-"`
	RemovalAt          *time.Time        `json:"removalAt,omitempty"`
	Tags               []string          `json:"tags,omitempty"`
}

type ServerOwnership struct {
	// OwnerID is "" while unclaimed; compare it, not Owner, to decide whose server it is.
	OwnerID   string
	Owner     string // display identity: email, or username without one; "" while unclaimed
	Username  string // the owner's username; "" while unclaimed
	Protected bool
	// Retire=nil means no request; pending deletion prevents claims.
	Retire *RetireState
	Idle   *IdleNotice
	// RemovalStarted means the reaper has begun to archive and delete the world.
	RemovalStarted bool
}

// Actor is display text; ActorUserID is the binding attribution.
type AuditEntry struct {
	Actor       string
	ActorUserID string
	Source      string
	Action      string
	ServerName  string
	RequestID   string
	ClientIP    string // empty for internal callers
	UserAgent   string
	Payload     []byte    // valid JSON or nil (stored as NULL)
	At          time.Time // zero for an entry written right after its action
}

// AuditRecord is one stored audit_logs row; columns without a value serialize as null.
type AuditRecord struct {
	ID          int64           `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	Actor       string          `json:"actor"`
	ActorUserID *string         `json:"actor_user_id"`
	Source      string          `json:"source"`
	Action      string          `json:"action"`
	ServerName  *string         `json:"server_name"`
	RequestID   *string         `json:"request_id"`
	ClientIP    *string         `json:"client_ip"`
	UserAgent   *string         `json:"user_agent"`
	Payload     json.RawMessage `json:"payload"`
}

// AuditQuery filters ListAudit; a zero field does not filter, and BeforeID 0 starts at the newest row.
type AuditQuery struct {
	Actor    string    // case-insensitive substring
	Actions  []string  // prefixes, any of which may match; * stands for any text
	Server   string    // exact name, or the username of a user record
	Since    time.Time // inclusive
	Until    time.Time // exclusive
	Keyword  string    // case-insensitive substring of actor, action, server name or payload text
	BeforeID int64     // only rows with a smaller id
	Exclude  []string  // exact actions to leave out
	Limit    int
}

// BackupView is one row of GET /api/v1/backups; it omits backup_ref, the internal storage handle.
type BackupView struct {
	ID              string    `json:"id"`
	ServerName      string    `json:"server_name"`
	FormerOwner     string    `json:"former_owner,omitempty"`
	FormerOwnerName string    `json:"former_owner_name,omitempty"`
	SizeBytes       int64     `json:"size_bytes"`
	Reason          string    `json:"reason"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	// Corrupt blocks restore; SkippedEntries counts links, devices and sockets excluded from the archive.
	Corrupt        bool       `json:"corrupt,omitempty"`
	VerifiedAt     *time.Time `json:"verified_at,omitempty"`
	SkippedEntries int        `json:"skipped_entries,omitempty"`
	// Software is the server software the world ran on when it was archived, absent when unknown.
	Software json.RawMessage `json:"software,omitempty"`
}

// BackupListOpts.Server empty includes every server in the caller's scope.
type BackupListOpts struct {
	Server string
	// Detached keeps only archives made before the live server of that name got its present owner, without those of login and lobby.
	Detached bool
	Limit    int
	Offset   int
}

const (
	DefaultBackupListLimit = 20
	MaxBackupListLimit     = 100
)

// BackupRecord drives a restore; BackupRef and FormerOwner are never serialized to the client.
type BackupRecord struct {
	ID          string
	ServerName  string
	FormerOwner string
	BackupRef   string
	SizeBytes   int64
	Corrupt     bool
	SHA256      string // empty for archives written before digests were kept
	CreatedAt   time.Time
	Reason      string
	// Guarded keeps administrators away from the backups of a protected server that was deleted.
	Guarded bool
}

type StaffUser struct {
	ID            string
	Username      string
	Email         string
	Role          string
	EmailVerified bool
}

// TOTPRecord stores one user's encrypted TOTP secret and replay watermark.
type TOTPRecord struct {
	UserID       string
	SecretEnc    []byte
	Pending      bool
	LastUsedStep int64
	CreatedAt    time.Time
	ConfirmedAt  *time.Time
	// NextSecretEnc replaces an enabled secret once its first code is confirmed.
	NextSecretEnc []byte
	NextCreatedAt time.Time
}

// enrolling returns the secret that still waits for its first code.
func (t TOTPRecord) enrolling() (secretEnc []byte, since time.Time, ok bool) {
	if t.Pending {
		return t.SecretEnc, t.CreatedAt, true
	}
	return t.NextSecretEnc, t.NextCreatedAt, len(t.NextSecretEnc) > 0
}

// PasskeyCredential is one bound passkey; it holds only public attestation material.
type PasskeyCredential struct {
	ID             string
	UserID         string
	CredentialID   string // base64url
	Domain         string // WebAuthn domain it was registered for; it signs in on no other
	PublicKey      string // base64 COSE key
	SignCount      uint32
	AAGUID         string
	Name           string
	CreatedAt      time.Time
	LastUsedAt     *time.Time // nil until a passkey sign-in or step-up
	UserVerified   bool
	BackupEligible bool
	BackupState    bool
}

type SessionedUser struct {
	ID            string
	Username      string
	Email         string
	Role          string
	EmailVerified bool
	LastSeenAt    time.Time // as last recorded by TouchSession, up to sessionTouchEvery stale
}

// NewSession is one session to record at sign-in; TokenHash is the sha-256 of the cookie value.
type NewSession struct {
	TokenHash string
	UserID    string
	CreatedAt time.Time // API clock; the staff idle cutoff measures from it
	ExpiresAt time.Time
	UserAgent string
	ClientIP  string
	Checked   SignInCredential
}

// SignInCredential names the stored credential a sign-in was checked against; it stays zero for a bind code.
type SignInCredential struct {
	OwnerPasswordHash string
	TOTPSecretEnc     []byte
	PasskeyID         string // base64url credential id
	Email             string // address the mail code was sent to
}

// KeptAccess names the caller's session and remembered device, which stay when all other access ends.
type KeptAccess struct {
	SessionHash string
	DeviceID    string
}

type OpLoginRequest struct {
	ID        string
	UserID    string
	Username  string
	Email     string
	Status    opLoginStatus
	Consumed  bool // consumed_at is set (single-use guard)
	ExpiresAt time.Time
	CreatedAt time.Time
	ClientIP  string
	UserAgent string
}

type NewOpLoginRequest struct {
	ID, UserID, Email   string
	ClientIP, UserAgent string
	ExpiresAt           time.Time
}

// MigrationView fields remain unset until their step; ConfirmSession is the proving session's token hash.
type MigrationView struct {
	ID             string
	SourceUserID   string
	TargetUserID   string
	State          string
	ConfirmFactor  string
	ConfirmSession string
	ConfirmedAt    *time.Time
	CodeExpiresAt  *time.Time
	CreatedAt      time.Time
}

// RedeemedMigration names the retired source; SourceEmail is empty when its address was unverified.
type RedeemedMigration struct {
	SourceUserID string
	SourceEmail  string
	Servers      []string
}

// BindRedemption names in ReplacedStaffID the staff account that lost its unconfirmed link, if any.
type BindRedemption struct {
	UserID          string
	MCUUID          string
	AuthSource      string
	ReplacedStaffID string
}

type ResizePolicy uint8

const (
	ResizePolicyStandard ResizePolicy = iota
	ResizePolicyAdmin
)

type Repo interface {
	Ping(ctx context.Context) error

	ServerBySubdomain(ctx context.Context, subdomain string) (*ServerRecord, error)
	ServerByName(ctx context.Context, name string) (*ServerRecord, error)
	IsLinked(ctx context.Context, userID string) (bool, error)
	CreateLinkCode(ctx context.Context, code, mcUUID, authSource string, expiresAt time.Time) error
	// CreateLinkOnlyCode stores a code that RedeemPlayerBindCode refuses for an existing player account with ErrCodeLinkOnly.
	CreateLinkOnlyCode(ctx context.Context, code, mcUUID, authSource string, expiresAt time.Time) error
	// VerifyLinkCode consumes the code, takes over a deleted account's link or an unconfirmed staff link, and returns ErrConflict for any other owner.
	VerifyLinkCode(ctx context.Context, userID, code string, now time.Time) (mcUUID, authSource string, err error)
	// RedeemPlayerBindCode creates no account for an empty newUserID, replaces an unconfirmed staff link only for notStaff, and changes nothing when it refuses.
	RedeemPlayerBindCode(ctx context.Context, newUserID, code string, notStaff bool, now time.Time) (BindRedemption, error)
	// QuotaCheck is advisory, excludes excludeName from existing usage, treats unset caps as unlimited and returns ErrQuotaExceeded for a server that does not fit.
	QuotaCheck(ctx context.Context, userID string, excludeName string, incoming ResourceSpec) error
	// ClaimServer atomically checks owner and quota and resets activity; false means already claimed.
	ClaimServer(ctx context.Context, name, userID string) (bool, error)
	UserInAllowlist(ctx context.Context, name, userID string) (bool, error)
	UUIDInAllowlist(ctx context.Context, name, mcUUID string) (bool, error)
	// ServerAllowlist lists the wake allowlist, newest first, including revoked entries.
	ServerAllowlist(ctx context.Context, name string) ([]AllowlistEntry, error)
	// SetAllowlistWake retains revoked entries until ownership changes so rejoining cannot restore access.
	SetAllowlistWake(ctx context.Context, name, mcUUID string, canWake bool) error
	// RequestRetire keeps the first request time and a pending deletion, refuses to delete an entry server, and returns ErrConflict unless owner and protection match.
	RequestRetire(ctx context.Context, name, owner string, deleteServer, protected bool) (RetireState, error)
	// CancelRetire requires mayCancelDelete for a pending deletion, otherwise ErrConflict; ErrRemovalStarted means the world is already going.
	CancelRetire(ctx context.Context, name string, mayCancelDelete bool) error
	// UserByMCUUID returns ErrNotFound for missing, disabled or deleted accounts.
	UserByMCUUID(ctx context.Context, mcUUID string) (userID string, err error)
	// RecordJoin clears inactivity warnings, preserves revoked wake entries and keeps the stored name for an empty playerName.
	RecordJoin(ctx context.Context, name, mcUUID, playerName string) error
	MyServers(ctx context.Context, userID string) ([]MyServerView, error)
	// ServerOwners omits deleted servers and uses empty OwnerID for unclaimed ones.
	ServerOwners(ctx context.Context) (map[string]ServerOwnership, error)
	// AssignPreview reports the current owner and the caps userID would pass with one more server of size res.
	AssignPreview(ctx context.Context, name, userID string, res ResourceSpec) (owner string, over []QuotaExcess, err error)
	// AssignServer returns the previous owner, with ErrQuotaExceeded unless allowOver and ErrConflict when a non-nil expectedOwner is outdated.
	AssignServer(ctx context.Context, name, userID string, expectedOwner *string, res ResourceSpec, allowOver bool) (previous string, over []QuotaExcess, err error)
	// ServerTags lists the tags of live servers that have any.
	ServerTags(ctx context.Context) (map[string][]string, error)
	// SetServerTags replaces the whole validated tag set, with ErrConflict when a non-nil base differs from the stored tags and ErrNotFound without a live server.
	SetServerTags(ctx context.Context, name string, tags, base []string) error
	// ServerNoticeRecipients is the owner's verified email, or every Owner's if unclaimed.
	ServerNoticeRecipients(ctx context.Context, server string) ([]string, error)
	AllBackups(ctx context.Context, opts BackupListOpts) ([]BackupView, int, error)
	// BackupsForAdmin hides others' guarded backups and those of protected servers where adminUserID lacks collaborator access.
	BackupsForAdmin(ctx context.Context, adminUserID string, opts BackupListOpts) ([]BackupView, int, error)
	// BackupsForUser lists the backups userID owned when they were made and, for collaborators, those made since the present owner received the server.
	BackupsForUser(ctx context.Context, userID string, opts BackupListOpts) ([]BackupView, int, error)
	// SetServerProtected, when it turns protection on, withdraws a pending removal and makes actorID the author of other admins' schedules.
	SetServerProtected(ctx context.Context, name string, protected bool, actorID string) (withdrawn bool, err error)
	ServerCollaborators(ctx context.Context, name string) ([]CollaboratorRecord, error)
	// CollaboratorCandidates finds active accounts other than platform Owners, the server's owner and its collaborators by part of the username or in-game name, or the whole email.
	CollaboratorCandidates(ctx context.Context, server, query string, limit int) ([]CollaboratorCandidate, error)
	UserCollaboratorRole(ctx context.Context, name, userID string) (string, error)
	UserCollaboratorRoles(ctx context.Context, userID string) (map[string]string, error)
	HasAnyCollaboratorAccess(ctx context.Context, userID string) (bool, error)
	// UpsertServerCollaborator returns ErrConflict when ownerID no longer owns the server.
	UpsertServerCollaborator(ctx context.Context, name, ownerID, userID, role, grantedBy string) (*CollaboratorRecord, error)
	// ChangeCollaboratorRole is UpsertServerCollaborator for a present collaborator, with ErrCollaboratorChanged unless the role is from or already role.
	ChangeCollaboratorRole(ctx context.Context, name, ownerID, userID, from, role, grantedBy string) (*CollaboratorRecord, error)
	DeleteServerCollaborator(ctx context.Context, name, userID string) error
	LatestBackup(ctx context.Context, serverName string) (*BackupRecord, error)
	// HoldBackup keeps retention from removing the backup before until; ErrNotFound means it is already gone.
	HoldBackup(ctx context.Context, id string, until time.Time) error
	// LatestWorldCopy is the newest intact copy of the world as it is now: after a restore or a change of owner, the restored or inherited backup until a newer one exists.
	LatestWorldCopy(ctx context.Context, serverName string) (*BackupRecord, error)
	// WorldCopyForRebuild is LatestWorldCopy without the backups made since a rebuild replaced the database.
	WorldCopyForRebuild(ctx context.Context, serverName string) (*BackupRecord, error)
	// WorldChangedAt is when the current owner's world was last played, edited or received with a backup, zero when it never was.
	WorldChangedAt(ctx context.Context, serverName string) (time.Time, error)
	// RecordRestore notes the archive that replaced the world at the given time; an older restore changes nothing.
	RecordRestore(ctx context.Context, serverName, backupRef string, at time.Time) error
	// RestoredSinceRebuild is the id of the backup restored into the server's world after a rebuild replaced the database, "" when there is none.
	RestoredSinceRebuild(ctx context.Context, serverName string) (string, error)
	// UsedSince reports whether the server was played, changed by anyone but a rebuild, or handed over after since.
	UsedSince(ctx context.Context, serverName string, since time.Time) (bool, error)
	// MarkBackupsCorrupt takes the backups with these archive references out of every list of restorable copies.
	MarkBackupsCorrupt(ctx context.Context, refs []string) error
	BackupByID(ctx context.Context, id string) (*BackupRecord, error)
	// ExpireBackup removes restore and budget eligibility immediately; retention and offsite sync clean up archive bytes later.
	ExpireBackup(ctx context.Context, id string, at time.Time) error
	// SetArchivePolicy applies the change like CompareAndSetSetting and moves kept backups' expiry out to the given retention by reason, never closer.
	SetArchivePolicy(ctx context.Context, change SettingChange, byReason map[string]time.Duration) error
	// LastBackupRequest returns zero when no manual backup was accepted between since and now.
	LastBackupRequest(ctx context.Context, serverName string, since time.Time) (time.Time, error)
	// BackupRecordedSince reports a manual backup taken at or after since, even one deleted by now.
	BackupRecordedSince(ctx context.Context, serverName string, since time.Time) (bool, error)
	BackupStoreBytes(ctx context.Context) (int64, error)
	OwnerBackupStoreBytes(ctx context.Context, ownerID string) (used int64, owners int, err error)
	// SeedServer reuses a deleted or abandoned row; a live one is ErrServerExists and a taken subdomain ErrConflict.
	SeedServer(ctx context.Context, name, subdomain string, cpuMilli, memoryMB, storageMB int) error
	// SeedOwnedServer checks effective quotas and inserts ownership atomically; absent quotas disable self-service creation.
	SeedOwnedServer(ctx context.Context, name, subdomain, userID string, res ResourceSpec) (time.Time, error)
	// SeedProgram is SeedOwnedServer for a program, or SeedServer when ownerID is empty.
	SeedProgram(ctx context.Context, name, ownerID string, res ResourceSpec) (time.Time, error)
	DiscardSeededServer(ctx context.Context, name, ownerID string, claimedAt time.Time) error
	SelfServiceState(ctx context.Context, userID string) (QuotaState, error)
	// ModTags returns what the mods of every live server define, as software.ModTags names it, those read last first.
	ModTags(ctx context.Context) ([]map[string][]string, error)
	UpdateServerResources(ctx context.Context, name string, cpuMilli, memoryMB, storageMB int) error
	UpdateUnownedServerResources(ctx context.Context, name string, cpuMilli, memoryMB, storageMB int) error
	// ResizeServer serializes with claims, enforces quota policy and returns previous values; absent live rows are unchanged.
	ResizeServer(ctx context.Context, name string, to ResourceSpec, policy ResizePolicy) (prev ResourceSpec, err error)
	// PatchServerPorts locks the server row and checks a nonempty ownerID before apply.
	PatchServerPorts(ctx context.Context, name, ownerID string, apply func() error) error
	Audit(ctx context.Context, e AuditEntry) error
	// AuditOnce repeats an insert whose answer was lost: e, whose At is set, is stored unless its row is there already.
	AuditOnce(ctx context.Context, e AuditEntry) error
	// ListAudit returns rows matching q, newest id first.
	ListAudit(ctx context.Context, q AuditQuery) ([]AuditRecord, error)
	CountAuthFailures(ctx context.Context, since time.Time) (int, error)

	// CreateEmailOTP supersedes live codes for the same (user,purpose), storing only the hash.
	CreateEmailOTP(ctx context.Context, id, userID, email, codeHash, purpose string, expiresAt time.Time) error
	// AddLoginEmailOTP keeps recent codes live so unauthenticated starts cannot invalidate existing sign-in proof.
	AddLoginEmailOTP(ctx context.Context, id, userID, email, codeHash, purpose string, now, expiresAt time.Time) error
	// VerifyEmailOTP consumes a match but leaves the code live on an email conflict; replacing a verified address ends access like RevokeOtherUserSessions.
	VerifyEmailOTP(ctx context.Context, userID, purpose, codeHash string, now time.Time, keep KeptAccess) (email string, ended int, err error)
	// ChangeOwnEmail returns ErrLastLoginMethod when the verified address is the last sign-in method; replacing it ends access like RevokeOtherUserSessions.
	ChangeOwnEmail(ctx context.Context, userID, email string, on SignInSupport, keep KeptAccess) (ended int, err error)
	// ConsumeLoginEmailOTP consumes all live codes on a match, applies OTP lockout rules and never changes account identity.
	// deviceID names a browser that has signed in to the account, or is empty; each such browser has its own failure budget.
	ConsumeLoginEmailOTP(ctx context.Context, userID, purpose, deviceID, codeHash string, now time.Time) error
	// OTPLockedUntil returns zero without a current account lock; starts must not mail codes into a locked account.
	OTPLockedUntil(ctx context.Context, userID, purpose, deviceID string, now time.Time) (time.Time, error)

	CreateOpLoginRequest(ctx context.Context, req NewOpLoginRequest) error
	OpLoginRequestByID(ctx context.Context, id string) (*OpLoginRequest, error)
	// ListPendingOpLogins returns pending, unconsumed, unexpired requests oldest first.
	ListPendingOpLogins(ctx context.Context, now time.Time) ([]OpLoginRequest, error)
	ApproveOpLogin(ctx context.Context, id, approverUserID string, now time.Time) error
	ConsumeOpLoginRequest(ctx context.Context, id string, now time.Time) error

	CreatePasskeyChallenge(ctx context.Context, id, userID, purpose string, sessionData []byte, expiresAt time.Time) error
	ConsumePasskeyChallengeByUser(ctx context.Context, userID, purpose string, now time.Time) (sessionData []byte, err error)
	// AddPasskeyLoginChallenge keeps existing challenges, prunes expired or consumed ones and enforces the per-source live cap; an empty userID belongs to no account.
	AddPasskeyLoginChallenge(ctx context.Context, id, userID, purpose, source, challenge string, sessionData []byte, now, expiresAt time.Time) error
	ConsumePasskeyLoginChallenge(ctx context.Context, userID, purpose, challenge string, now time.Time) (sessionData []byte, err error)
	// CreateDiscoverableChallenge enforces per-source and global live-row bounds after pruning expired challenges.
	CreateDiscoverableChallenge(ctx context.Context, id, source string, sessionData []byte, now, expiresAt time.Time) error
	// ConsumeDiscoverableChallenge atomically consumes once; unknown, expired and consumed handles share ErrPasskeyChallengeInvalid.
	ConsumeDiscoverableChallenge(ctx context.Context, id string, now time.Time) (sessionData []byte, err error)
	CreatePasskeyCredential(ctx context.Context, c PasskeyCredential) error
	PasskeyCredentialsForUser(ctx context.Context, userID string) ([]PasskeyCredential, error)
	// DeletePasskeyCredential returns ErrLastPasskey when no other sign-in method is left, and otherwise ends access like RevokeOtherUserSessions.
	DeletePasskeyCredential(ctx context.Context, userID, id string, on SignInSupport, keep KeptAccess) (ended int, err error)
	// DeleteAllPasskeyCredentialsForUser must be paired with a session revoke; zero rows is success.
	DeleteAllPasskeyCredentialsForUser(ctx context.Context, userID string) error

	// StageTOTP leaves an enabled secret in use until ConfirmTOTP replaces it.
	StageTOTP(ctx context.Context, userID string, secretEnc []byte, now time.Time) error
	GetTOTP(ctx context.Context, userID string) (TOTPRecord, error)
	// ConfirmTOTP enables the staged secretEnc and returns ErrNotFound when another one was staged since; a non-nil keep ends access like RevokeOtherUserSessions.
	ConfirmTOTP(ctx context.Context, userID string, secretEnc []byte, step int64, now time.Time, keep *KeptAccess) (ended int, err error)
	// ConsumeTOTPStep reports false when the step was used before or secretEnc is no longer the enabled secret.
	ConsumeTOTPStep(ctx context.Context, userID string, secretEnc []byte, step int64) (bool, error)
	DeleteTOTP(ctx context.Context, userID string) error
	// RemoveOwnTOTP returns ErrLastLoginMethod when no other sign-in method would be left, and otherwise ends access like RevokeOtherUserSessions.
	RemoveOwnTOTP(ctx context.Context, userID string, on SignInSupport, keep KeptAccess) (ended int, err error)
	ListAllTOTPRecords(ctx context.Context) ([]TOTPRecord, error)
	UpdateTOTPSecretEnc(ctx context.Context, userID string, secretEnc []byte) error
	GetOwnerPasswordHash(ctx context.Context, userID string) (string, error)
	// SetOwnerPasswordFallback ends access like RevokeOtherUserSessions when it replaces or clears an earlier password.
	SetOwnerPasswordFallback(ctx context.Context, userID, hash string, keep KeptAccess) (ended int, err error)
	// DisableOwnerPassword returns ErrLastLoginMethod when no other sign-in method would be left, and otherwise ends access like RevokeOtherUserSessions.
	DisableOwnerPassword(ctx context.Context, userID string, on SignInSupport, keep KeptAccess) (ended int, err error)
	ReserveFactorAttempt(ctx context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (bool, time.Duration, error)
	// FactorAttemptWait returns how long ReserveFactorAttempt would refuse, or zero, without spending an attempt.
	FactorAttemptWait(ctx context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (time.Duration, error)
	RefundFactorAttempt(ctx context.Context, bucketKey string) error
	ClearFactorAttempt(ctx context.Context, bucketKey string) error
	// ClearFactorAttempts drops every bucket whose key starts with bucketPrefix and returns the dropped keys.
	ClearFactorAttempts(ctx context.Context, bucketPrefix string) ([]string, error)
	// ClearOTPFailures reopens the mail-code budgets of userID on every browser.
	ClearOTPFailures(ctx context.Context, userID string) error
	// UpsertTrustedDevice returns ErrNotFound when the session was revoked in the meantime.
	UpsertTrustedDevice(ctx context.Context, userID, deviceID, sessionHash string, now, expiresAt time.Time, maxActive int) error
	IsTrustedDeviceActive(ctx context.Context, userID, deviceID string, now time.Time) (bool, error)
	// AdvanceCredentialSignCount requires accepted clone policy; missing credentials are a no-op and counters cannot regress.
	AdvanceCredentialSignCount(ctx context.Context, credentialID string, newSignCount uint32, usedAt time.Time) error

	IsUsernameBlacklisted(ctx context.Context, mcUUID string) (bool, error)
	ListPlayerBlacklist(ctx context.Context) ([]BlacklistEntry, error)
	// AddPlayerBlacklist reports whether the entry is new and returns ErrConflict for a confirmed identity of an admin or Owner.
	AddPlayerBlacklist(ctx context.Context, e BlacklistEntry) (bool, error)
	RemovePlayerBlacklist(ctx context.Context, mcUUID string) error

	// ThirdPartyName returns the in-game name last given to mcUUID under profileName and the same sources, or ErrNotFound.
	ThirdPartyName(ctx context.Context, mcUUID, profileName, sourcesRevision string) (string, error)
	// HoldsThirdPartyName reports whether gameName, ignoring case, was ever given to mcUUID.
	HoldsThirdPartyName(ctx context.Context, mcUUID, gameName string) (bool, error)
	// SaveThirdPartyName returns ErrConflict when gameName, ignoring case, was ever given to another player.
	SaveThirdPartyName(ctx context.Context, mcUUID, profileName, gameName, sourcesRevision string) error

	// SavePlayerProfile keeps the in-game name and skin address of the player's latest login.
	SavePlayerProfile(ctx context.Context, mcUUID, gameName, skinURL string) error
	// PlayerSkin is empty for a player without a skin of their own and returns ErrNotFound for one who never logged in.
	PlayerSkin(ctx context.Context, mcUUID string) (string, error)
	// PlayersByName maps each of names, ignoring case, to the UUID of the player who last logged in under it.
	PlayersByName(ctx context.Context, names []string) (map[string]string, error)

	UserByUsername(ctx context.Context, username string) (*StaffUser, error)
	UserByID(ctx context.Context, id string) (*StaffUser, error)
	// UserByEmail is case-insensitive and resolves only verified addresses on live accounts, regardless of role.
	UserByEmail(ctx context.Context, email string) (*StaffUser, error)
	UpsertOwner(ctx context.Context, id, username, email string) error
	SignInConfigured(ctx context.Context) (bool, error)
	// CreateSession returns ErrNotFound when the account is closed or disabled, or no longer holds s.Checked.
	CreateSession(ctx context.Context, s NewSession) error
	// SessionUser requires an unrevoked, unexpired session on a live account.
	SessionUser(ctx context.Context, tokenHash string, now time.Time) (*SessionedUser, error)
	// TouchSession records activity at now and extends a live session to expiresAt; it never moves either backwards, and an absent session is not an error.
	TouchSession(ctx context.Context, tokenHash string, now, expiresAt time.Time) error

	// CreateAPIToken fills CreatedAt, or returns ErrAPITokenLimit when the user already has limit live keys and ErrNotFound when the session that asked has ended.
	CreateAPIToken(ctx context.Context, t *APIToken, hash, sessionHash string, limit int, now time.Time) error
	// CreateOAuthGrant is CreateAPIToken for an application, with its own limit; the key works once the code is redeemed.
	CreateOAuthGrant(ctx context.Context, t *APIToken, g OAuthGrant, sessionHash string, limit int, now time.Time) error
	// RedeemOAuthCode returns the key and the end of its access token, or ErrNotFound for a wrong or expired code;
	// a code used before revokes the key, which comes back with ErrOAuthReplayed.
	RedeemOAuthCode(ctx context.Context, q OAuthRedemption, next OAuthTokenHashes, now time.Time) (*APIToken, time.Time, error)
	// RefreshOAuthGrant answers like RedeemOAuthCode and accepts the refresh token it replaced last for the time of retry.
	RefreshOAuthGrant(ctx context.Context, presented, clientID string, next OAuthTokenHashes, retry time.Duration, now time.Time) (*APIToken, time.Time, error)

	// CreateApproval stores q, or fills q with the same request that already waits and returns false;
	// it returns ErrApprovalLimit when limit requests of the key wait and ErrNotFound when the key has ended.
	CreateApproval(ctx context.Context, q *Approval, limit int, now time.Time) (bool, error)
	// ListApprovals lists the newest requests of the user, or of one key unless keyID is empty.
	ListApprovals(ctx context.Context, userID, keyID string, limit int, now time.Time) ([]Approval, error)
	Approval(ctx context.Context, userID, keyID, id string, now time.Time) (*Approval, error)
	// DecideApproval moves a waiting request to its next status and returns it with its body, or ErrConflict when it no longer waits.
	DecideApproval(ctx context.Context, userID, id string, to ApprovalStatus, now time.Time) (*Approval, error)
	FinishApproval(ctx context.Context, q *Approval) error
	// ListAPITokens lists the user's live keys, newest first.
	ListAPITokens(ctx context.Context, userID string, now time.Time) ([]APIToken, error)
	// RevokeAPIToken returns ErrNotFound for another user's or an already revoked key.
	RevokeAPIToken(ctx context.Context, userID, id string, now time.Time) error
	// APITokenUser resolves a live key of an active account.
	APITokenUser(ctx context.Context, hash string, now time.Time) (*StaffUser, *APIToken, error)
	TouchAPIToken(ctx context.Context, id string, now time.Time) error
	RevokeSession(ctx context.Context, tokenHash string) error
	RevokeUserSession(ctx context.Context, userID, tokenHash string) error
	// RevokeOtherUserSessions ends every session and remembered device of userID except keep, all API keys and all sign-in links, and returns the number of ended sessions.
	RevokeOtherUserSessions(ctx context.Context, userID string, keep KeptAccess) (ended int, err error)

	// CreateSetupToken replaces userID's earlier one-time sign-in links with the one stored by tokenHash.
	CreateSetupToken(ctx context.Context, tokenHash, userID string, expiresAt time.Time) error
	// SetupTokenUser returns the live account of an unspent link without spending it, or ErrNotFound.
	SetupTokenUser(ctx context.Context, tokenHash string, now time.Time) (*StaffUser, error)
	// RedeemSetupToken atomically spends the token and creates its user's session, ignoring s.UserID; failure leaves the token usable.
	RedeemSetupToken(ctx context.Context, tokenHash string, now time.Time, s NewSession) (userID string, err error)

	// GetSetting returns raw jsonb or ErrNotFound; callers choose their refresh policy.
	GetSetting(ctx context.Context, key string) ([]byte, error)
	SetSetting(ctx context.Context, key string, value []byte) error
	// CompareAndSetSetting returns ErrConflict on a concurrent edit; a nil expected creates only a never-written setting.
	CompareAndSetSetting(ctx context.Context, key string, expected, value []byte) error
	// CompareAndSetSettings applies every change like CompareAndSetSetting, or none of them.
	CompareAndSetSettings(ctx context.Context, changes ...SettingChange) error

	ListUsers(ctx context.Context, opts ListUsersOpts) ([]UserView, int, error)
	// UserDetail includes deleted users because their rows remain for auditing.
	UserDetail(ctx context.Context, userID string) (*UserDetail, error)
	CreateUser(ctx context.Context, input CreateUserInput, createdBy string) (*UserView, error)
	UpdateUser(ctx context.Context, userID string, patch UpdateUserInput, updatedBy string) (*UserView, error)
	// DeleteUser removes access and credentials, keeps the audit identity and retires the servers, then runs takeDown for each of them and only logs its errors.
	DeleteUser(ctx context.Context, userID, deletedBy string, takeDown func(context.Context, string) error) error
	// SetUserDisabled flips the disabled flag of a live user, revoking all existing access when disabling; ErrNotFound if unknown or deleted.
	SetUserDisabled(ctx context.Context, userID string, disabled bool) error

	// GetQuotas returns the user's quotas row, or a zero-value view when none exists (default quota applies, see readQuota).
	GetQuotas(ctx context.Context, userID string) (*QuotaView, error)
	// SetQuotas replaces the quotas row: a nil field is NULL (unlimited), any other value is the cap, 0 included; ErrConflict when q.Revision is outdated.
	SetQuotas(ctx context.Context, userID string, q QuotaInput, setBy string) (*QuotaView, error)
	// ClearQuotas returns the user to the default quota; ErrConflict when a non-empty revision is outdated.
	ClearQuotas(ctx context.Context, userID, revision string) (*QuotaView, error)

	ListUserSessions(ctx context.Context, userID string, now time.Time) ([]SessionView, error)
	// RevokeAllUserSessions revokes every session, API key, remembered device and unused sign-in link of userID; having none is not an error.
	RevokeAllUserSessions(ctx context.Context, userID string) error

	ListUserLinks(ctx context.Context, userID string) ([]LinkedAccount, error)
	// SavePlayerName stores the in-game name of a linked player and does nothing for an unlinked one.
	SavePlayerName(ctx context.Context, mcUUID, name string) error
	// UnlinkOwnAccount returns ErrLastLoginMethod for the only link when no other sign-in method would be left, and otherwise ends access like RevokeOtherUserSessions.
	UnlinkOwnAccount(ctx context.Context, userID, mcUUID string, on SignInSupport, keep KeptAccess) (ended int, err error)
	UnlinkAccount(ctx context.Context, userID, mcUUID string) error
	// LinkAccount stores an unconfirmed link; ErrNotFound for a retired account, ErrConflict for another account's identity.
	LinkAccount(ctx context.Context, userID, mcUUID, authSource string) error
	// LinkStaffAccount is LinkAccount for an active admin or Owner, and returns ErrNotFound for everyone else.
	LinkStaffAccount(ctx context.Context, userID, mcUUID, authSource string) error

	// StartMigration puts a live source account into migrate mode, superseding any unfinished migration; ErrNotFound for a retired account.
	StartMigration(ctx context.Context, id, sourceUserID string, now time.Time) error
	MigrationForSource(ctx context.Context, sourceUserID string) (*MigrationView, error)
	// ConfirmMigration accepts initiated, expired or other-session confirmation states; other transitions return ErrConflict.
	ConfirmMigration(ctx context.Context, sourceUserID, factor, session string, now time.Time) error
	// IssueMigrationCode requires fresh same-session confirmation; callers must validate a live target distinct from the source.
	IssueMigrationCode(ctx context.Context, sourceUserID, targetUserID, session, codeHash string, now, expiresAt time.Time) error
	// RedeemMigration atomically transfers ownership and retires the source; quota refusals preserve the code and credentials never move.
	RedeemMigration(ctx context.Context, targetUserID, codeHash string, now time.Time) (*RedeemedMigration, error)
}

type SettingChange struct {
	Key             string
	Expected, Value []byte
}

type ListUsersOpts struct {
	Query  string // substring match on username, email, in-game name or Minecraft UUID
	Role   string // exact role match ("admin" / "user"), or "" for all
	Hidden string // "true" = disabled only, "false" = enabled only, "" = all
	Limit  int    // page size; 0 → default 20
	Offset int
}

// UserView.PlayerName and MCUUID are set by ListUsers and UserDetail only; the name is empty until a linked player logs in to the game.
type UserView struct {
	ID            string    `json:"id"`
	Username      string    `json:"username"`
	PlayerName    string    `json:"player_name,omitempty"`
	MCUUID        string    `json:"mc_uuid,omitempty"`
	Email         string    `json:"email,omitempty"`
	Role          string    `json:"role"`
	Disabled      bool      `json:"disabled"`
	EmailVerified bool      `json:"email_verified"`
	ServerCount   int       `json:"server_count"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type UserDetail struct {
	UserView
	DeletedAt      *time.Time      `json:"deleted_at,omitempty"`
	LinkedAccounts []LinkedAccount `json:"linked_accounts,omitempty"`
}

// AllowlistEntry retains revoked entries; Username is empty without a live linked account.
type AllowlistEntry struct {
	MCUUID     string    `json:"mc_uuid"`
	PlayerName string    `json:"player_name,omitempty"`
	Username   string    `json:"username,omitempty"`
	AddedAt    time.Time `json:"added_at"`
	CanWake    bool      `json:"can_wake"`
}

// BlacklistEntry bars a game identity platform-wide; Username is empty when the source could not name it.
type BlacklistEntry struct {
	MCUUID        string    `json:"mc_uuid"`
	Username      string    `json:"username"`
	Reason        string    `json:"reason"`
	BlacklistedAt time.Time `json:"blacklisted_at"`
}

type LinkedAccount struct {
	MCUUID     string    `json:"mc_uuid"`
	PlayerName string    `json:"player_name,omitempty"`
	AuthSource string    `json:"auth_source"`
	VerifiedAt time.Time `json:"verified_at"`
	// Confirmed links were proven with an in-game code; only they may approve operator sign-ins.
	Confirmed bool `json:"confirmed"`
}

type CreateUserInput struct {
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role"`
}

type UpdateUserInput struct {
	Username *string `json:"username,omitempty"`
	Email    *string `json:"email,omitempty"`
	Role     *string `json:"role,omitempty"`
}

// QuotaView is the admin-visible quotas row; Custom is false when the user has no row of their own (default quota applies).
type QuotaView struct {
	UserID       string `json:"user_id"`
	Custom       bool   `json:"custom"`
	MaxServers   *int   `json:"max_servers,omitempty"`
	MaxCPUMilli  *int   `json:"max_cpu_milli,omitempty"`
	MaxMemoryMB  *int   `json:"max_memory_mb,omitempty"`
	MaxStorageGB *int   `json:"max_storage_gb,omitempty"`
	Revision     string `json:"revision"`
}

// QuotaInput replaces all four caps at once: absent or null is unlimited, 0 grants none.
type QuotaInput struct {
	MaxServers   *int `json:"max_servers,omitempty"`
	MaxCPUMilli  *int `json:"max_cpu_milli,omitempty"`
	MaxMemoryMB  *int `json:"max_memory_mb,omitempty"`
	MaxStorageGB *int `json:"max_storage_gb,omitempty"`
	// Revision is the QuotaView the caps are based on; empty replaces whatever is stored.
	Revision string `json:"revision,omitempty"`
}

// Source is "user", "default" or "" (unlimited claims, no server creation, nil Limits).
type QuotaState struct {
	Source string      `json:"source"`
	Limits *QuotaInput `json:"limits"`
	Usage  QuotaUsage  `json:"usage"`
}

type QuotaUsage struct {
	Servers   int `json:"servers"`
	CPUMilli  int `json:"cpu_milli"`
	MemoryMB  int `json:"memory_mb"`
	StorageMB int `json:"storage_mb"`
}

type ResourceSpec struct {
	CPUMilli  int // millicores
	MemoryMB  int
	StorageMB int
}

type SessionView struct {
	TokenHash  string     `json:"token_hash"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastSeenAt time.Time  `json:"last_seen_at"`
	UserAgent  string     `json:"user_agent"`
	ClientIP   string     `json:"client_ip"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	Current    bool       `json:"current,omitempty"`
}
