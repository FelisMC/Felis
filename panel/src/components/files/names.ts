import type { ServerFileEntry } from "@/lib/types";

export function joinPath(dir: string, name: string): string {
  return dir === "" ? name : `${dir}/${name}`;
}

export function parentOf(dir: string): string {
  const i = dir.lastIndexOf("/");
  return i === -1 ? "" : dir.slice(0, i);
}

/** isWithin reports whether path is dir itself or an entry below it. */
export function isWithin(path: string, dir: string): boolean {
  return path === dir || path.startsWith(`${dir}/`);
}

/** topPaths leaves out every path that lies inside another one of the list. */
export function topPaths(paths: readonly string[]): string[] {
  return paths.filter((path) => !paths.some((other) => other !== path && isWithin(path, other)));
}

/** Must match fileedit.secretConfigPath, the file the read path refuses outright. */
export const SECRET_CONFIG_PATH = "config/paper-global.yml";

/** Files the server hands out with the proxy forwarding secret blanked. */
export const REDACTED_SECRET_PATHS = new Set(["paper.yml", "config/legacy-backup/paper.yml.old", "config/proxy-compatible-forge.toml"]);

// Renaming guarded files could bypass read protection; neither backend nor UI permits it.
const MANAGED_PATHS = new Set([SECRET_CONFIG_PATH, "config", "server.properties", "config/legacy-backup", ...REDACTED_SECRET_PATHS]);

export function isManaged(path: string): boolean {
  return MANAGED_PATHS.has(path);
}

/** canCopy is false for the file the server never hands out and for the folder that holds it. */
export function canCopy(path: string): boolean {
  return path !== SECRET_CONFIG_PATH && path !== parentOf(SECRET_CONFIG_PATH);
}

/** The longest name a Linux filesystem takes, in bytes (NAME_MAX). */
const NAME_MAX = 255;

/** One byte that is not UTF-8 in a name on the server, as the file API writes it. */
const BYTE_MARK = /\uFFFD[89a-f][0-9a-f]/g;

/** nameTooLong counts bytes, because a Mac or Windows disk allows names in characters that exceed NAME_MAX on the server. */
export function nameTooLong(name: string): boolean {
  return new TextEncoder().encode(name.replace(BYTE_MARK, "x")).length > NAME_MAX;
}

export type NameProblem = "name_required" | "name_slash" | "name_dots" | "name_too_long" | "name_taken";

// nameProblem returns null for valid names; the current entry is excluded from rename conflicts.
export function nameProblem(
  raw: string,
  entries: readonly ServerFileEntry[] | null,
  current?: string,
): NameProblem | null {
  const name = raw.trim();
  if (name === "") return "name_required";
  if (name.includes("/")) return "name_slash";
  if (name === "." || name === "..") return "name_dots";
  if (nameTooLong(name)) return "name_too_long";
  if (name !== current && entries?.some((e) => e.name === name)) return "name_taken";
  return null;
}

/** sortEntries puts folders first, then orders names numerically ("r.2.0" before "r.10.0") with case second. */
export function sortEntries(entries: readonly ServerFileEntry[]): ServerFileEntry[] {
  return [...entries].sort(
    (a, b) =>
      Number(b.is_dir) - Number(a.is_dir) ||
      a.name.localeCompare(b.name, undefined, { numeric: true }),
  );
}
