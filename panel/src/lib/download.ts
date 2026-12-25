import { api, isTransient } from "./api";
import { wait } from "./clock";
import { MAX_ATTEMPTS, retryDelay } from "./contextUpload";
import type { ExportStatus } from "./types";

/** How often a ticket is read while its export Job gets the archive ready. */
const EXPORT_POLL_MS = 2000;

/** retryTransient repeats a read that failed for a passing reason; use it only for requests that change nothing. */
export async function retryTransient<T>(read: () => Promise<T>): Promise<T> {
  for (let failures = 1; ; failures++) {
    try {
      return await read();
    } catch (e) {
      if (!isTransient(e) || failures >= MAX_ATTEMPTS) throw e;
      await wait(retryDelay(failures));
    }
  }
}

// Tickets live 90 seconds once ready, and a pending one ends as 410 export_expired after 10 minutes.
export async function awaitExport(ticket: string, alive: () => boolean): Promise<ExportStatus | null> {
  for (;;) {
    await wait(EXPORT_POLL_MS);
    if (!alive()) return null;
    const s = await retryTransient(() => api.exportStatus(ticket));
    if (!alive()) return null;
    if (s.state !== "pending") return s;
  }
}

/** saveBlob hands a file read into memory to the browser's download manager. */
export function saveBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  saveDownload(url, filename);
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

// Use an attachment link so the browser streams worlds without buffering them in a Blob.
export function saveDownload(url: string, filename: string) {
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.rel = "noopener";
  a.hidden = true;
  document.body.appendChild(a);
  a.click();
  a.remove();
}
