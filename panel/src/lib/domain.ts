import type {
  AccessRole,
  DesiredState as DesiredStateType,
  EntryPolicySettings,
  Phase,
} from "./types";

export const ServerPhase = {
  Running: "Running",
  Starting: "Starting",
  Stopping: "Stopping",
  Stopped: "Stopped",
  Failed: "Failed",
  Unknown: "Unknown",
  Hibernating: "Hibernating",
  Hibernated: "Hibernated",
} as const satisfies Record<string, Phase>;

export const DesiredState = {
  Running: "Running",
  Stopped: "Stopped",
  Hibernated: "Hibernated",
} as const satisfies Record<string, DesiredStateType>;

export const JobStatus = {
  Pending: "pending",
  Queued: "queued",
  Running: "running",
  Succeeded: "succeeded",
  Failed: "failed",
} as const;

export const EntryModes = {
  Lobby: "lobby",
  Direct: "direct",
  Domain: "domain",
} as const satisfies Record<string, EntryPolicySettings["mode"]>;

export const OfflineActions = {
  Wake: "wake",
  Fallback: "fallback",
  Disconnect: "disconnect",
} as const satisfies Record<string, EntryPolicySettings["offlineAction"]>;

export const PlatformRoles = {
  Owner: "owner",
  Admin: "admin",
  User: "user",
} as const;
export type PlatformRoleValue = (typeof PlatformRoles)[keyof typeof PlatformRoles];

export const AccessRoles = {
  Owner: "owner",
  Admin: "admin",
  Manager: "manager",
  Operator: "operator",
  Readonly: "readonly",
  None: "none",
} as const satisfies Record<string, AccessRole | "none">;

const TRANSIENT_PHASES: ReadonlySet<Phase> = new Set([
  ServerPhase.Starting,
  ServerPhase.Stopping,
  ServerPhase.Hibernating,
]);

const LIVE_PHASES: ReadonlySet<Phase> = new Set([
  ServerPhase.Running,
  ServerPhase.Starting,
]);

export function isServerLive(phase?: Phase): boolean {
  return phase !== undefined && LIVE_PHASES.has(phase);
}

export function isServerTransient(phase?: Phase): boolean {
  return phase !== undefined && TRANSIENT_PHASES.has(phase);
}

export function isJobFailed(status?: string): boolean {
  return status === JobStatus.Failed;
}

export function isJobSucceeded(status?: string): boolean {
  return status === JobStatus.Succeeded;
}
