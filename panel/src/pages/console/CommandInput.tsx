import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { Loader2, SendHorizontal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { FormattedText } from "@/components/LogConsole";
import { InlineError } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { parseFormatting, rconLines, type Formatted } from "@/lib/mcformat";

function loadHistory(name: string): string[] {
  try {
    const raw = localStorage.getItem(HISTORY_KEY(name));
    return raw ? JSON.parse(raw) : [];
  } catch {
    return [];
  }
}

function persistHistory(name: string, h: string[]): void {
  try {
    localStorage.setItem(HISTORY_KEY(name), JSON.stringify(h));
  } catch {
    /* storage full — silently drop */
  }
}

const MAX_HISTORY = 50;
const HISTORY_KEY = (name: string) => `felis:cmd:history:${name}`;

export type Echo = (raw: string, input?: boolean) => boolean;

export function CommandInput({ name, echo }: { name: string; echo: Echo }) {
  const { t } = useTranslation("servers");
  const [command, setCommand] = useState("");
  const [sending, setSending] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [note, setNote] = useState<Formatted | null>(null);
  const inFlight = useRef(false);
  const generation = useRef(0);
  const historyRef = useRef<string[]>(loadHistory(name));
  const cursorRef = useRef(-1);
  const draftRef = useRef("");
  const inputRef = useRef<HTMLInputElement>(null);
  const composingRef = useRef(false);
  useEffect(() => () => { generation.current += 1; inFlight.current = false; }, []);

  const send = useCallback(async (text: string) => {
    if (!text || inFlight.current) return;
    inFlight.current = true;
    const ticket = ++generation.current;
    setSending(true);
    setErr(null);
    setNote(null);
    const shown = echo("> " + text, true);
    const h = historyRef.current;
    if (h.length === 0 || h[h.length - 1] !== text) {
      if (h.length >= MAX_HISTORY) h.shift();
      h.push(text);
      persistHistory(name, h);
    }
    cursorRef.current = h.length;
    try {
      const res = await api.sendCommand(name, text);
      if (ticket !== generation.current) return;
      setCommand("");
      const reply = res.transport === "rcon" ? rconLines(res.output.trim()) : "";
      if (!shown) setNote(reply ? parseFormatting(reply) : { text: t("command_sent_stdin") });
      else if (reply) for (const line of reply.split("\n")) echo(line);
    } catch (ex) {
      if (ticket !== generation.current) return;
      setErr((ex as { code?: string }).code === "not_running" ? t("command_not_running") : humanizeError(ex));
    } finally {
      if (ticket === generation.current) { inFlight.current = false; setSending(false); }
    }
  }, [name, t, echo]);

  useLayoutEffect(() => {
    if (!sending) inputRef.current?.focus();
  }, [sending]);

  const onKeyDown = useCallback((e: KeyboardEvent<HTMLInputElement>) => {
    if (composingRef.current) return;
    const h = historyRef.current;
    if (e.key === "Enter") {
      e.preventDefault();
      if (!e.repeat) void send(command.trim());
      return;
    }
    if (h.length === 0) return;
    const onLine = cursorRef.current === -1 || cursorRef.current >= h.length;
    if (e.key === "ArrowUp") {
      e.preventDefault();
      if (onLine) draftRef.current = command;
      const idx = Math.max(0, onLine ? h.length - 1 : cursorRef.current - 1);
      cursorRef.current = idx;
      setCommand(h[idx]);
      setTimeout(() => { inputRef.current?.setSelectionRange(h[idx].length, h[idx].length); }, 0);
    }
    if (e.key === "ArrowDown" && !onLine) {
      e.preventDefault();
      const idx = cursorRef.current + 1;
      cursorRef.current = idx;
      const next = idx < h.length ? h[idx] : draftRef.current;
      setCommand(next);
      setTimeout(() => { inputRef.current?.setSelectionRange(next.length, next.length); }, 0);
    }
  }, [command, send]);

  return (
    <div className="space-y-2">
      {note && (
        <pre role="status" className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words font-mono text-xs text-zinc-400">
          <FormattedText formatted={note} />
        </pre>
      )}
      <div className="flex items-center gap-2 font-mono text-xs text-zinc-200">
        <span className="shrink-0 select-none text-zinc-500">{">"}</span>
        <input
          ref={inputRef}
          value={command}
          disabled={sending}
          onChange={(e) => { setCommand(e.target.value); cursorRef.current = -1; }}
          onKeyDown={onKeyDown}
          onCompositionStart={() => { composingRef.current = true; }}
          onCompositionEnd={() => { composingRef.current = false; }}
          aria-label={t("command_label")}
          placeholder={t("command_placeholder")}
          autoComplete="off"
          enterKeyHint="send"
          spellCheck={false}
          className="min-w-0 flex-1 bg-transparent py-1 text-base text-zinc-100 placeholder:text-zinc-500 focus:outline-none sm:text-xs"
        />
        <Button
          type="button"
          size="icon"
          variant="outline"
          aria-label={t("command_send")}
          title={t("command_send")}
          disabled={sending || !command.trim()}
          onClick={() => void send(command.trim())}
          className="h-6 w-6 shrink-0 border-zinc-700 bg-zinc-800/80 text-zinc-200 hover:bg-zinc-700 hover:text-white"
        >
          {sending ? <Loader2 className="h-3 w-3 animate-spin" /> : <SendHorizontal className="h-3 w-3" />}
        </Button>
      </div>
      <InlineError message={err} className="text-xs" />
    </div>
  );
}
