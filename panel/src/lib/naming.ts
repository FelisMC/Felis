// Keep server-name validation aligned with internal/naming.
// The create form checks it as the person types, so a name the API would refuse with 400 never reaches it.

// RESERVED_SERVER_NAMES mirrors `reserved` in internal/naming/naming.go.
export const RESERVED_SERVER_NAMES: readonly string[] = [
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

// DISPLAY_NAME_MAX mirrors naming.MaxDisplayName. The input counts UTF-16 units, so an
// emoji takes two of them there: the box may stop a little early, never late.
export const DISPLAY_NAME_MAX = 64;

export type ServerNameIssue = "shape" | "reserved";

export function serverNameIssue(name: string): ServerNameIssue | null {
  if (!SERVER_NAME_RE.test(name) || name.startsWith("-") || name.endsWith("-")) return "shape";
  if (RESERVED_SERVER_NAMES.includes(name) || name.endsWith("-hl")) return "reserved";
  return null;
}

export function deriveServerSlug(displayName: string): string {
  return displayName
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32)
    .replace(/-+$/g, "");
}
