import { describe, expect, it } from "vitest";
import {
  diagnoseHibernation,
  diagnoseRecovery,
  diagnoseStartup,
  extractErrorTechnicalDetails,
  hostRecoveryCommands,
} from "./serverDiagnosis";
import type { ServerStatus } from "./types";

function baseStatus(over: Partial<ServerStatus> = {}): ServerStatus {
  return {
    name: "survival",
    subdomain: "survival",
    phase: "Stopped",
    desiredState: "Stopped",
    ready: false,
    playersOnline: 0,
    playersMax: 20,
    idleStopSeconds: 0,
    resumeAfterHostRestart: true,
    restartOnCrash: true,
    maxCrashRestarts: 3,
    notify: { started: false, stopped: false, problems: true },
    ...over,
  };
}

describe("hostRecoveryCommands", () => {
  it("returns kubectl commands for valid server slugs and rejects invalid slugs", () => {
    expect(hostRecoveryCommands("survival-1")).toContain("kubectl patch minecraftserver survival-1 -n minecraft");
    expect(hostRecoveryCommands("survival; rm -rf /")).toBeNull();
    expect(hostRecoveryCommands("Survival")).toBeNull();
    expect(hostRecoveryCommands("")).toBeNull();
  });
});

describe("diagnoseStartup", () => {
  it("returns null when no failure or reason is reported", () => {
    expect(diagnoseStartup({ stage: "booting", logsAvailable: true })).toBeNull();
  });

  it("reports nothing while a start is progressing normally", () => {
    expect(diagnoseStartup({ stage: "preparing", reason: "PodInitializing", logsAvailable: false })).toBeNull();
    expect(diagnoseStartup({ stage: "booting", reason: "RconNotReachable", message: "dial tcp 10.42.0.82:25575: connect: connection refused", logsAvailable: true })).toBeNull();
  });

  it("maps Unschedulable reasons to targeted actionable keys", () => {
    const mem = diagnoseStartup({ stage: "scheduling", reason: "Unschedulable", message: "0/1 nodes: Insufficient memory", logsAvailable: false });
    expect(mem).toMatchObject({ summaryKey: "startup_memory", actionKind: "settings" });

    const cpu = diagnoseStartup({ stage: "scheduling", reason: "Unschedulable", message: "0/1 nodes: Insufficient cpu", logsAvailable: false });
    expect(cpu).toMatchObject({ summaryKey: "diag_unschedulable_cpu", actionKind: "settings" });

    const pvc = diagnoseStartup({ stage: "scheduling", reason: "Unschedulable", message: "pod has unbound immediate PersistentVolumeClaims", logsAvailable: false });
    expect(pvc).toMatchObject({ summaryKey: "diag_unschedulable_volume", actionKind: "settings" });

    const generic = diagnoseStartup({ stage: "scheduling", reason: "Unschedulable", message: "node taint", logsAvailable: false });
    expect(generic).toMatchObject({ summaryKey: "diag_unschedulable_generic", actionKind: "settings" });
  });

  it("maps container image, OOM, CrashLoopBackOff, config errors, and missing pod", () => {
    expect(diagnoseStartup({ stage: "failed", reason: "ImagePullBackOff", message: "manifest unknown", logsAvailable: false })).toMatchObject({
      summaryKey: "diag_image_pull",
      actionKind: "settings",
      rawLine: "ImagePullBackOff: manifest unknown",
    });

    expect(diagnoseStartup({ stage: "failed", reason: "Error", message: "Container minecraft exited with code 137", logsAvailable: false })).toMatchObject({
      summaryKey: "diag_oom_killed",
      actionKind: "settings",
    });

    expect(diagnoseStartup({ stage: "failed", reason: "CrashLoopBackOff", message: "back-off 10s", logsAvailable: false })).toMatchObject({
      summaryKey: "diag_crash_loop",
      suggestionKey: "diag_crash_loop_hint",
    });

    expect(diagnoseStartup({ stage: "failed", reason: "CreateContainerConfigError", logsAvailable: false })).toMatchObject({
      summaryKey: "diag_container_config",
      actionKind: "settings",
    });

    expect(diagnoseStartup({ stage: "failed", reason: "GamePodMissing", logsAvailable: false })).toMatchObject({
      summaryKey: "diag_pod_missing",
      actionKind: "retry",
    });
  });

  it("falls back to generic diagnosis for unknown failed startup without reason", () => {
    const res = diagnoseStartup({ stage: "failed", logsAvailable: false });
    expect(res?.summaryKey).toBe("diag_startup_generic");
    expect(res?.details).toEqual([{ labelKey: "diag_detail_stage", value: "failed" }]);
  });
});

describe("diagnoseHibernation and diagnoseRecovery", () => {
  it("extracts wake block details only when hibernation message is non-empty", () => {
    expect(diagnoseHibernation({ stage: "Frozen", since: "2026-11-28T00:00:00Z" })).toBeNull();
    expect(diagnoseHibernation({ stage: "Frozen", since: "2026-11-28T00:00:00Z", message: "node memory tight" })).toMatchObject({
      summaryKey: "hibernation_wake_blocked_body",
      actionKind: "settings",
      rawLine: "node memory tight",
    });
  });

  it("isolates DiskFull details from stale crash records and points to files while blocked", () => {
    const blocked = diagnoseRecovery(
      baseStatus({
        autoStop: { reason: "DiskFull", at: "2026-11-28T01:00:00Z" },
        diskFull: true,
        lastCrash: { reason: "OOMKilled", exitCode: 137, at: "2026-11-20T00:00:00Z" },
      }),
    );
    expect(blocked?.actionKind).toBe("files");
    expect(blocked?.details).toEqual([
      { labelKey: "diag_detail_reason", value: "DiskFull" },
      { labelKey: "diag_detail_at", value: "2026-11-28T01:00:00Z" },
    ]);

    const cleared = diagnoseRecovery(baseStatus({ autoStop: { reason: "DiskFull", at: "2026-11-28T01:00:00Z" }, diskFull: false }));
    expect(cleared?.actionKind).toBeUndefined();
  });

  it("maps CrashLimit and OOM running crashes to settings action", () => {
    const crashStop = diagnoseRecovery(
      baseStatus({
        autoStop: { reason: "CrashLimit", at: "2026-11-28T01:00:00Z" },
        lastCrash: { reason: "OOMKilled", exitCode: 137, at: "2026-11-28T01:00:00Z" },
      }),
    );
    expect(crashStop?.actionKind).toBe("settings");
    expect(crashStop?.details).toHaveLength(3);

    const runningOom = diagnoseRecovery(
      baseStatus({
        phase: "Running",
        desiredState: "Running",
        recentCrashes: 2,
        lastCrash: { reason: "Error", exitCode: 137, at: "2026-11-28T02:00:00Z" },
      }),
    );
    expect(runningOom?.actionKind).toBe("settings");
  });
});

describe("extractErrorTechnicalDetails", () => {
  it("extracts HTTP status, error code, and message safely", () => {
    expect(extractErrorTechnicalDetails({ status: 503, code: "upstream_unavailable", message: "kube-apiserver timeout" })).toEqual([
      { labelKey: "diag_detail_status", value: "503" },
      { labelKey: "diag_detail_code", value: "upstream_unavailable" },
      { labelKey: "diag_detail_message", value: "kube-apiserver timeout" },
    ]);
    expect(extractErrorTechnicalDetails(null)).toEqual([]);
  });
});
