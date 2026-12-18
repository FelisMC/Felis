import type { MailSettings, PlatformFeaturesSettings } from "@/lib/types";

export type StorageMode = "local" | "s3";

export const PORTS = [587, 465, 25, 2525] as const;
export type Port = (typeof PORTS)[number];

export const INITIAL_FEATURES: PlatformFeaturesSettings = {
  mode: "team",
  useLobby: false,
  lobbyAvailable: false,
  customImages: false,
  allowSubmissions: false,
  requireAccountLink: false,
  revision: "",
};

export interface MailDraft {
  host: string;
  port: Port;
  from: string;
  username: string;
  password: string;
  requireTLS: boolean;
  maxPerHour: string;
}

export function mailDraftOf(s: MailSettings): MailDraft {
  return {
    host: s.host,
    port: (PORTS as readonly number[]).includes(s.port) ? (s.port as Port) : 587,
    from: s.from,
    username: s.username,
    password: "",
    requireTLS: s.source === "none" ? true : s.require_tls,
    maxPerHour: s.max_per_hour ? String(s.max_per_hour) : "",
  };
}
