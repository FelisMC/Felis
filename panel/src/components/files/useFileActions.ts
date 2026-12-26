import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useToast } from "@/components/Toaster";
import { deleteInTurn } from "@/components/files/deleteInTurn";
import { droppedFiles } from "@/components/files/folderUpload";
import { isWithin, joinPath, topPaths } from "@/components/files/names";
import { opErrorText } from "@/components/files/opText";
import { useFileOps } from "@/components/files/useFileOps";
import { useUploads } from "@/components/files/useUploads";
import type { useFileWorldConfirmation } from "@/components/files/useFileWorldConfirmation";
import { useWorldJobs } from "@/components/files/useWorldJobs";
import { api, errorCode, humanizeError } from "@/lib/api";
import { awaitExport, saveDownload } from "@/lib/download";
import { useUnsavedGuard, type ActionMessage } from "@/lib/hooks";
import type { FileOp, ServerFileEntry } from "@/lib/types";
import {
  downloadErrorText,
  downloadSuccessKey,
  existingTargetOp,
  OP_FINISHED_KEY,
  resolveWaitTitle,
  taskTargets,
  type FileTask,
} from "./serverFiles.utils";

export type DownloadTarget = Pick<ServerFileEntry, "name" | "is_dir">;

export function useFileActions({
  name,
  dir,
  owned,
  accessible,
  live,
  entries,
  free,
  checked,
  setChecked,
  setMsg,
  load,
  refresh,
  world,
  clearFolderCache,
}: {
  name: string;
  dir: string;
  owned: boolean;
  accessible: boolean;
  live: boolean;
  entries: ServerFileEntry[] | null;
  free: number | null;
  checked: ReadonlySet<string>;
  setChecked: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>;
  setMsg: (msg: ActionMessage | null) => void;
  load: (p: string, cached?: boolean) => Promise<void>;
  refresh: () => void;
  world: ReturnType<typeof useFileWorldConfirmation>;
  clearFolderCache: () => void;
}) {
  const { t } = useTranslation("files");
  const toast = useToast();
  const { requireConfirmation: requireWorldConfirmation, guard: guardWorld, reload: reloadWorlds } = world;

  const [clipboard, setClipboard] = useState<{ op: "copy" | "move"; paths: string[] } | null>(null);
  const startedHere = useRef(new Set<string>());
  const taskRequests = useRef(new Map<string, FileTask>());
  const [conflicts, setConflicts] = useState<FileOp | null>(null);
  const [conflictsOpen, setConflictsOpen] = useState(false);
  const [downloading, setDownloading] = useState<string | null>(null);
  const [unzipping, setUnzipping] = useState<string | null>(null);
  const [startingTask, setStartingTask] = useState(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  function showConflicts(op: FileOp) {
    setConflicts(op);
    setConflictsOpen(true);
  }

  function opEnded(op: FileOp) {
    if (op.state === "succeeded") {
      const request = taskRequests.current.get(op.id);
      if (request?.kind === "transfer" && request.op === "move") setClipboard(null);
      refresh();
      reloadWorlds();
      toast.success(t(OP_FINISHED_KEY[op.op]));
    } else if (op.error?.code === "file_exists" && startedHere.current.has(op.id)) {
      showConflicts(op);
    } else if (op.error?.code !== "download_cancelled" && op.error?.code !== "file_op_cancelled") {
      if (op.op === "delete") refresh();
      toast.error(opErrorText(op.op, op.error ?? { code: "job_failed", message: "" }));
    }
  }

  const fileOps = useFileOps(name, owned && accessible, live, opEnded);
  const worldJobs = useWorldJobs(name, owned && accessible, refresh);
  const held = worldJobs.holder;
  useEffect(() => {
    if (held !== null) clearFolderCache();
  }, [held, clearFolderCache]);

  const landedCount = useRef(0);
  const uploads = useUploads(name, {
    onLanded: () => {
      landedCount.current += 1;
    },
    onOp: fileOps.ignore,
    beforeUpload: (path) => requireWorldConfirmation([path]),
    onHeld: () => {
      worldJobs.refresh();
      fileOps.refresh();
    },
    hold: fileOps.running || downloading !== null || unzipping !== null || startingTask || held !== null,
    free,
  });

  const changing = uploads.busy || fileOps.running || downloading !== null || unzipping !== null || startingTask || held !== null;
  const waitTitle = resolveWaitTitle(t, fileOps.running || unzipping !== null, downloading !== null, held);

  useEffect(() => {
    if (uploads.busy || landedCount.current === 0) return;
    const count = landedCount.current;
    landedCount.current = 0;
    refresh();
    reloadWorlds();
    toast.success(t("upload_batch_done", { count }));
  }, [uploads.busy, refresh, reloadWorlds, t, toast]);
  useUnsavedGuard(uploads.busy, "upload");

  // Claim file drops across the page so stray browser drops never open a tab and abort the queue.
  useEffect(() => {
    const refuse = (e: DragEvent) => {
      if (e.defaultPrevented || !e.dataTransfer?.types.includes("Files")) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "none";
    };
    window.addEventListener("dragover", refuse);
    window.addEventListener("drop", refuse);
    return () => {
      window.removeEventListener("dragover", refuse);
      window.removeEventListener("drop", refuse);
    };
  }, []);

  function addFiles(files: readonly File[], paths?: readonly string[]) {
    if (files.length === 0) return;
    const targets = files.map((file, index) => joinPath(dir, paths?.[index] || file.webkitRelativePath || file.name));
    if (!guardWorld(targets, () => addFiles(files, paths))) return;
    setMsg(null);
    uploads.add(files, dir, entries, paths);
  }

  async function addDropped(data: DataTransfer) {
    try {
      const { files, paths } = await droppedFiles(data);
      if (files.length === 0) setMsg({ kind: "error", text: t("drop_no_files") });
      addFiles(files, paths);
    } catch (e) {
      setMsg({ kind: "error", text: humanizeError(e) });
    }
  }

  function heldElsewhere(e: unknown) {
    if (errorCode(e) !== "maintenance_in_progress") return;
    worldJobs.refresh();
    fileOps.refresh();
  }

  async function unzip(p: string, overwrite: boolean) {
    requireWorldConfirmation([]);
    const { op } = await api.unzipServerFile(name, p, overwrite);
    startedHere.current.add(op.id);
    fileOps.started(op);
    if (op.state !== "running") opEnded(op);
  }

  async function startUnzip(entry: ServerFileEntry) {
    const p = joinPath(dir, entry.name);
    if (!guardWorld([], () => void startUnzip(entry))) return;
    setMsg(null);
    setUnzipping(p);
    try {
      await unzip(p, false);
    } catch (e) {
      heldElsewhere(e);
      setMsg({ kind: "error", text: humanizeError(e) });
    } finally {
      setUnzipping(null);
    }
  }

  async function runTask(request: FileTask, overwrite = false) {
    requireWorldConfirmation(taskTargets(request));
    setStartingTask(true);
    try {
      let result: { op: FileOp };
      if (request.kind === "transfer") {
        result = await api.transferServerFiles(name, request.op, request.paths, request.to, overwrite);
      } else if (request.kind === "zip") {
        result = await api.zipServerFiles(name, request.paths, request.to, overwrite);
      } else {
        result = await api.fetchServerFile(name, request.url, request.path, overwrite);
      }
      const { op } = result;
      startedHere.current.add(op.id);
      taskRequests.current.set(op.id, request);
      fileOps.started(op);
      if (op.state !== "running") opEnded(op);
      setChecked(new Set());
    } catch (e) {
      if (overwrite || request.kind !== "url" || errorCode(e) !== "file_exists") throw e;
      const refused = existingTargetOp(request.path);
      taskRequests.current.set(refused.id, request);
      showConflicts(refused);
    } finally {
      setStartingTask(false);
    }
  }

  async function overwriteConflicts() {
    if (!conflicts) return;
    const request = taskRequests.current.get(conflicts.id);
    if (request) await runTask(request, true);
    else await unzip(conflicts.path, true);
    fileOps.dismiss(conflicts.id);
  }

  function beginTask(request: FileTask) {
    if (!guardWorld(taskTargets(request), () => beginTask(request))) return;
    setMsg(null);
    void runTask(request).catch((e) => {
      heldElsewhere(e);
      setMsg({ kind: "error", text: humanizeError(e) });
    });
  }

  async function cancelDownload(id: string) {
    setMsg(null);
    try {
      await api.cancelServerFileDownload(name, id);
    } catch (e) {
      // upload_not_found means the download has already ended, which its row shows.
      if (errorCode(e) !== "upload_not_found") setMsg({ kind: "error", text: humanizeError(e) });
    }
    fileOps.refresh();
  }

  async function deleteChecked() {
    const count = checked.size;
    let left = [...checked];
    requireWorldConfirmation(left);
    setStartingTask(true);
    try {
      for (const path of topPaths(left)) {
        requireWorldConfirmation([path]);
        try {
          await deleteInTurn(name, path, () => {
            fileOps.refresh();
            return alive.current;
          });
        } catch (e) {
          if (errorCode(e) !== "not_found") {
            heldElsewhere(e);
            throw new Error(t("batch_delete_failed", { path, reason: humanizeError(e) }));
          }
        }
        left = left.filter((p) => !isWithin(p, path));
        setChecked(new Set(left));
      }
      setMsg({ kind: "success", text: t("batch_deleted", { count }) });
    } finally {
      setStartingTask(false);
      reloadWorlds();
      fileOps.refresh();
      await load(dir);
      // Loading the folder leaves out selected search results from other folders.
      setChecked(new Set(left));
    }
  }

  function copyPaths(op: "copy" | "move", selection: string[]) {
    const paths = topPaths(selection);
    setClipboard({ op, paths });
    setMsg({ kind: "success", text: t(op === "copy" ? "copied_selection" : "cut_selection", { count: paths.length }) });
  }

  async function download(entry?: DownloadTarget) {
    const p = entry ? joinPath(dir, entry.name) : "*";
    setMsg(null);
    setDownloading(p);
    try {
      const tk = entry ? await api.downloadServerFile(name, p, entry.is_dir) : await api.downloadServerFiles(name, topPaths([...checked]));
      const s = await awaitExport(tk.ticket, () => alive.current);
      if (s === null) return;
      if (s.state === "failed") {
        setMsg({ kind: "error", text: downloadErrorText(t, s.message) });
        return;
      }
      saveDownload(await api.exportDownloadURL(tk.ticket), tk.filename);
      worldJobs.refresh();
      const note = downloadSuccessKey(p);
      setMsg({ kind: "success", text: t(note, { filename: tk.filename }) });
    } catch (e) {
      if (!alive.current) return;
      heldElsewhere(e);
      setMsg({
        kind: "error",
        text: errorCode(e) === "export_busy"
          ? t("download_busy")
          : t("download_failed_because", { reason: humanizeError(e) }),
      });
    } finally {
      if (alive.current) setDownloading(null);
    }
  }

  const activeConflictRequest = conflicts ? (taskRequests.current.get(conflicts.id) ?? null) : null;

  return {
    clipboard,
    conflicts,
    conflictsOpen,
    setConflictsOpen,
    activeConflictRequest,
    downloading,
    unzipping,
    changing,
    waitTitle,
    fileOps,
    held,
    uploads,
    showConflicts,
    addFiles,
    addDropped,
    startUnzip,
    runTask,
    overwriteConflicts,
    beginTask,
    deleteChecked,
    copyPaths,
    download,
    cancelDownload,
  };
}
