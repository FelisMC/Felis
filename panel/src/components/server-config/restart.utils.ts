import type { TFunction } from "i18next";
import { SystemSpace } from "@/lib/capabilities";
import { ServerPhase } from "@/lib/domain";
import type { Phase, ServerStartupSettings } from "@/lib/types";

const RESTART_HINTS: Partial<Record<Phase, string>> = {
  Starting: "edit_startup_starting_hint",
  Running: "edit_startup_restart_hint",
  Hibernating: "edit_startup_hibernated_hint",
  Hibernated: "edit_startup_hibernated_hint",
};

const SAVED_KEYS: Partial<Record<Phase, string>> = {
  Running: "settings_saved_restart",
  Hibernating: "settings_saved_hibernated",
  Hibernated: "settings_saved_hibernated",
};

/** restartLabels names the changed settings that the server process reads only when it starts. */
export function restartLabels({
  software,
  image,
  memory,
  cpu,
  idleAction,
  startupChanges,
}: {
  software: boolean;
  image: boolean;
  memory: boolean;
  cpu: boolean;
  idleAction: boolean;
  startupChanges: Partial<ServerStartupSettings>;
}): string[] {
  const changed: Record<string, boolean> = {
    edit_server_software: software,
    create_server_image: image,
    create_server_memory: memory,
    edit_server_cpu: cpu,
    edit_server_idle_action: idleAction,
    edit_startup_java_flags: "java_flags" in startupChanges,
    edit_startup_args: "args" in startupChanges,
    edit_startup_env: "env" in startupChanges,
  };
  return Object.keys(changed).filter((label) => changed[label]);
}

/** restartHint says when the changes named by labels take effect; null when the next start is the first to use them. */
export function restartHint(serverName: string, phase: Phase | undefined, labels: string[], t: TFunction): string | null {
  if (!phase || labels.length === 0) return null;
  if (serverName === SystemSpace.Login && phase === ServerPhase.Running) return t("edit_login_applies_at_once");
  const hint = RESTART_HINTS[phase];
  return hint ? t(hint) : null;
}

/** savedText confirms a save and names the changes the server does not use yet. */
export function savedText(serverName: string, phase: Phase | undefined, labels: string[], t: TFunction): string {
  const key = phase && labels.length > 0 && serverName !== SystemSpace.Login ? SAVED_KEYS[phase] : undefined;
  if (!key) return t("settings_saved");
  return t(key, { fields: labels.map((label) => t(label)).join(t("settings_list_separator")) });
}
