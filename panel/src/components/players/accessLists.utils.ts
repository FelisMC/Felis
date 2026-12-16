import type { TFunction } from "i18next";
import type { AccessApplied, AccessListChange, ListedPlayer, MinecraftAuthSource, PlayerOrigin } from "@/lib/types";
import type { Feedback } from "./shared";

// Contains "@", which no configured source tag can, so it never collides with a real source.
export const JOINED_SOURCE = "@joined";

export function originOf(choice: string): PlayerOrigin {
  return choice === JOINED_SOURCE ? { joined: true } : { source: choice };
}

export function defaultSourceChoice(sources: MinecraftAuthSource[]): string {
  return sources.find((s) => s.lookup_available)?.tag ?? JOINED_SOURCE;
}

export function sourceLabel(tag: string, t: TFunction): string {
  return tag === "mojang" ? t("servers:access_source_mojang") : tag;
}

export function shortUUID(uuid: string): string {
  return uuid.slice(0, 8);
}

export function listedName(p: ListedPlayer): string {
  return p.name || shortUUID(p.uuid);
}

/** Lowercased names carried by more than one entry; those rows also show a UUID prefix. */
export function repeatedNames(players: ListedPlayer[]): Set<string> {
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const p of players) {
    const key = listedName(p).toLowerCase();
    if (seen.has(key)) repeated.add(key);
    seen.add(key);
  }
  return repeated;
}

const APPLIED_KEY: Record<AccessApplied, string> = {
  live: "servers:access_applied_live",
  next_start: "servers:access_applied_next_start",
  reload_failed: "servers:access_applied_reload_failed",
};

export function changeFeedback(
  res: AccessListChange,
  keys: { changed: string; unchanged: string },
  t: TFunction,
): Feedback {
  const player = res.player.name || shortUUID(res.player.uuid);
  if (!res.changed) return { kind: "ok", msg: t(keys.unchanged, { player }) };
  const msg = t("servers:access_change_applied", { change: t(keys.changed, { player }), applied: t(APPLIED_KEY[res.applied]) });
  const reply = res.output?.trim();
  return { kind: res.applied === "reload_failed" ? "warn" : "ok", msg, ...(reply ? { reply } : {}) };
}
