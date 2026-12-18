export type RecordState = "loading" | "error" | "never" | "stale" | "ok";

/** recordState reads a host-written record fetch: loading, failed, absent, stale or fresh. */
export function recordState(data: { stale: boolean } | null, error: unknown, hasRecord: boolean): RecordState {
  if (!data) return error ? "error" : "loading";
  if (!hasRecord) return "never";
  return data.stale ? "stale" : "ok";
}
