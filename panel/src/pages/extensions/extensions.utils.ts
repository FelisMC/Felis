import { forgeClientsBlocked, LOADERS, releaseBefore } from "@/components/software.utils";
import type { ServerExtension, ServerSoftware } from "@/lib/types";

const LOADER_LABELS: Record<string, string> = { bukkit: "Bukkit", paper: "Paper", fabric: "Fabric", quilt: "Quilt", forge: "Forge", neoforge: "NeoForge", velocity: "Velocity" };

/** The file name prefix of the mods the platform installs (internal/software ManagedPrefix). */
const MANAGED_PREFIX = "felis-managed-";

export type ExtensionFolder = "plugins" | "mods";

export function loaderNames(loaders: string[]): string {
  return [...new Set(loaders.map((loader) => LOADER_LABELS[loader] ?? loader))].join(", ");
}

/** extensionFolder is the folder this software loads files from, or undefined for vanilla, a custom jar and a server image. */
export function extensionFolder(software?: ServerSoftware): ExtensionFolder | undefined {
  if (!software) return undefined;
  if (LOADERS.includes(software.type)) return "mods";
  return software.type === "paper" || software.type === "purpur" ? "plugins" : undefined;
}

function acceptedLoaders({ type, minecraftVersion = "" }: ServerSoftware): string[] {
  if (type === "paper" || type === "purpur") return ["bukkit", "paper"];
  if (type === "quilt") return ["quilt", "fabric"];
  // Before Minecraft 1.20.5, NeoForge mods declare themselves in the same file as Forge mods.
  if (type === "neoforge" && releaseBefore(minecraftVersion, 20, 5)) return ["neoforge", "forge"];
  return [type];
}

export function declaredLoaders(entry: ServerExtension): string[] {
  return entry.metadata.flatMap((item) => item.loaders);
}

/** platformManaged reports whether the platform puts this file back at every start. */
export function platformManaged(entry: ServerExtension, software?: ServerSoftware): boolean {
  return entry.enabled && entry.kind === "mod" && entry.filename.startsWith(MANAGED_PREFIX) && extensionFolder(software) === "mods";
}

/** loadProblem is the text key for why this software normally skips an enabled file. */
export function loadProblem(entry: ServerExtension, software?: ServerSoftware) {
  const folder = extensionFolder(software);
  if (!software || !folder || !entry.enabled) return null;
  const declared = declaredLoaders(entry);
  const accepted = acceptedLoaders(software);
  if (declared.length > 0 && !declared.some((loader) => accepted.includes(loader))) return "extensions_wrong_loader";
  return entry.path.startsWith(`${folder}/`) ? null : "extensions_wrong_folder";
}

/** duplicatedNames maps a file's path to the plugin or mod that another enabled file in its folder provides too. */
export function duplicatedNames(entries: ServerExtension[]): Map<string, string> {
  const providers = new Map<string, { name: string; paths: Set<string> }>();
  for (const entry of entries) {
    if (!entry.enabled || entry.filename.startsWith(MANAGED_PREFIX)) continue;
    for (const { id, name } of entry.metadata) {
      const key = `${entry.kind}:${id}`;
      const provider = providers.get(key) ?? { name, paths: new Set<string>() };
      provider.paths.add(entry.path);
      providers.set(key, provider);
    }
  }
  const names = new Map<string, string>();
  for (const { name, paths } of providers.values()) {
    if (paths.size > 1) paths.forEach((path) => names.set(path, name));
  }
  return names;
}

/** softwareNote is the text key for what the owner should know about plugins and mods on this software. */
export function softwareNote(software?: ServerSoftware) {
  if (!software) return null;
  if (software.type === "vanilla") return "extensions_vanilla";
  if (forgeClientsBlocked(software.type, software.minecraftVersion)) return "software_forge_modded_clients";
  return LOADERS.includes(software.type) ? "extensions_client_mods" : null;
}
