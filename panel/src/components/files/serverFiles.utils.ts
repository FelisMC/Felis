import { joinPath, parentOf, SECRET_CONFIG_PATH } from "@/components/files/names";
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
  editable: boolean;
  sha256: string;
  conflict: boolean;
  error: string | null;
  preview?: "binary" | "large";
  size?: number;
}

export interface FileMessage {
  kind: "success" | "error";
  text: string;
}

export const OP_FINISHED_KEY = {
  copy: "op_finished_copy",
  move: "op_finished_move",
  zip: "op_finished_zip",
  unzip: "op_finished_unzip",
  upload: "op_finished_upload",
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
  t: (key: string, opts?: Record<string, unknown>) => string,
  message?: string,
): string {
  if (message?.includes("OOMKilled")) return t("download_out_of_memory");
  return message ? t("download_failed_because", { reason: message }) : t("download_failed");
}

export function downloadSuccessKey(path: string): string {
  if (path === "server.properties") return "download_started_props";
  if (path === parentOf(SECRET_CONFIG_PATH)) return "download_started_config";
  return "download_started";
}

export function namingDialogTitle(
  t: (key: string, opts?: Record<string, unknown>) => string,
  naming: { kind: "file" | "folder" | "rename"; entry?: { name: string } },
): string {
  if (naming.kind === "rename" && naming.entry) return t("rename_title", { name: naming.entry.name });
  return t(naming.kind === "file" ? "new_file" : "new_folder");
}

export function downloadTooltipTitle(
  t: (key: string, opts?: Record<string, unknown>) => string,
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
  t: (key: string, opts?: Record<string, unknown>) => string,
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

export function conflictCount(op: FileOp | null): number {
  return op?.error?.conflict_count ?? op?.error?.conflicts?.length ?? 0;
}
