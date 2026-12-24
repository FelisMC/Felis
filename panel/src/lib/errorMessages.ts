import i18next, { type TFunction } from "i18next";
import { formatDuration } from "./format";
import type { ApiError } from "./types";

const DOM_ERROR_KEYS: Readonly<Record<string, string>> = {
  NotAllowedError: "passkey_not_allowed",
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
  "request_id",
  "passkey_not_allowed",
  "passkey_aborted",
  "passkey_already_registered",
  "session_expired",
  "forbidden",
  "payload_too_large",
  "rate_limited_wait",
]);

type ErrorFormatter = (err: Partial<ApiError>, t: TFunction) => string;

function formatWithDetail(key: string): ErrorFormatter {
  return (err, t) => (err.message ? t(key, { detail: err.message }) : t("generic"));
}

function formatInternalError(err: Partial<ApiError>, t: TFunction): string {
  const base = t("internal_error");
  if (!err.request_id) return base;
  return `${base} ${t("request_id", { id: err.request_id })}`;
}

function formatRateLimited(err: Partial<ApiError>, t: TFunction): string {
  return err.retry_after ? t("rate_limited_wait", { wait: formatDuration(err.retry_after, t) }) : t("rate_limited");
}

const CUSTOM_ERROR_FORMATTERS: Readonly<Record<string, ErrorFormatter>> = {
  bad_request: formatWithDetail("bad_request"),
  bad_schedule: formatWithDetail("bad_schedule"),
  internal: formatInternalError,
  rate_limited: formatRateLimited,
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
    if (err.status >= 500) return t("upstream_unavailable");
  }
  return err.message ?? t("generic");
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
