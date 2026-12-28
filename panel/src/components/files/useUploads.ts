import { useCallback, useEffect, useRef, useState } from "react";
import i18next from "i18next";
import { api, clientError, errorCode, humanizeError } from "@/lib/api";
import { MAX_ATTEMPTS, retryDelay } from "@/lib/contextUpload";
import { formatBytes } from "@/lib/format";
import type { FileOpError, ServerFileEntry } from "@/lib/types";
import { joinPath, nameTooLong, parentOf } from "./names";
import { opErrorText } from "./opText";
import { discardSession, forgetSession, sendInParts, watchOp } from "./sessionUpload";

// Keep the single-request limit aligned with fileedit.MaxUploadBytes; larger uploads use sessions.
export const ONE_REQUEST_BYTES = 64 * 1024 * 1024;

/** exists found a file already at its path and waits for replace or skip; failed stays until it is retried or dismissed. */
export type UploadState = "queued" | "uploading" | "done" | "exists" | "failed";

export interface UploadItem {
  id: number;
  file: File;
  /** The folder it lands in, fixed when it was added. */
  dir: string;
  createParents?: boolean;
  state: UploadState;
  sent: number;
  overwrite: boolean;
  error: string | null;
  /** false for a refusal sending again cannot change (a folder there). */
  retryable: boolean;
  /** How far the Job landing a file sent in parts has got, once it reports. */
  landing: { done: number; total: number } | null;
}

/** The entries of a folder by name, with whether each one is a folder. */
type FolderNames = ReadonlyMap<string, boolean>;

/** The code of an upload refused here because a folder has its name. */
const FOLDER_THERE = "upload_folder_there";

/** An op that ended failed, thrown so the queue settles it like any refusal. */
interface OpFailure {
  status: 0;
  code: string;
  message: string;
  opError: FileOpError;
}

interface Options {
  /** Runs after each upload that landed, with the folder it landed in. */
  onLanded: (dir: string) => void;
  /** Runs with the id of each op a file sent in parts is landed by. */
  onOp?: (id: string) => void;
  beforeUpload?: (path: string) => void;
  /** Runs when an upload was refused because another operation holds the world. */
  onHeld?: () => void;
  /** Holds the queue: nothing new starts while it is true. */
  hold?: boolean;
  /** Bytes free on the world volume, from the latest listing. */
  free?: number | null;
}

export function useUploads(server: string, { onLanded, onOp, beforeUpload, onHeld, hold = false, free = null }: Options) {
  const [items, setItems] = useState<UploadItem[]>([]);
  const current = useRef(items);
  current.current = items;
  const nextId = useRef(1);
  const running = useRef<number | null>(null);
  const abort = useRef<AbortController | null>(null);
  // An upload cancelled on purpose gives its session back; one stopped by leaving the page keeps it for a resume.
  const cancelled = useRef<number | null>(null);
  // The session each file sent in parts went up in, by item.
  const sessions = useRef(new Map<number, { path: string; id: string }>());
  const hooks = useRef({ onLanded, onOp, beforeUpload, onHeld });
  hooks.current = { onLanded, onOp, beforeUpload, onHeld };
  const room = useRef(free);
  room.current = free;
  // Refusals in a row because an operation holds the world or all file operation places are taken; the queue pauses after each until there are too many.
  const refusals = useRef(0);
  const [paused, setPaused] = useState(false);
  useEffect(() => {
    if (!paused) return;
    const timer = window.setTimeout(() => setPaused(false), retryDelay(refusals.current));
    return () => window.clearTimeout(timer);
  }, [paused]);
  // The folders of this batch with the names they held before it, null while unknown; a missing folder clears them, so the next attempt creates it again.
  const directories = useRef(new Map<string, FolderNames | null>());
  useEffect(() => {
    directories.current.clear();
    sessions.current.clear();
    abort.current?.abort();
    setItems([]);
  }, [server]);

  const patch = useCallback((id: number, change: Partial<UploadItem>) => {
    setItems((all) => all.map((it) => (it.id === id ? { ...it, ...change } : it)));
  }, []);
  const drop = useCallback((id: number) => {
    setItems((all) => all.filter((it) => it.id !== id));
  }, []);
  // discard gives back the session an item holds, if any.
  const discard = useCallback(
    (id: number) => {
      const s = sessions.current.get(id);
      sessions.current.delete(id);
      if (s) void discardSession(server, s.path, s.id);
    },
    [server],
  );

  // Leaving the page stops the upload in flight; the queued ones were never sent.
  useEffect(() => () => abort.current?.abort(), []);

  // sendLarge sends a file in parts and follows the op landing it to its end.
  const sendLarge = useCallback(
    async (it: UploadItem, path: string, signal: AbortSignal) => {
      const op = await sendInParts(server, path, it.file, {
        overwrite: it.overwrite,
        signal,
        onProgress: (sent) => patch(it.id, { sent }),
        onSession: (id) => sessions.current.set(it.id, { path, id }),
        beforeCommit: () => hooks.current.beforeUpload?.(path),
      });
      hooks.current.onOp?.(op.id);
      patch(it.id, { sent: it.file.size });
      const end =
        op.state === "running"
          ? await watchOp(server, op.id, {
              signal,
              onProgress: (o) => patch(it.id, { landing: { done: o.done, total: o.total } }),
            })
          : op;
      if (end.state === "failed") {
        const opError = end.error ?? { code: "job_failed", message: "" };
        const failure: OpFailure = { status: 0, code: opError.code, message: opError.message, opError };
        throw failure;
      }
      sessions.current.delete(it.id);
      forgetSession(server, path);
    },
    [server, patch],
  );

  useEffect(() => {
    if (hold || paused || running.current !== null) return;
    const next = items.find((it) => it.state === "queued");
    if (!next) return;
    running.current = next.id;
    const ctrl = new AbortController();
    abort.current = ctrl;
    patch(next.id, { state: "uploading", sent: 0, error: null, landing: null });
    const settle = () => {
      running.current = null;
      abort.current = null;
    };
    const path = joinPath(next.dir, next.file.name);
    const sending = Promise.resolve().then(async () => {
      hooks.current.beforeUpload?.(path);
      if (next.createParents) {
        const parts = next.dir.split("/");
        for (let i = 1; i <= parts.length; i++) {
          const dir = parts.slice(0, i).join("/");
          if (!dir || directories.current.has(dir)) continue;
          hooks.current.beforeUpload?.(dir);
          directories.current.set(dir, await ensureFolder(server, dir));
        }
      }
      if (next.createParents && !next.overwrite) {
        const names = directories.current.get(next.dir) ?? (await listNames(server, next.dir));
        directories.current.set(next.dir, names);
        ctrl.signal.throwIfAborted();
        const folderThere = names?.get(next.file.name);
        if (folderThere !== undefined) throw clientError(folderThere ? FOLDER_THERE : "file_exists");
      }
      hooks.current.beforeUpload?.(path);
      await (next.file.size > ONE_REQUEST_BYTES
        ? sendLarge(next, path, ctrl.signal)
        : api.uploadServerFile(server, path, next.file, next.overwrite, {
            signal: ctrl.signal,
            onProgress: (sent) => patch(next.id, { sent }),
          }));
    });
    sending.then(
      () => {
        settle();
        refusals.current = 0;
        patch(next.id, { state: "done", sent: next.file.size });
        hooks.current.onLanded(next.dir);
      },
      (e: unknown) => {
        settle();
        const held = errorCode(e) === "maintenance_in_progress";
        const full = errorCode(e) === "too_many_file_ops";
        if (held) hooks.current.onHeld?.();
        if (e instanceof DOMException && e.name === "AbortError") {
          if (cancelled.current === next.id) discard(next.id);
          cancelled.current = null;
          drop(next.id);
        } else if (errorCode(e) === "file_exists") {
          // A file sent in parts keeps its session, so replacing the existing one reuses the bytes already sent.
          patch(next.id, { state: "exists", sent: 0, landing: null });
        } else if ((held || full) && refusals.current < MAX_ATTEMPTS) {
          refusals.current += 1;
          setPaused(true);
          patch(next.id, { state: "queued", sent: 0, landing: null });
        } else {
          if (errorCode(e) === "not_found") directories.current.clear();
          patch(next.id, {
            state: "failed",
            sent: 0,
            landing: null,
            error: failureText(e),
            retryable: errorCode(e) !== FOLDER_THERE,
          });
        }
      },
    );
  }, [items, hold, paused, server, patch, drop, discard, sendLarge]);

  // Check total queued space before sending; existing names require replace or skip.
  const add = useCallback((files: readonly File[], dir: string, entries: readonly ServerFileEntry[] | null, paths?: readonly string[]) => {
    directories.current.clear();
    refusals.current = 0;
    const t = i18next.getFixedT(null, "files");
    let budget = room.current;
    const added = files.map((file, index): UploadItem => {
      const relative = paths?.[index] || file.webkitRelativePath || file.name;
      const parent = parentOf(relative);
      const base = {
        id: nextId.current++,
        file,
        dir: parent ? joinPath(dir, parent) : dir,
        createParents: parent !== "",
        sent: 0,
        overwrite: false,
        error: null,
        retryable: false,
        landing: null,
      };
      // The server would refuse it only after the bytes were sent.
      if (relative.startsWith("/") || relative.split("/").some((p) => p === ".." || p === "." || p === "" || nameTooLong(p))) {
        return { ...base, state: "failed", error: t("upload_name_too_long") };
      }
      const there = parent ? undefined : entries?.find((e) => e.name === file.name);
      if (there?.is_dir) {
        return { ...base, state: "failed", error: t("upload_folder_there") };
      }
      if (budget !== null && file.size > budget) {
        return { ...base, state: "failed", error: noRoom(file, budget), retryable: true };
      }
      if (budget !== null) budget -= file.size;
      return { ...base, state: there ? "exists" : "queued" };
    });
    setItems((all) => [...all, ...added]);
  }, []);

  // requeue sends the picked items again; one the latest listing has no room for stays failed.
  const requeue = useCallback((pick: (it: UploadItem) => boolean, change: Partial<UploadItem>) => {
    const free = room.current;
    refusals.current = 0;
    setItems((all) =>
      all.map((it) => {
        if (!pick(it)) return it;
        if (free !== null && it.file.size > free) {
          return { ...it, state: "failed", error: noRoom(it.file, free), retryable: true };
        }
        return { ...it, ...change, state: "queued", error: null };
      }),
    );
  }, []);

  const replace = useCallback((id: number) => requeue((it) => it.id === id, { overwrite: true }), [requeue]);
  const retry = useCallback((id: number) => requeue((it) => it.id === id, {}), [requeue]);
  /** remove cancels an upload in flight, or takes any other one off the list. */
  const remove = useCallback(
    (id: number) => {
      if (running.current === id) {
        cancelled.current = id;
        abort.current?.abort();
      } else {
        discard(id);
        drop(id);
      }
    },
    [drop, discard],
  );
  const replaceAll = useCallback(() => requeue((it) => it.state === "exists", { overwrite: true }), [requeue]);
  const skipAll = useCallback(() => {
    for (const it of current.current) if (it.state === "exists") discard(it.id);
    setItems((all) => all.filter((it) => it.state !== "exists"));
  }, [discard]);
  const clearDone = useCallback(() => setItems((all) => all.filter((it) => it.state !== "done")), []);

  const busy = items.some((it) => it.state === "queued" || it.state === "uploading");
  return { items, busy, add, replace, retry, remove, replaceAll, skipAll, clearDone };
}

/** ensureFolder creates dir and returns its names, which are unknown when it already existed. */
async function ensureFolder(server: string, dir: string): Promise<FolderNames | null> {
  try {
    await api.mkdirServerFolder(server, dir);
    return new Map();
  } catch (e) {
    if (errorCode(e) !== "file_exists") throw e;
    return null;
  }
}

/** listNames returns null when dir cannot be read; the server then checks the names itself. */
async function listNames(server: string, dir: string): Promise<FolderNames | null> {
  try {
    const { entries } = await api.listServerFiles(server, dir);
    return new Map((entries ?? []).map((entry) => [entry.name, entry.is_dir]));
  } catch {
    return null;
  }
}

function failureText(e: unknown): string {
  if (errorCode(e) === FOLDER_THERE) return i18next.t("files:upload_folder_there");
  const { opError } = e as Partial<OpFailure>;
  return opError ? opErrorText("upload", opError) : humanizeError(e);
}

function noRoom(file: File, free: number): string {
  return i18next.t("files:upload_no_room", { free: formatBytes(free), size: formatBytes(file.size) });
}
