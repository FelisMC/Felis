import { ChevronRight, FolderOpen, RotateCcw, Settings } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "@/components/ui/button";
import { hostRecoveryCommands, type DiagnosisActionKind, type TechnicalDetailEntry } from "@/lib/serverDiagnosis";
import { cn } from "@/lib/utils";

type Tone = "default" | "console";

export function DiagnosisAction({
  serverName,
  actionKind,
  canManage,
  onRetry,
  tone = "default",
}: {
  serverName: string;
  actionKind?: DiagnosisActionKind;
  canManage: boolean;
  onRetry?: () => void;
  tone?: Tone;
}) {
  const { t } = useTranslation("servers");
  if (!actionKind) return null;
  if ((actionKind === "settings" || actionKind === "files") && !canManage) return null;

  const btnClass = cn(
    "h-7 gap-1.5 text-xs",
    tone === "console" && "border-zinc-700 bg-zinc-800/80 text-zinc-100 hover:bg-zinc-700 hover:text-white",
  );

  if (actionKind === "settings") {
    return (
      <Button type="button" size="sm" variant="outline" asChild className={btnClass}>
        <Link to={`/servers/${serverName}/settings`}>
          <Settings className="h-3.5 w-3.5" aria-hidden="true" />
          {t("diag_open_settings")}
        </Link>
      </Button>
    );
  }
  if (actionKind === "files") {
    return (
      <Button type="button" size="sm" variant="outline" asChild className={btnClass}>
        <Link to={`/servers/${serverName}/files`}>
          <FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />
          {t("diag_open_files")}
        </Link>
      </Button>
    );
  }
  if (!onRetry) return null;
  return (
    <Button type="button" size="sm" variant="outline" onClick={onRetry} className={btnClass}>
      <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
      {t("diag_retry_check")}
    </Button>
  );
}

/** TechnicalDetails folds raw cluster diagnostics and owner-only kubectl recovery steps. */
export function TechnicalDetails({
  entries,
  rawLine,
  hostRecoveryServer,
  tone = "default",
  className,
}: {
  entries: TechnicalDetailEntry[];
  rawLine?: string;
  hostRecoveryServer?: string;
  tone?: Tone;
  className?: string;
}) {
  const { t } = useTranslation("servers");
  const commands = hostRecoveryServer ? hostRecoveryCommands(hostRecoveryServer) : null;
  if (entries.length === 0 && !rawLine && !commands) return null;

  const dark = tone === "console";
  return (
    <details
      className={cn(
        "group rounded-md border text-xs",
        dark ? "border-zinc-800 bg-zinc-950/60 text-zinc-300" : "border-border/80 bg-muted/40 text-foreground",
        className,
      )}
    >
      <summary
        className={cn(
          "flex cursor-pointer list-none items-center gap-1.5 px-2.5 py-1.5 font-medium select-none",
          dark ? "text-zinc-400 hover:text-zinc-200" : "text-muted-foreground hover:text-foreground",
        )}
      >
        <ChevronRight className="h-3.5 w-3.5 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" />
        {t("diag_technical_details")}
      </summary>
      <div className={cn("space-y-2.5 border-t px-3 py-2.5", dark ? "border-zinc-800/80" : "border-border/60")}>
        {rawLine && (
          <pre className={cn("max-h-48 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] leading-relaxed", dark ? "text-zinc-300" : "text-foreground/90")}>
            {rawLine}
          </pre>
        )}
        {entries.length > 0 && (
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-[11px]">
            {entries.map((entry, idx) => (
              <div key={`${entry.labelKey}-${idx}`} className="contents">
                <dt className={dark ? "text-zinc-500" : "text-muted-foreground"}>{t(entry.labelKey)}</dt>
                <dd className={cn("break-all font-mono", dark ? "text-zinc-200" : "text-foreground")}>{entry.value}</dd>
              </div>
            ))}
          </dl>
        )}
        {commands && (
          <div className={cn("space-y-2 border-t pt-2.5", dark ? "border-zinc-800/80" : "border-border/60")}>
            <p className={cn("font-medium", dark ? "text-zinc-200" : "text-foreground")}>{t("host_recovery")}</p>
            <p className={cn("leading-relaxed", dark ? "text-zinc-400" : "text-muted-foreground")}>{t("host_recovery_hint")}</p>
            <pre
              className={cn(
                "overflow-x-auto whitespace-pre-wrap rounded p-2.5 font-mono text-[11px]",
                dark ? "bg-zinc-900 text-zinc-200" : "bg-muted text-foreground",
              )}
            >
              {commands}
            </pre>
            <p className={cn("leading-relaxed", dark ? "text-zinc-400" : "text-muted-foreground")}>{t("host_recovery_verify")}</p>
          </div>
        )}
      </div>
    </details>
  );
}
