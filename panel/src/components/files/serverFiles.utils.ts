import type { TFunction } from "i18next";
import { isArchive } from "@/components/files/encoding";
import { isWithin, joinPath, parentOf, REDACTED_SECRET_PATHS, SECRET_CONFIG_PATH } from "@/components/files/names";
import { formEdits, type PropertyEdit } from "@/components/files/properties";
import { holderText } from "@/components/files/useWorldJobs";
import type { FileOp, ServerFileEntry } from "@/lib/types";

export const MAX_WRITE_BYTES = 5 * 1024 * 1024;
export const MAX_READ_BYTES = MAX_WRITE_BYTES;

export type FileTask =
  | { kind: "transfer"; op: "copy" | "move"; paths: string[]; to: string }
  | { kind: "zip"; paths: string[]; to: string }
  | { kind: "url"; url: string; path: string };

export type Naming =
  | { kind: "file" | "folder"; dir: string }
  | { kind: "rename"; dir: string; entry: ServerFileEntry };

export interface OpenFile {
  path: string;
  text: string;
  original: string;
  /** Whether the file starts with a byte order mark, which text leaves out and a save writes back. */
  bom?: boolean;
  editable: boolean;
  sha256: string;
  conflict: boolean;
  error: string | null;
  preview?: "binary" | "encoding" | "large";
  size?: number;
}

/** overwriteEdits gives the values an overwrite applies to the latest server.properties, or null when it writes the whole text. */
export function overwriteEdits(file: OpenFile): PropertyEdit[] | null {
  return file.path === "server.properties" ? formEdits(file.original, file.text) : null;
}

/** unreadableText names the strings that explain why file cannot be edited here. */
export function unreadableText(file: OpenFile, readOnly: boolean): { title: string; hint: string } {
  if (file.preview === "large") return { title: "preview_large_title", hint: "preview_large_hint" };
  if (file.preview === "encoding") return { title: "encoding_title", hint: "encoding_hint" };
  if (/\.(rar|7z)$/i.test(file.path)) return { title: "binary_title", hint: "archive_unsupported_hint" };
  return { title: "binary_title", hint: isArchive(file.path) && !readOnly ? "archive_hint" : "binary_hint" };
}

export const OP_FINISHED_KEY = {
  copy: "op_finished_copy",
  move: "op_finished_move",
  zip: "op_finished_zip",
  unzip: "op_finished_unzip",
  upload: "op_finished_upload",
  delete: "op_finished_delete",
} as const;

export function resolveWaitTitle(
  t: (key: string) => string,
  opRunning: boolean,
  downloading: boolean,
  held: Parameters<typeof holderText>[0] | null,
): string {
  if (opRunning) return t("wait_for_op");
  if (downloading) return t("wait_for_download");
  if (held !== null) return t(holderText(held));
  return t("wait_for_uploads");
}

export function downloadErrorText(
  t: TFunction,
  message?: string,
): string {
  if (message?.includes("OOMKilled")) return t("download_out_of_memory");
  return message ? t("download_failed_because", { reason: message }) : t("download_failed");
}

export function downloadSuccessKey(path: string): string {
  if (path === "server.properties") return "download_started_props";
  if (path === parentOf(SECRET_CONFIG_PATH)) return "download_started_config";
  if (REDACTED_SECRET_PATHS.has(path)) return "download_started_redacted";
  return "download_started";
}

export function namingDialogTitle(
  t: TFunction,
  naming: { kind: "file" | "folder" | "rename"; entry?: { name: string } },
): string {
  if (naming.kind === "rename" && naming.entry) return t("rename_title", { name: naming.entry.name });
  return t(naming.kind === "file" ? "new_file" : "new_folder");
}

export function downloadTooltipTitle(
  t: TFunction,
  isSecretConfig: boolean,
  isDownloading: boolean,
  changing: boolean,
  waitTitle: string,
  entry: ServerFileEntry,
): string {
  if (isSecretConfig) return t("secret_config_no_download");
  if (isDownloading) return t("download_preparing", { name: entry.name });
  if (changing) return waitTitle;
  return t(entry.is_dir ? "download_folder_item" : "download_item", { name: entry.name });
}

export function renameTooltipTitle(
  t: TFunction,
  managed: boolean,
  changing: boolean,
  waitTitle: string,
  name: string,
): string {
  if (managed) return t("managed_no_rename");
  if (changing) return waitTitle;
  return t("rename_item", { name });
}

export function taskTargets(request: FileTask): string[] {
  let targets: string[];
  if (request.kind === "transfer") {
    targets = request.paths.map((p) => joinPath(request.to, p.split("/").pop()!));
  } else {
    targets = [request.kind === "zip" ? request.to : request.path];
  }
  return request.kind === "transfer" && request.op === "move" ? [...targets, ...request.paths] : targets;
}

/** zipTargetPath adds the .zip ending the server requires; it is empty when path names no file. */
export function zipTargetPath(path: string): string {
  const target = path.trim();
  if (target === "" || target.endsWith("/")) return "";
  return /\.zip$/i.test(target) ? target : `${target}.zip`;
}

/** pasteRefused reports whether dir already holds one of the paths or lies inside one. */
export function pasteRefused(paths: readonly string[], dir: string): boolean {
  return paths.some((path) => parentOf(path) === dir || isWithin(dir, path));
}

/** urlTargetPath gives a target that names only a folder the file name of the URL; it is empty when no file name is known. */
export function urlTargetPath(path: string, url: string): string {
  const target = path.trim();
  if (target !== "" && !target.endsWith("/")) return target;
  const name = urlFileName(url.trim());
  return name === "" ? "" : target + name;
}

function urlFileName(url: string): string {
  try {
    const name = decodeURIComponent(new URL(url).pathname.split("/").pop() ?? "");
    return name.includes("/") ? "" : name;
  } catch {
    return "";
  }
}

/** conflictCount is the number of files in the way; a written file is refused without a list and counts as one. */
export function conflictCount(op: FileOp | null): number {
  if (op?.error?.code !== "file_exists") return 0;
  return op.error.conflict_count ?? op.error.conflicts?.length ?? 1;
}

/** existingTargetOp describes a download refused over an existing file in the form the conflict dialog shows. */
export function existingTargetOp(path: string): FileOp {
  return {
    id: `refused:${path}`,
    op: "upload",
    path,
    state: "failed",
    started_at: "",
    done: 0,
    total: 0,
    error: { code: "file_exists", message: "", conflicts: [path] },
  };
}
