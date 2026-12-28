import type { TFunction } from "i18next";
import { NODE_ACTIONS } from "@/lib/nodes";
import type { AuditEntry, HostTaskAction } from "@/lib/types";

/** Longest prefix wins, so "platform.node.failover" finds its own entry before "platform.node.". */
function byPrefix(labels: Record<string, string>, action: string): string | undefined {
  const hit = Object.keys(labels)
    .filter((p) => p.endsWith(".") && action.startsWith(p))
    .sort((a, b) => b.length - a.length)[0];
  return hit && labels[hit];
}

function actionLabels(t: TFunction): Record<string, string> {
  return (t("admin:audit_actions", { returnObjects: true }) ?? {}) as Record<string, string>;
}

/** taskLabel names a node or host operation, whose labels are those of the operation itself. */
function taskLabel(t: TFunction, action: string): string | undefined {
  for (const [prefix, key] of [
    ["platform.node.", "admin:node_control_"],
    ["platform.host.", "admin:host_action_"],
  ] as const) {
    if (action.startsWith(prefix)) {
      const label = t(key + action.slice(prefix.length), { defaultValue: "" });
      if (typeof label === "string" && label) return label;
    }
  }
  return undefined;
}

/** Names an audit action in the panel language; an action the panel does not know is shown as recorded. */
export function auditActionLabel(t: TFunction,action: string): string {
  const labels = actionLabels(t);
  if (typeof labels[action] === "string") return labels[action];
  if (action.startsWith("auth.") && action.endsWith(".failed")) return labels["auth.*.failed"] ?? action;
  return taskLabel(t, action) ?? byPrefix(labels, action) ?? action;
}

const HOST_ACTIONS: HostTaskAction[] = [
  "db-backup", "db-verify", "db-delete", "db-restore",
  "offsite-sync", "offsite-list", "offsite-check-key", "offsite-take-over", "offsite-configure", "offsite-disable", "restore-host",
  "backup-now", "rotate-token", "domain-check", "domain-set", "storage-configure", "connection-configure",
  "converge", "doctor", "support-bundle", "host-settings", "server-forwarding", "update",
];

/** auditActionNames pairs every action code or prefix the panel can name with that name. */
function auditActionNames(t: TFunction): [string, string][] {
  const tasks = [...NODE_ACTIONS.map((a) => `platform.node.${a}`), ...HOST_ACTIONS.map((a) => `platform.host.${a}`)];
  return [...Object.entries(actionLabels(t)), ...tasks.map((code): [string, string] => [code, taskLabel(t, code) ?? code])];
}

export function auditActionOptions(t: TFunction): string[] {
  return [...new Set(auditActionNames(t).map(([, name]) => name))];
}

/** auditActionCodes turns typed text into action prefixes: a full name gives its own codes, other text also counts as a code. */
export function auditActionCodes(t: TFunction, text: string): string[] {
  const wanted = text.toLowerCase();
  const names = auditActionNames(t).map(([code, name]) => ({ code, name: name.toLowerCase() }));
  const exact = names.filter(({ name }) => name === wanted);
  if (exact.length > 0) return exact.map(({ code }) => code);
  return [text, ...names.filter(({ name }) => name.includes(wanted)).map(({ code }) => code)];
}

/** auditTargetUser is the username recorded with a user operation, whose target is an account ID. */
export function auditTargetUser(entry: AuditEntry): string | null {
  const name = entry.action.startsWith("user.") ? entry.payload?.username : undefined;
  return typeof name === "string" ? name : null;
}
