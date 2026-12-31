// Only the fields of the felis-api JSON the panel renders.

// JSON is unvalidated at runtime; phase maps still need an unknown-value fallback.
export type Phase =
  | "Stopped"
  | "Starting"
  | "Running"
  | "Stopping"
  | "Failed"
  | "Unknown"
  | "Hibernating"
  | "Hibernated";

export type DesiredState = "Running" | "Stopped" | "Hibernated";

/** What an idle server does: freeze in place, or stop. */
export type IdleAction = "hibernate" | "stop";

/** A server whose process is being frozen, is frozen, or is waking. */
export interface ServerHibernation {
  /** Growing waits for the node to give the memory back; Thawing reads it back from swap. */
  stage: "Freezing" | "Frozen" | "Growing" | "Thawing" | "Killing";
  since: string;
  swappedBytes?: number;
  /** Why a wake is waiting. */
  message?: string;
}

export type AutostartPolicy = "ownerOnly" | "public" | "allowlist";

export interface ServerPowerResult {
  name: string;
  desiredState: "Running" | "Stopped";
}

export interface StartupEnvVar {
  name: string;
  value: string;
}

export interface ServerStartupSettings {
  java_flags: string[];
  args: string[];
  env: StartupEnvVar[];
  stop_commands: string[];
}

export interface StartupSettingsPatch {
  java_flags?: string[] | null;
  args?: (string | null)[] | null;
  env?: { name: string; value?: string | null }[] | null;
  stop_commands?: string[] | null;
}

// Pending retirement prevents waking or claiming until the reaper completes it.
export interface RetireState {
  requested_at: string;
  delete: boolean;
  /** The world is archived and is deleted once its off-site copy is complete. */
  awaiting_offsite?: boolean;
  /** The platform Owner confirmed that the world is lost, so it is deleted without an archive. */
  world_lost?: boolean;
}

export interface ServerDiskUsage {
  usedBytes: number;
  limitBytes: number;
  /** partial makes usedBytes a lower bound; none means that no scan has succeeded yet. */
  coverage?: "complete" | "partial" | "none";
  sampledAt: string;
  stale: boolean;
  unmeasured?: boolean;
}

export interface ServerExtraPortRequest {
  protocol: "TCP" | "UDP";
  port: number;
}

export interface ServerExtraPort extends ServerExtraPortRequest {
  nodePort?: number;
  address?: string;
}

/** The lists an edit started from; the save is refused when a stored one has changed since. */
export interface ServerSettingsBase extends Partial<ServerStartupSettings> {
  extraPorts?: ServerExtraPortRequest[];
}

export type ProgramKind = "frpc" | "jar" | "image";

/** What a program may connect to besides the public internet. */
export interface ProgramReach {
  gameEntry?: boolean;
  /** Servers whose extra ports are open to the program. */
  servers?: string[];
  /** Private networks or addresses. */
  cidrs?: string[];
}

export interface ProgramSpec {
  kind: ProgramKind;
  java?: SoftwareRequest["java"];
  jar?: string;
  /** Replaces the entrypoint of an image program. */
  command?: string[];
  reach?: ProgramReach;
}

export interface Program extends ServerStatus {
  /** Display text; absent for a program without an owner. */
  owner?: string;
  owned: boolean;
}

export interface CreateProgramRequest {
  /** May be empty with a display name: the server then picks the first free program-<n>. */
  name?: string;
  displayName?: string;
  kind: ProgramKind;
  image?: string;
  command?: string[];
  java?: ProgramSpec["java"];
  jar?: string;
  reach?: ProgramReach;
  memory: string;
  cpu?: string;
  storage: string;
  nodeName?: string;
}

export type ProgramPatch = Partial<Pick<CreateProgramRequest, "image" | "command" | "java" | "jar" | "reach">>;

/** One port of the frp server, leading to exactly one of the game entry, a server's port or an address's port. */
export interface FrpTunnel {
  name: string;
  protocol: "tcp" | "udp";
  gameEntry?: boolean;
  server?: string;
  address?: string;
  port?: number;
  /** 0 lets the frp server choose. */
  remotePort: number;
}

export interface FrpSettings {
  serverAddr: string;
  serverPort: number;
  user: string;
  tokenSet: boolean;
  tunnels: FrpTunnel[];
  /** Names of the proxies in frpc.toml the form leaves alone. */
  otherProxies: string[];
  /** Empty while there is no file. */
  revision: string;
}

export interface FrpSettingsRequest extends Pick<FrpSettings, "serverAddr" | "serverPort" | "tunnels" | "revision"> {
  user?: string;
  /** Absent keeps the stored token, empty removes it. */
  token?: string;
}

/** How players reach a server through the bare address of the host; only set on a platform without a root domain. */
export interface ServerEntry {
  via: "direct" | "lobby";
  /** The configured public IP address of the host. */
  address?: string;
}

// Only /me/servers reports ownership and claimability; private lifecycle fields appear on owned rows.
export interface MyServerView {
  entry?: ServerEntry;
  extraPorts?: ServerExtraPort[];
  extraPortsPending?: boolean;
  disk?: ServerDiskUsage;
  diskFull?: boolean;
  cpu?: string;
  memory?: string;
  cpuMilli?: number;
  memoryBytes?: number;
  name: string;
  subdomain: string;
  owned: boolean;
  /** Whether the caller may claim this server (unowned + linked + quota). */
  claimable: boolean;
  protected?: boolean;
  accessRole?: AccessRole;
  phase?: Phase;
  playersOnline: number;
  playersMax: number;
  displayName?: string;
  desiredState?: DesiredState;
  autostartPolicy?: AutostartPolicy;
  /** True while the operator cannot read the player count; a stop may drop players. */
  playerCountUnknown?: boolean;
  stopsInSeconds?: number;
  restartsInSeconds?: number;
  /** How often the operator recreated the pod of this start after it timed out. */
  autoRestarts?: number;
  /** True for a Failed server no automatic retry will bring up. */
  startGaveUp?: boolean;
  /** A pending retirement; present on the caller's own rows only. */
  retiring?: RetireState;
  /** When an idle server is archived and released; present on the caller's own rows only. */
  removalAt?: string;
  /** Present on the caller's own rows only. */
  tags?: string[];
}

// Public status may omit private fields; ownership gates must use /me/servers.
export interface ServerStatus {
  entry?: ServerEntry;
  extraPorts?: ServerExtraPort[];
  extraPortsPending?: boolean;
  disk?: ServerDiskUsage;
  diskFull?: boolean;
  startup?: {
    stage: "creating" | "scheduling" | "preparing" | "installing" | "booting" | "failed";
    container?: string;
    reason?: string;
    message?: string;
    startedAt?: string;
    logsAvailable: boolean;
  };
  nodeName?: string;
  name: string;
  subdomain: string;
  phase: Phase;
  ready: boolean;
  autostartPolicy?: AutostartPolicy;
  desiredState?: DesiredState;
  endpointMode?: string;
  endpointAddress?: string;
  playersOnline: number;
  playersMax: number;
  displayName?: string;
  image?: string;
  /** The JVM heap derived from `memory`. */
  javaMemory?: string;
  /** The pod memory limit — the server's memory as an admin picks it (e.g. "4Gi"). */
  memory?: string;
  storageSize?: string;
  cpu?: string;
  cpuMilli?: number;
  memoryBytes?: number;
  /** The limits of the running server while they differ from `cpu` and `memory`; "0" means no limit. */
  runningCpu?: string;
  runningMemory?: string;
  /** Seconds empty before idle auto-stop; 0 when the server never idles out. */
  idleStopSeconds: number;
  /** Owner and admin view only; absent means hibernate. */
  idleAction?: IdleAction;
  hibernation?: ServerHibernation;
  /** True while the operator cannot read the player count; idle stop waits. */
  playerCountUnknown?: boolean;
  /** Seconds until an announced stop begins, during which it can be cancelled. */
  stopsInSeconds?: number;
  /** Seconds until an announced restart begins, during which it can be cancelled. */
  restartsInSeconds?: number;
  /** The proxy forwards this server's players BungeeCord-style, for a Spigot or Paper version without modern forwarding. */
  legacyForwarding?: boolean;
  /** How often the operator recreated the pod of this start after it timed out. */
  autoRestarts?: number;
  /** True for a Failed server no automatic retry will bring up; without it the server is in its restart backoff. */
  startGaveUp?: boolean;
  /** A system server, which cannot be given up or deleted; owner and admin view only. */
  reaperExempt?: boolean;
  /** Absent for a server image; owner and admin view only. */
  software?: ServerSoftware;
  /** Absent for a game server. */
  program?: ProgramSpec;
  /** Owner and admin view only. */
  retiring?: RetireState;
  /** When an idle server is archived and released; owner, collaborator and admin view only. */
  removalAt?: string;
  /** Owner and admin view only. */
  tags?: string[];
  protected?: boolean;
  accessRole?: AccessRole;
  resumeAfterHostRestart: boolean;
  /** Covers exits and hangs of the server process. */
  restartOnCrash: boolean;
  /** Consecutive crashes restarted before a stop (1–20), kept while restarts are off. */
  maxCrashRestarts: number;
  notify: ServerNotify;
  /** Seconds a start may take until the server is ready. */
  startTimeoutSeconds: number;
  /** Crashes in a row, the latest within the last hour. */
  recentCrashes?: number;
  lastCrash?: CrashInfo;
  /** Why the platform stopped the server, cleared on start. */
  autoStop?: AutoStopInfo;
  /** Stopped after crashing: only its owner or an admin starts it. */
  crashStopped?: boolean;
  /** Lifecycle events, oldest first. */
  events?: ServerEvent[];
}

export interface UsagePoint {
  at: string;
  cpuMilli: number;
  memoryBytes: number;
}

export interface ServerUsage {
  current: UsagePoint | null;
  history: UsagePoint[];
}

/** The running servers added together at one sampling. */
export interface PlatformUsagePoint {
  at: string;
  cpuMilli: number;
  memoryBytes: number;
  running: number;
  ioLatencyMs?: number;
  ioPressurePct?: number;
}

export interface NodeUsage {
  name: string;
  cpuMilli: number;
  memoryBytes: number;
  running: number;
  ioLatencyMs?: number;
  ioPressurePct?: number;
}

/** NodeFreeMemory is what one schedulable node can still promise a new server. */
export interface NodeFreeMemory {
  node: string;
  bytes: number;
  /** The node's total memory. */
  capacity?: number;
}

/** GET /fleet/usage. */
export interface PlatformUsage {
  current: PlatformUsagePoint | null;
  history: PlatformUsagePoint[];
  nodes: NodeUsage[];
  loginFailures24h: number;
  /** Absent when felis-api cannot read the nodes. */
  freeMemory?: NodeFreeMemory[];
}

export interface ConsoleHistoryPage {
  content: string;
  content_sha256: string;
  next_cursor?: string;
  has_more: boolean;
  byte_limited: boolean;
}

export interface ConsoleCommandResult {
  name: string;
  output: string;
  transport: "rcon" | "stdin" | "platform";
}

export interface ServerNotify {
  started: boolean;
  stopped: boolean;
  /** Crashes, failed starts, host restarts and disk alerts. */
  problems: boolean;
}

export interface CrashInfo {
  at: string;
  /** The container termination reason, such as OOMKilled. */
  reason?: string;
  exitCode: number;
  /** The process's last output before it exited. */
  message?: string;
}

export type AutoStopReason = "Idle" | "Exited" | "Crashed" | "CrashLimit" | "HostRestarted" | "DiskFull";

export interface AutoStopInfo {
  reason: AutoStopReason;
  at: string;
}

export type ServerEventType =
  | "Started"
  | "Stopped"
  | "Restarted"
  | "Crashed"
  | "Evicted"
  | "HostRestarted"
  | "StartFailed"
  | "DiskWarning"
  | "DiskFull"
  | "Hibernated";

export interface ServerEvent {
  seq: number;
  type: ServerEventType;
  at: string;
  reason?: string;
  exitCode?: number;
  crashes?: number;
  /** The restart limit in force, 0 when restarts were off. */
  limit?: number;
  /** The platform stopped the server because of this event. */
  stopping?: boolean;
}

/** The kinds of server software a server can run from the runtime image. */
export type SoftwareType = "paper" | "purpur" | "fabric" | "quilt" | "forge" | "neoforge" | "vanilla" | "custom";

// forwarding=none uses offline-mode UUIDs; velocity accepts the proxy's identity.
export interface ServerSoftware {
  type: SoftwareType;
  minecraftVersion?: string;
  /** The Paper/Purpur build or the loader version. */
  build?: string;
  java: 8 | 17 | 21 | 25;
  /** A custom server's jar, relative to the server directory. */
  jar?: string;
  forwarding: "velocity" | "none";
}

/** build defaults to the recommended one, java to the runtime the version needs. */
export interface SoftwareRequest {
  type: SoftwareType;
  minecraftVersion?: string;
  build?: string;
  java?: 8 | 17 | 21 | 25;
  jar?: string;
}

export interface SoftwareVersion {
  id: string;
  /** False for pre-releases, release candidates and snapshots. */
  stable: boolean;
}

export interface SoftwareBuild {
  id: string;
  stable: boolean;
  /** The build preselected when none is picked. */
  recommended?: boolean;
}

/** SoftwareVersionInfo is GET /software/{type}/versions/{version}. */
export interface SoftwareVersionInfo {
  version: string;
  requiredJava: number;
  /** The runtime the version gets by default; absent when none is new enough. */
  java?: number;
  builds: SoftwareBuild[];
  forwarding: "velocity" | "none";
}

/** QuotaLimits are a quota's caps: an absent cap is unlimited, 0 grants none. */
export interface QuotaLimits {
  max_servers?: number;
  max_cpu_milli?: number;
  max_memory_mb?: number;
  max_storage_gb?: number;
}

/** ServerQuota is GET /me/server-quota. */
export interface ServerQuota {
  source: "" | "user" | "default";
  limits: QuotaLimits | null;
  usage: { servers: number; cpu_milli: number; memory_mb: number; storage_mb: number };
  canCreate: boolean;
  reason?: "not_linked" | "self_service_disabled" | "software_unavailable" | "quota_full";
  /** The default memory for a new server, lower when the host has little room. */
  suggestedMemoryMb?: number;
}

/** SelfServiceQuotaSettings is the Owner's default quota (GET /settings/self-service). */
export interface SelfServiceQuotaSettings {
  enabled: boolean;
  max_servers: number | null;
  max_cpu_milli: number | null;
  max_memory_mb: number | null;
  max_storage_gb: number | null;
  revision: string;
}

/** The kind of account behind a listed UUID; an offline one matches no player where the proxy forwards identities. */
export type PlayerIdentity = "premium" | "third_party" | "offline";

export interface ListedPlayer {
  uuid: string;
  name: string;
  reason?: string;
  expires?: string;
  identity: PlayerIdentity;
  /** For an offline identity: the player who last logged in to the platform under this name. */
  mc_uuid?: string;
}

export interface AccessListResult {
  name: string;
  players: ListedPlayer[];
  /** Whether server.properties turns the whitelist on; sent for the whitelist only, and absent when unknown. */
  enabled?: boolean;
}

/** When the game sees a list change: now, at the next start, or after a restart because the reload failed. */
export type AccessApplied = "live" | "next_start" | "reload_failed";

export interface AccessListChange {
  name: string;
  action: string;
  player: { uuid: string; name: string };
  /** False when the list already had, or already lacked, this player. */
  changed: boolean;
  applied: AccessApplied;
  output?: string;
}

export interface WhitelistSwitchResult {
  name: string;
  enabled: boolean;
  applied: AccessApplied;
}

/** A new entry is looked up in an authentication source, or among players who have joined this server. */
export type PlayerOrigin = { source: string } | { joined: true };

// Retain can_wake=false rows so a later join cannot restore revoked wake access.
export interface AllowlistEntry {
  mc_uuid: string;
  player_name?: string;
  username?: string;
  added_at: string;
  can_wake: boolean;
}

/** The request that restores what a LuckPerms change replaced. */
export interface LuckPermsUndo {
  action: "set" | "unset" | "add" | "remove";
  value?: boolean;
}

export interface AccessResult {
  name: string;
  action: string;
  player: string;
  node?: string;
  group?: string;
  /** unknown: LuckPerms sent no answer, so the change may or may not have taken effect. */
  result: "changed" | "unchanged" | "unknown";
  undo: LuckPermsUndo | null;
  output: string;
}

export interface LuckPermsEntry {
  node: string;
  /** Absent when the server strips colours from the reply. */
  value?: boolean;
  world?: string;
  /** Conditions other than a world, such as server=survival. */
  contexts?: string;
  temporary?: boolean;
}

export interface LuckPermsInfo {
  player: string;
  /** False when LuckPerms' answer did not arrive completely. */
  read: boolean;
  truncated: boolean;
  groups: string[];
  permissions: LuckPermsEntry[];
  output: string;
}

// online can exceed players.length on a server whose list format is not parsed; output then holds the names.
export interface PlayersResult {
  name: string;
  online: number;
  max: number;
  players: string[];
  /** Keyed by name; without the names nobody has logged in to the platform under. */
  mc_uuids: Record<string, string>;
  output: string;
}

export interface KickResult {
  name: string;
  player: string;
  /** False when the player had already left. */
  changed: boolean;
  output: string;
}

// Fleet uses raw CRD fields with required player counts, unlike the ownership projection.
export interface FleetServer extends ServerStatus {
  // ownerUnknown distinguishes failed owner lookup from an unclaimed server.
  owner?: string;
  /** The caller claimed this server, decided by account id on the server. */
  owned: boolean;
  /** Live, unclaimed and not a system service; false while ownership is unknown. */
  claimable: boolean;
  /** The owner lookup failed: an absent owner says nothing about the claim. */
  ownerUnknown?: boolean;
  // System-server rows are read-only because per-server routes reject reserved names.
  system?: boolean;
}

export interface ServerTagsRequest {
  tags: string[];
  /** The tags the edit started from; the server answers 409 when it holds different ones. */
  base?: string[];
}

export interface ServerTags {
  name: string;
  tags: string[];
}

/** One quota cap a change would pass; `used` is the account's usage before it, and storage is counted in MB. */
export interface QuotaExcess {
  resource: "servers" | "cpu_milli" | "memory_mb" | "storage_mb";
  limit: number;
  used: number;
  after: number;
  /** The server has no CPU limit, so `after` counts only the owner's other servers. */
  unlimited?: boolean;
}

/** `owner_id` is the current owner in a preview (empty when unclaimed) and the new owner after an assignment. */
export interface ServerAssignment {
  name: string;
  owner_id: string;
  over: QuotaExcess[];
}

export type AccessRole = "owner" | "admin" | "manager" | "operator" | "readonly";

export type CollaboratorRole = "operator" | "manager";

export interface ServerProtection {
  name: string;
  protected: boolean;
}

export interface ServerCollaborator {
  server_name: string;
  user_id: string;
  username: string;
  player_name?: string;
  email?: string;
  user_role: "owner" | "admin" | "user";
  role: CollaboratorRole;
  granted_by?: string;
  created_at: string;
  updated_at: string;
}

export interface CollaboratorCandidate {
  id: string;
  username: string;
  player_name?: string;
  email?: string;
  role: "admin" | "user";
}

export interface ServerCollaboratorsResponse {
  server: string;
  protected: boolean;
  collaborators: ServerCollaborator[];
  candidates: CollaboratorCandidate[];
  more_candidates: boolean;
}

// Restore by eligible backup identity; tolerate unknown reason/status values from unvalidated JSON.
export interface BackupView {
  id: string;
  server_name: string;
  /** Present only when the world had an owner when it was archived. */
  former_owner?: string;
  former_owner_name?: string;
  size_bytes: number;
  reason: string;
  status: string;
  created_at: string;
  expires_at: string;
  // Corrupt archives remain visible but restoration rejects with backup_corrupt.
  corrupt?: boolean;
  /** Absent until the reaper first reads the archive back intact. */
  verified_at?: string;
  /** World entries left out of the archive because they are not plain files or directories. */
  skipped_entries?: number;
  /** Absent for a server image or an older backup. */
  software?: Pick<ServerSoftware, "type" | "minecraftVersion" | "build">;
}

// World/files exports hold the world; backup exports hold only archive storage.
export interface ServerJob {
  name: string;
  kind: string; // "backup" | "restore" | "export_world" | "export_backup" | "export_files"
  state: string; // "running" | "succeeded" | "failed"
  message?: string;
  dropped?: "server_stopped" | "copy_timeout" | "saving_resumed";
  started_at?: string;
  finished_at?: string;
  // Safety snapshots hold pending until the chained restore starts or is abandoned.
  then_restore?: string;
  then_restore_reason?: string;
  restore_backup_id?: string;
  /** The daily backup of a played world, or the backup step of a scheduled task. */
  scheduled?: boolean;
  /** Only the backup step of a scheduled task. */
  task?: boolean;
}

// Export tickets are single-use and bound to the requesting viewer.
export interface ExportTicket {
  ticket: string;
  state: "pending";
  filename: string;
}

// Ready exports expire after 90 seconds; consumed or expired tickets return 410.
export interface ExportStatus {
  state: "pending" | "ready" | "failed";
  message?: string;
}

export type ScheduleStepType = "command" | "delay" | "start" | "stop" | "restart" | "kill" | "backup";
/** One step of a run; `command` and `seconds` belong to the command and delay steps only. */
export interface ScheduleStep {
  type: ScheduleStepType;
  /** Without a slash. */
  command?: string;
  /** 1–3600. */
  seconds?: number;
}
// Zero means daily, or once for a one-time task; steps that change the power state repeat at most hourly.
export type ScheduleEveryMinutes = 0 | 1 | 5 | 10 | 15 | 30 | 60 | 120 | 180 | 240 | 360 | 480 | 720;
/** How long before a run that takes the server down the players are told in game. */
export type ScheduleWarnMinutes = 0 | 1 | 5 | 10 | 15 | 30;
/** What the run in progress is doing at step `run_step`; empty when none is. */
export type ScheduleRunState =
  | ""
  | "claimed"
  | "queued"
  | "delaying"
  | "taking_down"
  | "restart_notice"
  | "restarting"
  | "stopping"
  | "backup_stopping"
  | "backup_waiting"
  | "backing_up"
  | "backup_restart"
  | "starting"
  | "settling"
  | "returning";
/** How the last run ended; empty before the first and during a run. */
export type ScheduleResult = "" | "ok" | "skipped" | "failed" | "missed";

// Weekday bits run Sunday=0 through Saturday=6; interval multiples are measured from local midnight.
export interface Schedule {
  id: number;
  server: string;
  label: string;
  steps: ScheduleStep[];
  every_minutes: ScheduleEveryMinutes;
  minute_of_day: number;
  weekdays: number;
  timezone: string;
  /** The moment a one-time task runs; null for a repeating task. */
  run_once_at: string | null;
  /** Runs after which the task disables itself; 0 for no limit. */
  max_runs: number;
  run_count: number;
  warn_minutes: ScheduleWarnMinutes;
  enabled: boolean;
  /** Null while disabled. */
  next_run_at: string | null;
  run_state: ScheduleRunState;
  /** Index of the step in progress, from 0. */
  run_step: number;
  /** The run stopped the server and still has to start it again; such a task cannot be deleted. */
  run_resume: boolean;
  last_run_at: string | null;
  last_result: ScheduleResult;
  last_detail: string;
  created_by: string;
  created_at: string;
  updated_at: string;
}

// Commands strip a leading slash; enabled defaults to true; updated_at makes an update fail with schedule_changed once the task was saved elsewhere.
export interface ScheduleInput {
  label?: string;
  steps: ScheduleStep[];
  every_minutes?: ScheduleEveryMinutes;
  minute_of_day?: number;
  weekdays: number;
  timezone: string;
  run_once_at?: string | null;
  max_runs?: number;
  warn_minutes?: ScheduleWarnMinutes;
  enabled?: boolean;
  updated_at?: string;
}

/** WhitelistImage is one row of GET /images (the create-form dropdown source). */
export interface WhitelistImage {
  image_ref: string;
  enabled: boolean;
  source: string;
  /** Set when the image came out of a panel build (build.Image BuildID). */
  build_id?: string;
  added_by: string;
  added_at: string;
}

/** CreateServerRequest is the structured create form, the only create path. */
export interface CreateServerRequest {
  nodeName?: string;
  /** May be empty with a display name: the server then picks the first free server-<n>. */
  name?: string;
  /** Defaults to the name. */
  subdomain?: string;
  displayName?: string;
  /** A whitelisted server image, or else software; never both. */
  image?: string;
  software?: SoftwareRequest;
  /** Required with software: the Minecraft EULA it runs under. */
  acceptEula?: boolean;
  /** Only with software; omitted, the game picks a random seed. */
  seed?: string;
  memory: string;
  storage: string;
  autostartPolicy?: AutostartPolicy;
  resources?: {
    cpu?: string;
    cpuRequest?: string;
    memory?: string;
    memoryRequest?: string;
  };
  /** The account that owns the new server; omitted, it starts unclaimed. */
  ownerId?: string;
}

/** SelfCreateRequest is POST /me/servers: always server software, within the caller's quota. */
export interface SelfCreateRequest {
  /** May be empty with a display name: the server then picks the first free server-<n>. */
  name?: string;
  /** Defaults to the name. */
  subdomain?: string;
  displayName?: string;
  software: SoftwareRequest;
  memory: string;
  cpu?: string;
  storage: string;
  autostartPolicy?: AutostartPolicy;
  acceptEula: boolean;
  /** Omitted, the game picks a random seed. */
  seed?: string;
}

export interface MinecraftAuthSource {
  tag: string;
  lookup_available: boolean;
}

export interface PlayerBlacklistEntry {
  mc_uuid: string;
  /** Empty when the source could not name the role. */
  username: string;
  reason: string;
  blacklisted_at: string;
}

export interface MojangAuthSourceConfig {
  enabled: boolean;
  position: number;
}

export interface AuthSourceConfig {
  tag: string;
  prefix: string;
  url: string;
  api_url: string;
  enabled: boolean;
}

/** MailSettings is the relay in force (GET /settings/smtp); password_set stands in for the password, which never comes back. */
export interface MailSettings {
  source: "panel" | "host" | "none";
  host: string;
  port: number;
  from: string;
  username: string;
  password_set: boolean;
  require_tls: boolean;
  max_per_hour: number;
  revision: string;
}

/** MailSettingsRequest is a relay to save or test; an absent password keeps the current one. */
export interface MailSettingsRequest {
  host: string;
  port: 25 | 465 | 587 | 2525;
  from: string;
  username: string;
  password?: string;
  require_tls: boolean;
  max_per_hour: number;
  revision: string;
}

/** A deleted source's tag can be added again only with the endpoint it pointed at. */
export interface RetiredAuthSource {
  tag: string;
  url: string;
}

export interface AuthSourcesSettings {
  mojang: MojangAuthSourceConfig;
  sources: AuthSourceConfig[];
  retired: RetiredAuthSource[];
  revision: string;
  managed: boolean;
}

export interface MinecraftProfile {
  source: string;
  name: string;
  profile_uuid: string;
  mc_uuid: string;
  auth_source: string;
}

// The API's generic instructions are omitted because the panel provides localized copy.
export interface LinkStatus {
  linked: boolean;
}

// The linked Minecraft UUID is returned only by code verification.
export interface LinkResult {
  linked: boolean;
  mc_uuid: string;
}

/** ApiError is the stable error envelope ({ error: { code, message } }). */
export interface ApiError {
  status: number;
  code: string;
  message: string;
  request_id?: string;
  /** Seconds from the Retry-After header. */
  retry_after?: number;
  /** The quota caps behind a quota_exceeded refusal, when the server names them. */
  over?: QuotaExcess[];
}

// Use the server-computed is_admin for authorization display; role is a label only.
export interface Identity {
  user_id: string;
  username: string;
  email: string;
  role: "user" | "admin" | "owner";
  is_admin: boolean;
  /** Computed by the server; owners get user management, administrators do not. */
  is_owner: boolean;
  /** The admin console's address, sent only to admins and owners signed in at another address. */
  admin_url?: string;
  /** The first linked Minecraft account; omitted without one. */
  mc_uuid?: string;
  email_verified?: boolean;
  passkey_available?: boolean;
  mail_available?: boolean;
}

export interface BindResult {
  user_id: string;
  linked: boolean;
  mc_uuid: string;
  auth_source: string;
  /** False in team mode when the account has no access to a server; no session exists then. */
  signed_in: boolean;
}

export type BuildStatus = "pending" | "building" | "succeeded" | "failed" | "cancelled";

/** ServerFileEntry mirrors fileedit.Entry. */
export interface ServerFileEntry {
  name: string;
  size: number;
  is_dir: boolean;
  mod_time: string;
}

// received is the next part offset; part_max_bytes bounds each part.
export interface FileUploadSession {
  id: string;
  path: string;
  size: number;
  received: number;
  part_max_bytes: number;
  parts: { size: number; sha256: string }[];
}

export interface ExtensionMetadata {
  id: string;
  name: string;
  version?: string;
  authors: string[];
  loaders: string[];
}

export interface ServerExtension {
  path: string;
  filename: string;
  size: number;
  enabled: boolean;
  kind: "plugin" | "mod";
  metadata_status: "ok" | "unavailable";
  metadata: ExtensionMetadata[];
  config_path?: string;
}

export interface ServerExtensionsListing {
  entries: ServerExtension[];
  truncated: boolean;
}

export interface PaperGlobalValues {
  "chunk-loading-advanced.auto-config-send-distance"?: boolean;
  "chunk-loading-advanced.player-max-concurrent-chunk-generates"?: number;
  "chunk-loading-advanced.player-max-concurrent-chunk-loads"?: number;
  "chunk-loading-basic.player-max-chunk-generate-rate"?: number;
  "chunk-loading-basic.player-max-chunk-load-rate"?: number;
  "chunk-loading-basic.player-max-chunk-send-rate"?: number;
  "collisions.enable-player-collisions"?: boolean;
  "collisions.send-full-pos-for-hard-colliding-entities"?: boolean;
  "commands.suggest-player-names-when-null-tab-completions"?: boolean;
  "console.enable-brigadier-completions"?: boolean;
  "console.enable-brigadier-highlighting"?: boolean;
  "messages.use-display-name-in-quit-message"?: boolean;
  "messages.no-permission"?: string;
  "messages.kick.connection-throttle"?: string;
  "player-auto-save.max-per-tick"?: number;
  "player-auto-save.rate"?: number;
  "scoreboards.save-empty-scoreboard-teams"?: boolean;
  "scoreboards.track-plugin-scoreboards"?: boolean;
  "watchdog.early-warning-delay"?: number;
  "watchdog.early-warning-every"?: number;
}

export interface PaperGlobalConfig {
  values: PaperGlobalValues;
  sha256: string;
}

export interface PaperGlobalPatch {
  values: PaperGlobalValues;
  expect_sha256: string;
}

// done/total are progress bytes; files/bytes report extracted output; a receiving download blocks no other file operation.
export interface FileOp {
  id: string;
  op: "upload" | "unzip" | "copy" | "move" | "zip" | "delete";
  path: string;
  state: "running" | "succeeded" | "failed";
  receiving?: boolean;
  started_at: string;
  finished_at?: string;
  done: number;
  total: number;
  files?: number;
  bytes?: number;
  /** Entries a finished zip left out: links, devices, sockets and files that disappeared meanwhile. */
  skipped?: number;
  /** Protected files a finished zip left out. */
  withheld?: number;
  error?: FileOpError;
}

// Extraction conflicts list at most 200 names; need/avail are bytes on volume_full.
export interface FileOpError {
  code: string;
  message: string;
  entry?: string;
  conflicts?: string[];
  recovery_paths?: string[];
  conflict_count?: number;
  need?: number;
  avail?: number;
}

/** Build mirrors an image_builds row. */
export interface Build {
  id: string;
  image_ref: string;
  status: BuildStatus;
  dockerfile?: string;
  context_ref?: string;
  base_image?: string;
  requested_by: string;
  job_name?: string;
  log_ref?: string;
  error?: string;
  created_at: string;
  finished_at?: string;
  /** sha256 of the build context the Job fetched. */
  context_digest?: string;
}

export type ScanSeverity = "CRITICAL" | "HIGH" | "MEDIUM" | "LOW" | "UNKNOWN";

/** ScanFinding mirrors build.ScanFinding — one vulnerability or leaked secret. */
export interface ScanFinding {
  id: string;
  kind: "vulnerability" | "secret";
  severity: ScanSeverity;
  package?: string;
  installed?: string;
  /** The first release that fixes it; absent when none exists. */
  fixed?: string;
  target: string;
  title?: string;
  blocking: boolean;
  /** The policy accepts this id, so it never blocks; absent when false. */
  accepted?: boolean;
}

/** ScanPolicy mirrors build.ScanPolicy ([registry] scan_fail_on / scan_fail_unfixed / scan_accept). */
export interface ScanPolicy {
  fail_on: ScanSeverity[];
  fail_unfixed: boolean;
  /** Finding ids accepted as known risks; absent when none. */
  accept?: string[];
}

/** ScanSummary mirrors build.ScanSummary — the verdict scan-gate reached. */
export interface ScanSummary {
  policy: ScanPolicy;
  blocked: boolean;
  packages: number;
  counts: Record<string, number>;
  blocking_counts: Record<string, number>;
  /** Blocking first, then most severe first; at most 100. */
  findings: ScanFinding[];
  omitted?: ("report" | "sbom")[];
}

/** BuildScan is GET /images/build/{id}/scan. */
export interface BuildScan {
  build_id: string;
  scanned_at: string;
  summary: ScanSummary;
  has_report: boolean;
  has_sbom: boolean;
}

export type SubmissionStatus = "pending_review" | "approved" | "rejected";

/** Submission mirrors an image_submissions row. */
export interface Submission {
  id: string;
  submitted_by: string;
  /** Only the admin list carries the submitter's name and account state. */
  submitter_name?: string;
  submitter_state?: "active" | "disabled" | "deleted";
  display_name: string;
  context_ref: string;
  status: SubmissionStatus;
  image_ref?: string;
  build_id?: string;
  build_status?: BuildStatus;
  build_error?: string;
  reviewed_by?: string;
  reject_reason?: string;
  created_at: string;
  reviewed_at?: string;
  /** sha256 of the uploaded context; approval must name it. */
  context_sha256?: string;
  context_uploaded_at?: string;
  /** Digest this admin downloaded last; only the admin list carries it. */
  reviewed_sha256?: string;
}

// received is the next offset; part_max_bytes and max_context_bytes bound uploads; stored means the submission has its archive.
export interface ContextUploadProgress {
  received: number;
  part_max_bytes: number;
  max_context_bytes: number;
  stored: boolean;
}

export interface SubmissionListParams {
  status?: SubmissionStatus;
  query?: string;
  limit?: number;
  offset?: number;
}

/** total counts the rows that match status and query; counts covers the whole scope per status. */
export interface SubmissionPage {
  submissions: Submission[];
  total: number;
  counts: Record<SubmissionStatus, number>;
}

export interface UpdateWindow {
  start: string | null;
  end: string | null;
  /** Always present in an answer; a save that carries an outdated one is refused. */
  revision?: string;
}

export type DBBackupLabel = "daily" | "pre-migrate" | "pre-restore" | "offsite" | "manual";

export interface DBBackupRecord {
  at: string;
  name: string;
  label: DBBackupLabel;
  size_bytes: number;
  felis_version?: string;
  schema_version?: number;
  dir: string;
  /** Why the bundle lacks the MinecraftServer objects, when it does: a restore from it brings back no servers. */
  servers_error?: string;
  /** When the newest daily bundle in dir was written, as of this record; absent when there was none. */
  daily_at?: string;
}

export interface DBBackupStatus {
  /** Null until the host has recorded its first backup. */
  last: DBBackupRecord | null;
  /** True when there is no record, no daily bundle, or the newest daily bundle is older than max_age_seconds. */
  stale: boolean;
  max_age_seconds: number;
}

export type UpdateComponentState = "current" | "available" | "unknown" | "unreadable" | "pinned";

export interface UpdateComponent {
  name: string;
  /** Installed version; absent when unreadable. */
  current?: string;
  /** The newer stable release, or the full commit SHA of the newest published snapshot for felis-api on a development build; present only when state is available. */
  latest?: string;
  state: UpdateComponentState;
  /** The `felis update --<selector>` flag that prints how to apply it. */
  selector?: string;
  note?: string;
  /** Why a version is missing (unknown / unreadable). */
  error?: string;
}

export interface UpdateStatusReport {
  checked_at: string;
  felis: string;
  components: UpdateComponent[];
}

export interface UpdateReport {
  /** Null until the felis-update-check CronJob has recorded a check. */
  report: UpdateStatusReport | null;
  /** True when there is no record or it is older than max_age_seconds. */
  stale: boolean;
  max_age_seconds: number;
}

export interface UserView {
  id: string;
  username: string;
  /** In-game name of a linked Minecraft account; omitted until that player logs in to the game. */
  player_name?: string;
  /** A linked Minecraft account; omitted without one. */
  mc_uuid?: string;
  /** Omitted for accounts created without one (bind-code / op-login only). */
  email?: string;
  role: "admin" | "user" | "owner";
  disabled: boolean;
  email_verified: boolean;
  server_count: number;
  created_at: string;
  updated_at: string;
}

export interface LinkedAccount {
  mc_uuid: string;
  player_name?: string;
  auth_source: string;
  verified_at: string;
  confirmed: boolean;
}

export interface UserDetail extends UserView {
  deleted_at?: string;
  /** Omitted when the user has no linked Minecraft account. */
  linked_accounts?: LinkedAccount[];
}

export interface CreateUserRequest {
  username: string;
  email?: string;
  role: "admin" | "user";
}

export interface PatchUserRequest {
  username?: string;
  email?: string;
  role?: "admin" | "user";
}

export interface QuotaView {
  user_id: string;
  /** False means the default quota, when on, applies and every cap is absent. */
  custom: boolean;
  revision: string;
  max_servers?: number | null;
  max_cpu_milli?: number | null;
  max_memory_mb?: number | null;
  max_storage_gb?: number | null;
}

export interface QuotaInput {
  max_servers?: number | null;
  max_cpu_milli?: number | null;
  max_memory_mb?: number | null;
  max_storage_gb?: number | null;
}

// One registered passkey as GET /account/passkey/credentials lists it.
export interface PasskeyCredential {
  id: string;
  name: string;
  /** False when it was registered under another domain and cannot sign in here. */
  usable: boolean;
  aaguid?: string;
  created_at: string;
  last_used_at?: string;
}

export interface SessionView {
  token_hash: string;
  created_at: string;
  expires_at: string;
  /** When the session last authenticated a request (recorded at most once a minute). */
  last_seen_at: string;
  /** The browser's User-Agent at sign-in; empty when none was sent. */
  user_agent: string;
  /** The address the sign-in came from; empty when unknown. */
  client_ip: string;
  revoked_at?: string;
  /** On the holder's own list only: the session this request came in on. */
  current?: boolean;
}

/** How much of its owner's access a key carries, each including the ones before it. */
export type KeyScope = "read" | "operate" | "full";

export interface APIToken {
  id: string;
  name: string;
  /** The first 18 characters of the key, enough to recognise it in a list. */
  prefix: string;
  scope: KeyScope;
  /** Where an application's sign-in led back to; absent for a key made by hand. */
  app?: string;
  admin: boolean;
  created_at: string;
  expires_at: string | null;
  last_used_at: string | null;
}

/** GET /account/api-tokens: the caller's live keys, newest first, with the rules that apply to them. */
export interface APITokenList {
  enabled: boolean;
  limit: number;
  can_create_admin: boolean;
  tokens: APIToken[];
}

/** The create response carries the plaintext key, which no later call returns. */
export type CreatedAPIToken = APIToken & { token: string };

/** The platform switch for API keys (GET/PUT /settings/api-tokens). */
export interface APITokenSettings {
  enabled: boolean;
  revision: string;
}

/** The access that a person gives a key or an application. */
export interface KeyGrant {
  scope: KeyScope;
  admin?: boolean;
  expires_at: string;
}

/** What an application sent the browser to /authorize with. */
export interface OAuthRequest {
  response_type: string;
  client_id: string;
  redirect_uri: string;
  code_challenge: string;
  code_challenge_method: string;
  state?: string;
  resource?: string;
}

export interface OAuthRequestInfo {
  /** The name the application gives itself; nobody checked it. */
  client_name: string;
  redirect_target: string;
  this_computer: boolean;
  can_create_admin: boolean;
  deny_url: string;
}

/** A change that an API key asked for and that runs once its owner approves it. */
export interface Approval {
  id: string;
  status: "pending" | "running" | "done" | "failed" | "denied" | "expired" | "interrupted";
  method: string;
  route: string;
  path: string;
  key: { name: string; prefix: string; app?: string };
  /** Sent only for one pending request, with credentials masked. */
  body?: unknown;
  task?: NodeControlRequest;
  names?: Record<string, string>;
  result_status?: number;
  result_code?: string;
  created_at: string;
  expires_at: string;
  decided_at: string | null;
}

export interface ExecutionNode {
  name: string;
  role: string;
  ready: boolean;
  approved: boolean;
  addresses: string[];
  architecture: string;
  k3sVersion: string;
  /** Set by the panel itself, for the only node of a single-node installation. */
  felisVersion?: string;
  /** A lost worker taken out of service for a failover: cordoned, unapproved, and tainted out of service. */
  fenced: boolean;
  /** When an offline node stopped reporting ready. */
  lostSince?: string;
  /** The node was deleted from the cluster while servers are still placed on it. */
  removed?: boolean;
}
export interface WorldMigration {
  id: string;
  server: string;
  state: string;
  stage: string;
  sourceNode: string;
  targetNode: string;
  sourcePVC: string;
  targetPVC: string;
  error?: string;
  switched: boolean;
  attempt: number;
  /** "failover" for a failover; absent for a migration. */
  kind?: "failover";
  /** The desired state a failover gives the server back once it has switched. */
  resume?: string;
}

export interface WakePolicySettings {
  maxRunningServers: number;
  wakeCooldownSeconds: number;
  revision: string;
  managed: boolean;
}

/** An empty language follows the browser. */
export type PanelLanguageSetting = "" | "zh-CN" | "en-US";

/** The platform default panel language (GET/PUT /settings/default-language). */
export interface DefaultLanguageSettings {
  language: PanelLanguageSetting;
  revision: string;
}

/** The public default panel language (GET /panel/language). */
export interface PanelLanguage {
  language: PanelLanguageSetting;
}

/** The panel name, sign-in notice and footer credit (GET/PUT /settings/branding); the images have their own endpoints. */
export interface BrandingSettings {
  /** Empty uses the default name. */
  name: string;
  notice: string;
  show_powered_by: boolean;
  has_logo: boolean;
  has_background: boolean;
  revision: string;
}

export type BrandingImageKind = "logo" | "background";

/** What the panel shows before sign-in (GET /branding). */
export interface PublicBranding {
  name: string;
  notice: string;
  show_powered_by: boolean;
  logo: string | null;
  background: string | null;
}

/** Only the heartbeat URL's scheme and host are shown. */
export interface HeartbeatSettings {
  set: boolean;
  display: string;
  revision: string;
}

/** Columns without a value are null. */
export interface AuditEntry {
  id: number;
  created_at: string;
  actor: string;
  actor_user_id: string | null;
  source: string;
  action: string;
  server_name: string | null;
  request_id: string | null;
  client_ip: string | null;
  user_agent: string | null;
  payload: Record<string, unknown> | null;
}

export interface AuditPage {
  entries: AuditEntry[];
  /** Empty when no older rows remain. */
  next_cursor: string;
}

export interface AuditListParams {
  actor?: string;
  /** Action prefixes, any of which may match. */
  action?: string[];
  server?: string;
  since?: string;
  until?: string;
  q?: string;
  limit?: number;
  cursor?: string;
  /** Exact action names to leave out. */
  exclude_action?: string[];
}

/** The backup and audit retention in force (GET/PUT/DELETE /settings/archive-policy). */
export interface ArchivePolicy {
  manualKeep: number;
  manualRetentionDays: number;
  manualCooldownMinutes: number;
  /** 0 turns the scheduled restore points off. */
  scheduledEveryHours: number;
  scheduledKeep: number;
  /** Counts the backups made by scheduled tasks. */
  taskKeep: number;
  scheduledRetentionDays: number;
  releasedRetentionDays: number;
  /** 0 for no cap. */
  maxStoreGiB: number;
  /** 0 keeps every audit row; otherwise at least 30. */
  auditRetentionDays: number;
}

export interface ArchivePolicySettings extends ArchivePolicy {
  source: "panel" | "host";
  revision: string;
}

/** The Owner's failover setting (GET/PUT /settings/failover). */
export interface FailoverPolicySettings {
  automatic: boolean;
  afterMinutes: number;
  /** 0 turns the replicas off; otherwise 15 to 1440. */
  replicaMinutes: number;
  revision: string;
  managed: boolean;
}

/** The backup a failover would restore. */
export interface FailoverBackup {
  id: string;
  createdAt: string;
  sizeBytes: number;
  reason: string;
}

export interface FailoverServer {
  name: string;
  desiredState: string;
  backup: FailoverBackup | null;
  /** No backup can be used because only ones older than the last restore are left. */
  onlyOlder: boolean;
  /** The server is being given up or deleted and stays on the lost node. */
  retiring: boolean;
  operation: WorldMigration | null;
}

/** What failing a lost worker over would do (GET /nodes/{node}/failover). */
export interface FailoverPlan {
  node: string;
  lost: boolean;
  fenced: boolean;
  lostSince: string | null;
  servers: FailoverServer[];
  targets: string[];
}

export interface FailoverSkip {
  name: string;
  reason: "no_backup" | "only_older_backups" | "retiring" | "unknown_server" | "failed";
  error?: string;
}

export interface FailoverResult {
  operations: WorldMigration[];
  skipped: FailoverSkip[];
  fenceTask?: NodeControlTask;
  fenceError?: string;
}

export type NodeLifecycleAction = "enable" | "join" | "approve" | "upgrade" | "fence" | "unfence" | "enable-ha" | "join-controller";
/** Platform operations the panel runs through node-control. */
export type HostTaskAction =
  | "db-backup" | "db-verify" | "db-delete" | "db-restore"
  | "offsite-sync" | "offsite-list" | "offsite-check-key" | "offsite-take-over" | "offsite-configure" | "offsite-disable" | "restore-host"
  | "backup-now" | "rotate-token" | "domain-check" | "domain-set" | "storage-configure" | "connection-configure"
  | "converge" | "doctor" | "support-bundle" | "host-settings" | "server-forwarding" | "update";
export interface NodeControlRequest {
  action: NodeLifecycleAction | HostTaskAction;
  name?: string;
  sshTarget?: string;
  externalIP?: string;
  peers?: string[];
  confirmMaintenance: boolean;
  /** The action's own inputs, kept with the task. */
  params?: Record<string, string>;
  /** Credentials the host needs; never stored with the task or returned. */
  secrets?: Record<string, string>;
}
export interface NodeControlTask {
  id: string;
  request: NodeControlRequest;
  /** Names of the credentials the task was started with; their values are not kept, so it cannot be retried. */
  secretNames?: string[];
  actor: string;
  state: "running" | "succeeded" | "failed";
  stage: string;
  startedAt: string;
  finishedAt?: string;
  error?: string;
  /** The cause of the failure when it is a known one. */
  errorCode?: string;
  /** What a failed task left behind: a saved change, or a state that could not be confirmed. */
  outcome?: "saved" | "unknown";
  log?: string;
  /** What the action reports as data, such as a health check's findings. */
  result?: Record<string, unknown>;
  /** A file the action produced, downloadable from the task. */
  artifact?: string;
}

export interface HostAlert {
  key: string;
  severity: "warning" | "critical";
  summary: string;
  summary_en: string;
  hint?: string;
  hint_zh?: string;
  firstSeen: string;
  notified?: string;
  /** The Owner ignores this check: it is not mailed or counted as open. */
  ignored?: boolean;
}
export interface HostOverview {
  host: string;
  namespace: string;
  at: string;
  version: string;
  disks: { path: string; total: number; available: number }[];
  memory?: { total: number; available: number };
  /** When the watchdog measured the disks and the memory. */
  measuredAt?: string;
  /** The platform's scheduled tasks. */
  units: { name: string; active: "active" | "activating" | "failed" | "inactive"; last?: string }[];
  proxy: { address?: string; reachable?: boolean };
  alerts: HostAlert[];
  alertsError?: string;
  quietUntil?: string;
  /** Every ignored check key, firing or not; absent from hosts older than the ignore list. */
  ignored?: string[];
  databaseBackups: { name: string; label: string; size: number; created: string }[];
  databaseBackupsError?: string;
  offsite: {
    configured: boolean;
    endpoint?: string;
    bucket?: string;
    region?: string;
    prefix?: string;
    dbKeep?: number;
    keyKept: boolean;
    syncing?: boolean;
    status?: Record<string, unknown>;
    error?: string;
  };
  settings: { dbBackupTime: string; dbBackupKeep: number; velocityXmx: string };
  connection: {
    mode: "local" | "reverse-proxy" | "cloudflare";
    panelHost: string;
    adminHost: string;
    /** The domain existing passkeys belong to. */
    passkeyDomain?: string;
    accessAud: string;
    accessTeamDomain: string;
    panelPort: number;
    trustedProxies: string[];
  };
  storage: { mode: "local" | "s3"; endpoint?: string; bucket?: string; region?: string };
  rootDomain: string;
}
/** The off-site run as the host records it (internal/offsite Status). */
export interface OffsiteStatus {
  last_attempt?: string;
  last_success?: string;
  last_error?: string;
  bucket?: string;
  key_id?: string;
  key_mismatch?: boolean;
  standby?: boolean;
  displaced?: boolean;
  writer?: { host_id: string; host: string; at: string };
}
/** A doctor run as the panel shows it. */
export interface DoctorFinding {
  key: string;
  severity: "warning" | "critical";
  summary: string;
  summary_en: string;
  hint?: string;
  hint_zh?: string;
}
export interface DoctorView {
  host: string;
  at: string;
  source: string;
  areas: { key: string; title: string; state: "ok" | "problem" | "skipped"; skipped?: string; skipped_zh?: string; findings?: DoctorFinding[] }[];
  notes?: string[];
  notes_zh?: string[];
  critical: number;
  warning: number;
}

export interface EntryPolicySettings {
  useLobby: boolean;
  acceptLobbyEula?: boolean;
  mode: "lobby" | "direct" | "domain";
  defaultServer: string;
  automaticServer?: string;
  requireAccountLink: boolean;
  offlineAction: "wake" | "fallback" | "disconnect";
  waitingSpace: "login" | "lobby";
  fallbackServer: string;
  revision: string;
}

export type PlatformMode = "team" | "community";

export interface PlatformFeaturesSettings {
  mode: PlatformMode;
  useLobby: boolean;
  lobbyAvailable: boolean;
  /** An address that names no server leads to the lobby. */
  lobbyEntry?: boolean;
  lobbyEulaAccepted?: boolean;
  customImages: boolean;
  allowSubmissions: boolean;
  requireAccountLink: boolean;
  /** Set when a save enabled custom images and the copy of the build tools did not start. */
  buildToolsDelayed?: boolean;
  revision: string;
}

export interface SetPlatformFeaturesRequest {
  mode: PlatformMode;
  useLobby?: boolean;
  acceptLobbyEula?: boolean;
  customImages: boolean;
  allowSubmissions: boolean;
  syncRequireAccountLink?: boolean;
  revision: string;
}
