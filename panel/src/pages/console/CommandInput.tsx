import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type Dispatch,
  type KeyboardEvent,
  type SetStateAction,
} from "react";
import { Loader2, SendHorizontal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { FormattedText } from "@/components/LogConsole";
import { InlineError } from "@/components/MessageLine";
import { api, errorCode, humanizeError } from "@/lib/api";
import { loadCommandHistory, persistCommandHistory } from "@/lib/commandHistory";
import { useTier } from "@/lib/tier";
import { parseFormatting, rconLines, type Formatted } from "@/lib/mcformat";

const MAX_HISTORY = 50;

export type Echo = (raw: string, input?: boolean) => boolean;

interface Props {
  name: string;
  /** The unsent line, kept by the page because this box is unmounted whenever the server takes no input. */
  command: string;
  setCommand: Dispatch<SetStateAction<string>>;
  echo: Echo;
  starting: boolean;
  /** Called after the platform took a stop or restart command, which changes the server's status. */
  onPlatformAction: () => void;
}

const BARE_RESTART = /^\/?(?:\w+:)?restart$/i;

export function CommandInput({ name, command, setCommand, echo, starting, onPlatformAction }: Props) {
  const { t } = useTranslation("servers");
  const [sending, setSending] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [note, setNote] = useState<Formatted | null>(null);
  const inFlight = useRef(false);
  const generation = useRef(0);
  const userID = useTier().identity?.user_id ?? "";
  const historyRef = useRef<string[]>([]);
  const cursorRef = useRef(-1);
  const draftRef = useRef("");
  const inputRef = useRef<HTMLInputElement>(null);
  const composingRef = useRef(false);
  useEffect(() => () => { generation.current += 1; inFlight.current = false; }, []);
  useEffect(() => {
    historyRef.current = loadCommandHistory(userID, name);
    cursorRef.current = -1;
  }, [userID, name]);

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
      persistCommandHistory(userID, name, h);
    }
    cursorRef.current = h.length;
    try {
      const res = await api.sendCommand(name, text);
      setCommand((current) => (current.trim() === text ? "" : current));
      if (ticket !== generation.current) return;
      if (res.transport === "platform") {
        setNote({ text: t(/restart$/i.test(text) ? "command_restart_platform" : "command_stop_platform") });
        onPlatformAction();
        return;
      }
      const reply = res.transport === "rcon" ? rconLines(res.output.trim()) : "";
      if (!shown) setNote(reply ? parseFormatting(reply) : { text: t("command_sent_stdin") });
      else if (reply) for (const line of reply.split("\n")) echo(line);
    } catch (ex) {
      if (ticket !== generation.current) return;
      const refused = errorCode(ex) === "not_running";
      const refusedKey = starting && BARE_RESTART.test(text) ? "command_restart_starting" : "command_not_running";
      setErr(refused ? t(refusedKey) : humanizeError(ex));
    } finally {
      if (ticket === generation.current) { inFlight.current = false; setSending(false); }
    }
  }, [userID, name, setCommand, t, echo, starting, onPlatformAction]);

  useLayoutEffect(() => {
    if (!sending) inputRef.current?.focus();
  }, [sending]);

  const onKeyDown = useCallback((e: KeyboardEvent<HTMLInputElement>) => {
    // Safari ends the composition before the keydown that accepted the text and marks that key only with code 229.
    if (composingRef.current || e.nativeEvent.isComposing || e.keyCode === 229) return;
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
  }, [command, setCommand, send]);

  return (
    <div className="space-y-2">
      {note && (
        <pre role="status" className="max-h-40 overflow-y-auto whitespace-pre-wrap wrap-break-word font-mono text-xs text-zinc-400">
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
          className="min-w-0 flex-1 bg-transparent py-1 text-base text-zinc-100 placeholder:text-zinc-500 focus:outline-hidden sm:text-xs"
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
