import i18next, { type TFunction } from "i18next";
import { currentConfig } from "./config";
import { diskRefusalText } from "./diskRefusal";
import { formatBytes, formatDuration } from "./format";
import { maintenanceBusyText } from "./maintenanceBusy";
import { quotaRefusalText } from "./quotaRefusal";
import type { ApiError } from "./types";

const DOM_ERROR_KEYS: Readonly<Record<string, string>> = {
  NotAllowedError: "passkey_not_allowed",
  SecurityError: "passkey_not_allowed",
  AbortError: "passkey_aborted",
  InvalidStateError: "passkey_already_registered",
};

const HTTP_STATUS_ERROR_KEYS: Readonly<Record<number, string>> = {
  401: "session_expired",
  403: "forbidden",
  413: "payload_too_large",
};

// Keys used only by DOM/HTTP/internal templates rather than direct API error codes.
const NON_CODE_KEYS: ReadonlySet<string> = new Set([
  "generic",
  "internal_error",
  "internal_error_nano",
  "request_id",
  "passkey_not_allowed",
  "passkey_aborted",
  "passkey_already_registered",
  "session_expired",
  "forbidden",
  "payload_too_large",
  "rate_limited_wait",
  "mail_rate_limited_wait",
  "otp_resend_cooldown_wait",
  "otp_account_locked_wait",
  "backup_cooldown_wait",
  "cooldown_wait",
  "node_withheld",
  "maintenance_restore",
  "maintenance_backup",
  "maintenance_file_write",
  "maintenance_settings",
  "maintenance_export",
  "maintenance_reap",
  "maintenance_owner_change",
  "maintenance_migration",
  "software_metadata_unavailable_host",
  "owns_protected_servers_named",
  "console_host_unresolved_named",
  "storage_below_usage_measured",
]);

// The text felis-api gives an online node that takes no servers; see nodeWithheldDetail in k8scluster.go.
const NODE_WITHHELD = "execution node is waiting for an administrator to approve it or return it to service";

type ErrorFormatter = (err: Partial<ApiError>, t: TFunction) => string;

function formatWithDetail(key: string): ErrorFormatter {
  return (err, t) => (err.message ? t(key, { detail: err.message }) : t("generic"));
}

function formatInternalError(err: Partial<ApiError>, t: TFunction): string {
  const base = t(currentConfig()?.nano ? "internal_error_nano" : "internal_error");
  if (!err.request_id) return base;
  return `${base} ${t("request_id", { id: err.request_id })}`;
}

function formatWithWait(key: string): ErrorFormatter {
  return (err, t) => (err.retry_after ? t(`${key}_wait`, { wait: formatDuration(err.retry_after, t) }) : t(key));
}

function formatSoftwareMetadataError(err: Partial<ApiError>, t: TFunction): string {
  const host = /https:\/\/([^/\s"]+)/.exec(err.message ?? "")?.[1];
  return host ? t("software_metadata_unavailable_host", { host }) : t("software_metadata_unavailable");
}

// The API lists the protected servers in parentheses; see closeAccount in pg_users_quotas.go.
function formatProtectedServersError(err: Partial<ApiError>, t: TFunction): string {
  const servers = /\(([^)]+)\)/.exec(err.message ?? "")?.[1];
  return servers ? t("owns_protected_servers_named", { servers }) : t("owns_protected_servers");
}

// The API's message starts with the hostname; see checkConsoleMove in console_move.go.
function formatConsoleHostUnresolved(err: Partial<ApiError>, t: TFunction): string {
  const host = /^(\S+) does not resolve/.exec(err.message ?? "")?.[1];
  return host ? t("console_host_unresolved_named", { host }) : t("console_host_unresolved");
}

// The API's message holds the measured bytes; see validateStoragePatch in handlers_user.go.
function formatStorageBelowUsage(err: Partial<ApiError>, t: TFunction): string {
  const bytes = /already uses (\d+) bytes/.exec(err.message ?? "")?.[1];
  return bytes ? t("storage_below_usage_measured", { used: formatBytes(Number(bytes)) }) : t("storage_below_usage");
}

const CUSTOM_ERROR_FORMATTERS: Readonly<Record<string, ErrorFormatter>> = {
  bad_request: formatWithDetail("bad_request"),
  bad_schedule: formatWithDetail("bad_schedule"),
  bad_build_context: formatWithDetail("bad_build_context"),
  bad_path: formatWithDetail("bad_path"),
  bad_program: formatWithDetail("bad_program"),
  bad_frp: formatWithDetail("bad_frp"),
  internal: formatInternalError,
  rate_limited: formatWithWait("rate_limited"),
  mail_rate_limited: formatWithWait("mail_rate_limited"),
  otp_resend_cooldown: formatWithWait("otp_resend_cooldown"),
  otp_account_locked: formatWithWait("otp_account_locked"),
  backup_cooldown: formatWithWait("backup_cooldown"),
  cooldown: formatWithWait("cooldown"),
  disk_full: (err, t) => diskRefusalText(err.message ?? "", t) ?? t("disk_full"),
  maintenance_in_progress: (err, t) => maintenanceBusyText(err.message ?? "", t) ?? t("maintenance_in_progress"),
  quota_exceeded: (err, t) => (err.over ? quotaRefusalText(err.over, t) : t("quota_exceeded")),
  storage_below_usage: formatStorageBelowUsage,
  software_metadata_unavailable: formatSoftwareMetadataError,
  owns_protected_servers: formatProtectedServersError,
  console_host_unresolved: formatConsoleHostUnresolved,
  node_unavailable: (err, t) => t(err.message === NODE_WITHHELD ? "node_withheld" : "node_unavailable"),
};

function resolveDomErrorKey(e: unknown): string | null {
  if (!e || typeof e !== "object" || !("name" in e)) return null;
  const name = (e as { name?: unknown }).name;
  if (typeof name !== "string") return null;
  return DOM_ERROR_KEYS[name] ?? null;
}

function resolveStatusFallback(err: Partial<ApiError>, t: TFunction): string {
  if (err.status !== undefined) {
    const statusKey = HTTP_STATUS_ERROR_KEYS[err.status];
    if (statusKey) return t(statusKey);
    if (err.status === 429) return formatWithWait("rate_limited")(err, t);
    if (err.status >= 500) return t("upstream_unavailable");
  }
  return err.message || t("generic");
}

export function humanizeError(e: unknown): string {
  const t = i18next.getFixedT(null, "errors");
  const domKey = resolveDomErrorKey(e);
  if (domKey) return t(domKey);

  const err = (e && typeof e === "object" ? e : {}) as Partial<ApiError>;
  // A DOMException carries a numeric code.
  if (typeof err.code === "string") {
    const formatter = CUSTOM_ERROR_FORMATTERS[err.code];
    if (formatter) return formatter(err, t);
    if (!NON_CODE_KEYS.has(err.code) && i18next.exists(err.code, { ns: "errors" })) {
      return t(err.code);
    }
  }
  return resolveStatusFallback(err, t);
}
