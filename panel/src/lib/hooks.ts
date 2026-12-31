import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type Dispatch,
  type SetStateAction,
} from "react";
import i18next from "i18next";
import { errorCode } from "./api";
import { currentConfig, loadConfig, subscribeConfig, type RuntimeConfig } from "./config";
import { humanizeError } from "./errorMessages";
import { rebase } from "./rebase";

/** useConfig returns null until the config is loaded; loadConfig never rejects. */
export function useConfig(): RuntimeConfig | null {
  useEffect(() => {
    void loadConfig();
  }, []);
  return useSyncExternalStore(subscribeConfig, currentConfig);
}

export interface AsyncState<T> {
  data: T | null;
  error: unknown;
  loading: boolean;
  updatedAt: number | null;
  /** Re-run the async fn (e.g. after a mutation). */
  reload: () => void;
}

export interface AsyncOptions {
  // Retain prior rows while filter or pagination dependencies reload.
  keepPrevious?: boolean;
  /** A reload during a pending request runs once after it instead of superseding it. */
  coalesce?: boolean;
}

interface Settled<T> {
  /** The producer this result came from; a new one means new deps. */
  run: () => Promise<T>;
  data: T | null;
  error: unknown;
  loading: boolean;
  updatedAt: number | null;
}

// Guard unmounts and stale responses; changed dependencies must never expose another resource's data.
export function useAsync<T>(
  fn: () => Promise<T>,
  deps: unknown[] = [],
  { keepPrevious = false, coalesce = false }: AsyncOptions = {},
): AsyncState<T> {
  const [settled, setSettled] = useState<Settled<T> | null>(null);
  /** The request whose response counts; a response of any other request is dropped. */
  const inFlight = useRef<{ run: () => Promise<T>; again: boolean } | null>(null);

  // eslint-disable-next-line react-hooks/exhaustive-deps -- Caller supplies explicit deps for fn.
  const run = useCallback(fn, deps);

  const reload = useCallback(() => {
    if (coalesce && inFlight.current?.run === run) {
      inFlight.current.again = true;
      return;
    }
    const start = () => {
      const flight = { run, again: false };
      inFlight.current = flight;
      setSettled((s) => ({
        run,
        data: s?.run === run || keepPrevious ? (s?.data ?? null) : null,
        error: s?.run === run ? s.error : null,
        updatedAt: s?.run === run ? s.updatedAt : null,
        loading: true,
      }));
      const settle = (next: (s: Settled<T> | null) => Settled<T>) => {
        if (inFlight.current !== flight) return;
        inFlight.current = null;
        setSettled(next);
        if (flight.again) start();
      };
      run().then(
        (data) => settle(() => ({ run, data, error: null, loading: false, updatedAt: Date.now() })),
        (error) => settle((s) => ({ run, data: s?.data ?? null, error, loading: false, updatedAt: s?.updatedAt ?? null })),
      );
    };
    start();
  }, [run, keepPrevious, coalesce]);

  useEffect(() => {
    reload();
    return () => {
      inFlight.current = null;
    };
  }, [reload]);

  // Checked at render, because until the effect reloads new deps the state still holds the old producer's result.
  const current = settled?.run === run;
  return {
    data: current || keepPrevious ? (settled?.data ?? null) : null,
    error: current ? settled.error : null,
    loading: current ? settled.loading : true,
    reload,
    updatedAt: current ? settled.updatedAt : null,
  };
}

export type LeaveLoss = "changes" | "upload" | "restore" | "save";

const unsavedGuards = new Map<string, LeaveLoss>();

export function hasUnsavedChanges(): boolean {
  return unsavedGuards.size > 0;
}

/** leaveLosses names what leaving the page affects right now. */
export function leaveLosses(): LeaveLoss[] {
  return [...new Set(unsavedGuards.values())];
}

let askToLeave: (() => Promise<boolean>) | null = null;

/** onLeaveQuestion sets the dialog behind confirmLeave and returns how to remove it. */
export function onLeaveQuestion(ask: () => Promise<boolean>): () => void {
  askToLeave = ask;
  return () => {
    if (askToLeave === ask) askToLeave = null;
  };
}

/** confirmLeave resolves to whether the page may go: at once while nothing is unsaved, otherwise after UnsavedPrompt was answered. */
export async function confirmLeave(): Promise<boolean> {
  if (!hasUnsavedChanges() || !askToLeave) return true;
  return askToLeave();
}

/** useUnsavedGuard asks before the tab closes or, through UnsavedPrompt, before another page opens while dirty; the prompt names the loss. */
export function useUnsavedGuard(dirty: boolean, loss: LeaveLoss = "changes"): void {
  const id = useId();
  useEffect(() => {
    if (!dirty) return;
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      // Older Chromium and Safari need returnValue set to show the prompt.
      e.returnValue = "";
    };
    unsavedGuards.set(id, loss);
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      unsavedGuards.delete(id);
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [dirty, id, loss]);
}

/** How often a server page rereads its status: fast while it waits on the server, slow otherwise. */
export const STATUS_POLL_FAST_MS = 4_000;
export const STATUS_POLL_SLOW_MS = 15_000;

// Poll only while visible and refresh on return; null pauses polling.
export function usePolling(reload: () => void, ms: number | null): void {
  const latest = useRef(reload);
  useEffect(() => {
    latest.current = reload;
  });
  useEffect(() => {
    if (ms === null) return;
    const tick = () => {
      if (!document.hidden) latest.current();
    };
    const id = window.setInterval(tick, ms);
    document.addEventListener("visibilitychange", tick);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [ms]);
}

const RETURN_REREAD_MS = 60_000;

/** useReturnToTab reads again when the person comes back to the tab, at most once a minute. */
export function useReturnToTab(reread: () => void): void {
  const latest = useRef(reread);
  useEffect(() => {
    latest.current = reread;
  });
  useEffect(() => {
    let last = Date.now();
    const onReturn = () => {
      if (document.hidden || Date.now() - last < RETURN_REREAD_MS) return;
      last = Date.now();
      latest.current();
    };
    window.addEventListener("focus", onReturn);
    document.addEventListener("visibilitychange", onReturn);
    return () => {
      window.removeEventListener("focus", onReturn);
      document.removeEventListener("visibilitychange", onReturn);
    };
  }, []);
}

export interface RefreshScope {
  signal: number;
  report: (card: string, dirty: boolean) => void;
}

export const RefreshContext = createContext<RefreshScope | null>(null);

/** usePageRefresh reloads the cards of one page; dirty holds while any of them has unsaved changes. */
export function usePageRefresh(): { scope: RefreshScope; refresh: () => void; dirty: boolean } {
  const [signal, setSignal] = useState(0);
  const [dirtyCards, setDirtyCards] = useState<ReadonlySet<string>>(() => new Set());
  const report = useCallback((card: string, dirty: boolean) => {
    setDirtyCards((cards) => {
      if (cards.has(card) === dirty) return cards;
      const next = new Set(cards);
      if (dirty) next.add(card);
      else next.delete(card);
      return next;
    });
  }, []);
  const scope = useMemo(() => ({ signal, report }), [signal, report]);
  const refresh = useCallback(() => setSignal((n) => n + 1), []);
  return { scope, refresh, dirty: dirtyCards.size > 0 };
}

/** useRefreshSignal reloads a card when its page refreshes; a dirty card waits until its edits are saved or discarded. */
export function useRefreshSignal(reload: () => void, dirty = false): void {
  const scope = useContext(RefreshContext);
  const card = useId();
  const report = scope?.report;
  useEffect(() => {
    if (!report) return;
    report(card, dirty);
    return () => report(card, false);
  }, [report, card, dirty]);
  const signal = scope?.signal;
  const seen = useRef(signal);
  useEffect(() => {
    if (dirty || signal === undefined || signal === seen.current) return;
    seen.current = signal;
    reload();
  }, [dirty, signal, reload]);
}

export interface ActionMessage {
  kind: "success" | "error";
  text: string;
}

export function useAsyncAction() {
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<ActionMessage | null>(null);

  const clear = useCallback(() => setMessage(null), []);

  const run = useCallback(async <T,>(fn: () => Promise<T>, successText?: string): Promise<T | undefined> => {
    setBusy(true);
    setMessage(null);
    try {
      const result = await fn();
      if (successText) setMessage({ kind: "success", text: successText });
      return result;
    } catch (error) {
      setMessage({ kind: "error", text: humanizeError(error) });
      return undefined;
    } finally {
      setBusy(false);
    }
  }, []);

  return { run, busy, message, setMessage, clear };
}

const STALE_CODES = new Set<string | undefined>(["conflict", "file_changed"]);

/** useSettingsDraft loads one settings document and edits a draft of it; toDraft must keep its identity between renders. */
export function useSettingsDraft<S, D extends object>(load: () => Promise<S>, toDraft: (saved: S) => D) {
  const query = useAsync(load, []);
  const [saved, setSaved] = useState<S | null>(null);
  const [draft, setDraft] = useState<D | null>(null);
  const { run, busy, message, setMessage, clear } = useAsyncAction();

  const adopt = useCallback(
    (next: S) => {
      setSaved(next);
      setDraft(toDraft(next));
    },
    [toDraft],
  );
  useEffect(() => {
    if (query.data) adopt(query.data);
  }, [query.data, adopt]);

  const dirty = saved !== null && JSON.stringify(draft) !== JSON.stringify(toDraft(saved));
  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);

  function edit(change: Partial<D>) {
    setDraft((current) => current && { ...current, ...change });
    clear();
  }

  function discard() {
    if (saved) setDraft(toDraft(saved));
    clear();
  }

  /** Replaces the document and its draft with what the server now holds. */
  function replace(next: S, successText: string) {
    adopt(next);
    setMessage({ kind: "success", text: successText });
  }

  /** Resolves to the stored document, or undefined when the request failed; after a conflict the edits stay on top of the stored values. */
  async function save(request: (draft: D, saved: S) => Promise<S>, successText: string): Promise<S | undefined> {
    if (!saved || !draft) return undefined;
    const next = await run(async () => {
      try {
        return await request(draft, saved);
      } catch (error) {
        if (!STALE_CODES.has(errorCode(error))) throw error;
        const stored = await load().catch(() => {
          throw error;
        });
        setSaved(stored);
        setDraft(rebase(draft, toDraft(saved), toDraft(stored)));
        throw new Error(i18next.t("common:settings_rebased"));
      }
    }, successText);
    if (next) adopt(next);
    return next;
  }

  return { query, saved, setSaved, draft, dirty, busy, message, disabled: saved === null || busy || query.loading, edit, discard, replace, save };
}

const CONFIRM_ARM_MS = 400;

/** useConfirmArmed turns true shortly after an in-place question opens, so the second click of a double click cannot answer it. */
export function useConfirmArmed(open: boolean): boolean {
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!open) return;
    const timer = window.setTimeout(() => setArmed(true), CONFIRM_ARM_MS);
    return () => {
      window.clearTimeout(timer);
      setArmed(false);
    };
  }, [open]);
  return open && armed;
}

const RESEND_COOLDOWN_MS = 60_000;

/** useResendCooldown counts down the minute in which the server refuses to send another code. */
export function useResendCooldown(): { seconds: number; start: () => void } {
  const [until, setUntil] = useState(0);
  const [now, setNow] = useState(0);
  const seconds = Math.max(0, Math.ceil((until - now) / 1000));
  const waiting = seconds > 0;

  useEffect(() => {
    if (!waiting) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [waiting]);

  const start = useCallback(() => {
    const sentAt = Date.now();
    setNow(sentAt);
    setUntil(sentAt + RESEND_COOLDOWN_MS);
  }, []);

  return { seconds, start };
}

const COPY_FEEDBACK_MS = 2000;

/** useClipboard copies text and reports the outcome in state for a moment; copy resolves to whether it succeeded. */
export function useClipboard() {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  const copy = useCallback(async (text: string): Promise<boolean> => {
    let copied = true;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      // Refused, or no clipboard at all on an insecure origin.
      copied = false;
    }
    setState(copied ? "copied" : "failed");
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState("idle"), COPY_FEEDBACK_MS);
    return copied;
  }, []);

  return { state, copy };
}

/** useStable keeps the previous object while its JSON is unchanged, so a reload does not rerun effects on it. */
export function useStable<T>(value: T): T {
  const key = JSON.stringify(value);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- key stands for the content of value.
  return useMemo(() => value, [key]);
}

const SEARCH_DEBOUNCE_MS = 300;

/** useSearchDebounce applies the typed search text once typing pauses, and only when it differs from the active query. */
export function useSearchDebounce(typed: string, query: string, apply: (query: string) => void): void {
  const latest = useRef(apply);
  useEffect(() => {
    latest.current = apply;
  });
  useEffect(() => {
    if (typed === query) return;
    const timer = window.setTimeout(() => latest.current(typed), SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [typed, query]);
}

/** useStepBackOnEmptyPage moves a pager back one page when a page past the first comes back empty. */
export function useStepBackOnEmptyPage(empty: boolean, setPage: Dispatch<SetStateAction<number>>): void {
  useEffect(() => {
    if (empty) setPage((p) => Math.max(1, p - 1));
  }, [empty, setPage]);
}
