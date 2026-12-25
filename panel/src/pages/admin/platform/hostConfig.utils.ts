import { humanizeError } from "@/lib/api";
import type { AsyncState } from "@/lib/hooks";
import type { HostOverview } from "@/lib/types";

export type HostOverviewState = AsyncState<HostOverview>;
export type AccessMode = "local" | "reverse-proxy" | "cloudflare";
export const ACCESS_MODES: readonly AccessMode[] = ["local", "reverse-proxy", "cloudflare"];
export const DNS_NAME_RE = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;
export const S3_ENDPOINT_RE = /^https?:\/\/[^\s"'\\/?#]+\/*$/;
export const BUCKET_RE = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;

type HostnameIssue = "access_host_invalid" | "access_admin_host_required" | "access_admin_host_passkeys";

/** hostnameIssue names the admin copy key explaining why a hostname field blocks applying, or null when it does not. */
export function hostnameIssue(value: string, required = false): HostnameIssue | null {
  if (value === "") return required ? "access_admin_host_required" : null;
  return DNS_NAME_RE.test(value) ? null : "access_host_invalid";
}

const covers = (domain: string, host: string) => host === domain || host.endsWith(`.${domain}`);

/** consoleHosts mirrors naming.ConsoleHosts and naming.PasskeyDomain: the effective hostnames and what blocks applying them. */
export function consoleHosts(rootDomain: string, mode: AccessMode, panelHost: string, adminHost: string) {
  const panel = panelHost || (rootDomain && `console.${rootDomain}`);
  const admin = adminHost || (rootDomain && `op.console.${rootDomain}`);
  const sharesRoot = rootDomain !== "" && covers(rootDomain, panel) && covers(rootDomain, admin);
  const sharesPasskeys = !panel || !admin || covers(panel, admin) || sharesRoot;
  const adminRequired = mode !== "local" || (!rootDomain && panelHost !== "");
  const panelIssue = hostnameIssue(panelHost);
  const adminIssue = hostnameIssue(adminHost, adminRequired) ?? (sharesPasskeys ? null : "access_admin_host_passkeys");
  return { panel, admin, panelIssue, adminIssue, valid: !panelIssue && !adminIssue };
}

export function tunnelTokenValid(token: string): boolean {
  return token.length >= 20 && !/\s/.test(token);
}

export function newRootDomainValid(domain: string, rootDomain: string): boolean {
  return DNS_NAME_RE.test(domain) && domain !== rootDomain;
}

export function domainConfirmKeys(firstDomain: boolean) {
  return firstDomain
    ? { title: "admin:domain_confirm_title_first", body: "admin:domain_confirm_first", action: "admin:domain_set_first" }
    : { title: "admin:domain_confirm_title", body: "admin:domain_confirm", action: "admin:domain_set" };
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

/** consoleMove is where a change puts the admin console, or null when it stays at this page's address. */
export function consoleMove(adminHost: string, from: AccessMode, to: AccessMode, panelPort?: number): ConsoleMove | null {
  const { hostname, port: currentPort } = window.location;
  let port = currentPort;
  if (from !== to) port = to === "local" && panelPort ? String(panelPort) : "";
  if (adminHost === "" || (adminHost === hostname.toLowerCase() && port === currentPort)) return null;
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
