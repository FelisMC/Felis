import type { SetupState } from "@/lib/api";
import { DNS_NAME_RE } from "@/pages/admin/platform/hostConfig.utils";

export type WizardStepId = "access" | "storage" | "mode" | "mail" | "auth";

export interface WizardStepDef {
  id: WizardStepId;
  required: boolean;
}

export const FULL_STEPS: WizardStepDef[] = [
  { id: "access", required: false },
  { id: "storage", required: false },
  { id: "mode", required: false },
  { id: "mail", required: false },
  { id: "auth", required: true },
];

export const NANO_STEPS: WizardStepDef[] = [
  { id: "mail", required: false },
  { id: "auth", required: true },
];

// Steps without a checkable outcome never show a tick.
export function completedSteps(state: SetupState): Partial<Record<WizardStepId, boolean>> {
  return { mail: state.mail_available, auth: !state.setup_required };
}

/** setupTextKey picks the variant of a text that names a wizard step: only the Owner has steps, and Felis-nano has other ones. */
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
  return `https://${host}/setup`;
}
