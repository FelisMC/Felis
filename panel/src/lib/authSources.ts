import type { AuthSourceConfig, MojangAuthSourceConfig, RetiredAuthSource } from "@/lib/types";

export type SourceDraft = AuthSourceConfig & { locked?: boolean; expanded?: boolean };

export type UnifiedAuthItem =
  | { kind: "mojang"; enabled: boolean }
  | { kind: "custom"; source: SourceDraft };

export function emptyCustomSource(): AuthSourceConfig {
  return { tag: "", prefix: "", url: "", api_url: "", enabled: true };
}

/** The tag is part of every LittleSkin player's UUID, so it must stay the same. */
export const LITTLESKIN: AuthSourceConfig = {
  tag: "littleskin",
  prefix: "LS",
  url: "https://littleskin.cn/api/yggdrasil/sessionserver/session/minecraft/hasJoined",
  api_url: "",
  enabled: true,
};

export function hasLittleSkin(sources: readonly AuthSourceConfig[]): boolean {
  return sources.some((source) => source.tag === LITTLESKIN.tag || source.url === LITTLESKIN.url);
}

function isValidEndpoint(value: string): boolean {
  try {
    const url = new URL(value);
    return value.trim() === value && ["http:", "https:"].includes(url.protocol) && !!url.hostname && !/[?#]/.test(value);
  } catch {
    return false;
  }
}

export function isValidCustomSource(source: AuthSourceConfig): boolean {
  return (
    !!source.tag &&
    source.tag.trim() === source.tag &&
    !source.tag.includes(":") &&
    source.tag.toLowerCase() !== "mojang" &&
    /^[a-z0-9]{1,4}$/i.test(source.prefix) &&
    isValidEndpoint(source.url) &&
    (!source.api_url || isValidEndpoint(source.api_url))
  );
}

export function wireCustomSources(sources: readonly SourceDraft[]): AuthSourceConfig[] {
  return sources.map(({ locked: _locked, expanded: _expanded, ...source }) => source);
}

export function retiredForSource(source: SourceDraft, retired: readonly RetiredAuthSource[]): RetiredAuthSource | undefined {
  return source.locked ? undefined : retired.find((r) => r.tag === source.tag);
}

export function toUnifiedAuthItems(
  mojang: MojangAuthSourceConfig,
  sources: readonly SourceDraft[],
): UnifiedAuthItem[] {
  const pos = Math.max(0, Math.min(mojang.position, sources.length));
  const items: UnifiedAuthItem[] = [];
  for (let i = 0; i <= sources.length; i += 1) {
    if (i === pos) items.push({ kind: "mojang", enabled: mojang.enabled });
    if (i < sources.length) items.push({ kind: "custom", source: sources[i] });
  }
  return items;
}

export function fromUnifiedAuthItems(items: readonly UnifiedAuthItem[]): {
  mojang: MojangAuthSourceConfig;
  sources: SourceDraft[];
} {
  const sources: SourceDraft[] = [];
  let position = 0;
  let enabled = false;
  for (const item of items) {
    if (item.kind === "mojang") {
      position = sources.length;
      enabled = item.enabled;
    } else {
      sources.push(item.source);
    }
  }
  return { mojang: { enabled, position }, sources };
}

export function moveAuthItem(
  items: readonly UnifiedAuthItem[],
  index: number,
  offset: number,
): UnifiedAuthItem[] {
  const target = index + offset;
  if (index < 0 || index >= items.length || target < 0 || target >= items.length || offset === 0) {
    return [...items];
  }
  const next = [...items];
  [next[index], next[target]] = [next[target], next[index]];
  return next;
}

export function countEnabledAuthItems(items: readonly UnifiedAuthItem[]): number {
  return items.filter((item) => (item.kind === "mojang" ? item.enabled : item.source.enabled)).length;
}

export function isAuthSourcesConfigValid(
  mojang: MojangAuthSourceConfig,
  sources: readonly SourceDraft[],
  retired: readonly RetiredAuthSource[],
): boolean {
  if (mojang.position < 0 || mojang.position > sources.length) return false;
  if (!sources.every(isValidCustomSource)) return false;
  if (!sources.every((s) => {
    const prev = retiredForSource(s, retired);
    return !prev || prev.url === s.url;
  })) return false;
  if (new Set(sources.map((s) => s.tag)).size !== sources.length) return false;
  return new Set(sources.map((s) => s.prefix.toLowerCase())).size === sources.length;
}
