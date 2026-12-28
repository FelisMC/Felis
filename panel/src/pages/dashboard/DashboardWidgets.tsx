import { Link } from "react-router";
import { AlertTriangle, ArrowRight, Loader2, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Loading, ErrorState } from "@/components/States";
import { api, humanizeError } from "@/lib/api";
import { auditActionLabel } from "@/lib/auditLabels";
import { formatAbsolute } from "@/lib/format";
import { useAsync, type AsyncState } from "@/lib/hooks";
import { cn } from "@/lib/utils";

const RECENT_AUDIT_COUNT = 10;
// Viewing actions repeat on every reconnect and would push the changes out of the short list.
const RECENT_AUDIT_HIDDEN = ["console.attach", "image.build.logs"];

const METER_TONE_CLASS = {
  accent: "bg-primary",
  danger: "bg-destructive",
  default: "bg-foreground/35",
} as const;

function formatAuditClock(iso: string, now: number, locale: string): string {
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return "";
  const ref = new Date(now);
  const sameDay =
    d.getFullYear() === ref.getFullYear() &&
    d.getMonth() === ref.getMonth() &&
    d.getDate() === ref.getDate();
  return sameDay
    ? d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false })
    : d.toLocaleString(locale, { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
}

export function RecentAudit({ className }: { className?: string }) {
  const { t, i18n } = useTranslation("dashboard");
  const audit = useAsync(
    () => api.listAudit({ limit: RECENT_AUDIT_COUNT, exclude_action: RECENT_AUDIT_HIDDEN }),
    [],
  );
  const now = Date.now();

  function renderAuditContent() {
    if (audit.error && !audit.data) return <ErrorState error={audit.error} onRetry={audit.reload} />;
    if (!audit.data) return <Loading />;
    if (audit.data.entries.length === 0) {
      return <p className="p-4 text-xs text-muted-foreground">{t("audit_empty")}</p>;
    }
    return (
      <ul className="divide-y divide-border/50 text-xs">
        {audit.data.entries.map((entry) => (
          <li
            key={entry.id}
            className="flex min-h-[56px] items-center justify-between gap-3 px-3.5 py-2.5 transition-colors hover:bg-accent/40"
          >
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="truncate font-medium leading-4 text-foreground" title={entry.action}>
                  {auditActionLabel(t, entry.action)}
                </span>
                {entry.server_name && (
                  <span
                    className="min-w-0 max-w-[50%] truncate rounded border border-border bg-muted px-1.5 font-mono text-[10.5px] leading-4 text-muted-foreground"
                    title={entry.server_name}
                  >
                    {entry.server_name}
                  </span>
                )}
              </div>
              <div className="mt-1 truncate text-[11px] leading-4 text-muted-foreground" title={entry.actor}>
                {entry.actor}
              </div>
            </div>
            <time
              dateTime={entry.created_at}
              title={formatAbsolute(entry.created_at, i18n.language)}
              className="shrink-0 whitespace-nowrap font-mono text-[11px] text-muted-foreground tabular-nums"
            >
              {formatAuditClock(entry.created_at, now, i18n.language)}
            </time>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <Card className={cn("flex h-full min-h-0 flex-col overflow-hidden", className)}>
      <CardHeader className="min-h-10 shrink-0 flex-row items-center justify-between gap-3 py-2">
        <CardTitle>{t("audit_title")}</CardTitle>
        <Button variant="outline" size="sm" asChild className="group h-6 px-2 text-[11px]">
          <Link to="/admin/audit">
            {t("audit_view_all")}
            <ArrowRight className="h-3 w-3 transition-transform duration-150 ease-out group-hover:translate-x-0.5" />
          </Link>
        </Button>
      </CardHeader>
      <CardContent className="min-h-0 flex-1 overflow-y-auto p-0 max-h-[282px] min-[87.5rem]:max-h-none">
        {renderAuditContent()}
      </CardContent>
    </Card>
  );
}

export function LinkRow({ link, staff, teamMode }: { link: AsyncState<{ linked: boolean }>; staff: boolean; teamMode: boolean }) {
  const { t } = useTranslation("dashboard");
  const memberDesc = teamMode ? "team_unlinked_desc" : "account_unlinked_desc";

  if (link.error) {
    return (
      <div className="space-y-2 px-3.5 py-2.5 text-xs">
        <div role="alert" className="space-y-0.5">
          <div className="flex items-center gap-1.5 font-medium text-foreground">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-destructive" />
            <span>{t("link_status_failed")}</span>
          </div>
          <p className="text-[11px] leading-relaxed text-muted-foreground">{humanizeError(link.error)}</p>
        </div>
        <Button variant="outline" size="sm" className="w-full" onClick={link.reload} disabled={link.loading}>
          <RefreshCw className={link.loading ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
          {t("common:try_again")}
        </Button>
      </div>
    );
  }

  if (!link.data) {
    return (
      <div className="flex items-center gap-2 px-3.5 py-2.5 text-xs text-muted-foreground">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        {t("link_status_checking")}
      </div>
    );
  }

  if (link.data.linked) {
    return (
      <div className="flex items-center justify-between gap-2 px-3.5 py-2 text-xs">
        <span className="inline-flex min-w-0 items-center gap-1.5 text-foreground">
          <span aria-hidden="true" className="h-[5.5px] w-[5.5px] shrink-0 rounded-full bg-primary" />
          <span className="truncate">{t("account_linked_title")}</span>
        </span>
        <Button variant="outline" size="sm" asChild className="h-6 shrink-0 px-2 text-[11px]">
          <Link to="/account">{t("manage_game_character")}</Link>
        </Button>
      </div>
    );
  }

  return (
    <div className="space-y-2 px-3.5 py-2.5 text-xs">
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 font-medium text-amber-600 dark:text-amber-400">
          <span aria-hidden="true" className="h-[5.5px] w-[5.5px] shrink-0 rounded-full bg-amber-500" />
          <span>{t("account_unlinked_title")}</span>
        </div>
        <p className="text-[11px] leading-relaxed text-muted-foreground">
          {t(staff ? "staff_unlinked_desc" : memberDesc)}
        </p>
      </div>
      <Button variant={teamMode ? "outline" : "default"} size="sm" asChild className="w-full">
        <Link to="/account">
          {t("go_link")} <ArrowRight className="h-3 w-3" />
        </Link>
      </Button>
    </div>
  );
}

export function SummaryMetric({
  label,
  value,
  suffix,
  pct,
  tone = "default",
}: {
  label: string;
  value: React.ReactNode;
  suffix?: React.ReactNode;
  pct: number;
  tone?: "default" | "accent" | "danger";
}) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[11px] text-muted-foreground">{label}</span>
      <div className="flex items-baseline gap-1 font-mono text-[19px] font-semibold leading-tight tracking-tight text-foreground tabular-nums">
        <span className={tone === "danger" ? "text-destructive" : undefined}>{value}</span>
        {suffix && <span className="text-xs font-normal text-muted-foreground">{suffix}</span>}
      </div>
      <div className="mt-1 h-[2px] w-full overflow-hidden rounded-full bg-secondary">
        <div
          className={cn(
            "h-full origin-left animate-bar-grow rounded-full transition-[width,background-color] duration-500 ease-[cubic-bezier(0.22,1,0.36,1)]",
            METER_TONE_CLASS[tone ?? "default"],
          )}
          style={{ width: `${Math.min(100, Math.max(0, pct))}%` }}
        />
      </div>
    </div>
  );
}
