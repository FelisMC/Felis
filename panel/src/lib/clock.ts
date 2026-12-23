let offset = 0;

/** noteServerDate keeps how far the server's clock is from this browser's, from a response's Date header. */
export function noteServerDate(header: string | null): void {
  const at = header ? Date.parse(header) : NaN;
  if (!Number.isNaN(at)) offset = at - Date.now();
}

/** serverNow reads the server's clock, so timestamps the server wrote line up even when the two clocks differ. */
export function serverNow(): number {
  return Date.now() + offset;
}

/** wait pauses ms, or rejects with an AbortError as soon as signal aborts. */
export function wait(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException("The wait was cancelled", "AbortError"));
      return;
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      reject(new DOMException("The wait was cancelled", "AbortError"));
    };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}
