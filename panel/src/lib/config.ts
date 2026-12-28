// Load deployment settings from /config.json so one panel build serves any domain.

import type { ServerEntry } from "./types";

/** The internal registry of a default install, shown until the server has named its own. */
export const DEFAULT_REGISTRY = "registry.felis.svc:5000";

/** The control plane's namespace in a default install. */
export const DEFAULT_NAMESPACE = "felis";

/** BuildInfo is the server's build stamp (internal/panel buildInfo). */
export interface BuildInfo {
  /** The raw stamp, e.g. "v1.0.0-earlyAccess+g1a2b3c4". */
  version: string;
  /** The tag without any commit suffix, e.g. "v1.0.0-earlyAccess". */
  release: string;
  /** Short commit of a dev build; absent for a clean release. */
  commit?: string;
  /** Anything but a clean release build. */
  dev: boolean;
}

export interface RuntimeConfig {
  distributed?: boolean;
  /** Several controllers share the control plane (controller high availability). */
  controllerHA?: boolean;
  apiBase: string;
  rootDomain: string;
  /** Player-console hostname (console.<root>), absent when unconfigured. */
  panelHostname?: string;
  /** Operator-console hostname (op.console.<root>), absent when unconfigured. */
  adminHostname?: string;
  /** The public Minecraft port, absent when it is the default 25565. */
  gamePort?: number;
  /** Login/lobby Minecraft protocol, unknown for unconfigured custom images. */
  gameVersion?: string;
  /** What the server runs, for the version badge. */
  build?: BuildInfo;
  /** The install has no formal lobby; players sign in, wait and leave from the login space. */
  noLobby?: boolean;
  /** Felis-nano: the panel has sign-in, accounts and auth sources, and no servers. */
  nano?: boolean;
  /** /config.json could not be read, so addresses built from these build-time defaults may be wrong. */
  fallback?: boolean;
}

const FALLBACK: RuntimeConfig = {
  apiBase: import.meta.env.VITE_API_BASE ?? "/api/v1",
  rootDomain: import.meta.env.VITE_ROOT_DOMAIN ?? "localhost",
  fallback: true,
};

// A port that could not be dialed is dropped; the bare hostname is the safer guess.
function parsePort(raw: unknown): number | undefined {
  return Number.isInteger(raw) && (raw as number) > 0 && (raw as number) <= 65535
    ? (raw as number)
    : undefined;
}

function parseBuild(raw: unknown): BuildInfo | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const b = raw as Partial<BuildInfo>;
  if (typeof b.version !== "string" || typeof b.release !== "string") return undefined;
  return {
    version: b.version,
    release: b.release,
    commit: typeof b.commit === "string" && b.commit ? b.commit : undefined,
    dev: b.dev === true,
  };
}

/** versionLabel is the release, plus the commit for a dev build. */
export function versionLabel(b: BuildInfo): string {
  return b.dev && b.commit ? `${b.release}+${b.commit}` : b.release;
}

const CONFIG_TIMEOUT_MS = 10_000;

let cached: RuntimeConfig | null = null;
let firstRead: Promise<RuntimeConfig> | null = null;
let openedVersion: string | undefined;
const subscribers = new Set<() => void>();

async function readConfig(): Promise<RuntimeConfig> {
  const res = await fetch("/config.json", { cache: "no-store", signal: AbortSignal.timeout(CONFIG_TIMEOUT_MS) });
  if (!res.ok) throw new Error(`config.json ${res.status}`);
  const raw = (await res.json()) as Partial<RuntimeConfig> | null;
  // Missing rootDomain means the payload is not a valid Felis config; empty string is valid before a domain is set.
  if (typeof raw?.rootDomain !== "string") {
    throw new Error("config.json has no rootDomain");
  }
  return {
    apiBase: raw.apiBase ?? FALLBACK.apiBase,
    distributed: raw.distributed === true,
    controllerHA: raw.controllerHA === true,
    rootDomain: raw.rootDomain,
    panelHostname: raw.panelHostname,
    adminHostname: raw.adminHostname,
    gamePort: parsePort(raw.gamePort),
    gameVersion: typeof raw.gameVersion === "string" && raw.gameVersion ? raw.gameVersion : undefined,
    build: parseBuild(raw.build),
    noLobby: raw.noLobby === true,
    nano: raw.nano === true,
  };
}

function store(next: RuntimeConfig): RuntimeConfig {
  cached = next;
  openedVersion ??= next.build?.version;
  for (const notify of subscribers) notify();
  return next;
}

async function readFirst(): Promise<RuntimeConfig> {
  try {
    return store(await readConfig());
  } catch (err) {
    console.warn("felis panel: /config.json unavailable, using build-time defaults", err);
    return store(FALLBACK);
  }
}

/** loadConfig shares one read; a failure falls back to the build-time defaults, marked `fallback`, so the SPA still mounts. */
export async function loadConfig(): Promise<RuntimeConfig> {
  if (cached) return cached;
  firstRead ??= readFirst();
  return firstRead;
}

/** refreshConfig reads /config.json again; a failed read keeps the value in use. */
export async function refreshConfig(): Promise<void> {
  await loadConfig();
  try {
    const next = await readConfig();
    if (JSON.stringify(next) !== JSON.stringify(cached)) store(next);
  } catch (err) {
    console.warn("felis panel: /config.json could not be read again", err);
  }
}

export function currentConfig(): RuntimeConfig | null {
  return cached;
}

export function subscribeConfig(notify: () => void): () => void {
  subscribers.add(notify);
  return () => {
    subscribers.delete(notify);
  };
}

/** isPanelOutdated reports whether the server was upgraded after this tab loaded the panel. */
export function isPanelOutdated(cfg: RuntimeConfig | null): boolean {
  return Boolean(openedVersion && cfg?.build && cfg.build.version !== openedVersion);
}

function rootOf(cfg: RuntimeConfig): string {
  return cfg.rootDomain.trim().replace(/\.$/, "");
}

export function hostFor(subdomain: string, cfg: RuntimeConfig): string {
  const root = rootOf(cfg);
  return root ? `${subdomain}.${root}` : "";
}

// Minecraft looks up port 25565 by itself, and an IPv6 address needs brackets before a port.
function withPort(host: string, cfg: RuntimeConfig): string {
  if (!host || !cfg.gamePort || cfg.gamePort === 25565) return host;
  return host.includes(":") ? `[${host}]:${cfg.gamePort}` : `${host}:${cfg.gamePort}`;
}

// As strict as Go's net.ParseIP.
function isIPv4(host: string): boolean {
  const parts = host.split(".");
  return parts.length === 4 && parts.every((p) => /^(0|[1-9]\d{0,2})$/.test(p) && Number(p) <= 255);
}

/** The IPv4 address this browser opened the panel with, empty for a hostname or a loopback address. */
function browserIPv4(): string {
  const host = window.location.hostname;
  return isIPv4(host) && !host.startsWith("127.") ? host : "";
}

/** joinAddress is what players enter to join a server, empty when no address leads to it. */
export function joinAddress(subdomain: string, cfg: RuntimeConfig, entry?: ServerEntry): string {
  if (rootOf(cfg)) return subdomain ? withPort(hostFor(subdomain, cfg), cfg) : "";
  if (!entry) return "";
  return withPort(browserIPv4() || (entry.address ?? ""), cfg);
}

// The IPv4 address in a nip.io or sslip.io root domain.
function embeddedIPv4(domain: string): string {
  const suffix = [".nip.io", ".sslip.io"].find((s) => domain.endsWith(s));
  const base = suffix ? domain.slice(0, -suffix.length) : "";
  return isIPv4(base) ? base : "";
}

/** entryAddress is the address of the platform itself, without naming a server. */
export function entryAddress(cfg: RuntimeConfig): string {
  if (cfg.fallback) return "";
  const root = rootOf(cfg);
  if (root) return withPort(embeddedIPv4(root) || root, cfg);
  return cfg.nano ? "" : withPort(browserIPv4(), cfg);
}
