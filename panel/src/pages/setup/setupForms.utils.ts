import { useAsync } from "@/lib/hooks";
import type { HostOverview, MailSettings, PlatformFeaturesSettings } from "@/lib/types";

export type OverviewQuery = ReturnType<typeof useAsync<HostOverview>>;
export type AccessMode = "local" | "reverse-proxy" | "cloudflare";
export type StorageMode = "local" | "s3";

export const HOST_PATTERN =
  /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,63}$/;
export const BUCKET_PATTERN = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;
export const S3_URL_PATTERN = /^https?:\/\/[^\s"'\\]+$/i;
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

export function sharesPasskeyOrigin(panel: string, admin: string): boolean {
  if (!admin) return true;
  if (!panel) return false;
  return admin === panel || admin.endsWith(`.${panel}`);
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
