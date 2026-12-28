import type { MailSettings, MailSettingsRequest } from "@/lib/types";

type MailPort = MailSettingsRequest["port"];

/** The ports the server accepts from the panel; a relay configured on the host may use another one. */
export const MAIL_PORTS: readonly MailPort[] = [587, 465, 25, 2525];
const MAX_PER_HOUR = 100000;

export interface MailDraft {
  host: string;
  port: number;
  from: string;
  username: string;
  password: string;
  requireTLS: boolean;
  maxPerHour: string;
}

export const EMPTY_MAIL_DRAFT: MailDraft = {
  host: "",
  port: 587,
  from: "",
  username: "",
  password: "",
  requireTLS: true,
  maxPerHour: "",
};

export function mailDraftOf(saved: MailSettings): MailDraft {
  return {
    host: saved.host,
    port: saved.port || EMPTY_MAIL_DRAFT.port,
    from: saved.from,
    username: saved.username,
    password: "",
    requireTLS: saved.source === "none" || saved.require_tls,
    maxPerHour: saved.max_per_hour ? String(saved.max_per_hour) : "",
  };
}

export function mailRequestOf(draft: MailDraft, revision: string): MailSettingsRequest {
  return {
    host: draft.host.trim(),
    port: draft.port as MailPort,
    from: draft.from.trim(),
    username: draft.username.trim(),
    ...(draft.password && { password: draft.password }),
    require_tls: draft.requireTLS,
    max_per_hour: Number(draft.maxPerHour),
    revision,
  };
}

export function mailPortValid(draft: MailDraft): boolean {
  return MAIL_PORTS.some((port) => port === draft.port);
}

export function mailFromValid(draft: MailDraft): boolean {
  return /^[^\s@]+@[^\s@]+$/.test(draft.from.trim());
}

export function mailCapValid(draft: MailDraft): boolean {
  return draft.maxPerHour === "" || (/^\d+$/.test(draft.maxPerHour) && Number(draft.maxPerHour) <= MAX_PER_HOUR);
}

/** The server reuses the saved password only for the same host, port and user name. */
export function mailPasswordDue(draft: MailDraft, saved: MailSettings | null): boolean {
  const username = draft.username.trim();
  if (!saved?.password_set || !username || draft.password) return false;
  return draft.host.trim() !== saved.host || draft.port !== saved.port || username !== saved.username;
}

export function mailDraftValid(draft: MailDraft, saved: MailSettings | null): boolean {
  const complete = draft.host.trim() !== "" && mailPortValid(draft) && mailFromValid(draft) && mailCapValid(draft);
  return complete && !mailPasswordDue(draft, saved);
}
