import type { TFunction } from "i18next";

export const MC_NAME = /^[A-Za-z0-9_]{1,16}$/;
export const LP_NODE = /^[A-Za-z0-9_.*-]{1,64}$/;
export const LP_CTX = /^[A-Za-z0-9_-]{1,48}$/;

export const PRESET_GROUPS = ["default", "vip", "vip+", "mvp", "admin", "moderator", "helper", "builder"];
export const PRESET_PERMS = [
  "essentials.fly",
  "essentials.tpa",
  "essentials.home",
  "essentials.warp",
  "essentials.back",
  "luckperms.use",
  "minecraft.command.gamemode",
];

export interface ActionHistoryItem {
  id: string;
  timestamp: string;
  type: "group" | "permission";
  player: string;
  action: string;
  target: string;
  value?: boolean;
  world?: string;
  // Revert only known prior values; guessing after removing a deny could grant access.
  undo?: { action: "set" | "unset"; value?: boolean };
  status: "success" | "error";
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
  if (!h.undo) return undefined;
  if (h.undo.action === "set") {
    return t("luckperms_revert_to_set", { node: h.target, value: h.undo.value ? "TRUE" : "FALSE" });
  }
  return t("luckperms_revert_to_unset", { node: h.target });
}

export function historyActionTextClass(h: ActionHistoryItem): string {
  if (h.reverted) return "line-through text-muted-foreground";
  if (h.status === "success") return "text-foreground font-medium";
  return "text-destructive";
}
