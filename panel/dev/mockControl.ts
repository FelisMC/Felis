import type { EntryPolicySettings, PlatformFeaturesSettings, SelfServiceQuotaSettings, ServerCollaborator, ServerStatus } from "../src/lib/types";

export type MockScenarioId = "default" | "empty" | "team" | "community" | "distributed" | "nano";

export type ServerFaultId =
  | "clear"
  | "image_pull"
  | "unschedulable_mem"
  | "unschedulable_cpu"
  | "unschedulable_pvc"
  | "oom"
  | "crash_loop"
  | "software_install"
  | "container_config"
  | "pod_missing"
  | "disk_full"
  | "hibernation_blocked"
  | "crash_limit";

export interface MockSetupConfig {
  active: boolean;
  mailAvailable: boolean;
  email: string | null;
  emailVerified: boolean;
  hasPasskey: boolean;
  hasTOTP?: boolean;
  hasPassword?: boolean;
}

export interface MockRuntimeConfig {
  ownerBound: boolean;
  distributed: boolean;
  controllerHA?: boolean;
  nano: boolean;
  adminHostname: boolean;
  /** The panel is open at an address other than the admin console's. */
  playerAddress?: boolean;
  latencyMs: number;
  statusOutage: boolean;
  failNextRequest: boolean;
  opAutoApproveMs: number;
  autoFinishStart: boolean;
  passkeyAccount: string;
  activeScenario: MockScenarioId;
  setup: MockSetupConfig;
}

export function defaultMockConfig(): MockRuntimeConfig {
  return {
    ownerBound: true,
    distributed: false,
    controllerHA: false,
    nano: false,
    adminHostname: false,
    playerAddress: false,
    latencyMs: 0,
    statusOutage: false,
    failNextRequest: false,
    opAutoApproveMs: 9_000,
    autoFinishStart: false,
    passkeyAccount: "owner",
    activeScenario: "default",
    setup: {
      active: false,
      mailAvailable: true,
      email: null,
      emailVerified: false,
      hasPasskey: false,
    },
  };
}

/** Matches exact email, account id, or email local-part against known mock accounts. */
export function resolveLoginAccount<T extends { id: string; email: string }>(accounts: Record<string, T>, input?: string): T {
  const query = input?.trim().toLowerCase() ?? "";
  const list = Object.values(accounts);
  if (query) {
    const exactEmail = list.find((acc) => acc.email.toLowerCase() === query);
    if (exactEmail) return exactEmail;
    if (accounts[query]) return accounts[query];
    const localPart = query.split("@")[0];
    if (localPart && accounts[localPart]) return accounts[localPart];
  }
  return accounts.owner ?? list[0];
}

export function requestHostname(hostHeader?: string): string {
  const raw = hostHeader?.trim() ?? "";
  if (!raw) return "localhost";
  if (raw.startsWith("[")) {
    const end = raw.indexOf("]");
    if (end > 1) return raw.slice(1, end);
  }
  return raw.split(":")[0] || "localhost";
}

function clearFaultFields(server: ServerStatus): void {
  server.startup = undefined;
  server.hibernation = undefined;
  server.autoStop = undefined;
  server.lastCrash = undefined;
  server.diskFull = false;
  server.crashStopped = undefined;
  server.recentCrashes = undefined;
}

export function applyServerFault(server: ServerStatus, fault: ServerFaultId): void {
  clearFaultFields(server);
  const now = new Date().toISOString();

  switch (fault) {
    case "clear":
      server.phase = "Running";
      server.desiredState = "Running";
      server.ready = true;
      return;
    case "image_pull":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "failed",
        reason: "ImagePullBackOff",
        message: "manifest for registry.felis.svc:5000/custom:1.0 not found",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "unschedulable_mem":
      server.phase = "Starting";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "scheduling",
        reason: "Unschedulable",
        message: "0/1 nodes are available: 1 Insufficient memory.",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "unschedulable_cpu":
      server.phase = "Starting";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "scheduling",
        reason: "Unschedulable",
        message: "0/1 nodes are available: 1 Insufficient cpu.",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "unschedulable_pvc":
      server.phase = "Starting";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "scheduling",
        reason: "Unschedulable",
        message: "pod has unbound immediate PersistentVolumeClaims",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "oom":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "failed",
        reason: "OOMKilled",
        message: "Container minecraft exited with code 137",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "crash_loop":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.autoRestarts = 3;
      server.startGaveUp = true;
      server.startup = {
        stage: "failed",
        reason: "CrashLoopBackOff",
        message: "back-off 40s restarting failed container=minecraft",
        startedAt: now,
        logsAvailable: true,
      };
      server.lastCrash = { at: now, reason: "Error", exitCode: 1 };
      return;
    case "software_install":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "failed",
        container: "install-server",
        reason: "Error",
        message: "felis install-server: software: the custom jar server.jar is not in the server's files yet; upload it, then start the server",
        startedAt: now,
        logsAvailable: true,
      };
      return;
    case "container_config":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "failed",
        reason: "CreateContainerConfigError",
        message: "secret \"felis-env\" not found",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "pod_missing":
      server.phase = "Failed";
      server.desiredState = "Running";
      server.ready = false;
      server.startup = {
        stage: "failed",
        reason: "GamePodMissing",
        message: "game Pod is missing; recorded Running status is no longer confirmed",
        startedAt: now,
        logsAvailable: false,
      };
      return;
    case "disk_full":
      server.phase = "Stopped";
      server.desiredState = "Stopped";
      server.ready = false;
      server.diskFull = true;
      server.autoStop = { reason: "DiskFull", at: now };
      return;
    case "hibernation_blocked":
      server.phase = "Hibernated";
      server.desiredState = "Running";
      server.ready = false;
      server.hibernation = {
        stage: "Frozen",
        since: now,
        swappedBytes: 1024 * 1024 * 1024,
        message: "0/1 nodes have enough free memory to restore frozen swap pages",
      };
      return;
    case "crash_limit":
      server.phase = "Stopped";
      server.desiredState = "Stopped";
      server.ready = false;
      server.crashStopped = true;
      server.recentCrashes = 4;
      server.autoStop = { reason: "CrashLimit", at: now };
      server.lastCrash = { at: now, reason: "OOMKilled", exitCode: 137 };
      return;
  }
}

export interface ScenarioTargetState {
  servers: ServerStatus[];
  collaborators: Record<string, ServerCollaborator[]>;
  backups: unknown[];
  jobs: Record<string, unknown[]>;
  features: PlatformFeaturesSettings;
  entryPolicy: EntryPolicySettings;
  selfService: SelfServiceQuotaSettings;
  mockConfig: MockRuntimeConfig;
}

export function applyScenarioOverrides(state: ScenarioTargetState, scenario: MockScenarioId): void {
  state.mockConfig.activeScenario = scenario;
  if (scenario === "default") return;

  if (scenario === "empty") {
    state.servers = [];
    state.backups = [];
    state.jobs = {};
    return;
  }

  if (scenario === "team") {
    state.features.mode = "team";
    state.features.useLobby = false;
    state.features.customImages = false;
    state.features.allowSubmissions = false;
    state.features.requireAccountLink = false;
    state.entryPolicy.useLobby = false;
    state.entryPolicy.requireAccountLink = false;
    state.entryPolicy.waitingSpace = "login";
    const survival = state.servers.find((s) => s.name === "survival");
    if (survival) {
      const now = new Date().toISOString();
      survival.protected = true;
      state.collaborators.survival = [
        {
          server_name: "survival",
          user_id: "mock-user",
          username: "user",
          email: "user@mock.felis.local",
          user_role: "user",
          role: "operator",
          created_at: now,
          updated_at: now,
        },
      ];
    }
    return;
  }

  if (scenario === "community") {
    state.features.mode = "community";
    state.features.useLobby = true;
    state.features.customImages = true;
    state.features.allowSubmissions = true;
    state.features.requireAccountLink = true;
    state.entryPolicy.useLobby = true;
    state.selfService.enabled = true;
    return;
  }

  if (scenario === "distributed") {
    state.mockConfig.distributed = true;
    return;
  }

  if (scenario === "nano") {
    state.mockConfig.nano = true;
  }
}
