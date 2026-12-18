import { Button } from "@/components/ui/button";
import { humanizeError } from "@/lib/api";
import type { AsyncState } from "@/lib/hooks";
import type { HostOverview } from "@/lib/types";
import { cn } from "@/lib/utils";

export type HostOverviewState = AsyncState<HostOverview>;
export type AccessMode = "local" | "reverse-proxy" | "cloudflare";
export const ACCESS_MODES: readonly AccessMode[] = ["local", "reverse-proxy", "cloudflare"];
export const DNS_NAME_RE = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;
export const S3_ENDPOINT_RE = /^https?:\/\/[^\s"'\\]+$/;
export const BUCKET_RE = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;

type HostnameIssue = "access_host_invalid" | "access_admin_host_required" | "access_admin_host_passkeys";

/** hostnameIssue names the admin copy key explaining why a hostname field blocks applying, or null when it does not. */
export function hostnameIssue(value: string, required = false): HostnameIssue | null {
  if (value === "") return required ? "access_admin_host_required" : null;
  return DNS_NAME_RE.test(value) ? null : "access_host_invalid";
}

/** consoleHosts mirrors naming.ConsoleHosts and ValidateConsoleHosts: the effective hostnames and what blocks applying them. */
export function consoleHosts(rootDomain: string, mode: AccessMode, panelHost: string, adminHost: string) {
  const panel = panelHost || (rootDomain && `console.${rootDomain}`);
  const admin = adminHost || (rootDomain && `op.console.${rootDomain}`);
  // Passkeys are bound to the panel hostname, so the admin console must be that name or one under it.
  const sharesPasskeys = !panel || !admin || admin === panel || admin.endsWith(`.${panel}`);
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

/** adminHostAfterDomain mirrors naming.MovedConsoleHosts: an unset or default admin hostname follows the new root domain. */
export function adminHostAfterDomain(root: string, adminHost: string, newRoot: string): string {
  const current = adminHost || (root && `op.console.${root}`);
  return !current || current === `op.console.${root}` ? `op.console.${newRoot}` : current;
}

/** movesAdminConsole reports whether adminHost is an address other than the one this page is served from. */
export function movesAdminConsole(adminHost: string): boolean {
  return adminHost !== "" && adminHost !== window.location.hostname.toLowerCase();
}

/** consoleMovePath is the hand-off page that follows a task moving the admin console to adminHost. */
export function consoleMovePath(adminHost: string, mode: string, from: "setup" | "platform", taskId: string): string {
  return `/console-moved?${new URLSearchParams({ host: adminHost, mode, from, task: taskId })}`;
}

interface ChoiceProps<T extends string> {
  value: T;
  options: readonly T[];
  onChange: (v: T) => void;
  disabled?: boolean;
  label: string;
  describe: (v: T) => string;
}

/** Choice is a row of mutually exclusive options that read as one control. */
export function Choice<T extends string>({ value, options, onChange, disabled, label, describe }: ChoiceProps<T>) {
  return (
    <div role="radiogroup" aria-label={label} className="grid gap-2 sm:grid-cols-3">
      {options.map((o) => (
        <Button
          key={o}
          type="button"
          role="radio"
          aria-checked={value === o}
          variant="outline"
          disabled={disabled}
          className={cn(
            "h-auto justify-start whitespace-normal px-3 py-2 text-left active:scale-100",
            value === o && "border-primary/40 bg-primary/5 ring-1 ring-primary/20",
          )}
          onClick={() => onChange(o)}
        >
          {describe(o)}
        </Button>
      ))}
    </div>
  );
}

export function overviewErrorText(overview: HostOverviewState) {
  return overview.error != null ? humanizeError(overview.error) : null;
}
