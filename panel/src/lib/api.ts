import type {
  HostOverview,
  PlatformUsage,
  ServerUsage,
  ConsoleHistoryPage,
  ConsoleCommandResult,
  NodeControlRequest,
  NodeControlTask,
  AccessResult,
  ExecutionNode,
  WorldMigration,
  AllowlistEntry,
  ApiError,
  AutostartPolicy,
  IdleAction,
  BackupView,
  AccessListChange,
  AccessListResult,
  PlayerOrigin,
  Build,
  BuildScan,
  ContextUploadProgress,
  CreateServerRequest,
  CreateProgramRequest,
  FrpSettings,
  FrpSettingsRequest,
  Program,
  ProgramPatch,
  ProgramSpec,
  SelfCreateRequest,
  SelfServiceQuotaSettings,
  ServerNotify,
  ServerAssignment,
  ServerProtection,
  ServerCollaboratorsResponse,
  ServerCollaborator,
  CollaboratorRole,
  ServerPowerResult,
  ServerTags,
  ServerStartupSettings,
  ServerExtraPortRequest,
  ServerSettingsBase,
  StartupSettingsPatch,
  ServerQuota,
  SoftwareRequest,
  SoftwareType,
  SoftwareVersion,
  SoftwareVersionInfo,
  CreateUserRequest,
  ExportStatus,
  ExportTicket,
  FileOp,
  FileUploadSession,
  FleetServer,
  Identity,
  KickResult,
  LinkedAccount,
  LinkResult,
  LuckPermsInfo,
  MinecraftAuthSource,
  MojangAuthSourceConfig,
  PlayerBlacklistEntry,
  AuthSourceConfig,
  AuthSourcesSettings,
  MailSettings,
  MailSettingsRequest,
  WakePolicySettings,
  DefaultLanguageSettings,
  PanelLanguage,
  BrandingImageKind,
  BrandingSettings,
  PublicBranding,
  APITokenList,
  APITokenSettings,
  Approval,
  CreatedAPIToken,
  KeyGrant,
  OAuthRequest,
  OAuthRequestInfo,
  FailoverPolicySettings,
  ArchivePolicy,
  ArchivePolicySettings,
  AuditListParams,
  AuditPage,
  HeartbeatSettings,
  FailoverPlan,
  FailoverResult,
  EntryPolicySettings,
  PlatformFeaturesSettings,
  PlatformMode,
  SetPlatformFeaturesRequest,
  MinecraftProfile,
  LinkStatus,
  BindResult,
  PasskeyCredential,
  PatchUserRequest,
  PlayersResult,
  QuotaExcess,
  QuotaInput,
  QuotaView,
  RetireState,
  Schedule,
  ScheduleInput,
  ServerFileEntry,
  ServerExtensionsListing,
  PaperGlobalConfig,
  PaperGlobalValues,
  ServerJob,
  MyServerView,
  ServerStatus,
  SessionView,
  UserDetail,
  UserView,
  WhitelistImage,
  WhitelistSwitchResult,
  Submission,
  SubmissionListParams,
  SubmissionPage,
  UpdateWindow,
  DBBackupStatus,
  UpdateReport,
} from "./types";
import { loadConfig } from "./config";
import { clearCommandHistory } from "./commandHistory";
import { noteServerDate } from "./clock";
import { base64Sha256, sha256Of } from "./digest";
import { clearServerListView } from "./serverListView";

async function verifyContentDigest(content: string, expected: string): Promise<void> {
  let got: string | undefined;
  try {
    got = await base64Sha256(content);
  } catch {
    // Malformed base64 is reported as a damaged transfer.
  }
  if (!got || got !== expected) throw clientError("read_damaged");
}

// Send session cookies; the panel never receives service tokens or RCON passwords.

function isApiError(x: unknown): x is { error: { code: string; message: string; request_id?: string }; over?: QuotaExcess[] } {
  if (typeof x !== "object" || x === null || !("error" in x)) return false;
  const e = (x as { error: unknown }).error;
  return typeof e === "object" && e !== null && typeof (e as { code?: unknown }).code === "string";
}

// Announce setup_required so the router can resume passkey enrollment.
export const SETUP_REQUIRED_EVENT = "felis:setup-required";

function announceSetupRequired(err: ApiError): void {
  if (err.status !== 403 || err.code !== "setup_required") return;
  window.dispatchEvent(new Event(SETUP_REQUIRED_EVENT));
}

// Recheck identity after protected-route 401s; exclude /me and unauthenticated sign-in endpoints.
export const SESSION_EXPIRED_EVENT = "felis:session-expired";

function announceSessionExpired(err: ApiError, path: string): void {
  if (err.status !== 401) return;
  if (path === "/me" || path.startsWith("/auth/")) return;
  window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT));
}

// Recheck identity after role-gate 403s to remove access after demotion.
export const ACCESS_REFUSED_EVENT = "felis:access-refused";
const ROLE_REFUSALS = new Set(["forbidden", "not_admin", "team_mode_staff_only", "login_owner_only"]);

function announceAccessRefused(err: ApiError): void {
  if (err.status !== 403 || !ROLE_REFUSALS.has(err.code)) return;
  window.dispatchEvent(new Event(ACCESS_REFUSED_EVENT));
}

// A rejected fetch is a network outage or a cross-origin Access redirect, which only a full page load can pass.
export const CONNECTION_EVENT = "felis:connection";
let connectionLost = false;

/** isConnectionLost reports whether the last call got no response. */
export function isConnectionLost(): boolean {
  return connectionLost;
}

function reportConnection(ok: boolean): void {
  if (connectionLost === !ok) return;
  connectionLost = !ok;
  window.dispatchEvent(new CustomEvent(CONNECTION_EVENT, { detail: { ok } }));
}

function networkError(e: unknown): ApiError {
  return {
    status: 0,
    code: "network_error",
    message: e instanceof Error ? e.message : String(e),
  };
}

const REQUEST_TIMEOUT_MS = 30_000;
// The longest server budget is three minutes: a change made through a file pod and the world flush of a live backup.
const LONG_REQUEST_TIMEOUT_MS = 200_000;
const UPLOAD_STALL_MS = 60_000;

// The server may still carry out a write whose answer did not arrive.
function unansweredError(init: RequestInit, e: unknown): unknown {
  const reads = (init.method ?? "GET") === "GET";
  const reason: unknown = init.signal?.reason;
  if (reason instanceof DOMException && reason.name === "TimeoutError") {
    return clientError(reads ? "request_timeout" : "request_outcome_unknown");
  }
  if (e instanceof DOMException && e.name === "AbortError") return e;
  reportConnection(false);
  return reads ? networkError(e) : clientError("request_outcome_unknown");
}

// Encode individual path segments and reject empty, dot, and parent segments before authenticated fetches.
function urlPath(strings: TemplateStringsArray, ...values: string[]): string {
  let out = strings[0];
  values.forEach((v, i) => {
    const seg = String(v);
    if (seg === "" || seg === "." || seg === "..") {
      const err: ApiError = {
        status: 0,
        code: "bad_path_param",
        message: `refusing ${JSON.stringify(seg)} as a path segment`,
      };
      throw err;
    }
    out += encodeURIComponent(seg) + strings[i + 1];
  });
  return out;
}

// Preserve HTTP status even for non-JSON upstream errors.
async function fetchOK(path: string, init: RequestInit): Promise<Response> {
  const { apiBase } = await loadConfig();
  let res: Response;
  try {
    res = await fetch(`${apiBase}${path}`, { ...init, credentials: "include" });
  } catch (e) {
    throw unansweredError(init, e);
  }
  reportConnection(true);
  noteServerDate(res.headers?.get("Date") ?? null);
  if (res.ok) return res;

  let text = "";
  try {
    text = await res.text();
  } catch {
    /* the body broke off; the status still says what happened */
  }
  throw failed(path, res.status, res.statusText, text, res.headers?.get("Retry-After") ?? null);
}

// failed also announces the codes the app shell acts on.
function failed(
  path: string,
  status: number,
  statusText: string,
  text: string,
  retryAfter: string | null,
): ApiError {
  let parsed: unknown = null;
  try {
    parsed = JSON.parse(text);
  } catch {
    /* no body, or not JSON: an ingress or tunnel answered */
  }
  let err: ApiError;
  if (isApiError(parsed)) {
    err = {
      status,
      code: parsed.error.code,
      message: parsed.error.message,
      ...(typeof parsed.error.request_id === "string" && { request_id: parsed.error.request_id }),
      ...(parsed.over && { over: parsed.over }),
    };
  } else {
    err = {
      status,
      code: status >= 500 ? "upstream_unavailable" : "error",
      message: statusText,
    };
  }
  const wait = Number(retryAfter);
  if (wait > 0) err.retry_after = wait;
  announceSetupRequired(err);
  announceSessionExpired(err, path);
  announceAccessRefused(err);
  return err;
}

// send returns a 2xx response's parsed JSON body (null for 204).
async function send<T>(path: string, init: RequestInit): Promise<T> {
  const res = await fetchOK(path, init);
  if (res.status === 204) return null as T;
  let text: string;
  try {
    text = await res.text();
  } catch (e) {
    throw unansweredError(init, e);
  }
  try {
    return JSON.parse(text) as T;
  } catch {
    const err: ApiError = {
      status: res.status,
      code: "upstream_unavailable",
      message: "the response was not JSON",
    };
    throw err;
  }
}

// fetchBlob reads a whole download; one that breaks off is reported like a request without an answer.
async function fetchBlob(path: string): Promise<{ blob: Blob; headers: Headers }> {
  const init = { method: "GET" };
  const res = await fetchOK(path, init);
  try {
    return { blob: await res.blob(), headers: res.headers };
  } catch (e) {
    throw unansweredError(init, e);
  }
}

async function downloadBlob(path: string): Promise<{ blob: Blob; filename: string }> {
  const { blob, headers } = await fetchBlob(path);
  const disposition = headers.get("Content-Disposition") ?? "";
  const filename = /filename="([^"]+)"/.exec(disposition)?.[1] ?? "felis-download";
  return { blob, filename };
}

function request<T>(method: string, path: string, body?: unknown, timeoutMs = REQUEST_TIMEOUT_MS): Promise<T> {
  return send<T>(path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(timeoutMs),
  });
}

/** longRequest is for calls that wait for a file pod, a live backup, the mail relay or an outside catalog. */
function longRequest<T>(method: string, path: string, body?: unknown): Promise<T> {
  return request<T>(method, path, body, LONG_REQUEST_TIMEOUT_MS);
}

// XMLHttpRequest supplies upload progress; cancellation rejects with AbortError.
async function sendWithProgress<T>(
  method: string,
  path: string,
  body: Blob,
  opts: { onProgress?: (sent: number) => void; signal?: AbortSignal; headers?: Record<string, string> } = {},
): Promise<T> {
  const { apiBase } = await loadConfig();
  const { onProgress, signal, headers } = opts;
  return new Promise<T>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const onAbort = () => xhr.abort();
    let limit = 0;
    let stalled = false;
    let sent = false;
    const settle = () => {
      window.clearTimeout(limit);
      signal?.removeEventListener("abort", onAbort);
    };
    const expectWithin = (ms: number) => {
      window.clearTimeout(limit);
      limit = window.setTimeout(() => {
        stalled = true;
        xhr.abort();
      }, ms);
    };
    const unanswered = () => {
      settle();
      reportConnection(false);
      reject(sent ? clientError("request_outcome_unknown") : networkError(new Error("the upload did not reach the API")));
    };
    xhr.open(method, `${apiBase}${path}`);
    xhr.withCredentials = true;
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    for (const [k, v] of Object.entries(headers ?? {})) xhr.setRequestHeader(k, v);
    xhr.upload.onprogress = (e) => {
      expectWithin(UPLOAD_STALL_MS);
      onProgress?.(e.loaded);
    };
    xhr.upload.onload = () => {
      sent = true;
      expectWithin(LONG_REQUEST_TIMEOUT_MS);
    };
    xhr.onabort = () => {
      if (stalled) {
        unanswered();
        return;
      }
      settle();
      reject(new DOMException("The upload was cancelled", "AbortError"));
    };
    xhr.onerror = unanswered;
    xhr.onload = () => {
      settle();
      reportConnection(true);
      if (xhr.status < 200 || xhr.status >= 300) {
        reject(failed(path, xhr.status, xhr.statusText, xhr.responseText, xhr.getResponseHeader("Retry-After")));
        return;
      }
      try {
        resolve((xhr.status === 204 ? null : JSON.parse(xhr.responseText)) as T);
      } catch {
        const err: ApiError = {
          status: xhr.status,
          code: "upstream_unavailable",
          message: "the response was not JSON",
        };
        reject(err);
      }
    };
    if (signal?.aborted) {
      reject(new DOMException("The upload was cancelled", "AbortError"));
      return;
    }
    signal?.addEventListener("abort", onAbort);
    expectWithin(UPLOAD_STALL_MS);
    xhr.send(body);
  });
}

// Attach Content-Digest and reject mismatched bodies before storing any bytes.
async function sendDigested<T>(
  method: string,
  path: string,
  body: Blob,
  opts: { onProgress?: (sent: number) => void; signal?: AbortSignal } = {},
): Promise<T> {
  const { header } = await sha256Of(body);
  return sendWithProgress<T>(method, path, body, { ...opts, headers: { "Content-Digest": header } });
}

// rejectingSync turns a synchronous throw (urlPath refusing a segment) into a rejected promise, like any failed call.
function rejectingSync<T extends Record<string, unknown>>(methods: T): T {
  const out: Record<string, unknown> = {};
  for (const [key, fn] of Object.entries(methods)) {
    out[key] =
      typeof fn === "function"
        ? (...args: unknown[]) => {
            try {
              return fn(...args);
            } catch (e) {
              return Promise.reject(e);
            }
          }
        : fn;
  }
  return out as T;
}

// A status count the API left out reads as zero.
function submissionPage(path: string, params?: SubmissionListParams): Promise<SubmissionPage> {
  const sp = new URLSearchParams();
  if (params?.status) sp.set("status", params.status);
  if (params?.query) sp.set("query", params.query);
  if (params?.limit) sp.set("limit", String(params.limit));
  if (params?.offset) sp.set("offset", String(params.offset));
  const qs = sp.toString();
  return request<Partial<SubmissionPage>>("GET", `${path}${qs ? `?${qs}` : ""}`).then((r) => ({
    submissions: r.submissions ?? [],
    total: r.total ?? 0,
    counts: {
      pending_review: r.counts?.pending_review ?? 0,
      approved: r.counts?.approved ?? 0,
      rejected: r.counts?.rejected ?? 0,
    },
  }));
}

// Setup token redemption creates a restricted session until onboarding completes.
export interface SetupState {
  user_id: string;
  username: string;
  role: string;
  email: string | null;
  email_verified: boolean;
  has_passkey: boolean;
  has_totp?: boolean;
  has_password?: boolean;
  totp_available?: boolean;
  passkey_available?: boolean;
  setup_required: boolean;
  mail_available: boolean;
}

export const api = rejectingSync({
  // Sign-in endpoints set HttpOnly cookies and may reject local_auth_disabled.

  // Logout is idempotent; reloading /me after clearing the session returns 401.
  logout: async () => {
    try {
      return await request<{ ok: boolean }>("POST", "/auth/logout");
    } finally {
      clearCommandHistory();
      clearServerListView();
    }
  },

  bind: (code: string, notStaff = false) =>
    request<BindResult>("POST", "/auth/bind", notStaff ? { code, not_staff: true } : { code }),

  // Whether `felis setup` has bound an Owner; until then every sign-in route answers 403 local_auth_disabled.
  authOwnerStatus: () =>
    request<{ owner_bound: boolean; mode?: PlatformMode }>("GET", "/auth/owner-status"),

  authEmailStart: (email: string) =>
    request<{ sent: boolean; expires_at: string }>("POST", "/auth/email/start", { email }),

  authEmailVerify: (email: string, code: string) =>
    request<{ user_id: string; role: string }>("POST", "/auth/email/verify", { email, code }),

  authPasskeyLoginBegin: (email: string) =>
    request<any>("POST", "/auth/passkey/login/begin", { email }),

  authPasskeyLoginFinish: (email: string, assertion: any) =>
    request<any>("POST", "/auth/passkey/login/finish", { email, assertion }),

  authPasskeyDiscoverableBegin: () =>
    request<any>("POST", "/auth/passkey/login/discoverable/begin", {}),

  authPasskeyDiscoverableFinish: (login_id: string, assertion: any) =>
    request<any>("POST", "/auth/passkey/login/discoverable/finish", { login_id, assertion }),

  // Staff sign-in needs an emailed code and in-game approval; start answers 202 for any well-formed address, to prevent enumeration.
  opLoginStart: (email: string) =>
    request<{ request_id: string; expires_at: string }>("POST", "/auth/op-login/start", { email }),

  opLoginStatus: (id: string) =>
    request<{ approved: boolean }>("GET", urlPath`/auth/op-login/status/${id}`),

  opLoginFinish: (request_id: string, code: string) =>
    request<{ user_id: string; role: string }>("POST", "/auth/op-login/finish", {
      request_id,
      code,
    }),

  setupRedeem: (token: string) =>
    request<SetupState>("POST", "/auth/setup/redeem", { token }),

  setupStatus: () =>
    request<SetupState>("GET", "/auth/setup/status"),

  authOptions: (email: string) =>
    request<{ methods: string[] }>("POST", "/auth/options", { email }),

  authTOTPLogin: (email: string, code: string) =>
    request<{ user_id: string; role: string }>("POST", "/auth/totp/login", { email, code }),

  authPasswordLogin: (email: string, password: string) =>
    request<{ user_id: string; role: string }>("POST", "/auth/password/login", { email, password }),

  totpStatus: () =>
    request<{ enabled: boolean; confirmed_at: string | null }>("GET", "/account/totp"),

  totpEnrollBegin: () =>
    request<{ secret: string; otpauth_uri: string; issuer: string; account: string }>("POST", "/account/totp/enroll/begin", {}),

  totpEnrollFinish: (code: string) =>
    request<{ enabled: boolean }>("POST", "/account/totp/enroll/finish", { code }),

  totpDelete: () =>
    request<{ enabled: boolean }>("DELETE", "/account/totp"),

  ownerPasswordStatus: () =>
    request<{ enabled: boolean }>("GET", "/account/password"),

  ownerPasswordSet: (password: string) =>
    request<{ enabled: boolean }>("POST", "/account/password", { password }),

  ownerPasswordDisable: () =>
    request<{ enabled: boolean }>("DELETE", "/account/password"),

  // Navigation uses server-computed is_admin; backend routes enforce authorization independently.
  me: () => request<Identity>("GET", "/me"),

  myServers: () =>
    request<{ servers: MyServerView[] }>("GET", "/me/servers").then((r) => r.servers ?? []),

  fleet: () =>
    request<{ servers: FleetServer[] }>("GET", "/fleet").then((r) => r.servers ?? []),

  fleetUsage: (opts?: { freeMemory?: boolean }) =>
    request<PlatformUsage>("GET", opts?.freeMemory ? "/fleet/usage?include=free_memory" : "/fleet/usage"),

  emergencyStop: (name: string) => send<{ name: string; desiredState: string }>(urlPath`/servers/${name}/emergency-stop`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ confirm: name }), signal: AbortSignal.timeout(20_000) }),
  status: (name: string) => send<ServerStatus>(urlPath`/servers/${name}/status`, { method: "GET", signal: AbortSignal.timeout(12_000) }),
  serverUsage: (name: string) => send<ServerUsage>(urlPath`/servers/${name}/usage`, { method: "GET", signal: AbortSignal.timeout(12_000) }),
  getStartupSettings: (name: string) => request<ServerStartupSettings>("GET", urlPath`/servers/${name}/startup-settings`),

  wake: (name: string) =>
    request<ServerPowerResult>("POST", urlPath`/servers/${name}/wake`),

  stop: (name: string) =>
    request<ServerPowerResult>("POST", urlPath`/servers/${name}/stop`),

  cancelStop: (name: string) =>
    request<ServerPowerResult>("DELETE", urlPath`/servers/${name}/stop`),

  restart: (name: string, notice = false) =>
    request<ServerPowerResult>("POST", urlPath`/servers/${name}/restart`, { notice }),

  cancelRestart: (name: string) =>
    request<ServerPowerResult>("DELETE", urlPath`/servers/${name}/restart`),

  kill: (name: string) =>
    request<ServerPowerResult>("POST", urlPath`/servers/${name}/kill`),

  claim: (name: string) =>
    request<{ name: string; claimed: boolean }>("POST", urlPath`/servers/${name}/claim`),

  // Only administrators can request deletion; the owner may cancel a give-up, an administrator a deletion.
  retireServer: (name: string, body: { confirm: string; delete: boolean; world_lost?: boolean }) =>
    request<{ name: string; retiring: RetireState }>("PUT", urlPath`/servers/${name}/retirement`, body),

  cancelRetire: (name: string) => request<void>("DELETE", urlPath`/servers/${name}/retirement`),

  // Replaces the whole tag set; the response carries the set as stored.
  setServerTags: (name: string, tags: string[], base?: string[]) =>
    request<ServerTags>("PUT", urlPath`/servers/${name}/tags`, { tags, base }),

  // Owner only; the preview names the current owner and the quota caps the account would pass.
  previewServerAssignment: (name: string, userId: string) =>
    request<ServerAssignment>("GET", urlPath`/servers/${name}/assignment` + `?user_id=${encodeURIComponent(userId)}`),

  assignServer: (name: string, body: { user_id: string; expected_owner_id: string; allow_over_quota: boolean }) =>
    request<ServerAssignment>("POST", urlPath`/servers/${name}/assignment`, body),

  setServerProtection: (name: string, isProtected: boolean) =>
    request<ServerProtection>("PUT", urlPath`/servers/${name}/protection`, { protected: isProtected }),

  listServerCollaborators: (name: string, query = "") =>
    request<ServerCollaboratorsResponse>(
      "GET",
      urlPath`/servers/${name}/collaborators` + (query ? `?${new URLSearchParams({ query })}` : ""),
    ),

  // With expectedRole the server only changes a collaborator who still has that role; without it, it adds one.
  setServerCollaborator: (name: string, userId: string, role: CollaboratorRole, expectedRole?: CollaboratorRole) =>
    request<ServerCollaborator>("PUT", urlPath`/servers/${name}/collaborators/${userId}`, { role, expected_role: expectedRole }),

  removeServerCollaborator: (name: string, userId: string) =>
    request<void>("DELETE", urlPath`/servers/${name}/collaborators/${userId}`),

  // The server strips a leading slash and rejects control chars or >1024 bytes; the line is typed into the server console, so its output arrives in the log.
  sendCommand: (name: string, command: string) =>
    request<ConsoleCommandResult>("POST", urlPath`/servers/${name}/command`, { command, console: true }),

  serverConsoleHistory: async (name: string, cursor?: string) => {
    const page = await longRequest<ConsoleHistoryPage>("GET", urlPath`/servers/${name}/console/history` + (cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""));
    await verifyContentDigest(page.content, page.content_sha256);
    return page;
  },

  // Whitelist and bans are the game's own files, readable and editable while the server runs or is fully stopped.
  accessWhitelistList: (name: string) =>
    longRequest<AccessListResult>("GET", urlPath`/servers/${name}/access/whitelist`),

  accessWhitelistSwitch: (name: string, enabled: boolean) =>
    longRequest<WhitelistSwitchResult>("PUT", urlPath`/servers/${name}/access/whitelist`, { enabled }),

  accessWhitelistAdd: (name: string, player: string, origin: PlayerOrigin) =>
    longRequest<AccessListChange>("POST", urlPath`/servers/${name}/access/whitelist`, { action: "add", player, ...origin }),

  accessWhitelistRemove: (name: string, uuid: string) =>
    longRequest<AccessListChange>("POST", urlPath`/servers/${name}/access/whitelist`, { action: "remove", uuid }),

  accessBanList: (name: string) =>
    longRequest<AccessListResult>("GET", urlPath`/servers/${name}/access/ban`),

  accessBan: (name: string, player: string, origin: PlayerOrigin) =>
    longRequest<AccessListChange>("POST", urlPath`/servers/${name}/access/ban`, { action: "ban", player, ...origin }),

  accessPardon: (name: string, uuid: string) =>
    longRequest<AccessListChange>("POST", urlPath`/servers/${name}/access/ban`, { action: "pardon", uuid }),

  accessSources: (name: string) =>
    request<{ sources: MinecraftAuthSource[] }>("GET", urlPath`/servers/${name}/access/sources`),

  // Player names, kicks and permissions go through RCON and need a running server.
  accessPlayers: (name: string) =>
    request<PlayersResult>("GET", urlPath`/servers/${name}/access/players`),

  accessKick: (name: string, player: string) =>
    request<KickResult>("POST", urlPath`/servers/${name}/access/kick`, { player }),

  // The wake allowlist is independent of the game's whitelist and works while stopped.
  serverAllowlist: (name: string) =>
    request<{ server: string; entries: AllowlistEntry[] }>(
      "GET",
      urlPath`/servers/${name}/allowlist`,
    ).then((r) => r.entries ?? []),

  setAllowlistWake: (name: string, mcUUID: string, canWake: boolean) =>
    request<void>("PUT", urlPath`/servers/${name}/allowlist/${mcUUID}`, { can_wake: canWake }),

  accessLuckPermsInfo: (name: string, player: string) =>
    longRequest<LuckPermsInfo>("GET", urlPath`/servers/${name}/access/luckperms/${player}`),

  accessPermission: (
    name: string,
    action: "set" | "unset",
    player: string,
    node: string,
    value?: boolean,
    world?: string
  ) =>
    longRequest<AccessResult>("POST", urlPath`/servers/${name}/access/permission`, { action, player, node, value, world }),

  accessGroup: (
    name: string,
    action: "add" | "remove",
    player: string,
    group: string
  ) =>
    longRequest<AccessResult>("POST", urlPath`/servers/${name}/access/group`, { action, player, group }),

  // Sent without console, so it goes through RCON and stays ahead of the LuckPerms commands that follow.
  createLuckPermsGroup: (name: string, group: string) =>
    request<ConsoleCommandResult>("POST", urlPath`/servers/${name}/command`, { command: `lp creategroup ${group}` }),

  listImages: () =>
    request<{ images: WhitelistImage[] }>("GET", "/images").then((r) => r.images ?? []),

  addImage: (imageRef: string) =>
    longRequest<WhitelistImage>("POST", "/images", { image_ref: imageRef }),

  removeImage: (imageRef: string) =>
    request<void>("DELETE", `/images?ref=${encodeURIComponent(imageRef)}`),

  buildImage: (req: { image_ref: string; dockerfile: string; context_ref: string; base_image?: string }) =>
    longRequest<Build>("POST", "/images/build", req),

  /** One page of the build history, newest first; rows leave out the Dockerfile. */
  listBuilds: (params?: { query?: string; limit?: number; offset?: number }) => {
    const sp = new URLSearchParams();
    if (params?.query) sp.set("query", params.query);
    if (params?.limit) sp.set("limit", String(params.limit));
    if (params?.offset) sp.set("offset", String(params.offset));
    const qs = sp.toString();
    return request<{ builds: Build[]; total: number }>(
      "GET",
      `/images/build${qs ? `?${qs}` : ""}`,
    ).then((r) => ({ builds: r.builds ?? [], total: r.total ?? 0 }));
  },

  getBuild: (id: string) =>
    request<Build>("GET", urlPath`/images/build/${id}`),

  cancelBuild: (id: string) =>
    request<Build>("POST", urlPath`/images/build/${id}/cancel`),

  /** What the build's scan gate kept; 404 scan_not_found before the scan step. */
  getBuildScan: (id: string) =>
    request<BuildScan>("GET", urlPath`/images/build/${id}/scan`),

  /** The Trivy report and CycloneDX SBOM carry the image's own names and paths, so they are downloaded, never rendered. */
  downloadBuildScanDocument: (id: string, doc: "report" | "sbom") =>
    downloadBlob(doc === "report" ? urlPath`/images/build/${id}/scan/report` : urlPath`/images/build/${id}/sbom`),

  nodeTasks: () =>
    request<{ available: boolean; actions?: NodeControlRequest["action"][]; tasks: NodeControlTask[] }>("GET", "/settings/node-control"),
  nodeTask: (id: string) => request<NodeControlTask>("GET", urlPath`/settings/node-control/tasks/${id}`),
  startNodeTask: (body: NodeControlRequest) => request<NodeControlTask>("POST", "/settings/node-control/tasks", body),
  retryNodeTask: (id: string) => request<NodeControlTask>("POST", urlPath`/settings/node-control/tasks/${id}/retry`),
  nodeTaskArtifact: (id: string) => downloadBlob(urlPath`/settings/node-control/tasks/${id}/artifact`),
  hostOverview: () => request<HostOverview>("GET", "/platform/host"),
  holdAlerts: (until: string | null) => request<null>("POST", "/platform/host/quiet", { until }),
  ignoreAlert: (key: string, ignored: boolean) => request<null>("POST", "/platform/host/ignore", { key, ignored }),
  revealOffsiteKey: () => request<{ key: string }>("POST", "/platform/offsite/key"),
  exportAudit: (since: string, until: string) => {
    const q = new URLSearchParams();
    if (since) q.set("since", since);
    if (until) q.set("until", until);
    const query = q.toString();
    return downloadBlob(`/platform/audit-export${query ? `?${query}` : ""}`);
  },
  listAudit: (params: AuditListParams = {}) => {
    const sp = new URLSearchParams();
    for (const [key, value] of Object.entries(params)) {
      for (const v of [value].flat()) {
        if (v !== undefined && v !== "") sp.append(key, String(v));
      }
    }
    const qs = sp.toString();
    return request<AuditPage>("GET", `/platform/audit${qs ? `?${qs}` : ""}`);
  },
  nodes: () => request<{ nodes: ExecutionNode[] }>("GET", "/nodes").then((r) => r.nodes),
  migration: (name: string) => request<WorldMigration>("GET", urlPath`/servers/${name}/migrations`),
  migrateServer: (name: string, targetNode: string) =>
    request<WorldMigration>("POST", urlPath`/servers/${name}/migrations`, { targetNode }),
  retryMigration: (name: string, id: string) =>
    request<WorldMigration>("POST", urlPath`/servers/${name}/migrations/${id}/retry`),
  // Gives up a failed migration: the server stays on its source world and node.
  abortMigration: (name: string, id: string) =>
    request<WorldMigration>("POST", urlPath`/servers/${name}/migrations/${id}/abort`),
  // Failover (Owner) restores each server on targetNode from its newest intact backup.
  failoverPlan: (node: string) => request<FailoverPlan>("GET", urlPath`/nodes/${node}/failover`),
  failOverNode: (node: string, targetNode: string, confirm: string) =>
    longRequest<FailoverResult>("POST", urlPath`/nodes/${node}/failover`, { targetNode, confirm }),

  createServer: (req: CreateServerRequest) =>
    longRequest<{ name: string; subdomain: string; desiredState: string }>(
      "POST",
      "/servers",
      req,
    ),

  softwareCatalog: () =>
    request<{ types: { type: SoftwareType; builds: boolean }[]; runtimes: number[] }>("GET", "/software"),
  softwareVersions: (type: SoftwareType) =>
    longRequest<{ versions: SoftwareVersion[] }>("GET", urlPath`/software/${type}/versions`).then((r) => r.versions ?? []),
  softwareVersion: (type: SoftwareType, version: string) =>
    longRequest<SoftwareVersionInfo>("GET", urlPath`/software/${type}/versions/${version}`),

  myServerQuota: () => request<ServerQuota>("GET", "/me/server-quota"),
  createMyServer: (req: SelfCreateRequest) =>
    longRequest<{ name: string; subdomain: string; desiredState: string }>("POST", "/me/servers", req),
  patchMyServer: (name: string, req: StartupSettingsPatch & {
    base?: ServerSettingsBase;
    extraPorts?: ServerExtraPortRequest[] | null;
    displayName?: string;
    autostartPolicy?: AutostartPolicy;
    idleStopSeconds?: number;
    idleAction?: IdleAction;
    memory?: string;
    storage?: string;
    cpu?: string;
    software?: SoftwareRequest;
    confirmSoftwareChange?: boolean;
    acceptEula?: boolean;
    resumeAfterHostRestart?: boolean;
    restartOnCrash?: boolean;
    maxCrashRestarts?: number;
    notify?: Partial<ServerNotify>;
    startTimeoutSeconds?: number;
  }) => longRequest<{ name: string; patched: string[] }>("PATCH", urlPath`/me/servers/${name}`, req),

  listPrograms: () => request<{ programs: Program[] }>("GET", "/programs").then((r) => r.programs ?? []),
  createProgram: (req: CreateProgramRequest) =>
    longRequest<{ name: string; desiredState: string }>("POST", "/programs", req),
  // Changes only the given fields; resources, startup settings and ports go through the server patches.
  patchProgram: (name: string, patch: ProgramPatch) =>
    longRequest<{ name: string; program: ProgramSpec; image: string }>("PATCH", urlPath`/programs/${name}`, patch),
  readFrp: (name: string) => longRequest<FrpSettings>("GET", urlPath`/programs/${name}/frp`),
  writeFrp: (name: string, settings: FrpSettingsRequest) =>
    longRequest<FrpSettings>("PUT", urlPath`/programs/${name}/frp`, settings),

  // The Owner's default quota: the caps of every user without one of their own.
  getSelfServiceQuota: () => request<SelfServiceQuotaSettings>("GET", "/settings/self-service"),
  setSelfServiceQuota: (body: Omit<SelfServiceQuotaSettings, "revision"> & { revision: string }) =>
    request<SelfServiceQuotaSettings>("PUT", "/settings/self-service", body),

  patchServer: (name: string, req: StartupSettingsPatch & {
    base?: ServerSettingsBase;
    extraPorts?: ServerExtraPortRequest[] | null;
    /** Trimmed server-side; an empty one clears it. */
    displayName?: string;
    autostartPolicy?: AutostartPolicy;
    image?: string;
    /** Required when the image moves the server to another build, whose Minecraft version opens the world irreversibly. */
    confirmImageChange?: boolean;
    memory?: string;
    /** The world's storage quota; it cannot drop to or below the space already used. */
    storage?: string;
    /** Idle auto-stop: 0 turns it off, else seconds empty before the stop (60–86400). */
    idleStopSeconds?: number;
    idleAction?: IdleAction;
    /** Moves the server onto (other) server software; not together with image. */
    software?: SoftwareRequest;
    /** Required for another type or Minecraft version, or leaving a server image. */
    confirmSoftwareChange?: boolean;
    /** Required when leaving a server image for server software. */
    acceptEula?: boolean;
    /** A field left out keeps its value; an empty cpu or cpuRequest removes that limit or request. */
    resources?: {
      cpu?: string;
      cpuRequest?: string;
      memory?: string;
      memoryRequest?: string;
    };
    resumeAfterHostRestart?: boolean;
    restartOnCrash?: boolean;
    /** Crashes in a row restarted before the server stops (1–20). */
    maxCrashRestarts?: number;
    /** Only the given switches change. */
    notify?: Partial<ServerNotify>;
    /** Seconds from a start request until the server must be ready (60–3600). */
    startTimeoutSeconds?: number;
  }) =>
    longRequest<{ name: string; patched: string[] }>(
      "PATCH",
      urlPath`/servers/${name}`,
      req,
    ),

  // Paginate present backups within the backend's administrator/former-owner scope.
  listBackups: (params?: { server?: string; detached?: boolean; limit?: number; offset?: number }) => {
    const sp = new URLSearchParams();
    if (params?.server) sp.set("server", params.server);
    if (params?.detached) sp.set("detached", "true");
    if (params?.limit) sp.set("limit", String(params.limit));
    if (params?.offset) sp.set("offset", String(params.offset));
    const qs = sp.toString();
    return request<{ backups: BackupView[]; total: number }>("GET", `/backups${qs ? `?${qs}` : ""}`).then(
      (r) => ({ backups: r.backups ?? [], total: r.total ?? 0 }),
    );
  },

  // Deleting a backup queues archive removal; active restores reject with restore_in_progress.
  deleteBackup: (id: string) =>
    request<{ id: string; status: "expired" }>("DELETE", urlPath`/backups/${id}`),

  // Restore selects the latest backup by default and queues after its safety snapshot succeeds.
  restoreBackup: (name: string, backupId?: string, safetySnapshot = true) => {
    const body: { backup_id?: string; safety_snapshot?: boolean } = {};
    if (backupId) body.backup_id = backupId;
    if (!safetySnapshot) body.safety_snapshot = false;
    return request<{ name: string; status: string; backup_id: string; safety_snapshot?: boolean }>(
      "POST",
      urlPath`/servers/${name}/restore-backup`,
      Object.keys(body).length ? body : undefined,
    );
  },

  // 202 means the manual backup is queued; follow serverJobs for completion.
  backupNow: (name: string) =>
    longRequest<{ name: string; status: string }>("POST", urlPath`/servers/${name}/backup`),

  // Export tickets are single-use, expire after 90 seconds ready, and are subject to per-user and platform limits.
  startBackupExport: (name: string, id: string) =>
    request<ExportTicket>("POST", urlPath`/servers/${name}/backups/${id}/export`),

  startArchiveExport: (id: string) => request<ExportTicket>("POST", urlPath`/backups/${id}/export`),

  exportStatus: (ticket: string) => request<ExportStatus>("GET", urlPath`/exports/${ticket}`),

  exportDownloadURL: async (ticket: string) => {
    const { apiBase } = await loadConfig();
    return `${apiBase}${urlPath`/exports/${ticket}/download`}`;
  },

  endExports: (name: string) => request<void>("DELETE", urlPath`/servers/${name}/exports`),

  // Job status may return 503 when its reader is unavailable.
  serverJobs: (name: string) =>
    request<{ server: string; jobs: ServerJob[] }>(
      "GET",
      urlPath`/servers/${name}/jobs`,
    ).then((r) => r.jobs ?? []),

  listSchedules: (name: string) =>
    request<{ server: string; schedules: Schedule[]; limit: number }>(
      "GET",
      urlPath`/servers/${name}/schedules`,
    ).then((r) => ({ schedules: r.schedules ?? [], limit: r.limit })),

  // A refusal is 400 bad_request or bad_schedule with the reason in the message.
  createSchedule: (name: string, input: ScheduleInput) =>
    request<Schedule>("POST", urlPath`/servers/${name}/schedules`, input),

  // Updating replaces the whole schedule and transfers it to the current owner.
  updateSchedule: (name: string, id: number, input: ScheduleInput) =>
    request<Schedule>("PUT", urlPath`/servers/${name}/schedules/${String(id)}`, input),

  // deleteSchedule answers 204; 409 schedule_running while it runs, except while the run waits and has not stopped the server.
  deleteSchedule: (name: string, id: number) =>
    request<null>("DELETE", urlPath`/servers/${name}/schedules/${String(id)}`),

  // Manual runs preserve the next scheduled time; restart/backup progress continues asynchronously.
  runSchedule: (name: string, id: number) =>
    longRequest<Schedule>("POST", urlPath`/servers/${name}/schedules/${String(id)}/run`),

  // File paths use query parameters and binary contents use base64; listings include free space.
  listServerFiles: (name: string, path: string) =>
    longRequest<{ path: string; entries: ServerFileEntry[]; truncated: boolean; free_bytes: number | null }>(
      "GET",
      urlPath`/servers/${name}/files` + `?path=${encodeURIComponent(path)}`,
    ),

  listServerExtensions: (name: string) =>
    longRequest<ServerExtensionsListing>("GET", urlPath`/servers/${name}/extensions`),

  serverPaperGlobal: (name: string) =>
    longRequest<PaperGlobalConfig>("GET", urlPath`/servers/${name}/config/paper-global`),

  patchServerPaperGlobal: (name: string, values: PaperGlobalValues, expect: string) =>
    longRequest<PaperGlobalConfig>("PATCH", urlPath`/servers/${name}/config/paper-global`, { values, expect_sha256: expect }),

  searchServerFiles: (name: string, path: string, query: string) =>
    longRequest<{ path: string; entries: ServerFileEntry[]; truncated: boolean; free_bytes: number | null }>(
      "GET", urlPath`/servers/${name}/files/search` + `?path=${encodeURIComponent(path)}&q=${encodeURIComponent(query)}`,
    ),

  transferServerFiles: (name: string, op: "copy" | "move", paths: string[], to: string, overwrite = false) =>
    longRequest<{ op: FileOp }>("POST", urlPath`/servers/${name}/files/transfer`, { op, paths, to, overwrite }),

  zipServerFiles: (name: string, paths: string[], to: string, overwrite = false) =>
    longRequest<{ op: FileOp }>("POST", urlPath`/servers/${name}/files/zip`, { paths, to, overwrite }),

  fetchServerFile: (name: string, url: string, path: string, overwrite = false) =>
    longRequest<{ op: FileOp }>("POST", urlPath`/servers/${name}/files/from-url`, { url, path, overwrite }),

  // Reject oversized or digest-damaged reads so subsequent saves cannot truncate or corrupt the original.
  readServerFile: async (name: string, path: string) => {
    const r = await longRequest<{ path: string; content: string; sha256: string; content_sha256: string }>(
      "GET",
      urlPath`/servers/${name}/file` + `?path=${encodeURIComponent(path)}`,
    );
    await verifyContentDigest(r.content, r.content_sha256);
    return r;
  },

  // An empty body truncates; verify content digest and expected prior hash before atomic replacement.
  writeServerFile: async (name: string, path: string, content: string, expectSha256?: string) =>
    longRequest<{ path: string; status: string; sha256: string }>(
      "PUT",
      urlPath`/servers/${name}/file` + `?path=${encodeURIComponent(path)}`,
      {
        content,
        content_sha256: await base64Sha256(content),
        ...(expectSha256 ? { expect_sha256: expectSha256 } : {}),
      },
    ),

  // createServerFile never replaces: a file that appeared meanwhile is 409 file_exists.
  createServerFile: async (name: string, path: string, content: string) =>
    longRequest<{ path: string; status: string; sha256: string }>(
      "PUT",
      urlPath`/servers/${name}/file` + `?path=${encodeURIComponent(path)}`,
      { content, content_sha256: await base64Sha256(content), create_only: true },
    ),

  // deleteServerFile deletes a folder with everything in it and a link without its target; the page confirms first.
  deleteServerFile: (name: string, path: string) =>
    longRequest<{ path: string; status: string }>(
      "DELETE",
      urlPath`/servers/${name}/file` + `?path=${encodeURIComponent(path)}`,
    ),

  // mkdirServerFolder needs an existing parent (404 otherwise); anything already at the path is 409 file_exists.
  mkdirServerFolder: (name: string, path: string) =>
    longRequest<{ path: string; status: string }>(
      "POST",
      urlPath`/servers/${name}/files/mkdir` + `?path=${encodeURIComponent(path)}`,
    ),

  // renameServerFile never replaces: an existing `to` is 409 file_exists, and a file Felis manages is 400 path_protected.
  renameServerFile: (name: string, path: string, to: string) =>
    longRequest<{ path: string; to: string; status: string }>(
      "POST",
      urlPath`/servers/${name}/files/rename` + `?path=${encodeURIComponent(path)}`,
      { to },
    ),

  // Uploads replace a file atomically only when overwrite is requested.
  uploadServerFile: (
    name: string,
    path: string,
    file: Blob,
    overwrite: boolean,
    opts?: { onProgress?: (sent: number) => void; signal?: AbortSignal },
  ) =>
    sendDigested<{ path: string; status: string; sha256: string; size: number }>(
      "PUT",
      urlPath`/servers/${name}/files/upload` +
        `?path=${encodeURIComponent(path)}` +
        (overwrite ? "&overwrite=true" : ""),
      file,
      opts,
    ),

  // Upload sessions stay usable after a failed landing and expire after six idle hours.
  beginServerFileUpload: (name: string, path: string, size: number) =>
    longRequest<FileUploadSession>(
      "POST",
      urlPath`/servers/${name}/files/uploads` + `?path=${encodeURIComponent(path)}`,
      { size },
    ),

  getServerFileUpload: (name: string, id: string) =>
    longRequest<FileUploadSession>("GET", urlPath`/servers/${name}/files/uploads/${id}`),

  putServerFileUploadPart: (
    name: string,
    id: string,
    offset: number,
    part: Blob,
    opts?: { onProgress?: (sent: number) => void; signal?: AbortSignal },
  ) =>
    sendDigested<FileUploadSession>(
      "PUT",
      urlPath`/servers/${name}/files/uploads/${id}` + `?offset=${offset}`,
      part,
      opts,
    ),

  deleteServerFileUpload: (name: string, id: string) =>
    longRequest<null>("DELETE", urlPath`/servers/${name}/files/uploads/${id}`),

  commitServerFileUpload: (name: string, id: string, overwrite: boolean) =>
    longRequest<{ op: FileOp }>("POST", urlPath`/servers/${name}/files/uploads/${id}/commit`, { overwrite }),

  // Extraction conflicts require confirmation before retrying with overwrite.
  unzipServerFile: (name: string, path: string, overwrite: boolean) =>
    longRequest<{ op: FileOp }>(
      "POST",
      urlPath`/servers/${name}/files/unzip` + `?path=${encodeURIComponent(path)}`,
      { overwrite },
    ),

  // listServerFileOps returns the running op and those that ended within the last 30 minutes, newest first.
  listServerFileOps: (name: string) =>
    request<{ ops: FileOp[] }>("GET", urlPath`/servers/${name}/files/ops`),

  cancelServerFileDownload: (name: string, id: string) =>
    request<null>("DELETE", urlPath`/servers/${name}/files/ops/${id}`),

  // downloadServerFile answers a ticket for exportStatus and exportDownloadURL; the world is held until the download ends.
  downloadServerFile: (name: string, path: string, dir: boolean) =>
    longRequest<ExportTicket>(
      "POST",
      urlPath`/servers/${name}/files/download` + `?path=${encodeURIComponent(path)}&dir=${dir}`,
    ),

  downloadServerFiles: (name: string, paths: string[]) =>
    longRequest<ExportTicket>("POST", urlPath`/servers/${name}/files/download`, { paths }),

  // Link codes originate in-game; the web client can only redeem them.
  linkStatus: () => request<LinkStatus>("POST", "/account/link/start"),

  linkVerify: (code: string) =>
    request<LinkResult>("POST", "/account/link/verify", { code }),

  listMyLinks: () => request<{ links: LinkedAccount[] }>("GET", "/account/links"),

  unlinkMyAccount: (mcUUID: string) =>
    request<{ ok: true; mc_uuid: string }>("DELETE", urlPath`/account/links/${mcUUID}`),

  linkSources: () => request<{ sources: MinecraftAuthSource[] }>("GET", "/account/link/sources"),

  getPlayerBlacklist: () => request<{ entries: PlayerBlacklistEntry[] }>("GET", "/settings/player-blacklist"),
  addPlayerBlacklist: (body: { source: string; player: string; reason: string }) =>
    request<{ added: boolean }>("POST", "/settings/player-blacklist", body),
  removePlayerBlacklist: (uuid: string) => request<void>("DELETE", urlPath`/settings/player-blacklist/${uuid}`),

  getEntryPolicy: () => request<EntryPolicySettings>("GET", "/settings/entry-policy"),
  setEntryPolicy: (policy: EntryPolicySettings) => request<EntryPolicySettings>("PUT", "/settings/entry-policy", policy),
  getFeatures: () => request<PlatformFeaturesSettings>("GET", "/settings/features"),
  setFeatures: (body: SetPlatformFeaturesRequest) => request<PlatformFeaturesSettings>("PUT", "/settings/features", body),

  getWakePolicy: () => request<WakePolicySettings>("GET", "/settings/wake-policy"),
  setWakePolicy: (policy: Omit<WakePolicySettings, "managed">) => request<WakePolicySettings>("PUT", "/settings/wake-policy", policy),
  getDefaultLanguage: () => request<DefaultLanguageSettings>("GET", "/settings/default-language"),
  setDefaultLanguage: (settings: DefaultLanguageSettings) => request<DefaultLanguageSettings>("PUT", "/settings/default-language", settings),
  getPanelLanguage: () => request<PanelLanguage>("GET", "/panel/language"),
  getBranding: () => request<PublicBranding>("GET", "/branding"),
  getBrandingSettings: () => request<BrandingSettings>("GET", "/settings/branding"),
  setBrandingSettings: (settings: Omit<BrandingSettings, "has_logo" | "has_background">) => request<BrandingSettings>("PUT", "/settings/branding", settings),
  // The image goes up as the request body; its own type is the Content-Type the server checks.
  uploadBrandingImage: (kind: BrandingImageKind, image: File) => send<BrandingSettings>(`/settings/branding/${kind}`, { method: "PUT", headers: { "Content-Type": image.type }, body: image }),
  removeBrandingImage: (kind: BrandingImageKind) => request<BrandingSettings>("DELETE", `/settings/branding/${kind}`),
  getAPITokenSettings: () => request<APITokenSettings>("GET", "/settings/api-tokens"),
  setAPITokenSettings: (settings: APITokenSettings) => request<APITokenSettings>("PUT", "/settings/api-tokens", settings),
  getHeartbeat: () => request<HeartbeatSettings>("GET", "/settings/heartbeat"),
  setHeartbeat: (url: string, revision: string) => request<HeartbeatSettings>("PUT", "/settings/heartbeat", { url, revision }),
  clearHeartbeat: () => request<HeartbeatSettings>("DELETE", "/settings/heartbeat"),
  getArchivePolicy: () => request<ArchivePolicySettings>("GET", "/settings/archive-policy"),
  setArchivePolicy: (policy: ArchivePolicy & { revision: string }) => request<ArchivePolicySettings>("PUT", "/settings/archive-policy", policy),
  clearArchivePolicy: () => request<ArchivePolicySettings>("DELETE", "/settings/archive-policy"),
  getFailoverPolicy: () => request<FailoverPolicySettings>("GET", "/settings/failover"),
  setFailoverPolicy: (policy: Omit<FailoverPolicySettings, "managed">) => request<FailoverPolicySettings>("PUT", "/settings/failover", policy),
  // Saving proves the relay first, clearing hands it back to felis.toml, and a test mails the caller without saving.
  getMailSettings: () => request<MailSettings>("GET", "/settings/smtp"),
  setMailSettings: (body: MailSettingsRequest) => longRequest<MailSettings>("PUT", "/settings/smtp", body),
  clearMailSettings: () => request<MailSettings>("DELETE", "/settings/smtp"),
  testMailSettings: (body: MailSettingsRequest) => longRequest<{ sent_to: string }>("POST", "/settings/smtp/test", body),
  getAuthSources: () => request<AuthSourcesSettings>("GET", "/settings/auth-sources"),
  setAuthSources: (mojang: MojangAuthSourceConfig, sources: AuthSourceConfig[], revision: string) =>
    request<AuthSourcesSettings>("PUT", "/settings/auth-sources", { mojang, sources, revision }),
  testAuthSource: (source: AuthSourceConfig) => request<{ ok: boolean; status: number; elapsed_ms: number }>("POST", "/settings/auth-sources/test", source),

  lookupProfile: (source: string, profile: string) =>
    request<MinecraftProfile>("GET", `/account/link/profile?${new URLSearchParams({ source, profile })}`),

  linkProfile: (source: string, profile_uuid: string) =>
    request<LinkResult>("POST", "/account/link/profile", { source, profile_uuid }),

  emailStart: (email: string) =>
    longRequest<{ sent: boolean; expires_at: string }>("POST", "/account/email/start", { email }),

  emailVerify: (code: string) =>
    request<{ verified: boolean; email: string }>("POST", "/account/email/verify", { code }),

  // Recording an email does not verify it; SMTP verification is a separate step.
  setEmail: (email: string) =>
    request<{ email: string }>("POST", "/account/email", { email }),

  passkeyRegisterBegin: () =>
    request<any>("POST", "/account/passkey/register/begin"),

  passkeyRegisterFinish: (name: string, attestation: any) =>
    request<any>("POST", "/account/passkey/register/finish", { name, attestation }),

  passkeyList: () =>
    request<{ credentials: PasskeyCredential[] }>("GET", "/account/passkey/credentials"),

  passkeyDelete: (id: string) =>
    request<void>("DELETE", urlPath`/account/passkey/credentials/${id}`),

  // Revoking the current session signs the caller out.
  listMySessions: () =>
    request<{ sessions: SessionView[] }>("GET", "/account/sessions").then((r) => r.sessions ?? []),

  revokeMySession: (hash: string) =>
    request<{ ok: boolean; signed_out: boolean }>("DELETE", urlPath`/account/sessions/${hash}`),

  revokeMyOtherSessions: () =>
    request<{ revoked: number }>("POST", "/account/sessions/revoke-others"),

  listAPITokens: () => request<APITokenList>("GET", "/account/api-tokens"),

  createAPIToken: (body: KeyGrant & { name: string }) => request<CreatedAPIToken>("POST", "/account/api-tokens", body),

  revokeAPIToken: (id: string) => request<void>("DELETE", urlPath`/account/api-tokens/${id}`),

  checkOAuthRequest: (search: string) => request<OAuthRequestInfo>("GET", `/oauth/request${search}`),

  authorizeApplication: (body: KeyGrant & { request: OAuthRequest }) => request<{ redirect_to: string }>("POST", "/oauth/authorize", body),

  listApprovals: () => request<{ approvals: Approval[] }>("GET", "/account/approvals").then((r) => r.approvals),

  getApproval: (id: string) => request<Approval>("GET", urlPath`/account/approvals/${id}`),

  approveRequest: (id: string) => longRequest<{ approval: Approval; answer?: unknown }>("POST", urlPath`/account/approvals/${id}/approve`),

  denyRequest: (id: string) => request<Approval>("POST", urlPath`/account/approvals/${id}/deny`),

  // Account migration starts in-game and uses step-up confirmation before source-code issue and target redemption.
  migrateStatus: () =>
    request<{
      active: boolean;
      state?: string;
      target_user_id?: string;
      confirm_factor?: string;
      confirm_expires_at?: string;
      code_expires_at?: string;
    }>("GET", "/account/migrate"),

  migrateConfirmOTPStart: () =>
    longRequest<{ sent: boolean; expires_at: string }>("POST", "/account/migrate/confirm/otp/start"),

  migrateConfirmOTPVerify: (code: string) =>
    request<{ confirmed: boolean }>("POST", "/account/migrate/confirm/otp/verify", { code }),

  migrateConfirmTOTP: (code: string) =>
    request<{ confirmed: boolean }>("POST", "/account/migrate/confirm/totp", { code }),

  migrateConfirmPasskeyBegin: () =>
    request<any>("POST", "/account/migrate/confirm/passkey/begin"),

  migrateConfirmPasskeyFinish: (assertion: any) =>
    request<{ confirmed: boolean }>("POST", "/account/migrate/confirm/passkey/finish", {
      assertion,
    }),

  migrateIssueCode: (target_user_id: string) =>
    request<{ code: string; expires_at: string }>("POST", "/account/migrate/issue-code", {
      target_user_id,
    }),

  migrateRedeem: (code: string) =>
    request<{ migrated: boolean; servers_moved: number; servers: string[] }>(
      "POST",
      "/account/migrate/redeem",
      { code },
    ),

  // The admin review queue, one page at a time (see submissionPage).
  listSubmissions: (params?: SubmissionListParams) => submissionPage("/submissions", params),

  // expectedDigest is the sha256 of the context the reviewer read; an upload changed since is refused with 409 context_changed.
  approveSubmission: (id: string, expectedDigest: string) =>
    longRequest<Submission>("POST", urlPath`/submissions/${id}/approve`, { expected_digest: expectedDigest }),

  rejectSubmission: (id: string, reason: string) =>
    request<Submission>("POST", urlPath`/submissions/${id}/reject`, { reason }),

  // The only way an uploaded context is reclaimed from the volume.
  deleteSubmission: (id: string) => request<Submission>("DELETE", urlPath`/submissions/${id}`),

  // Contexts are attacker-controlled, so callers only save them; digest is the sha256 of what was read, which the approval names.
  downloadSubmissionContext: async (id: string): Promise<{ blob: Blob; digest: string | null }> => {
    const { blob, headers } = await fetchBlob(urlPath`/submissions/${id}/context`);
    return { blob, digest: headers.get("X-Felis-Context-Sha256")?.trim().toLowerCase() || null };
  },

  listMySubmissions: (params?: SubmissionListParams) => submissionPage("/me/submissions", params),
  /** The per-upload context cap, checked before a file is sent, and the internal registry base images come from. */
  submissionLimits: () => request<{ max_context_bytes: number; registry: string }>("GET", "/me/submissions/limits"),

  createSubmission: (displayName: string) =>
    request<Submission>("POST", "/me/submissions", { display_name: displayName }),

  // Send context parts by byte offset with SHA-256; retry digest_mismatch parts.
  getContextUpload: (id: string) =>
    request<ContextUploadProgress>("GET", urlPath`/me/submissions/${id}/context/upload`),

  putContextPart: (
    id: string,
    offset: number,
    part: Blob,
    opts?: { onProgress?: (sent: number) => void; signal?: AbortSignal },
  ) =>
    sendDigested<ContextUploadProgress>(
      "PUT",
      urlPath`/me/submissions/${id}/context/upload` + `?offset=${offset}`,
      part,
      opts,
    ),

  completeContextUpload: (id: string) =>
    longRequest<Submission>("POST", urlPath`/me/submissions/${id}/context/upload/complete`),

  // Withdrawing a pending submission frees its slot and storage budget; reviewed ones are frozen.
  withdrawSubmission: (id: string) => request<Submission>("DELETE", urlPath`/me/submissions/${id}`),

  getUpdateWindow: () => request<UpdateWindow>("GET", "/updates/window"),

  setUpdateWindow: (window: UpdateWindow) => request<UpdateWindow>("PUT", "/updates/window", window),

  // Freshness of the control-plane database backup (felis-db-backup CronJob).
  getDBBackup: () => request<DBBackupStatus>("GET", "/platform/db-backup"),
  getUpdateReport: () => request<UpdateReport>("GET", "/updates/report"),

  listUsers: (params?: {
    query?: string;
    role?: "admin" | "user";
    disabled?: "true" | "false";
    limit?: number;
    offset?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params?.query) sp.set("query", params.query);
    if (params?.role) sp.set("role", params.role);
    if (params?.disabled) sp.set("disabled", params.disabled);
    if (params?.limit) sp.set("limit", String(params.limit));
    if (params?.offset) sp.set("offset", String(params.offset));
    const qs = sp.toString();
    return request<{ users: UserView[]; total: number }>(
      "GET",
      `/users${qs ? `?${qs}` : ""}`,
    ).then((r) => ({ users: r.users ?? [], total: r.total ?? 0 }));
  },

  getUser: (id: string) => request<UserDetail>("GET", urlPath`/users/${id}`),

  createUser: (req: CreateUserRequest) =>
    request<UserView>("POST", "/users", req),

  patchUser: (id: string, patch: PatchUserRequest) =>
    request<UserView>("PATCH", urlPath`/users/${id}`, patch),

  deleteUser: (id: string) =>
    request<{ deleted: boolean }>("DELETE", urlPath`/users/${id}`),

  disableUser: (id: string, disabled: boolean) =>
    request<{ id: string; disabled: boolean }>("POST", urlPath`/users/${id}/disable`, { disabled }),

  getUserQuotas: (id: string) => request<QuotaView>("GET", urlPath`/users/${id}/quotas`),

  setUserQuotas: (id: string, quotas: QuotaInput, revision: string) =>
    request<QuotaView>("PUT", urlPath`/users/${id}/quotas`, { ...quotas, revision }),
  // clearUserQuotas removes the user's own quota, returning them to the default.
  clearUserQuotas: (id: string, revision: string) =>
    request<QuotaView>("DELETE", urlPath`/users/${id}/quotas` + `?${new URLSearchParams({ revision })}`),

  listUserSessions: (id: string) =>
    request<{ sessions: SessionView[] }>("GET", urlPath`/users/${id}/sessions`).then((r) => r.sessions ?? []),

  revokeUserSessions: (id: string) =>
    request<{ ok: boolean }>("DELETE", urlPath`/users/${id}/sessions`),

  revokeUserSession: (id: string, hash: string) =>
    request<{ ok: boolean }>("DELETE", urlPath`/users/${id}/sessions/${hash}`),

  // Unbinding passkeys preserves other sign-in methods and succeeds if none exist.
  unbindUserPasskeys: (id: string) =>
    request<{ ok: boolean }>("DELETE", urlPath`/users/${id}/passkeys`),

  removeUserTOTP: (id: string) =>
    request<{ ok: boolean }>("DELETE", urlPath`/users/${id}/totp`),

  // url is empty when no console hostname is configured.
  createUserSetupLink: (id: string) =>
    request<{ token: string; url: string; expires_at: string }>("POST", urlPath`/users/${id}/setup-link`),

  linkAccount: (id: string, source: string, player: string) =>
    request<{ ok: boolean; mc_uuid: string; auth_source: string }>("POST", urlPath`/users/${id}/links`, { source, player }),

  unlinkAccount: (id: string, mcUuid: string) =>
    request<{ ok: boolean; mc_uuid: string }>(
      "DELETE",
      urlPath`/users/${id}/links/${mcUuid}`,
    ),
});

// EventSource uses the encoded endpoint with withCredentials to carry session cookies.
export function consoleStreamURL(apiBase: string, name: string): string {
  return apiBase + urlPath`/servers/${name}/console`;
}

export function buildLogsStreamURL(apiBase: string, id: string): string {
  return apiBase + urlPath`/images/build/${id}/logs`;
}

export function playerAvatarURL(apiBase: string, mcUUID: string): string {
  return apiBase + urlPath`/players/${mcUUID}/avatar`;
}

/** streamRefusal rejects with the reason a stream is refused, which EventSource does not expose. */
export async function streamRefusal(url: string): Promise<null> {
  const { apiBase } = await loadConfig();
  const abort = new AbortController();
  const limit = window.setTimeout(() => abort.abort(new DOMException("", "TimeoutError")), REQUEST_TIMEOUT_MS);
  try {
    await fetchOK(url.slice(apiBase.length), { signal: abort.signal });
    return null;
  } finally {
    window.clearTimeout(limit);
    abort.abort();
  }
}

/** clientError shapes a failure the panel itself detects like a server error, so humanizeError words it from the code. */
export function clientError(code: string): ApiError {
  return { status: 0, code, message: "" };
}

export function errorCode(e: unknown): string | undefined {
  return e !== null && typeof e === "object" ? (e as Partial<ApiError>).code : undefined;
}

export function isNotFound(e: unknown): boolean {
  return e !== null && typeof e === "object" && (e as Partial<ApiError>).status === 404;
}

/** isTransient reports whether asking again may succeed: no response, a rate limit or a server error. */
export function isTransient(e: unknown): boolean {
  const status = e !== null && typeof e === "object" ? (e as Partial<ApiError>).status : undefined;
  return status !== undefined && (status === 0 || status === 429 || status >= 500);
}

export { humanizeError } from "./errorMessages";
