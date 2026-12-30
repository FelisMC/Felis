import type { TFunction } from "i18next";
import { hostActionLabel } from "@/components/hostTask.utils";
import type { BadgeProps } from "@/components/ui/badge";
import { auditActionLabel } from "@/lib/auditLabels";
import type { ApiError, Approval } from "@/lib/types";

const HOST_TASK = "platform.host.";

/** The audit action that each approved request is recorded as, which already has a name in the panel. */
const AUDIT_ACTIONS: Record<string, string> = {
  "POST /api/v1/servers/{name}/assignment": "server.assign",
  "PUT /api/v1/servers/{name}/collaborators/{user_id}": "server.collaborator.set",
  "POST /api/v1/platform/offsite/key": "platform.host.offsite-key",
  "PUT /api/v1/settings/auth-sources": "auth_sources.updated",
  "PUT /api/v1/settings/smtp": "smtp.updated",
  "DELETE /api/v1/settings/smtp": "smtp.cleared",
  "PUT /api/v1/settings/archive-policy": "platform.archive_policy",
  "DELETE /api/v1/settings/archive-policy": "platform.archive_policy.clear",
  "POST /api/v1/settings/node-control/tasks": HOST_TASK,
  "POST /api/v1/settings/node-control/tasks/{id}/retry": HOST_TASK,
  "POST /api/v1/users": "user.create",
  "PATCH /api/v1/users/{id}": "user.patch",
  "POST /api/v1/users/{id}/setup-link": "user.setup_link",
  "POST /api/v1/users/{id}/links": "user.link_account",
  "POST /api/v1/users/{id}/disable": "user.enable",
  "DELETE /api/v1/users/{id}/passkeys": "user.unbind_passkeys",
  "DELETE /api/v1/users/{id}/totp": "user.remove_totp",
};

const TESTS: Record<string, string> = {
  "POST /api/v1/settings/auth-sources/test": "account:approval_auth_source_test",
  "POST /api/v1/settings/smtp/test": "account:approval_smtp_test",
};

function hostAction({ body, task }: Approval): string | null {
  if (task) return task.action;
  const action = body && typeof body === "object" && "action" in body ? body.action : null;
  return typeof action === "string" ? action : null;
}

/** approvalTitle names what a request would do; an unknown one is shown as it was sent. */
export function approvalTitle(t: TFunction, approval: Approval): string {
  const route = `${approval.method} ${approval.route}`;
  if (TESTS[route]) return t(TESTS[route]);
  const action = AUDIT_ACTIONS[route];
  if (!action) return route;
  const host = action === HOST_TASK ? hostAction(approval) : null;
  return host ? hostActionLabel(t, host) : auditActionLabel(t, action);
}

/** approvalRequester names the key or application that sent the request. */
export function approvalRequester(t: TFunction, { key }: Approval): string {
  if (key.app) return t("account:approval_from_app", { name: key.name, target: key.app });
  return t("account:approval_from_key", { name: key.name, prefix: key.prefix });
}

export const APPROVAL_VARIANT: Record<Approval["status"], BadgeProps["variant"]> = {
  pending: "warning",
  running: "info",
  done: "success",
  failed: "destructive",
  denied: "muted",
  expired: "muted",
  interrupted: "destructive",
};

/** answerError is why an approved request failed: the refusal itself, or the recorded code once the answer is gone. */
export function answerError(approval: Approval, answer: unknown): ApiError {
  const recorded = { status: approval.result_status ?? 0, code: approval.result_code ?? "", message: "" };
  if (!answer || typeof answer !== "object" || !("error" in answer)) return recorded;
  return { ...recorded, ...(answer.error as Partial<ApiError>) };
}

/** startedTask is the ID of the host task that an approved request started. */
export function startedTask({ route }: Approval, answer: unknown): string | null {
  if (AUDIT_ACTIONS[`POST ${route}`] !== HOST_TASK || !answer || typeof answer !== "object") return null;
  return "id" in answer && typeof answer.id === "string" ? answer.id : null;
}

/** issuedCredential is the link or key that an approved request returned, which is shown only this once. */
export function issuedCredential(answer: unknown): string | null {
  if (!answer || typeof answer !== "object") return null;
  if ("url" in answer && typeof answer.url === "string") return answer.url;
  return "key" in answer && typeof answer.key === "string" ? answer.key : null;
}
