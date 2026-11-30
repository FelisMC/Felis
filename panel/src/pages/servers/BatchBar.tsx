import { useState } from "react";
import { Play, RotateCcw, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { type UnifiedServer } from "./servers.utils";

export type BatchKind = "wake" | "stop" | "restart";

export interface BatchProgress {
  current: number;
  total: number;
  label: string;
}

export interface BatchOutcome {
  name: string;
  label: string;
  error: string | null;
}

export function BatchBar({
  picked,
  progress,
  outcomes,
  onRun,
  onClear,
  onDismiss,
}: {
  picked: UnifiedServer[];
  progress: BatchProgress | null;
  outcomes: BatchOutcome[] | null;
  onRun: (kind: BatchKind) => void;
  onClear: () => void;
  onDismiss: () => void;
}) {
  const { t } = useTranslation("servers");
  const [confirming, setConfirming] = useState<"stop" | "restart" | null>(null);
  const kind = confirming ?? "stop";
  const busy = progress !== null;
  const withPlayers = picked.filter((s) => s.playersOnline > 0 || s.playerCountUnknown);

  return (
    <section aria-label={t("batch_label")} className="space-y-3 rounded-lg border border-primary/30 bg-primary/5 p-3">
      {picked.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <span className="mr-auto text-sm font-medium">{t("batch_selected", { count: picked.length })}</span>
          <Button size="sm" disabled={busy} onClick={() => onRun("wake")}>
            <Play /> {t("wake")}
          </Button>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirming("stop")}>
            <Square /> {t("stop")}
          </Button>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirming("restart")}>
            <RotateCcw /> {t("restart")}
          </Button>
          <Button size="sm" variant="outline" disabled={busy} onClick={onClear}>
            {t("batch_clear")}
          </Button>
        </div>
      )}
      {progress && (
        <p role="status" className="text-sm text-muted-foreground">
          {t("batch_progress", { current: progress.current, total: progress.total, name: progress.label })}
        </p>
      )}
      {outcomes && (
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <p className="text-sm font-medium">{t("batch_results")}</p>
            <Button size="sm" variant="outline" onClick={onDismiss}>
              {t("batch_results_dismiss")}
            </Button>
          </div>
          <ul className="space-y-1 text-sm">
            {outcomes.map((o) => (
              <li key={o.name} className={cn("flex flex-wrap gap-x-2", o.error !== null && "text-destructive")}>
                <span className="font-medium">{o.label}</span>
                <span>{o.error ?? t("batch_result_ok")}</span>
              </li>
            ))}
          </ul>
        </div>
      )}

      <Dialog open={confirming !== null} onOpenChange={(open) => !open && setConfirming(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t(`batch_${kind}_title`)}</DialogTitle>
            <DialogDescription>{t(`batch_${kind}_summary`, { count: picked.length })}</DialogDescription>
          </DialogHeader>
          {withPlayers.length > 0 && (
            <div className="space-y-2 text-sm">
              <p>{t("batch_players_intro")}</p>
              <ul className="list-disc space-y-0.5 pl-5">
                {withPlayers.map((s) => (
                  <li key={s.name}>
                    {s.playersOnline > 0
                      ? t("batch_player_item", { name: s.displayName || s.name, count: s.playersOnline })
                      : t("batch_player_unknown_item", { name: s.displayName || s.name })}
                  </li>
                ))}
              </ul>
            </div>
          )}
          <ConfirmFooter
            onCancel={() => setConfirming(null)}
            onConfirm={() => {
              setConfirming(null);
              onRun(kind);
            }}
            cancelLabel={t("common:cancel")}
            confirmLabel={t(kind)}
          />
        </DialogContent>
      </Dialog>
    </section>
  );
}

