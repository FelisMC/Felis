import type { TFunction } from "i18next";
import { errorCode, humanizeError } from "@/lib/api";
import type { AccessApplied, AccessListChange, ListedPlayer, MinecraftAuthSource, PlayerOrigin, WhitelistSwitchResult } from "@/lib/types";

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

/** The source a new entry is looked up in; undefined when it is matched against players who joined. */
export function lookupSource(choice: string, t: TFunction): string | undefined {
  return choice === JOINED_SOURCE ? undefined : sourceLabel(choice, t);
}

const LOOKUP_ERROR_KEY: Record<string, string> = {
  minecraft_profile_not_found: "servers:access_lookup_not_found",
  auth_source_unavailable: "servers:access_lookup_unavailable",
};

/** Names the source and the way around it when a lookup fails. */
export function addErrorText(e: unknown, entry: { player: string; choice: string }, t: TFunction): string {
  const key = LOOKUP_ERROR_KEY[errorCode(e) ?? ""];
  return key ? t(key, { player: entry.player, source: sourceLabel(entry.choice, t) }) : humanizeError(e);
}

/** Offers the console only for an official account, the one kind whose UUID the game can still look up by name. */
export function pardonErrorText(e: unknown, p: ListedPlayer, t: TFunction): string {
  if (errorCode(e) !== "ban_needs_stop") return humanizeError(e);
  const byCommand = p.identity === "premium" && p.name;
  return t(byCommand ? "servers:access_pardon_by_command" : "servers:access_pardon_needs_stop", { player: p.name });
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

export interface ChangeKeys {
  changed: string;
  /** Used instead of changed when the source is known. */
  changedFrom?: string;
  unchanged: string;
  /** Used instead of the shared text on when the change applies. */
  applied?: Partial<Record<AccessApplied, string>>;
}

export function changeFeedback(res: AccessListChange, keys: ChangeKeys, t: TFunction, source?: string): Feedback {
  const player = res.player.name || shortUUID(res.player.uuid);
  if (!res.changed) return { kind: "ok", msg: t(keys.unchanged, { player }) };
  const change = source && keys.changedFrom ? t(keys.changedFrom, { player, source }) : t(keys.changed, { player });
  const applied = t(keys.applied?.[res.applied] ?? APPLIED_KEY[res.applied]);
  const msg = t("servers:access_change_applied", { change, applied });
  const reply = res.output?.trim();
  return { kind: res.applied === "reload_failed" ? "warn" : "ok", msg, ...(reply ? { reply } : {}) };
}

export function switchFeedback(res: WhitelistSwitchResult, t: TFunction): Feedback {
  const change = t(res.enabled ? "servers:access_whitelist_turned_on" : "servers:access_whitelist_turned_off");
  return { kind: "ok", msg: t("servers:access_change_applied", { change, applied: t(APPLIED_KEY[res.applied]) }) };
}

export function whitelistHintKey(enabled: boolean | undefined): string {
  if (enabled === undefined) return "servers:access_whitelist_unknown";
  return enabled ? "servers:access_whitelist_on" : "servers:access_whitelist_off";
}

export type Feedback ={ kind: "ok" | "warn" | "err"; msg: string; reply?: string } | null;

/** The localized message leads; the game server's own reply follows because it may report a refusal. */
export function rconReply(output: string | undefined, message: string): { msg: string; reply?: string } {
  const reply = (output ?? "").trim();
  return reply ? { msg: message, reply } : { msg: message };
}
