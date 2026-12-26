import { useEffect, useState, type SubmitEvent } from "react";
import { Calendar, Clock, Globe } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { StatCard } from "@/components/StatCard";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { api, errorCode, humanizeError } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { formatAbsolute } from "@/lib/format";
import { useAsync, useRefreshSignal, useUnsavedGuard, type ActionMessage } from "@/lib/hooks";
import type { UpdateWindow } from "@/lib/types";
import { browserZone, localInput } from "@/pages/schedules/schedule.utils";
import { PanelUpdateCard } from "../PanelUpdateCard";
import { windowStatus, type WindowStatus } from "./updateWindow.utils";

const STAT_TEXT = "text-sm sm:text-base";
const STATUS_COLOR: Record<WindowStatus, string> = {
  unset: "text-zinc-500",
  pending: "text-blue-500",
  active: "text-emerald-500",
  expired: "text-zinc-500",
};

const inputOf = (instant: string | null) => (instant ? localInput(instant, browserZone()) : "");

export function UpdateWindowSection({ cluster }: { cluster: boolean }) {
  const { t, i18n } = useTranslation("admin");
  const { data, error, loading, reload } = useAsync(api.getUpdateWindow, []);
  const [message, setMessage] = useState<ActionMessage | null>(null);
  const [start, setStart] = useState("");
  const [end, setEnd] = useState("");
  const [pending, setPending] = useState<"save" | "clear" | null>(null);
  const busy = pending !== null || loading;
  const dirty = data !== null && (start !== inputOf(data.start) || end !== inputOf(data.end));
  useUnsavedGuard(dirty);
  useRefreshSignal(reload, dirty);

  useEffect(() => {
    if (!data) return;
    setStart(inputOf(data.start));
    setEnd(inputOf(data.end));
  }, [data]);

  if (loading && !data) return <Loading />;
  if (error) return <ErrorState error={error} onRetry={reload} />;

  const status = windowStatus(data, serverNow());

  async function store(action: "save" | "clear", window: UpdateWindow) {
    setPending(action);
    setMessage(null);
    try {
      await api.setUpdateWindow({ ...window, revision: data?.revision });
      setMessage({ kind: "success", text: t(`updates_${action}_success`) });
      reload();
    } catch (err) {
      const conflict = errorCode(err) === "conflict";
      setMessage({ kind: "error", text: conflict ? t("host_settings_changed") : humanizeError(err) });
      if (conflict) reload();
    } finally {
      setPending(null);
    }
  }

  function submit(e: SubmitEvent) {
    e.preventDefault();
    const from = new Date(start);
    const to = new Date(end);
    if (to <= from) {
      setMessage({ kind: "error", text: t("updates_validation_order") });
      return;
    }
    void store("save", { start: from.toISOString(), end: to.toISOString() });
  }

  return (
    <div className="space-y-6">
      {!cluster && <PanelUpdateCard windowClosed={status === "pending"} />}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
        <StatCard
          icon={Clock}
          label={t("updates_stat_status")}
          value={t(`updates_status_${status}`)}
          valueClass={`${STAT_TEXT} ${STATUS_COLOR[status]}`}
        />
        <StatCard
          icon={Calendar}
          label={t("updates_stat_start")}
          value={data?.start ? formatAbsolute(data.start, i18n.language) : "—"}
          valueClass={STAT_TEXT}
        />
        <StatCard
          icon={Calendar}
          label={t("updates_stat_end")}
          value={data?.end ? formatAbsolute(data.end, i18n.language) : "—"}
          valueClass={STAT_TEXT}
        />
        <StatCard icon={Globe} label={t("updates_stat_timezone")} value={browserZone()} valueClass={STAT_TEXT} />
      </div>

      <Card className="w-full">
        <CardHeader>
          <CardTitle>{t("updates_set_title")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-6 text-sm">
          <p className="text-muted-foreground leading-relaxed">{t("updates_window_advisory")}</p>
          {(status === "unset" || status === "expired") && (
            <p className="text-muted-foreground bg-muted/15 border border-dashed border-border rounded-lg p-4 leading-relaxed">
              {t(`updates_current_${status}`)}
            </p>
          )}

          <form onSubmit={submit} className="space-y-5">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <FormField id="startTime" label={`${t("updates_start_label")} *`}>
                <Input
                  id="startTime"
                  type="datetime-local"
                  value={start}
                  onChange={(e) => setStart(e.target.value)}
                  disabled={busy}
                  required
                />
              </FormField>
              <FormField id="endTime" label={`${t("updates_end_label")} *`}>
                <Input
                  id="endTime"
                  type="datetime-local"
                  value={end}
                  onChange={(e) => setEnd(e.target.value)}
                  disabled={busy}
                  required
                />
              </FormField>
            </div>

            <p className="text-[11px] text-muted-foreground leading-normal bg-muted/15 border border-border/40 rounded p-3">
              {t("updates_timezone_hint", { tz: browserZone() })}
            </p>

            {message && <MessageLine kind={message.kind} message={message.text} />}

            <div className="flex flex-wrap gap-3 pt-2">
              <Button type="submit" loading={pending === "save"} disabled={busy}>
                {t("updates_submit_btn")}
              </Button>
              {status !== "unset" && (
                <Button
                  variant="outline"
                  className="text-destructive hover:text-destructive hover:bg-destructive/10 hover:border-destructive/20"
                  loading={pending === "clear"}
                  disabled={busy}
                  onClick={() => void store("clear", { start: null, end: null })}
                >
                  {t("updates_clear_btn")}
                </Button>
              )}
            </div>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
