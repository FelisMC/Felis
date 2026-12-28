import { AlertCircle, ChevronDown, Terminal, XCircle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { BuildError } from "@/components/BuildError";
import { BuildFailureDocsLink } from "@/components/BuildFailureDocsLink";
import { BuildStatusBadge } from "@/components/BuildStatusBadge";
import { LogConsole } from "@/components/LogConsole";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { Build } from "@/lib/types";
import { cn } from "@/lib/utils";
import { BuildScanPanel } from "../BuildScanPanel";
import { BUILD_ROW_GRID, formatDuration, isActive } from "./imageBuild.utils";

export function ImageBuildRow({
  build,
  locale,
  now,
  isOwnBuild,
  logsOpen,
  logsUrl,
  onToggleLogs,
  onCancel,
}: {
  build: Build;
  locale: string;
  now: number;
  isOwnBuild: boolean;
  logsOpen: boolean;
  logsUrl: string;
  onToggleLogs: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation("admin");
  const imageTitle = [
    `${t("image_ref_label")}: ${build.image_ref}`,
    build.base_image ? `${t("base_image_label")}: ${build.base_image}` : "",
    build.context_ref ? `${t("context_ref_label")}: ${build.context_ref}` : "",
  ]
    .filter(Boolean)
    .join("\n");

  return (
    <li className={cn("px-4 py-3 text-xs transition-colors", logsOpen ? "bg-primary/5" : "hover:bg-accent/40")}>
      <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-2", BUILD_ROW_GRID)}>
        <div className="flex w-full min-w-0 flex-col gap-0.5 md:w-auto">
          <span className="font-mono font-medium text-foreground select-all truncate" title={imageTitle}>
            {build.image_ref}
          </span>
          <span className="font-mono text-[10px] text-muted-foreground select-all">{build.id}</span>
          {build.status === "failed" && build.error && (
            <div className="flex items-start gap-1.5 text-[11px] text-destructive font-medium mt-0.5 select-text">
              <AlertCircle className="h-3.5 w-3.5 mt-px shrink-0 text-destructive/80" />
              <div className="min-w-0 space-y-0.5">
                <BuildError error={build.error} />
                <BuildFailureDocsLink />
              </div>
            </div>
          )}
        </div>

        <div className="md:flex md:justify-center">
          <BuildStatusBadge
            status={build.status}
            title={build.status === "pending" ? t("build_queued_hint") : undefined}
            className="w-[80px] shrink-0 justify-center px-0 py-0.5 text-[10px] font-semibold uppercase tracking-wider"
          >
            {t(`build_status_${build.status}`)}
          </BuildStatusBadge>
        </div>

        <div className="flex min-w-0 flex-1 items-center text-muted-foreground" title={build.requested_by}>
          {isOwnBuild && (
            <Badge variant="outline" className="mr-1.5 shrink-0 px-1.5 py-0 text-[10px] font-medium">
              {t("build_requested_by_you")}
            </Badge>
          )}
          <span className="truncate">{build.requested_by || "—"}</span>
        </div>

        <div className="h-0 basis-full md:hidden" aria-hidden="true" />

        <div className="text-muted-foreground whitespace-nowrap md:text-center" title={formatAbsolute(build.created_at, locale)}>
          {formatRelative(build.created_at, now, locale)}
        </div>

        <div className="font-mono text-muted-foreground whitespace-nowrap md:text-center">
          {formatDuration(build.created_at, build.finished_at, t) || "—"}
        </div>

        <div className="ml-auto flex items-center justify-end gap-1.5 md:ml-0">
          {isActive(build) && (
            <Button
              variant="ghost"
              size="sm"
              onClick={onCancel}
              className="h-7 px-2 text-[11px] gap-1 font-semibold text-rose-500 hover:text-rose-600 hover:bg-rose-500/10 transition-colors"
            >
              <XCircle className="h-3 w-3" />
              {t("cancel_build_btn")}
            </Button>
          )}
          <Button
            variant="ghost"
            size="sm"
            aria-expanded={logsOpen}
            onClick={onToggleLogs}
            className={cn(
              "h-7 px-2 text-[11px] gap-1 font-semibold transition-colors",
              logsOpen
                ? "bg-primary/10 text-primary hover:bg-primary/15"
                : "text-muted-foreground hover:text-foreground hover:bg-accent",
            )}
          >
            <Terminal className="h-3 w-3" />
            <span>{t("view_logs_btn")}</span>
            <ChevronDown className={cn("h-3 w-3 transition-transform duration-200", logsOpen && "rotate-180")} />
          </Button>
        </div>
      </div>

      {logsOpen && (
        <>
          <BuildScanPanel build={build} />
          <div className="mt-3 h-[300px] flex flex-col">
            <LogConsole url={logsUrl} />
          </div>
        </>
      )}
    </li>
  );
}
