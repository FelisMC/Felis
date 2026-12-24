import { useEffect, useState, type ReactNode } from "react";
import { Loader2, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { MessageLine } from "@/components/MessageLine";
import { api } from "@/lib/api";
import { useAsyncAction } from "@/lib/hooks";

/** How often a cancelled stop asks the parent to refetch until its view shows it. */
const CANCELLED_RECHECK_MS = 2_000;

interface Props {
  name: string;
  /** Time left as of the last status read. */
  seconds: number;
  quiet: boolean;
  size: "sm" | "default";
  /** Shown once the countdown has run out. */
  ended: ReactNode;
  onChanged: () => void;
}

/** StopCountdown shows the time players have left before a stop and offers to cancel it. */
export function StopCountdown({ name, seconds, quiet, size, ended, onChanged }: Props) {
  const { t } = useTranslation("servers");
  const { run, busy, message } = useAsyncAction();
  const [left, setLeft] = useState(seconds);
  const [cancelled, setCancelled] = useState(false);

  useEffect(() => {
    const endsAt = Date.now() + seconds * 1000;
    setLeft(seconds);
    const timer = window.setInterval(() => setLeft(Math.max(0, Math.ceil((endsAt - Date.now()) / 1000))), 1000);
    return () => window.clearInterval(timer);
  }, [seconds]);

  useEffect(() => {
    if (!cancelled) return;
    const recheck = window.setInterval(onChanged, CANCELLED_RECHECK_MS);
    return () => window.clearInterval(recheck);
  }, [cancelled, onChanged]);

  if (left === 0) return ended;

  function cancel() {
    void run(async () => {
      await api.cancelStop(name);
      setCancelled(true);
      onChanged();
    });
  }

  const waiting = busy || cancelled;
  const icon = waiting ? <Loader2 className="animate-spin" /> : <Undo2 />;
  const remaining = t("stops_in", { seconds: left });
  return (
    <>
      <div className="flex items-center justify-end gap-2">
        {!cancelled && <span className="whitespace-nowrap text-xs tabular-nums text-muted-foreground">{remaining}</span>}
        {quiet ? (
          <Button
            size="icon"
            variant="ghost"
            className="h-7 w-7 border-transparent p-0"
            aria-label={t("cancel_stop")}
            title={t("cancel_stop")}
            onClick={cancel}
            disabled={waiting}
          >
            {icon}
          </Button>
        ) : (
          <Button size={size} variant="outline" onClick={cancel} disabled={waiting}>
            {icon}
            {waiting ? t("canceling_stop") : t("cancel_stop")}
          </Button>
        )}
      </div>
      {message && <MessageLine kind={message.kind} message={message.text} />}
    </>
  );
}
