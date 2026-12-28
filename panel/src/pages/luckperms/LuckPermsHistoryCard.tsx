import { History, Trash2, Undo } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import {
  formatHistoryActionLabel,
  historyRevertTitle,
  type ActionHistoryItem,
} from "./luckperms.utils";

export function LuckPermsHistoryCard({
  history,
  submitting,
  onClear,
  onRevert,
}: {
  history: ActionHistoryItem[];
  submitting: boolean;
  onClear: () => void;
  onRevert: (item: ActionHistoryItem) => void;
}) {
  const { t } = useTranslation("servers");
  return (
    <Card>
      <CardHeader className="shrink-0">
        <div className="flex items-center justify-between">
          <CardTitle className="flex items-center gap-1.5">
            <History className="h-4 w-4 text-primary" />
            {t("luckperms_recent_actions")}
          </CardTitle>
          {history.length > 0 && (
            <button
              type="button"
              onClick={onClear}
              className="text-muted-foreground hover:text-destructive transition-colors focus:outline-hidden"
              aria-label={t("luckperms_clear_history")}
              title={t("luckperms_clear_history")}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
        <p className="text-[11px] text-muted-foreground">{t("luckperms_history_hint")}</p>
      </CardHeader>
      <CardContent className="pt-3">
        {history.length === 0 ? (
          <p className="text-xs text-muted-foreground/60 py-4 italic select-none text-center">
            {t("luckperms_no_recent_actions")}
          </p>
        ) : (
          <div className="divide-y divide-border/60 max-h-[320px] overflow-y-auto pr-1">
            {history.map((h) => {
              const revertible = !!h.undo;

              return (
                <div
                  key={h.id}
                  className={cn(
                    "py-3 flex flex-col gap-1.5 transition-all",
                    h.reverted && "opacity-45"
                  )}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="flex items-center gap-2 flex-wrap min-w-0 text-xs">
                      <span className="font-mono bg-muted border border-border px-1.5 py-0.5 rounded font-semibold text-foreground">
                        {h.player}
                      </span>
                      <span
                        className={cn(
                          "font-mono break-all",
                          h.reverted ? "line-through text-muted-foreground" : "text-foreground font-medium",
                        )}
                      >
                        {formatHistoryActionLabel(h, t)}
                      </span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <span className="text-[10px] text-muted-foreground font-mono select-none">
                        {h.timestamp}
                      </span>
                      {!h.reverted && revertible && (
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={submitting}
                          onClick={() => onRevert(h)}
                          title={historyRevertTitle(h, t)}
                          className="h-6 text-[10px] text-muted-foreground hover:text-primary py-0 px-2 gap-1 focus:outline-hidden"
                        >
                          <Undo className="h-3 w-3" />
                          {t("luckperms_revert")}
                        </Button>
                      )}
                      {!h.reverted && !revertible && (
                        <span className="text-[10px] text-muted-foreground select-none">
                          {t(h.confirmed ? "luckperms_revert_unknown" : "luckperms_history_unconfirmed")}
                        </span>
                      )}
                      {h.reverted && (
                        <Badge
                          variant="outline"
                          className="text-[9px] h-5 border-emerald-500/30 text-emerald-600 bg-emerald-500/10 font-bold px-1.5 select-none uppercase"
                        >
                          {t("luckperms_revert")}
                        </Badge>
                      )}
                    </div>
                  </div>

                  <details className="group/details">
                    <summary
                      className={cn(
                        "cursor-pointer select-none text-[10px] text-muted-foreground/70 hover:text-foreground",
                        "font-mono transition-colors list-none flex items-center gap-1",
                      )}
                    >
                      <span className="transition-transform group-open/details:rotate-90">▶</span>
                      {t("luckperms_rcon_output")}
                    </summary>
                    <pre
                      className={cn(
                        "mt-1.5 p-2 rounded bg-muted/60 border border-border/80 font-mono text-[10px]",
                        "text-foreground/80 overflow-x-auto whitespace-pre-wrap break-all max-h-24",
                      )}
                    >
                      {h.output}
                    </pre>
                  </details>
                </div>
              );
            })}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
