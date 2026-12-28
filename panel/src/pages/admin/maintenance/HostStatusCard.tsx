import { useState } from "react";
import { AlertTriangle, Bell, BellOff, CheckCircle2, EyeOff, HardDrive, Loader2, MemoryStick, Server } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { AlertMailNotice } from "@/components/AlertMailNotice";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { formatAbsolute, formatBytes, formatRelative } from "@/lib/format";
import type { AsyncState } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { HostAlert, HostOverview } from "@/lib/types";
import { cn } from "@/lib/utils";
import { HintText } from "./HintText";

interface UsageBarProps {
  used: number;
  total: number;
  label: string;
  icon: typeof HardDrive;
  warnAbove: number;
  criticalAbove?: number;
  mono?: boolean;
}

/** Usage bars change colour at the shares the watchdog warns at and calls critical; memory has a warning only. */
function UsageBar({ used, total, label, icon: Icon, warnAbove, criticalAbove, mono = false }: UsageBarProps) {
  const { t } = useTranslation("admin");
  const share = total > 0 ? Math.min(1, used / total) : 0;
  let tone = "bg-primary";
  if (criticalAbove !== undefined && share > criticalAbove) tone = "bg-destructive";
  else if (share > warnAbove) tone = "bg-amber-500";
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-3 text-sm">
        <span className="flex min-w-0 items-center gap-2">
          <Icon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className={cn("truncate text-xs", mono && "font-mono")}>{label}</span>
        </span>
        <span className="shrink-0 text-xs text-muted-foreground">{t("host_usage", { free: formatBytes(total - used), total: formatBytes(total) })}</span>
      </div>
      <div
        className="h-1.5 overflow-hidden rounded-full bg-secondary"
        role="meter"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(share * 100)}
      >
        <div className={cn("h-full rounded-full", tone)} style={{ width: `${Math.round(share * 100)}%` }} />
      </div>
    </div>
  );
}

const holds = [1, 4, 24] as const;

const unitBadge = { active: "success", activating: "info", failed: "destructive", inactive: "warning" } as const;

export function HostStatusCard({ overview }: { overview: AsyncState<HostOverview> }) {
  const { t, i18n } = useTranslation("admin");
  const [hold, setHold] = useState<string>("4");
  const [holding, setHolding] = useState(false);
  const [ignoring, setIgnoring] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const mailUnavailable = useTier().identity?.mail_available === false;
  const data = overview.data;
  const now = serverNow();
  const locale = i18n.language;
  async function setQuiet(hours: number | null) {
    setHolding(true);
    setError(null);
    try {
      await api.holdAlerts(hours === null ? null : new Date(serverNow() + hours * 3600_000).toISOString());
      overview.reload();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setHolding(false);
    }
  }
  async function setIgnored(key: string, ignored: boolean) {
    setIgnoring(key);
    setError(null);
    try {
      await api.ignoreAlert(key, ignored);
      overview.reload();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setIgnoring(null);
    }
  }
  const summary = (a: HostAlert) => (locale.startsWith("zh") ? a.summary : a.summary_en) || a.summary_en || a.summary;
  function mailState(a: HostAlert) {
    if (a.notified) return ` · ${t("host_alert_mailed", { time: formatRelative(a.notified, now, locale) })}`;
    return mailUnavailable ? "" : ` · ${t("host_alert_pending")}`;
  }
  const open = data?.alerts.filter((a) => !a.ignored) ?? [];
  const ignored = data?.ignored ?? [];
  const watched = data?.units.some((u) => u.name === "felis-watchdog") ?? false;
  const calm = open.length === 0 && watched && !data?.alertsError;
  const alertsHeading = calm ? t("host_alerts_none") : t("host_alerts_title");
  const failedUnits = data?.units.filter((u) => u.active === "failed" || u.active === "inactive") ?? [];
  function unitLastRun(last: string | undefined, idle: boolean) {
    if (idle) return t("host_unit_offsite_idle");
    if (!last) return t("host_unit_never");
    return t("host_unit_last", { time: formatRelative(last, now, locale) });
  }
  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center gap-3">
        <CardTitle className="flex items-center gap-2"><Server className="h-4 w-4 text-primary" aria-hidden="true" />{t("host_status_title")}</CardTitle>
        {data && <span className="text-xs text-muted-foreground">{data.host} · {data.version}</span>}
      </CardHeader>
      <CardContent className="space-y-6">
        {overview.loading && !data && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("host_status_loading")}
          </p>
        )}
        {overview.error != null && <MessageLine kind="error" message={humanizeError(overview.error)} />}
        {data && <>
          {(data.disks.length > 0 || data.memory) && (
            <div className="space-y-2">
              <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                {data.disks.map((d) => (
                  <UsageBar key={d.path} icon={HardDrive} mono label={d.path} used={d.total - d.available} total={d.total} warnAbove={0.85} criticalAbove={0.9} />
                ))}
                {data.memory && (
                  <UsageBar
                    icon={MemoryStick}
                    label={t("host_memory")}
                    used={data.memory.total - data.memory.available}
                    total={data.memory.total}
                    warnAbove={0.9}
                  />
                )}
              </div>
              {data.measuredAt && <p className="text-xs text-muted-foreground">{t("host_measured_at", { time: formatRelative(data.measuredAt, now, locale) })}</p>}
            </div>
          )}

          <section aria-label={t("host_alerts_title")} className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h3 className="flex items-center gap-2 text-sm font-semibold">
                {open.length > 0 && <AlertTriangle className="h-4 w-4 text-destructive" aria-hidden="true" />}
                {calm && <CheckCircle2 className="h-4 w-4 text-primary" aria-hidden="true" />}
                {open.length ? t("host_alerts_open", { count: open.length }) : alertsHeading}
              </h3>
              {watched && <div className="flex flex-wrap items-center gap-2">
                {data.quietUntil ? <>
                  <Badge variant="muted" className="gap-1"><BellOff className="h-3 w-3" />{t("host_quiet_until", { time: formatAbsolute(data.quietUntil, locale) })}</Badge>
                  <Button variant="outline" size="sm" disabled={holding} onClick={() => void setQuiet(null)}>{t("host_quiet_lift")}</Button>
                </> : <>
                  <Select value={hold} onValueChange={setHold} disabled={holding}>
                    <SelectTrigger className="h-8 w-32" aria-label={t("host_quiet_duration")}><SelectValue /></SelectTrigger>
                    <SelectContent>{holds.map((h) => <SelectItem key={h} value={String(h)}>{t("host_quiet_hours", { count: h })}</SelectItem>)}</SelectContent>
                  </Select>
                  <Button variant="outline" size="sm" disabled={holding} onClick={() => void setQuiet(Number(hold))}>
                    {holding ? <Loader2 className="animate-spin" /> : <BellOff />}
                    {t("host_quiet_hold")}
                  </Button>
                </>}
              </div>}
            </div>
            {watched && <p className="text-xs leading-relaxed text-muted-foreground">{t("host_quiet_hint")}</p>}
            {watched && <AlertMailNotice />}
            {data.alertsError && <MessageLine kind="error" message={t("host_alerts_unreadable", { error: data.alertsError })} />}
            {open.length > 0 && <ul className="divide-y divide-border rounded-lg border border-border">
              {open.map((a) => (
                <li key={a.key} className="flex items-start gap-3 p-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant={a.severity === "critical" ? "destructive" : "muted"}>{t(`host_severity_${a.severity}`)}</Badge>
                      <span className="text-sm font-medium">{summary(a)}</span>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      <code>{a.key}</code> · {t("host_alert_since", { time: formatRelative(a.firstSeen, now, locale) })}
                      {mailState(a)}
                    </p>
                    <HintText finding={a} zh={locale.startsWith("zh")} />
                  </div>
                  {data.ignored && (
                    <Button
                      variant="outline"
                      size="sm"
                      className="shrink-0"
                      disabled={ignoring !== null}
                      aria-label={t("host_alert_ignore_label", { key: a.key })}
                      onClick={() => void setIgnored(a.key, true)}
                    >
                      {ignoring === a.key ? <Loader2 className="animate-spin" /> : <EyeOff />}
                      {t("host_alert_ignore")}
                    </Button>
                  )}
                </li>
              ))}
            </ul>}
            {ignored.length > 0 && (
              <details className="group rounded-lg border border-border">
                <summary className="flex cursor-pointer items-center gap-2 px-3 py-2 text-sm text-muted-foreground">
                  <EyeOff className="h-4 w-4" aria-hidden="true" />{t("host_ignored_title", { count: ignored.length })}
                </summary>
                <div className="space-y-2 border-t border-border p-3">
                  <p className="text-xs leading-relaxed text-muted-foreground">{t("host_ignored_hint")}</p>
                  <ul className="divide-y divide-border">
                    {ignored.map((key) => {
                      const firing = data.alerts.find((a) => a.key === key);
                      return (
                        <li key={key} className="flex items-center gap-3 py-2">
                          <div className="min-w-0 flex-1">
                            <p className="truncate text-sm">{firing ? summary(firing) : <code>{key}</code>}</p>
                            <p className="text-xs text-muted-foreground">{firing ? <code>{key}</code> : t("host_ignored_idle")}</p>
                          </div>
                          <Button
                            variant="outline"
                            size="sm"
                            className="shrink-0"
                            disabled={ignoring !== null}
                            aria-label={t("host_alert_restore_label", { key })}
                            onClick={() => void setIgnored(key, false)}
                          >
                            {ignoring === key ? <Loader2 className="animate-spin" /> : <Bell />}
                            {t("host_alert_restore")}
                          </Button>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              </details>
            )}
          </section>

          {(data.units.length > 0 || data.proxy.address) && <section aria-label={t("host_units_title")} className="space-y-3">
            {data.units.length > 0 && <>
              <h3 className="text-sm font-semibold">{failedUnits.length ? t("host_units_problem", { count: failedUnits.length }) : t("host_units_title")}</h3>
              <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                {data.units.map((u) => {
                  // The off-site task still runs on schedule without a target, copying nothing.
                  const idle = u.name === "felis-offsite" && !data.offsite.configured;
                  return (
                    <li key={u.name} className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
                      <span className="min-w-0" title={u.name}>
                        <span className="block truncate text-sm">{t(`host_unit_name_${u.name}`, { defaultValue: u.name })}</span>
                        <span className="block truncate text-[11px] text-muted-foreground">{unitLastRun(u.last, idle)}</span>
                      </span>
                      <Badge className="shrink-0" variant={idle ? "muted" : unitBadge[u.active]}>
                        {idle ? t("offsite_state_off") : t(`host_unit_${u.active}`)}
                      </Badge>
                    </li>
                  );
                })}
              </ul>
            </>}
            {data.proxy.address && (
              <p className="text-xs text-muted-foreground">
                {t(data.proxy.reachable ? "host_proxy_ok" : "host_proxy_down", { address: data.proxy.address })}
              </p>
            )}
          </section>}
        </>}
        {error && <MessageLine kind="error" message={error} />}
      </CardContent>
    </Card>
  );
}
