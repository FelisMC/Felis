// Must match internal/naming, so the form refuses a name before the API answers 400.

// RESERVED_SERVER_NAMES mirrors the names ValidateNewServerName in internal/naming/naming.go refuses.
const RESERVED_SERVER_NAMES: readonly string[] = [
  "op-console",
  "login",
  "lobby",
  "admin",
  "panel",
  "console",
  "api",
  "felis",
  "velocity",
  "registry",
  "internal",
  "www",
];

const SERVER_NAME_RE = /^[a-z0-9-]{3,32}$/;

// MC_NAME mirrors the backend's player-name charset for inline feedback; the backend still validates it.
export const MC_NAME = /^[A-Za-z0-9_]{1,16}$/;

// DISPLAY_NAME_MAX mirrors naming.MaxDisplayName; the input counts UTF-16 units, so it may stop early but never late.
export const DISPLAY_NAME_MAX = 64;

export type ServerNameIssue = "shape" | "reserved";

export function serverNameIssue(name: string): ServerNameIssue | null {
  if (!SERVER_NAME_RE.test(name) || name.startsWith("-") || name.endsWith("-")) return "shape";
  if (RESERVED_SERVER_NAMES.includes(name) || name.startsWith("felis-") || name.endsWith("-hl")) return "reserved";
  return null;
}

/** deriveServerSlug is empty when the display name gives no name the server would accept. */
export function deriveServerSlug(displayName: string): string {
  const slug = displayName
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32)
    .replace(/-+$/g, "");
  return serverNameIssue(slug) === null ? slug : "";
}
