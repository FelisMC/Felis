import { api } from "./api";
import { wait } from "./clock";
import type { ApiError } from "./types";

// Split contexts below proxy body limits and resume from the server's staged offset after transient failures.

export interface UploadContextOptions {
  /** Reports the bytes sent so far, including the part in flight, and as stored the bytes the server confirmed. */
  onProgress?: (sent: number, total: number, stored: number) => void;
  /** Cancels the upload; the staged parts stay for a later resume. */
  signal?: AbortSignal;
  // Resume only when staged parts match this file's prefix; otherwise discard the earlier upload.
  resume?: boolean;
}

/** Consecutive failed attempts before an upload gives up; their pauses add up to at least a minute, enough for a restart of k3s. */
export const MAX_ATTEMPTS = 8;
/** Checks while the server finishes storing a large context (about an hour). */
const MAX_COMPLETE_WAITS = 240;

// Retry transport, upstream, platform, storage, digest, and recoverable upload-state errors.
export function isTransient(e: unknown): boolean {
  const err = e as Partial<ApiError> | null;
  if (!err || typeof err.code !== "string") return false;
  return (
    err.code === "network_error" ||
    err.code === "request_timeout" ||
    err.code === "request_outcome_unknown" ||
    err.code === "upstream_unavailable" ||
    err.code === "platform_unavailable" ||
    err.code === "auth_unavailable" ||
    err.code === "uploads_store_unavailable" ||
    err.code === "upload_busy" ||
    err.code === "digest_mismatch" ||
    err.code === "upload_offset_mismatch"
  );
}

/** retryDelay is the pause before attempt n+1: 1s, 2s, 4s, 8s, then 15s; a longer Retry-After of e counts up to 15s. */
export function retryDelay(n: number, e?: unknown): number {
  const asked = (e as Partial<ApiError> | null | undefined)?.retry_after ?? 0;
  return Math.min(1000 * Math.max(2 ** (n - 1), asked), 15000);
}

export async function uploadContext(id: string, file: Blob, opts: UploadContextOptions = {}): Promise<void> {
  const { onProgress, signal } = opts;
  const total = file.size;

  // offset is where the next part starts; null means "ask the server first".
  let offset: number | null = null;
  let partMax = 0;
  let fresh = !opts.resume;
  let failures = 0;
  for (;;) {
    try {
      if (offset === null) {
        const at = await api.getContextUpload(id);
        partMax = at.part_max_bytes;
        // More staged than this file holds cannot be a prefix of it.
        offset = fresh || at.received > total ? 0 : at.received;
        onProgress?.(offset, total, offset);
      }
      if (offset < total || offset === 0) {
        const start = offset;
        const part = file.slice(start, Math.min(start + partMax, total));
        const at = await api.putContextPart(id, start, part, {
          signal,
          onProgress: (sent) => onProgress?.(start + sent, total, start),
        });
        offset = at.received;
        fresh = false;
        failures = 0;
        onProgress?.(offset, total, offset);
      }
      if (offset >= total) break;
    } catch (e) {
      // A pause (AbortError) is not transient, so it ends the upload here.
      if (!isTransient(e) || ++failures >= MAX_ATTEMPTS) throw e;
      await wait(retryDelay(failures, e), signal);
      offset = null;
    }
  }
  await complete(id, total, signal);
}

// Completion may outlive the edge timeout, so ask what the server holds before trying again.
async function complete(id: string, total: number, signal?: AbortSignal): Promise<void> {
  let lastErr: unknown;
  for (let waits = 0; waits <= MAX_COMPLETE_WAITS; waits++) {
    if (waits > 0) {
      await wait(retryDelay(waits, lastErr), signal);
      try {
        const at = await api.getContextUpload(id);
        if (at.received < total) {
          if (at.received === 0 && at.stored) return;
          throw lastErr;
        }
      } catch (e) {
        if (e === lastErr || !isTransient(e)) throw e;
        continue;
      }
    }
    try {
      await api.completeContextUpload(id);
      return;
    } catch (e) {
      // An attempt that lost its answer still holds the cooldown.
      if (!isTransient(e) && (e as Partial<ApiError>).code !== "submission_cooldown") throw e;
      lastErr = e;
    }
  }
  throw lastErr;
}
