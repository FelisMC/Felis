import type { SoftwareRequest, SoftwareType } from "@/lib/types";

/** jarPathValid mirrors software.ValidateJarPath: a relative .jar path inside the server directory and outside .felis. */
export function jarPathValid(p: string): boolean {
  if (!p || p.length > 255 || p.startsWith("/") || p.includes("\\") || !p.toLowerCase().endsWith(".jar")) return false;
  const parts = p.split("/");
  return parts.every((s) => s !== "" && s !== "." && s !== "..") && parts[0] !== ".felis";
}

/** The order the platform offers server software in (internal/software Types). */
export const SOFTWARE_TYPES: SoftwareType[] = ["paper", "purpur", "fabric", "quilt", "forge", "neoforge", "vanilla", "custom"];

/** Types that pick a build (Paper, Purpur) or a loader version on top of the game version. */
export const WITH_BUILDS: SoftwareType[] = ["paper", "purpur", "fabric", "quilt", "forge", "neoforge"];
export const LOADERS: SoftwareType[] = ["fabric", "quilt", "forge", "neoforge"];
export const RUNTIMES = [8, 17, 21, 25] as const;
export type Runtime = (typeof RUNTIMES)[number];

export interface SoftwareChoice {
  type: SoftwareType | "";
  minecraftVersion: string;
  build: string;
  java: Runtime | 0;
  jar: string;
}

export const EMPTY_SOFTWARE: SoftwareChoice = { type: "", minecraftVersion: "", build: "", java: 0, jar: "" };

/** releaseBefore reports whether version is a release earlier than Minecraft 1.minor.patch. */
export function releaseBefore(version: string, minor: number, patch: number): boolean {
  const [major, itsMinor, itsPatch = 0] = version.split(".").map(Number);
  return major === 1 && (itsMinor < minor || (itsMinor === minor && itsPatch < patch));
}

/** forgeClientsBlocked reports whether Forge clients with mods cannot join this version through the proxy. */
export function forgeClientsBlocked(type: SoftwareType | "", version = ""): boolean {
  return type === "forge" && releaseBefore(version, 20, 2);
}

/** softwareReady reports whether a choice names everything a request needs. */
export function softwareReady(c: SoftwareChoice): boolean {
  if (!c.type) return false;
  if (c.type === "custom") return jarPathValid(c.jar.trim()) && c.java !== 0;
  return !!c.minecraftVersion && (!WITH_BUILDS.includes(c.type) || !!c.build) && c.java !== 0;
}

/** softwareRequest turns a ready choice into the request body. */
export function softwareRequest(c: SoftwareChoice): SoftwareRequest {
  const type = c.type as SoftwareType;
  if (type === "custom") return { type, jar: c.jar.trim(), java: c.java as Runtime };
  return { type, minecraftVersion: c.minecraftVersion, build: c.build || undefined, java: c.java as Runtime };
}
