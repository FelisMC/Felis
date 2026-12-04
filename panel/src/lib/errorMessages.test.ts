import { describe, expect, it } from "vitest";
import i18next from "i18next";
import { humanizeError } from "./errorMessages";

describe("humanizeError", () => {
  it.each([
    ["NotAllowedError", "passkey_not_allowed"],
    ["AbortError", "passkey_aborted"],
  ])("maps DOMException %s to %s", (name, key) => {
    expect(humanizeError({ name })).toBe(i18next.t(`errors:${key}`));
  });

  it.each([
    "server_transitioning",
    "rate_limited",
    "conflict",
    "upstream_unavailable",
    "disk_full",
    "op_login_mismatch",
    "auth_source_unknown",
    "host_too_small",
    "bad_extra_ports",
    "extra_ports_pending",
    "cpu_limit_required",
    "upload_too_large",
    "upload_quota_exceeded",
  ])("localizes direct API code %s without echoing raw message", (code) => {
    const result = humanizeError({ status: 400, code, message: "raw-sentinel" });
    expect(result).toBe(i18next.t(`errors:${code}`));
    expect(result).not.toContain("raw-sentinel");
  });

  it("formats bad_request and bad_schedule with detail or falls back to generic", () => {
    expect(humanizeError({ status: 400, code: "bad_request", message: "invalid cpu" })).toBe(
      i18next.t("errors:bad_request", { detail: "invalid cpu" }),
    );
    expect(humanizeError({ status: 400, code: "bad_request", message: "" })).toBe(i18next.t("errors:generic"));
    expect(humanizeError({ status: 400, code: "bad_schedule", message: "bad cron" })).toBe(
      i18next.t("errors:bad_schedule", { detail: "bad cron" }),
    );
  });

  it("appends request_id on internal errors only when present", () => {
    expect(humanizeError({ status: 500, code: "internal" })).toBe(i18next.t("errors:internal_error"));
    expect(humanizeError({ status: 500, code: "internal", request_id: "req-42" })).toBe(
      `${i18next.t("errors:internal_error")} ${i18next.t("errors:request_id", { id: "req-42" })}`,
    );
  });

  it.each([
    [401, "session_expired"],
    [403, "forbidden"],
    [413, "payload_too_large"],
    [502, "upstream_unavailable"],
    [503, "upstream_unavailable"],
  ])("falls back by HTTP status %d to %s", (status, key) => {
    expect(humanizeError({ status, code: "unknown_code_xyz", message: "raw" })).toBe(
      i18next.t(`errors:${key}`),
    );
  });

  it("does not expose internal template keys as direct API error codes", () => {
    expect(humanizeError({ status: 400, code: "request_id", message: "fallback text" })).toBe("fallback text");
    expect(humanizeError({ status: 400, code: "unknown_code_xyz" })).toBe(i18next.t("errors:generic"));
  });
});
