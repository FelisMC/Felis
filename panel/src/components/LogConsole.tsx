import { memo, useEffect, useCallback, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { ArrowDown, RotateCw, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { humanizeError, isTransient, streamRefusal } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import { useLogStream } from "@/lib/useLogStream";
import { chunkLines, sameChunk } from "@/lib/logchunks";
import type { LogLevel, LogLine, LogWriter, StreamStatus } from "@/lib/logstream";
import type { Formatted, Segment } from "@/lib/mcformat";

const LEVEL_CLASS: Record<LogLevel, string> = {
  error: "text-red-400",
  warn: "text-amber-300",
  info: "text-zinc-200",
  debug: "text-zinc-500",
  plain: "text-zinc-300",
};

const PIN_THRESHOLD_PX = 24;
const REDIAL_DELAY_MS = 5_000;

function emptyLogMessage(t: (key: string) => string, over: boolean, starting: boolean, hiddenCount: number): string {
  if (over) return t("log_ended_empty");
  if (hiddenCount > 0) return t("log_rcon_only");
  return t(starting ? "log_starting_wait" : "log_waiting");
}

function segmentStyle(s: Segment): CSSProperties | undefined {
  const decoration = [s.underline && "underline", s.strike && "line-through"].filter(Boolean).join(" ");
  if (!s.color && !s.bold && !s.italic && !decoration) return undefined;
  return {
    color: s.color,
    fontWeight: s.bold ? 700 : undefined,
    fontStyle: s.italic ? "italic" : undefined,
    textDecorationLine: decoration || undefined,
  };
}

export function FormattedText({ formatted }: { formatted: Formatted }) {
  return formatted.segments
    ? formatted.segments.map((segment, i) => <span key={i} style={segmentStyle(segment)}>{segment.text}</span>)
    : formatted.text;
}

export function LogRow({ line }: { line: Pick<LogLine, "text" | "segments" | "level" | "input"> }) {
  return <div className={cn("whitespace-pre-wrap break-all", line.input ? "text-sky-300" : LEVEL_CLASS[line.level])}>
    <FormattedText formatted={line.text ? line : { text: "\u00A0" }} />
  </div>;
}

// Paper, vanilla and Forge line starts, in this order; Forge adds a date and a logger name.
const INFO_PREFIX = /^(?:\[\d{2}:\d{2}:\d{2} INFO\]|\[(?:\S+ )?\d{2}:\d{2}:\d{2}(?:\.\d+)?\] \[[^\]]+\/INFO\](?: \[[^\]]+\])?): /;
// Match only INFO lifecycle messages; RCON failures and command output remain visible.
export const RCON_LIFECYCLE = new RegExp(INFO_PREFIX.source + String.raw`Thread RCON Client \/\S+ (?:started|stopped|shutting down)$`);

// Before its first layout an off-screen chunk is sized as 100 unwrapped lines of text-xs at leading-relaxed (19.5px each).
const LogChunk = memo(function LogChunk({ lines }: { lines: LogLine[] }) {
  return (
    <div className="[content-visibility:auto] [contain-intrinsic-size:auto_1950px]">
      {lines.map((line) => (
        <LogRow key={line.seq} line={line} />
      ))}
    </div>
  );
}, sameChunk);

export function RconToggle({ shown, hidden, onToggle }: { shown: boolean; hidden: number; onToggle: () => void }) {
  const { t } = useTranslation("servers");
  if (hidden === 0 && !shown) return null;
  return (
    <Button
      variant="outline"
      size="sm"
      aria-pressed={shown}
      onClick={onToggle}
      className="h-6 border-zinc-700/80 bg-zinc-900 px-2 text-[11px] text-zinc-200 hover:bg-zinc-800 hover:text-zinc-50"
    >
      {t(shown ? "log_hide_rcon" : "log_show_rcon")}
      {hidden > 0 && <span className="tabular-nums">({hidden})</span>}
    </Button>
  );
}

function StatusIndicator({ status }: { status: StreamStatus }) {
  const { t } = useTranslation("servers");
  const map: Record<StreamStatus, { dot: string; label: string; text: string }> = {
    connecting: { dot: "bg-amber-400 animate-status-breathe", label: t("log_connecting"), text: "text-amber-300" },
    open: { dot: "bg-emerald-400", label: t("log_live"), text: "text-emerald-300" },
    reconnecting: { dot: "bg-amber-400 animate-status-breathe", label: t("log_reconnecting"), text: "text-amber-300" },
    ended: { dot: "bg-zinc-500", label: t("log_ended"), text: "text-zinc-400" },
  };
  const s = map[status];
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-xs font-medium", s.text)}>
      <span className={cn("h-2 w-2 rounded-full", s.dot)} />
      {s.label}
    </span>
  );
}

// Logs are read-only SSE, so onWriter hands out a way to echo typed commands into them.
// While live is false nothing is requested and the lines so far stay.
export function LogConsole({ url, className, live = true, starting = false, onWriter }: {
  url: string;
  className?: string;
  live?: boolean;
  starting?: boolean;
  onWriter?: (write: LogWriter | null) => void;
}) {
  const { t } = useTranslation("servers");
  const { lines, status, retryable, clear, reconnect, write } = useLogStream(url, live);
  useEffect(() => {
    if (!onWriter) return;
    onWriter(write);
    return () => onWriter(null);
  }, [onWriter, write]);
  const closed = status === "ended" && retryable;
  const probing = closed && !starting;
  const probe = useAsync(() => (probing ? streamRefusal(url) : Promise.resolve(null)), [probing, url]);
  const refusal = probe.error;
  const passing = probing && !probe.loading && (refusal === null || isTransient(refusal));
  const redialing = passing || (closed && starting);
  useEffect(() => {
    if (!redialing) return;
    const timer = window.setTimeout(reconnect, REDIAL_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [redialing, reconnect]);
  const [showRcon, setShowRcon] = useState(false);
  const visibleLines = useMemo(() => showRcon ? lines : lines.filter((line) => !RCON_LIFECYCLE.test(line.text)), [lines, showRcon]);
  const hiddenCount = lines.length - visibleLines.length;
  const chunks = useMemo(() => chunkLines(visibleLines), [visibleLines]);
  const scrollRef = useRef<HTMLDivElement>(null);
  const [pinned, setPinned] = useState(true);

  const onScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    setPinned(distance <= PIN_THRESHOLD_PX);
  }, []);

  // Scroll after layout only while pinned; preserve position during history inspection.
  useLayoutEffect(() => {
    if (!pinned) return;
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [visibleLines, pinned]);

  const jumpToLatest = useCallback(() => setPinned(true), []);

  return (
    <div className={cn("flex min-h-0 flex-1 flex-col overflow-hidden rounded-md border border-border bg-[#09090b]", className)}>
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-zinc-800/90 bg-[#121215] px-3 py-1.5">
        <StatusIndicator status={redialing ? "reconnecting" : status} />
        <div className="flex items-center gap-1.5">
          <RconToggle shown={showRcon} hidden={hiddenCount} onToggle={() => setShowRcon((shown) => !shown)} />
          {status === "ended" && (
            <Button
              variant="outline"
              size="sm"
              onClick={reconnect}
              className="h-6 border-zinc-700/80 bg-zinc-900 px-2 text-[11px] text-zinc-200 hover:bg-zinc-800 hover:text-zinc-50"
            >
              <RotateCw className="h-3 w-3" /> {t("log_reconnect_btn")}
            </Button>
          )}
          <Button
            variant="outline"
            size="sm"
            onClick={clear}
            disabled={lines.length === 0}
            className="h-6 border-zinc-700/80 bg-zinc-900 px-2 text-[11px] text-zinc-200 hover:bg-zinc-800 hover:text-zinc-50"
          >
            <Trash2 className="h-3 w-3" /> {t("log_clear_btn")}
          </Button>
        </div>
      </div>
      <InlineError message={refusal ? humanizeError(refusal) : null} className="shrink-0 px-3 pt-2 text-xs" />

      <div className="relative flex-1 min-h-0">
        <div
          ref={scrollRef}
          onScroll={onScroll}
          className="h-full overflow-y-auto px-3 py-2 font-mono text-xs leading-relaxed"
        >
          {visibleLines.length === 0 ? (
            <p className="select-none py-8 text-center text-zinc-600">
              {live ? emptyLogMessage(t, status === "ended" && !redialing, starting, hiddenCount) : t("console_waiting_logs")}
            </p>
          ) : (
            chunks.map((chunk) => <LogChunk key={chunk.key} lines={chunk.lines} />)
          )}
        </div>

        {!pinned && (
          <button
            type="button"
            onClick={jumpToLatest}
            className={cn(
              "absolute bottom-3 left-1/2 inline-flex -translate-x-1/2 items-center gap-1.5 rounded-full bg-primary",
              "px-3 py-1 text-xs font-medium text-primary-foreground shadow-lg transition-colors hover:bg-primary/90",
            )}
          >
            <ArrowDown className="h-3.5 w-3.5" /> {t("log_jump_latest")}
          </button>
        )}
      </div>
    </div>
  );
}
