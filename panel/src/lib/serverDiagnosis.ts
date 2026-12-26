import type { CrashInfo, ServerHibernation, ServerStatus } from "@/lib/types";

export type DiagnosisActionKind = "settings" | "files" | "retry";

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

const INSTALL_CONTAINER = "install-server";

function classifyStartupReason(reason: string, message: string, container?: string): StartupClass {
  if (container === INSTALL_CONTAINER && reason === "Error") {
    return { summaryKey: "diag_software_install_failed", suggestionKey: "diag_software_install_failed_hint", actionKind: "settings" };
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
    return { summaryKey: "diag_image_pull", actionKind: "settings" };
  }
  if (reason === "OOMKilled" || /exit(?:ed with)? code 137\b/i.test(message)) {
    return { summaryKey: "diag_oom_killed", actionKind: "settings" };
  }
  if (reason === "CrashLoopBackOff" || reason === "Error") {
    return { summaryKey: "diag_crash_loop", suggestionKey: "diag_crash_loop_hint", actionKind: "settings" };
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

export function diagnoseStartup(startup: NonNullable<ServerStatus["startup"]>): ServerDiagnosis | null {
  const reason = startup.reason?.trim() ?? "";
  const message = startup.message?.trim() ?? "";
  const matched = classifyStartupReason(reason, message, startup.container);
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
      return {
        actionKind: data.diskFull ? "files" : undefined,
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
    return {
      actionKind: crash?.reason === "OOMKilled" || crash?.exitCode === 137 || stop.reason === "CrashLimit" ? "settings" : undefined,
      details: crashDetails(crash ?? stop, stop.reason),
    };
  }

  if (data.phase === "Running" && data.recentCrashes && crash) {
    return {
      actionKind: crash.reason === "OOMKilled" || crash.exitCode === 137 ? "settings" : undefined,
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
