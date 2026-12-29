import { humanizeError } from "@/lib/api";
import { EntryModes } from "@/lib/domain";
import type { AsyncState } from "@/lib/hooks";
import type { EntryPolicySettings, FleetServer, HostOverview } from "@/lib/types";

export type HostOverviewState = AsyncState<HostOverview>;
export type AccessMode = "local" | "reverse-proxy" | "cloudflare";
export const ACCESS_MODES: readonly AccessMode[] = ["local", "reverse-proxy", "cloudflare"];
export const DNS_NAME_RE = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+([a-z]{2,63}|xn--[a-z0-9-]{0,58}[a-z0-9])$/;
export const S3_ENDPOINT_RE = /^https?:\/\/[^\s"'\\/?#]+\/*$/;
export const BUCKET_RE = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;

type HostnameIssue = "access_host_invalid" | "access_admin_host_required" | "access_admin_host_passkeys";

/** hostnameIssue names the admin copy key explaining why a hostname field blocks applying, or null when it does not. */
export function hostnameIssue(value: string, required = false): HostnameIssue | null {
  if (value === "") return required ? "access_admin_host_required" : null;
  return DNS_NAME_RE.test(value) ? null : "access_host_invalid";
}

type SavedHosts = Pick<HostOverview["connection"], "panelHost" | "adminHost" | "passkeyDomain">;

const covers = (domain: string, host: string) => host === domain || host.endsWith(`.${domain}`);

function effectiveHosts(rootDomain: string, panelHost: string, adminHost: string) {
  return {
    panel: panelHost || (rootDomain && `console.${rootDomain}`),
    admin: adminHost || (rootDomain && `op.console.${rootDomain}`),
  };
}

/** consoleHosts mirrors naming.ConsoleHosts and naming.PasskeyDomain: the effective hostnames and what blocks applying them. */
export function consoleHosts(rootDomain: string, mode: AccessMode, panelHost: string, adminHost: string, saved?: SavedHosts) {
  const { panel, admin } = effectiveHosts(rootDomain, panelHost, adminHost);
  const before = saved && effectiveHosts(rootDomain, saved.panelHost, saved.adminHost);
  const unchanged = before?.panel === panel && before?.admin === admin;
  const coversBoth = [saved?.passkeyDomain, panel, rootDomain].some((d) => d && covers(d, panel) && covers(d, admin));
  const sharesPasskeys = unchanged || !panel || !admin || coversBoth;
  const adminRequired = mode !== "local" || (!rootDomain && panelHost !== "");
  const panelIssue = hostnameIssue(panelHost);
  const adminIssue = hostnameIssue(adminHost, adminRequired) ?? (sharesPasskeys ? null : "access_admin_host_passkeys");
  return { panel, admin, panelIssue, adminIssue, unchanged, valid: !panelIssue && !adminIssue };
}

/** tunnelTokenFrom takes the token out of a pasted cloudflared install command. */
export function tunnelTokenFrom(input: string): string {
  return /eyJ[A-Za-z0-9+/]+={0,2}/.exec(input)?.[0] ?? input.trim();
}

/** tunnelTokenValid mirrors nodecontrol.ValidateCloudflareTunnelToken. */
export function tunnelTokenValid(token: string): boolean {
  try {
    const { a, t, s } = JSON.parse(atob(token)) as Record<string, unknown>;
    return [a, t, s].every((part) => typeof part === "string" && part !== "");
  } catch {
    return false;
  }
}

/** newRootDomainValid accepts the current root domain only to repeat a change that failed. */
export function newRootDomainValid(domain: string, rootDomain: string, repeat = false): boolean {
  return DNS_NAME_RE.test(domain) && (repeat || domain !== rootDomain);
}

const ACCESS_AUD_RE = /^[A-Za-z0-9_-]{8,256}$/;
const ACCESS_TEAM_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.cloudflareaccess\.com$/;

export type AccessAppState = "on" | "off" | "invalid";

export function accessAppState(aud: string, team: string): AccessAppState {
  if (aud === "" && team === "") return "off";
  return ACCESS_AUD_RE.test(aud) && ACCESS_TEAM_RE.test(team) ? "on" : "invalid";
}

export const PROXY_RE = /^[0-9A-Fa-f:.]+(\/\d{1,3})?$/;

export const proxyEntries = (text: string) => text.split(/[\s,]+/).filter(Boolean);

export function domainConfirmKeys(firstDomain: boolean) {
  return firstDomain
    ? { title: "admin:domain_confirm_title_first", body: "admin:domain_confirm_first", action: "admin:domain_set_first" }
    : { title: "admin:domain_confirm_title", body: "admin:domain_confirm", action: "admin:domain_set" };
}

/** defaultServerChoice is null unless a root domain leaves players who name no server without a destination. */
export function defaultServerChoice(policy: EntryPolicySettings, fleet: FleetServer[]) {
  const live = fleet.filter((s) => !s.system && !s.retiring);
  if (policy.mode !== EntryModes.Domain || policy.useLobby || policy.defaultServer || live.length < 2) return null;
  const servers = live.filter((s) => s.name !== policy.fallbackServer);
  return { servers, current: servers.find((s) => s.name === policy.automaticServer)?.name ?? "" };
}

/** adminHostForMode offers the tunnel an admin hostname one level under the domain, which Cloudflare's free certificate covers, and takes it back when another method is chosen. */
export function adminHostForMode(
  root: string,
  saved: { mode: AccessMode; adminHost: string },
  next: AccessMode,
  adminHost: string,
): string {
  if (!root || saved.mode === "cloudflare") return adminHost;
  const tunnelHost = `op-console.${root}`;
  if (next !== "cloudflare") return adminHost === tunnelHost ? saved.adminHost : adminHost;
  return adminHost === "" || adminHost === `op.console.${root}` ? tunnelHost : adminHost;
}

/** adminHostAfterDomain mirrors naming.MovedConsoleHosts: an unset or default admin hostname follows the new root domain. */
export function adminHostAfterDomain(root: string, adminHost: string, newRoot: string): string {
  if (root && adminHost === `op-console.${root}`) return `op-console.${newRoot}`;
  const current = adminHost || (root && `op.console.${root}`);
  return !current || current === `op.console.${root}` ? `op.console.${newRoot}` : current;
}

export interface ConsoleMove {
  address: string;
  /** The port the firewall must admit first; empty when it is already in use. */
  opensPort: string;
  /** The change ends this page's address before the new one is served. */
  closesAddress: boolean;
}

const IP_DOMAIN_SUFFIXES = [".nip.io", ".sslip.io"];

/** domainRecordNames lists the names that need an A record once newRoot is set; a tunnel publishes the console names itself, and nip.io names need none. */
export function domainRecordNames(newRoot: string, root: string, saved: Pick<SavedHosts, "panelHost" | "adminHost">, mode: AccessMode): string[] {
  if (IP_DOMAIN_SUFFIXES.some((suffix) => newRoot.endsWith(suffix))) return [];
  const game = [newRoot, `*.${newRoot}`];
  if (mode === "cloudflare") return game;
  const panelStays = saved.panelHost !== "" && saved.panelHost !== `console.${root}`;
  return [...new Set([...game, panelStays ? saved.panelHost : `console.${newRoot}`, adminHostAfterDomain(root, saved.adminHost, newRoot)])];
}

/** consoleMove is where a change to rootDomain and adminHost puts the admin console, or null when it stays at this page's address. */
export function consoleMove(adminHost: string, from: AccessMode, to: AccessMode, panelPort?: number, rootDomain = ""): ConsoleMove | null {
  const { hostname, port: currentPort } = window.location;
  let port = currentPort;
  if (from !== to) port = to === "local" && panelPort ? String(panelPort) : "";
  const servedByIP = from === to && IP_DOMAIN_SUFFIXES.some((suffix) => rootDomain === hostname + suffix);
  const servedHere = servedByIP || adminHost === hostname.toLowerCase();
  if (adminHost === "" || (servedHere && port === currentPort)) return null;
  return {
    address: port ? `${adminHost}:${port}` : adminHost,
    opensPort: to === "local" && port !== currentPort ? port : "",
    closesAddress: from !== to && (from === "cloudflare" || to === "cloudflare"),
  };
}

/** consoleMovePath is the hand-off page that follows a task moving the admin console to address. */
export function consoleMovePath(address: string, from: "setup" | "platform", taskId: string): string {
  return `/console-moved?${new URLSearchParams({ host: address, from, task: taskId })}`;
}

export function overviewErrorText(overview: HostOverviewState) {
  return overview.error != null ? humanizeError(overview.error) : null;
}
