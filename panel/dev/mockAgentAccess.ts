import type { APIToken, Approval } from "../src/lib/types";

const HOUR_MS = 60 * 60_000;

const ASSISTANT = { name: "Claude", prefix: "felis_app_9tYq2Lxw", app: "claude.ai" };
const SCRIPT = { name: "巡检脚本", prefix: "felis_pat_4kGm7QzR" };

function ago(hours: number): string {
  return new Date(Date.now() - hours * HOUR_MS).toISOString();
}

export function mockAgentTokens(): APIToken[] {
  return [
    { id: "tok-app", ...ASSISTANT, scope: "full", admin: true, created_at: ago(30), expires_at: ago(-29 * 24), last_used_at: ago(0.2) },
    { id: "tok-script", ...SCRIPT, scope: "read", admin: false, created_at: ago(200), expires_at: ago(-60 * 24), last_used_at: ago(5) },
  ];
}

function mockApproval(index: number, hours: number, approval: Pick<Approval, "status" | "method" | "route"> & Partial<Approval>): Approval {
  return {
    id: index.toString(16).padStart(24, "0"),
    path: approval.route,
    key: ASSISTANT,
    created_at: ago(hours),
    expires_at: ago(hours - 24),
    decided_at: approval.status === "pending" ? null : ago(hours - 1),
    ...approval,
  };
}

export function mockApprovals(): Approval[] {
  return [
    mockApproval(1, 0.1, {
      status: "pending",
      method: "POST",
      route: "/api/v1/settings/node-control/tasks",
      body: { action: "domain-set", params: { root: "mc.example.com" }, confirmMaintenance: true },
    }),
    mockApproval(2, 0.5, {
      status: "pending",
      method: "POST",
      route: "/api/v1/users/{id}/setup-link",
      path: "/api/v1/users/player/setup-link",
      body: {},
      names: { player: "player@mock.felis.local" },
    }),
    mockApproval(3, 2, {
      status: "pending",
      method: "PUT",
      route: "/api/v1/settings/smtp",
      body: { host: "smtp.example.com", port: 465, from: "felis@example.com", username: "felis", password: "••••••" },
      key: SCRIPT,
    }),
    mockApproval(4, 20, { status: "done", method: "POST", route: "/api/v1/users", result_status: 201 }),
    mockApproval(5, 26, { status: "failed", method: "PUT", route: "/api/v1/settings/smtp", result_status: 422, result_code: "smtp_auth" }),
    mockApproval(6, 40, { status: "expired", method: "PATCH", route: "/api/v1/users/{id}", path: "/api/v1/users/player" }),
    mockApproval(7, 70, { status: "denied", method: "PUT", route: "/api/v1/settings/auth-sources" }),
    mockApproval(8, 90, { status: "interrupted", method: "DELETE", route: "/api/v1/users/{id}/totp", path: "/api/v1/users/player/totp" }),
  ];
}
