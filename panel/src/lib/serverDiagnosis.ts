import type { CrashInfo, ServerHibernation, ServerStatus } from "@/lib/types";

/** "disk" offers both ways to make room: a larger volume in the settings, and deleting files. */
export type DiagnosisActionKind = "settings" | "extensions" | "files" | "disk" | "retry";

export interface TechnicalDetailEntry {
  labelKey: string;
  value: string;
}

export interface ServerDiagnosis {
  summaryKey: string;
  suggestionKey?: string;
  params?: Record<string, string | number>;
  actionKind?: DiagnosisActionKind;
  rawLine?: string;
  details: TechnicalDetailEntry[];
}

export interface HibernationDiagnosis {
  kind: "wake_blocked" | "wake_blocked_cpu";
  rawLine: string;
  details: TechnicalDetailEntry[];
}

export interface RecoveryDiagnosis {
  actionKind?: DiagnosisActionKind;
  details: TechnicalDetailEntry[];
}

const SERVER_NAME_RE = /^[a-z0-9][a-z0-9-]{0,31}$/;

/** Returns host emergency kubectl commands when name matches the server slug format. */
export function hostRecoveryCommands(name: string): string | null {
  if (!SERVER_NAME_RE.test(name)) return null;
  return [
    `sudo k3s kubectl patch minecraftserver ${name} -n minecraft --type=merge -p '{"spec":{"desiredState":"Stopped"}}'`,
    `sudo k3s kubectl scale statefulset ${name} -n minecraft --replicas=0`,
    `sudo k3s kubectl get pods -n minecraft -l felis.lolicon.best/server=${name},felis.lolicon.best/component=server -o wide`,
  ].join("\n");
}

type StartupClass = Pick<ServerDiagnosis, "summaryKey" | "suggestionKey" | "actionKind">;

type Startup = NonNullable<ServerStatus["startup"]>;

const INSTALL_CONTAINER = "install-server";

const REACH_NOT_APPLIED = "ReachNotApplied";
const HELD_REASONS: ReadonlySet<string> = new Set(["NodeAddressReachable", "NetworkPolicyMissing", REACH_NOT_APPLIED]);
const REFUSED_REASONS: ReadonlySet<string> = new Set(["InvalidSpec", "EgressGateUnavailable"]);

/** startupHeld reports whether the platform holds the start back until its network rules are in place. */
export function startupHeld(startup: Startup): boolean {
  return HELD_REASONS.has(startup.reason ?? "");
}

export function startupBlocked(startup: Startup): boolean {
  return startup.stage === "failed" || startup.reason === "Unschedulable" || startupHeld(startup);
}

/** startupOverran reports whether a start past its time limit is still downloading or loading. */
export function startupOverran(startup: Startup): boolean {
  return startup.stage !== "failed" && !REFUSED_REASONS.has(startup.reason ?? "") && diagnoseStartup(startup) === null;
}

/** What a server runs, which decides where the usual cause of a crash is undone. */
export type RunContent = Pick<ServerStatus, "software" | "program">;

/** crashAction opens the page that undoes the usual cause of a crash; vanilla servers take no plugins or mods. */
function crashAction({ software, program }: RunContent): DiagnosisActionKind {
  if (program) return "files";
  return software?.type === "vanilla" ? "settings" : "extensions";
}

function classifyStartupReason(reason: string, message: string, container: string | undefined, content: RunContent): StartupClass {
  if (container === INSTALL_CONTAINER && reason === "Error") {
    return { summaryKey: "diag_software_install_failed", suggestionKey: "diag_software_install_failed_hint", actionKind: "settings" };
  }
  if (reason === REACH_NOT_APPLIED) {
    return { summaryKey: "diag_reach_hold", suggestionKey: "diag_reach_hold_hint" };
  }
  if (HELD_REASONS.has(reason)) {
    return { summaryKey: "diag_isolation_hold", suggestionKey: "diag_isolation_hold_hint" };
  }
  if (reason === "NodeUnavailable") {
    return { summaryKey: "diag_node_unavailable", suggestionKey: "diag_node_unavailable_hint" };
  }
  if (reason === "Unschedulable") {
    if (message.includes("Insufficient memory")) return { summaryKey: "startup_memory", actionKind: "settings" };
    if (message.includes("Insufficient cpu")) return { summaryKey: "diag_unschedulable_cpu", actionKind: "settings" };
    if (message.includes("disk-pressure")) return { summaryKey: "diag_unschedulable_disk" };
    if (message.includes("Too many pods")) return { summaryKey: "diag_unschedulable_pods" };
    if (/persistentvolumeclaim|unbound|volume|storage/i.test(message)) {
      return { summaryKey: "diag_unschedulable_volume", actionKind: "settings" };
    }
    return { summaryKey: "diag_unschedulable_generic", actionKind: "settings" };
  }
  if (reason === "ImagePullBackOff" || reason === "ErrImagePull" || reason === "InvalidImageName") {
    if (message.includes("/mirror/")) return { summaryKey: "diag_runtime_pull", suggestionKey: "diag_runtime_pull_hint" };
    return { summaryKey: "diag_image_pull", actionKind: "settings" };
  }
  if (reason === "OOMKilled" || /exit(?:ed with)? code 137\b/i.test(message)) {
    return { summaryKey: "diag_oom_killed", actionKind: "settings" };
  }
  if (/java\.lang\.OutOfMemoryError: (?:Java heap space|GC overhead limit exceeded)/.test(message)) {
    return { summaryKey: "diag_heap_exhausted", actionKind: "settings" };
  }
  if (reason === "CrashLoopBackOff" || reason === "Error") {
    return { summaryKey: "diag_crash_loop", suggestionKey: "diag_crash_loop_hint", actionKind: crashAction(content) };
  }
  if (reason === "CreateContainerConfigError" || reason === "RunContainerError") {
    return { summaryKey: "diag_container_config", actionKind: "settings" };
  }
  if (reason === "GamePodMissing") {
    return { summaryKey: "diag_pod_missing", actionKind: "retry" };
  }
  if (reason === "ContainersNotReady") {
    return { summaryKey: "diag_not_ready" };
  }
  return { summaryKey: "diag_startup_generic" };
}

export function diagnoseStartup(startup: Startup, content: RunContent = {}): ServerDiagnosis | null {
  const reason = startup.reason?.trim() ?? "";
  const message = startup.message?.trim() ?? "";
  const matched = classifyStartupReason(reason, message, startup.container, content);
  // An unrecognised reason before failure is ordinary progress such as PodInitializing or RconNotReachable.
  if (startup.stage !== "failed" && matched.summaryKey === "diag_startup_generic") return null;

  const rawLine = [reason, message].filter(Boolean).join(": ") || undefined;
  const details: TechnicalDetailEntry[] = [{ labelKey: "diag_detail_stage", value: startup.stage }];
  if (reason) details.push({ labelKey: "diag_detail_reason", value: reason });

  return { ...matched, rawLine, details };
}

export function diagnoseHibernation(hibernation: ServerHibernation): HibernationDiagnosis | null {
  const message = hibernation.message?.trim() ?? "";
  if (!message) return null;
  return {
    kind: message.includes("resource: cpu") ? "wake_blocked_cpu" : "wake_blocked",
    rawLine: message,
    details: [
      { labelKey: "diag_detail_stage", value: hibernation.stage },
      { labelKey: "diag_detail_message", value: message },
    ],
  };
}

/** outOfMemory reports whether the server's memory was too small, for its container or for Java itself. */
export function outOfMemory(crash: CrashInfo | undefined): boolean {
  return crash?.reason === "OOMKilled" || crash?.reason === "HeapExhausted" || crash?.exitCode === 137;
}

export function crashDetails(crash: Partial<CrashInfo> & Pick<CrashInfo, "at">, fallbackReason = "Error"): TechnicalDetailEntry[] {
  const details: TechnicalDetailEntry[] = [{ labelKey: "diag_detail_reason", value: crash.reason || fallbackReason }];
  // The platform records these ends without an exit code, which arrives as 0.
  const uncoded = crash.reason === "Unresponsive" || crash.reason === "ScratchFull";
  const exited = crash.exitCode !== undefined && !(uncoded && crash.exitCode === 0);
  if (exited) details.push({ labelKey: "diag_detail_exit_code", value: String(crash.exitCode) });
  details.push({ labelKey: "diag_detail_at", value: crash.at });
  return details;
}

export function diagnoseRecovery(data: ServerStatus): RecoveryDiagnosis | null {
  const stop = data.desiredState === "Stopped" ? data.autoStop : undefined;
  const crash = data.lastCrash;

  if (stop && stop.reason !== "Idle" && stop.reason !== "Exited") {
    if (stop.reason === "DiskFull") {
      const makeRoom = data.disk?.unmeasured ? "files" : "disk";
      return {
        actionKind: data.diskFull ? makeRoom : undefined,
        details: [
          { labelKey: "diag_detail_reason", value: stop.reason },
          { labelKey: "diag_detail_at", value: stop.at },
        ],
      };
    }
    if (stop.reason === "HostRestarted") {
      return {
        actionKind: "settings",
        details: [
          { labelKey: "diag_detail_reason", value: stop.reason },
          { labelKey: "diag_detail_at", value: stop.at },
        ],
      };
    }
    const crashLimitAction = stop.reason === "CrashLimit" ? crashAction(data) : undefined;
    return {
      actionKind: outOfMemory(crash) ? "settings" : crashLimitAction,
      details: crashDetails(crash ?? stop, stop.reason),
    };
  }

  if (data.phase === "Running" && data.recentCrashes && crash) {
    return {
      actionKind: outOfMemory(crash) ? "settings" : undefined,
      details: crashDetails(crash),
    };
  }

  return null;
}

export function extractErrorTechnicalDetails(error: unknown): TechnicalDetailEntry[] {
  if (!error || typeof error !== "object") return [];
  const obj = error as Record<string, unknown>;
  const entries: TechnicalDetailEntry[] = [];
  if (typeof obj.status === "number" && Number.isFinite(obj.status) && obj.status > 0) {
    entries.push({ labelKey: "diag_detail_status", value: String(obj.status) });
  }
  if (typeof obj.code === "string" && obj.code.trim()) {
    entries.push({ labelKey: "diag_detail_code", value: obj.code.trim() });
  }
  if (typeof obj.message === "string" && obj.message.trim()) {
    entries.push({ labelKey: "diag_detail_message", value: obj.message.trim() });
  }
  return entries;
}
