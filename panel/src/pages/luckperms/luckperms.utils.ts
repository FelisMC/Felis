import type { TFunction } from "i18next";
import type { LuckPermsInfo, LuckPermsUndo } from "@/lib/types";

export const LP_NODE = /^[A-Za-z0-9_.*+:/-]{1,200}$/;
export const LP_WORLD = /^[A-Za-z0-9_.:/-]{1,64}$/;
export const LP_GROUP = /^[A-Za-z0-9_.+-]{1,36}$/;

export const PRESET_GROUPS = ["default", "vip", "vip+", "mvp", "admin", "moderator", "helper", "builder"];
export const PRESET_PERMS = [
  "essentials.fly",
  "essentials.tpa",
  "essentials.home",
  "essentials.warp",
  "essentials.back",
  "minecraft.command.gamemode",
];

/** hasOnlyDefaultGroup reports whether LuckPerms would add default back after its removal. */
export function hasOnlyDefaultGroup(info: LuckPermsInfo | null | undefined): boolean {
  if (!info?.read || info.truncated || info.groups.length !== 1 || info.groups[0] !== "default") return false;
  return !info.permissions.some((p) => p.temporary && !p.world && !p.contexts && p.node.startsWith("group."));
}

export interface ActionHistoryItem {
  id: string;
  timestamp: string;
  type: "group" | "permission";
  player: string;
  action: string;
  target: string;
  value?: boolean;
  world?: string;
  /** False when LuckPerms sent no answer. */
  confirmed: boolean;
  /** Null when the API could not establish the earlier state. */
  undo: LuckPermsUndo | null;
  output: string;
  reverted?: boolean;
}

export function formatHistoryActionLabel(h: ActionHistoryItem, t: TFunction): string {
  if (h.type === "group") {
    const sign = h.action === "add" ? "+" : "-";
    return `${sign} ${t("luckperms_group_name")}: ${h.target}`;
  }
  const sign = h.action === "set" ? "+" : "-";
  let shownValue = "";
  if (h.value !== undefined) {
    shownValue = h.value ? " (TRUE)" : " (FALSE)";
  }
  const worldTag = h.world ? ` [${h.world}]` : "";
  return `${sign} ${h.target}${shownValue}${worldTag}`;
}

export function historyRevertTitle(h: ActionHistoryItem, t: TFunction): string | undefined {
  if (h.undo?.action === "set") {
    return t("luckperms_revert_to_set", { node: h.target, value: h.undo.value ? "TRUE" : "FALSE" });
  }
  return h.undo?.action === "unset" ? t("luckperms_revert_to_unset", { node: h.target }) : undefined;
}
