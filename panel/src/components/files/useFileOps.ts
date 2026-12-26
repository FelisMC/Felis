import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";
import { usePolling } from "@/lib/hooks";
import type { FileOp } from "@/lib/types";
import { MAX_OP_MISSES, OP_POLL_MS } from "./sessionUpload";

interface WatchedOp {
  op: FileOp;
  misses: number;
}

/** countMisses returns the watched ops a read left out; one missing from MAX_OP_MISSES reads in a row becomes a failed op_lost. */
function countMisses(watched: ReadonlyMap<string, WatchedOp>, listed: readonly FileOp[]): WatchedOp[] {
  const ids = new Set(listed.map((op) => op.id));
  const missing = [...watched.values()].filter((w) => !ids.has(w.op.id));
  for (const w of missing) {
    w.misses++;
    if (w.misses === MAX_OP_MISSES) w.op = { ...w.op, state: "failed", error: { code: "op_lost", message: "" } };
  }
  return missing;
}

// Poll active operations and report each observed completion once, including after revisiting the page.
export function useFileOps(server: string, enabled: boolean, live: boolean, onEnded: (op: FileOp) => void) {
  const [ops, setOps] = useState<FileOp[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set());
  const watched = useRef(new Map<string, WatchedOp>());
  const ended = useRef(onEnded);
  ended.current = onEnded;
  // Only the newest read is shown and no read starts over one in flight, so a slow answer cannot undo a newer one.
  const seq = useRef(0);
  const inFlight = useRef(false);
  // Ops the upload queue shows on its own rows are left out here.
  const ignored = useRef(new Set<string>());

  const read = useCallback(async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    const ticket = ++seq.current;
    try {
      const r = await api.listServerFileOps(server);
      if (ticket !== seq.current) return;
      const all = (r.ops ?? []).filter((op) => !ignored.current.has(op.id));
      const missing = countMisses(watched.current, all);
      setError(null);
      setOps([...missing.map((w) => w.op), ...all]);
      for (const op of all) {
        if (op.state === "running") watched.current.set(op.id, { op, misses: 0 });
        else if (watched.current.delete(op.id)) ended.current(op);
      }
      for (const w of missing) {
        if (w.misses === MAX_OP_MISSES) ended.current(w.op);
      }
    } catch (e) {
      if (ticket === seq.current) setError(e);
    } finally {
      inFlight.current = false;
    }
  }, [server]);

  // The ops and the pending read of the previous server do not count for the next one.
  useEffect(() => {
    watched.current.clear();
    seq.current++;
    inFlight.current = false;
  }, [server]);

  useEffect(() => {
    if (enabled) void read();
  }, [enabled, read]);

  const unfinished = ops.filter((op) => op.state === "running");
  // A download that is still being received blocks no other file operation, and a deletion does so only on a stopped server.
  const running = unfinished.some((op) => !op.receiving && !(live && op.op === "delete"));
  const poll = useCallback(() => void read(), [read]);
  usePolling(poll, enabled && unfinished.length > 0 ? OP_POLL_MS : null);

  /** started shows an op this page just began ahead of the next read. */
  const started = useCallback((op: FileOp) => {
    if (op.state === "running") watched.current.set(op.id, { op, misses: 0 });
    seq.current++; // a read already in flight predates it
    setOps((all) => [op, ...all.filter((o) => o.id !== op.id)]);
  }, []);

  const dismiss = useCallback((id: string) => setDismissed((s) => new Set(s).add(id)), []);
  /** ignore leaves the op id out from now on. */
  const ignore = useCallback((id: string) => {
    ignored.current.add(id);
    watched.current.delete(id);
    setOps((all) => all.filter((o) => o.id !== id));
  }, []);

  return { ops: ops.filter((op) => !dismissed.has(op.id)), running, error, refresh: poll, started, dismiss, ignore };
}
