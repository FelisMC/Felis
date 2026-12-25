import { parseFormatting, type Segment } from "./mcformat";

/** LogLevel is the coarse severity used only for tinting a line. */
export type LogLevel = "error" | "warn" | "info" | "debug" | "plain";

// Native transient retries use reconnecting; fatal closure requires manual reconnection.
export type StreamStatus = "connecting" | "open" | "reconnecting" | "ended";

/** seq is a monotonic id for stable React keys. */
export interface LogLine {
  seq: number;
  /** The line without § or ANSI codes. */
  text: string;
  level: LogLevel;
  /** Styled runs when the line carried colour codes (see mcformat.ts). */
  segments?: Segment[];
  /** input marks a command typed in the panel and echoed into the log. */
  input?: boolean;
}

/** LogWriter adds a line the panel produced itself after what has arrived so far. */
export type LogWriter = (raw: string, input?: boolean) => void;

/** Immutable snapshot consumed by useSyncExternalStore. */
export interface LogStreamSnapshot {
  lines: LogLine[];
  status: StreamStatus;
  retryable: boolean;
}

/** Older lines are dropped past this. */
const MAX_LINES = 2000;

// Levels come only from log4j's thread/LEVEL marker, so chat text never sets a severity.
export function classifyLogLine(line: string): LogLevel {
  const m = line.match(/(?:[/[]|^\[\d{2}:\d{2}:\d{2} )(SEVERE|FATAL|ERROR|WARNING|WARN|INFO|DEBUG|TRACE)\]/);
  if (!m) return "plain";
  switch (m[1]) {
    case "SEVERE":
    case "FATAL":
    case "ERROR":
      return "error";
    case "WARNING":
    case "WARN":
      return "warn";
    case "INFO":
      return "info";
    default:
      return "debug"; // DEBUG, TRACE
  }
}

// Bound buffering and frame notifications; close streams during effect cleanup to prevent duplicate mounts leaking connections.
export class LogStreamController {
  private es: EventSource | null = null;
  private lines: LogLine[] = [];
  // Lines that arrived since the last frame.
  private pending: LogLine[] = [];
  private frame: number | null = null;
  private status: StreamStatus = "connecting";
  private seq = 0;
  // A new connection starts with lines that are already on screen.
  private readonly seenIds = new Set<string>();
  private readonly url: string;
  private readonly listeners = new Set<() => void>();
  // Rebuilt only in commit(), because useSyncExternalStore loops forever unless getSnapshot returns a stable reference.
  private snapshot: LogStreamSnapshot;
  private retryable = true;

  constructor(url: string) {
    this.url = url;
    this.snapshot = { lines: this.lines, status: this.status, retryable: this.retryable };
  }

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  getSnapshot = (): LogStreamSnapshot => this.snapshot;

  /** reconnect closes any current stream and dials again (manual retry). */
  reconnect(): void {
    this.disconnect();
    this.open();
  }

  /** clear empties the buffer without touching the stream. */
  clear(): void {
    this.dropPending();
    this.lines = [];
    this.commit();
  }

  readonly write: LogWriter = (raw, input = false) => this.pushLine(raw, input);

  /** close ends the stream and keeps the lines, so that open can go on after them. */
  close(): void {
    this.disconnect();
    this.setStatus("connecting");
  }

  open(): void {
    this.retryable = true;
    this.setStatus("connecting");
    const es = new EventSource(this.url, { withCredentials: true });
    this.es = es;
    es.onopen = () => this.setStatus("open");
    es.onmessage = (ev) => {
      if (this.isRepeat(ev.lastEventId)) return;
      this.pushLine(ev.data);
    };
    // Treat the server's revoked event as final instead of retrying an expired or unauthorized stream.
    es.addEventListener("revoked", () => {
      if (this.es !== es) return;
      this.disconnect();
      this.retryable = false;
      this.setStatus("ended");
    });
    es.onerror = () => {
      // Native EventSource retries transient drops but closes permanently on invalid status or content type.
      this.setStatus(es.readyState === EventSource.CLOSED ? "ended" : "reconnecting");
    };
  }

  private disconnect(): void {
    if (!this.es) return;
    // Detach handlers first so a close()-induced onerror can't flip status.
    this.es.onopen = null;
    this.es.onmessage = null;
    this.es.onerror = null;
    this.es.close();
    this.es = null;
  }

  // Ids are compared for equality only, because a server that moves to another node continues on that node's clock.
  private isRepeat(id: string): boolean {
    if (!id) return false;
    if (this.seenIds.has(id)) return true;
    this.seenIds.add(id);
    if (this.seenIds.size > MAX_LINES) {
      const [oldest] = this.seenIds;
      this.seenIds.delete(oldest);
    }
    return false;
  }

  private pushLine(raw: string, input = false): void {
    const { text, segments } = parseFormatting(raw);
    const line: LogLine = { seq: this.seq++, text, level: input ? "plain" : classifyLogLine(text) };
    if (segments) line.segments = segments;
    if (input) line.input = true;
    this.pending.push(line);
    // A background tab gets no frames, so the queue is trimmed at twice the buffer, which keeps a push O(1) on average.
    if (this.pending.length >= MAX_LINES * 2) {
      this.pending = this.pending.slice(-MAX_LINES);
    }
    this.frame ??= requestAnimationFrame(() => {
      if (this.flushPending()) this.commit();
    });
  }

  // Clear any scheduled frame when flushing pending lines, including flushes triggered by status changes.
  private flushPending(): boolean {
    this.cancelFrame();
    if (this.pending.length === 0) return false;
    const next = this.lines.concat(this.pending);
    this.pending = [];
    this.lines = next.length > MAX_LINES ? next.slice(-MAX_LINES) : next;
    return true;
  }

  private dropPending(): void {
    this.cancelFrame();
    this.pending = [];
  }

  private cancelFrame(): void {
    if (this.frame !== null) cancelAnimationFrame(this.frame);
    this.frame = null;
  }

  private setStatus(s: StreamStatus): void {
    if (this.status === s) return;
    // Lines that came before the change are shown with it, never after.
    this.flushPending();
    this.status = s;
    this.commit();
  }

  private commit(): void {
    this.snapshot = { lines: this.lines, status: this.status, retryable: this.retryable };
    this.listeners.forEach((fn) => fn());
  }
}
