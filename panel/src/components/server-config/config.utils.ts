import { EMPTY_SOFTWARE, type SoftwareChoice } from "@/components/SoftwarePicker";
import type { AutostartPolicy, IdleAction, ServerExtraPort, ServerNotify, ServerSoftware } from "@/lib/types";

/** cpuValid accepts what the API takes as a CPU limit: a positive number of
 *  cores ("2", "1.5") or millicores ("500m"). Empty is valid too: no limit. */
export function cpuValid(cpu: string): boolean {
  if (cpu === "") return true;
  const m = /^(\d+(?:\.\d+)?)(m?)$/.exec(cpu);
  return m !== null && Number(m[1]) > 0 && (m[2] === "" || !m[1].includes("."));
}

/** Idle auto-stop presets in seconds once it is on; the server default is 600. */
export const IDLE_OPTIONS = ["300", "600", "900", "1800", "3600", "7200"];
export const DEFAULT_IDLE_STOP = "600";

/** idleLabel renders an idle-stop duration the way a person says it. */
export function idleLabel(t: (key: string, opts?: Record<string, unknown>) => string, seconds: number): string {
  if (seconds <= 0) return t("idle_stop_never");
  if (seconds % 3600 === 0) return t("idle_stop_hours", { count: seconds / 3600 });
  if (seconds % 60 === 0) return t("idle_stop_minutes", { count: seconds / 60 });
  return t("idle_stop_seconds", { count: seconds });
}


export function policyOptions(t: (key: string) => string, teamMode = false): { value: AutostartPolicy; label: string }[] {
  return [
    { value: "ownerOnly", label: t(teamMode ? "create_server_policy_manual" : "create_server_policy_owner") },
    { value: "public", label: t("create_server_policy_public") },
    { value: "allowlist", label: t("create_server_policy_allowlist") },
  ];
}

export interface EditServerForm {
  displayName: string;
  tags: string[];
  autostartPolicy: AutostartPolicy;
  image: string;
  memory: string;
  storage: string;
  cpu: string;
  /** Idle auto-stop seconds as a Select value; "0" is Never. */
  idleStop: string;
  idleAction: IdleAction;
  resume: boolean;
  crashRestart: boolean;
  maxCrash: string;
  notify: ServerNotify;
}

export const MAX_CRASH_RESTARTS = 20;

export function crashLimit(text: string): number | null {
  const n = Number(text.trim());
  return /^\d+$/.test(text.trim()) && n >= 1 && n <= MAX_CRASH_RESTARTS ? n : null;
}

export const DEFAULT_NOTIFY: ServerNotify = { started: false, stopped: false, problems: true };
export const NO_TAGS: string[] = [];
export const NOTIFY_KEYS = ["problems", "started", "stopped"] as const;
export const STARTUP_KEYS = ["java_flags", "args", "env", "stop_commands"] as const;
export const STARTUP_LISTS = [{ key: "java_flags", max: 128 }, { key: "args", max: 128 }, { key: "stop_commands", max: 16 }] as const;
export const MAX_EXTRA_PORTS = 5;
export type ExtraPortDraft = { protocol: ServerExtraPort["protocol"]; port: string };


/** choiceOf turns a server's software into the picker's value. */
export function choiceOf(s?: ServerSoftware): SoftwareChoice {
  if (!s) return EMPTY_SOFTWARE;
  return { type: s.type, minecraftVersion: s.minecraftVersion ?? "", build: s.build ?? "", java: s.java, jar: s.jar ?? "" };
}

/** softwareSummary names a server's software the way the panel lists it. */
export function softwareSummary(t: (key: string, opts?: Record<string, unknown>) => string, s: ServerSoftware): string {
  const name = t(`software_type_${s.type}`);
  if (s.type === "custom") return `${name} · ${s.jar ?? ""}`;
  return [name, s.minecraftVersion, s.build].filter(Boolean).join(" ");
}

