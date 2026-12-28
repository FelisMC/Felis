import type { SetupState } from "@/lib/api";
import { DNS_NAME_RE } from "@/pages/admin/platform/hostConfig.utils";

export type WizardStepId = "auth" | "access" | "storage" | "mode" | "mail";

export interface WizardStepDef {
  id: WizardStepId;
  required: boolean;
}

export const FULL_STEPS: WizardStepDef[] = [
  { id: "auth", required: true },
  { id: "access", required: false },
  { id: "storage", required: false },
  { id: "mode", required: false },
  { id: "mail", required: false },
];

export const NANO_STEPS: WizardStepDef[] = [
  { id: "auth", required: true },
  { id: "mail", required: false },
];

const IP_HOST_RE = /^(\d+\.){3}\d+$|^\[/;

// Steps without a checkable outcome never show a tick.
export function completedSteps(state: SetupState): Partial<Record<WizardStepId, boolean>> {
  return { mail: state.mail_available, auth: !state.setup_required };
}

/** passkeyUsable reports whether this page can register a passkey: browsers refuse one at an IP address, even when the platform has a domain. */
export function passkeyUsable(state: SetupState): boolean {
  return state.passkey_available !== false && !IP_HOST_RE.test(window.location.hostname);
}

/** setupTextKey picks the variant of a text for the account and edition: only the Owner can change the domain, and Felis-nano sets it in a file. */
export function setupTextKey(key: string, role: string, nano: boolean): string {
  if (role !== "owner") return `${key}_user`;
  return nano ? `${key}_nano` : key;
}

export function safeNewAdminURL(adminHost: string, mode: string | undefined): string | null {
  const host = adminHost.trim().toLowerCase();
  const currentHost = window.location.hostname.toLowerCase();
  if (!DNS_NAME_RE.test(host) || !currentHost || host === currentHost || mode === "local") {
    return null;
  }
  return `https://${host}/`;
}
