import { api, clientError, errorCode } from "@/lib/api";
import { sha256Of } from "@/lib/digest";
import { wait } from "@/lib/clock";
import { MAX_ATTEMPTS, isTransient, retryDelay } from "@/lib/contextUpload";
import type { FileOp, FileUploadSession } from "@/lib/types";

// Remember per-path upload sessions; resume matching files from digest-verified staged offsets.

export const OP_POLL_MS = 2000;
export const MAX_OP_MISSES = 5; // missed reads of the ops list before an op counts as lost
const STALE_SESSION_MS = 5 * 60 * 1000; // idle time before a remembered session may be given back; younger ones may still be sending

const GIVEN_UP = 0; // `touched` of a cancelled session the server may still hold

const KEY_PREFIX = "felis-file-upload:";

interface Remembered {
  server: string;
  path: string;
  id: string;
  size: number;
  modified: number;
  touched: number;
}

// Storage can be missing or refuse (private window).
function storage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

const keyOf = (server: string, path: string) => `${KEY_PREFIX}${server}:${path}`;

function remember(r: Remembered) {
  try {
    storage()?.setItem(keyOf(r.server, r.path), JSON.stringify(r));
  } catch {
    /* not remembered */
  }
}

function recalled(server: string, path: string, file: File): Remembered | null {
  try {
    const raw = storage()?.getItem(keyOf(server, path));
    const r = raw ? (JSON.parse(raw) as Remembered) : null;
    return r && r.id && r.touched !== GIVEN_UP && r.size === file.size && r.modified === file.lastModified ? r : null;
  } catch {
    return null;
  }
}

function rememberedAll(): Remembered[] {
  const s = storage();
  const out: Remembered[] = [];
  try {
    for (let i = 0; s && i < s.length; i++) {
      const k = s.key(i);
      if (!k?.startsWith(KEY_PREFIX)) continue;
      const r = JSON.parse(s.getItem(k) ?? "null") as Remembered | null;
      if (r?.id && r.server && typeof r.path === "string") out.push(r);
    }
  } catch {
    /* keep what was read */
  }
  return out;
}

export function forgetSession(server: string, path: string) {
  try {
    storage()?.removeItem(keyOf(server, path));
  } catch {
    /* nothing to forget */
  }
}

const sessionGone = new Set(["upload_not_found", "not_found"]);

// Cancels a session and forgets it once the server no longer holds it.
async function dropSession(server: string, path: string, id: string) {
  try {
    await api.deleteServerFileUpload(server, id);
  } catch (e) {
    if (!sessionGone.has(errorCode(e) ?? "")) throw e;
  }
  // A newer upload to the same path may have replaced the note.
  if (rememberedAll().some((r) => r.id === id)) forgetSession(server, path);
}

/** Cancels a session; one that could not be cancelled stays remembered as given up, so its place is returned when it is needed. */
export async function discardSession(server: string, path: string, id: string) {
  const held = rememberedAll().find((r) => r.id === id);
  if (held) remember({ ...held, touched: GIVEN_UP });
  for (let n = 1; n <= 3; n++) {
    try {
      await dropSession(server, path, id);
      return;
    } catch (e) {
      if (!isTransient(e)) return;
      await wait(retryDelay(n, e));
    }
  }
}

// Cancels remembered sessions that have not sent a part lately; reports whether any place was returned.
async function dropStale(): Promise<boolean> {
  let freed = false;
  for (const r of rememberedAll()) {
    if (Date.now() - r.touched < STALE_SESSION_MS) continue;
    try {
      await dropSession(r.server, r.path, r.id);
      freed = true;
    } catch {
      /* still remembered for the next try */
    }
  }
  return freed;
}

export interface SendOptions {
  overwrite: boolean;
  /** Bytes the server holds plus the part in flight. */
  onProgress?: (sent: number) => void;
  onSession?: (id: string) => void;
  beforeCommit?: () => void;
  /** Stops sending; the session stays remembered for a later resume. */
  signal?: AbortSignal;
}

export async function sendInParts(server: string, path: string, file: File, opts: SendOptions): Promise<FileOp> {
  const { signal, onProgress } = opts;
  const size = file.size;

  let id: string | null = recalled(server, path, file)?.id ?? null;
  // null means "ask the server first"
  let offset: number | null = null;
  let partMax = 0;
  let failures = 0;
  // Bytes at the head of the session known to be the file's own (sent, or held parts hashed again).
  let known = 0;
  for (;;) {
    try {
      if (offset === null) {
        const at = await standing(server, path, file, id);
        id = at.id;
        opts.onSession?.(id);
        if (!(await holdsTheFile(file, at, known, onProgress, signal))) {
          await discardSession(server, path, at.id);
          id = null;
          continue;
        }
        known = at.received;
        partMax = at.part_max_bytes;
        offset = at.received;
        onProgress?.(offset);
      }
      if (offset >= size) break;
      const start = offset;
      const part = file.slice(start, Math.min(start + partMax, size));
      const at = await api.putServerFileUploadPart(server, id!, start, part, {
        signal,
        onProgress: (sent) => onProgress?.(start + sent),
      });
      offset = at.received;
      known = at.received;
      failures = 0;
      remember({ server, path, id: id!, size, modified: file.lastModified, touched: Date.now() });
      onProgress?.(offset);
    } catch (e) {
      // upload_not_found (server restarted or session idle): begin a new session on the next pass.
      if (errorCode(e) === "upload_not_found") {
        id = null;
      } else if (!isTransient(e)) {
        throw e;
      }
      if (++failures >= MAX_ATTEMPTS) throw e;
      await wait(retryDelay(failures, e), signal);
      offset = null;
    }
  }
  opts.beforeCommit?.();
  return commit(server, id!, opts.overwrite, signal);
}

// Four sessions per account is the server's bound; on too_many_uploads this browser's stale sessions are given back first.
async function standing(server: string, path: string, file: File, id: string | null): Promise<FileUploadSession> {
  if (id) {
    try {
      const at = await api.getServerFileUpload(server, id);
      if (at.path === path && at.size === file.size) return at;
    } catch (e) {
      if (errorCode(e) !== "upload_not_found") throw e;
    }
  }
  let at: FileUploadSession;
  try {
    at = await api.beginServerFileUpload(server, path, file.size);
  } catch (e) {
    const errCode = errorCode(e);
    if ((errCode !== "too_many_uploads" && errCode !== "upload_quota_exceeded") || !(await dropStale())) {
      throw e;
    }
    at = await api.beginServerFileUpload(server, path, file.size);
  }
  remember({ server, path, id: at.id, size: file.size, modified: file.lastModified, touched: Date.now() });
  return at;
}

// Hashes the session's held parts past `known` against the same ranges of file; true when all match.
async function holdsTheFile(
  file: File,
  at: FileUploadSession,
  known: number,
  onProgress?: (sent: number) => void,
  signal?: AbortSignal,
): Promise<boolean> {
  let start = 0;
  for (const part of at.parts) {
    const end = start + part.size;
    if (end > known) {
      if (signal?.aborted) throw new DOMException("The upload was cancelled", "AbortError");
      if ((await sha256Of(file.slice(start, end))).hex !== part.sha256) return false;
      onProgress?.(end);
    }
    start = end;
  }
  return start === at.received;
}

// The server answers a repeated commit with the operation the first one started.
async function commit(server: string, id: string, overwrite: boolean, signal?: AbortSignal): Promise<FileOp> {
  for (let failures = 1; ; failures++) {
    try {
      return (await api.commitServerFileUpload(server, id, overwrite)).op;
    } catch (e) {
      if (!isTransient(e) || failures >= MAX_ATTEMPTS) throw e;
      await wait(retryDelay(failures, e), signal);
    }
  }
}

export interface WatchOptions {
  signal?: AbortSignal;
  onProgress?: (op: FileOp) => void;
}

/** An op missing from MAX_OP_MISSES reads in a row is reported as op_lost. */
export async function watchOp(server: string, id: string, opts: WatchOptions = {}): Promise<FileOp> {
  let failures = 0;
  let misses = 0;
  let pause = OP_POLL_MS;
  for (;;) {
    await wait(pause, opts.signal);
    let ops: FileOp[];
    try {
      ops = (await api.listServerFileOps(server)).ops;
      failures = 0;
      pause = OP_POLL_MS;
    } catch (e) {
      if (!isTransient(e) || ++failures >= MAX_ATTEMPTS) throw e;
      pause = retryDelay(failures, e);
      continue;
    }
    const op = ops.find((o) => o.id === id);
    if (!op) {
      if (++misses >= MAX_OP_MISSES) throw clientError("op_lost");
      continue;
    }
    misses = 0;
    if (op.state !== "running") return op;
    opts.onProgress?.(op);
  }
}
