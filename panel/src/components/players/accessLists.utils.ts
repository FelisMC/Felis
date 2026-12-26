import type { TFunction } from "i18next";
import type { AccessApplied, AccessListChange, ListedPlayer, MinecraftAuthSource, PlayerOrigin } from "@/lib/types";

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

/** The end of a temporary ban as an ISO time; null for a permanent ban. */
export function banEnd(p: ListedPlayer): string | null {
  const m = /^(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2}:\d{2}) ([+-]\d{2})(\d{2})$/.exec(p.expires ?? "");
  return m ? `${m[1]}T${m[2]}${m[3]}:${m[4]}` : null;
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

export type Feedback = { kind: "ok" | "warn" | "err"; msg: string; reply?: string } | null;

/** The localized message leads; the game server's own reply follows because it may report a refusal. */
export function rconReply(output: string | undefined, message: string): { msg: string; reply?: string } {
  const reply = (output ?? "").trim();
  return reply ? { msg: message, reply } : { msg: message };
}
