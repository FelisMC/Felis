type Translate = (key: string, opts?: Record<string, unknown>) => unknown;

/** Longest prefix wins, so "platform.node.failover" finds its own entry before "platform.node.". */
function byPrefix(labels: Record<string, string>, action: string): string | undefined {
  const hit = Object.keys(labels)
    .filter((p) => p.endsWith(".") && action.startsWith(p))
    .sort((a, b) => b.length - a.length)[0];
  return hit && labels[hit];
}

/** Names an audit action in the panel language; an action the panel does not know is shown as recorded. */
export function auditActionLabel(t: Translate, action: string): string {
  const labels = (t("admin:audit_actions", { returnObjects: true }) ?? {}) as Record<string, string>;
  if (typeof labels[action] === "string") return labels[action];
  if (action.startsWith("auth.") && action.endsWith(".failed")) return labels["auth.*.failed"] ?? action;
  for (const [prefix, key] of [
    ["platform.node.", "admin:node_control_"],
    ["platform.host.", "admin:host_action_"],
  ] as const) {
    if (action.startsWith(prefix)) {
      const label = t(key + action.slice(prefix.length), { defaultValue: "" });
      if (typeof label === "string" && label) return label;
    }
  }
  return byPrefix(labels, action) ?? action;
}
