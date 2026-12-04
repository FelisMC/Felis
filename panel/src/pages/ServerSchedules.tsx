import { useState } from "react";
import { useParams } from "react-router-dom";
import { AlertTriangle, Archive, CalendarClock, Info, Megaphone, Plus, RotateCw, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { EmptyState, ErrorState, Loading, NotYours, RefreshError } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { api, humanizeError } from "@/lib/api";
import { useAsync, usePolling, STATUS_POLL_FAST_MS, STATUS_POLL_SLOW_MS } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { canManageRole, ownershipPending, resolveServerAccessRole } from "@/lib/ownership";
import type { Schedule } from "@/lib/types";
import { ScheduleDialog, Why } from "./schedules/ScheduleDialog";
import { ScheduleRow } from "./schedules/ScheduleRow";
import { browserZone, commandsOf, draftsOf, fromSchedule, newForm, stepsText, titleOf, toInput, warns, type Form } from "./schedules/schedule.utils";

export function ServerSchedules() {
  const { name = "" } = useParams();
  const { t, i18n } = useTranslation("schedules");
  const { isAdmin, loading: tierLoading } = useTier();
  const statusQ = useAsync(() => api.status(name), [name]);
  const mineQ = useAsync(() => (isAdmin ? Promise.resolve([]) : api.myServers()), [isAdmin, name]);
  // Ownership resolves from /me/servers for a non-admin; the list is read only
  // once the viewer is known to own the server (the route answers 403 otherwise).
  const pending = ownershipPending(tierLoading, isAdmin, mineQ.data, mineQ.error);
  const owned = statusQ.data ? canManageRole(resolveServerAccessRole(isAdmin, statusQ.data, mineQ.data, name)) : false;
  const listQ = useAsync(() => (owned ? api.listSchedules(name) : Promise.resolve(null)), [name, owned]);
  // A run in progress steps on every few seconds (and takes the server with it),
  // so both reads follow it closely; otherwise slowly, for the next runs and the
  // results of runs that came due.
  const running = (listQ.data?.schedules ?? []).some((s) => s.run_state !== "");
  const pollMs = running ? STATUS_POLL_FAST_MS : STATUS_POLL_SLOW_MS;
  usePolling(statusQ.reload, pollMs);
  usePolling(listQ.reload, pollMs);

  const [msg, setMsg] = useState<{ kind: "success" | "error"; text: string } | null>(null);
  const [editor, setEditor] = useState<{ editing: Schedule | null; form: Form } | null>(null);
  const [runTarget, setRunTarget] = useState<Schedule | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Schedule | null>(null);
  const [toggling, setToggling] = useState<number | null>(null);

  function openCreate(over: Partial<Form> = {}) {
    setMsg(null);
    setEditor({ editing: null, form: newForm(over) });
  }

  // The switch resaves the whole schedule with `enabled` flipped, and a one-time task whose moment has passed opens the editor instead.
  async function toggle(s: Schedule) {
    if (!s.enabled && s.run_once_at && Date.parse(s.run_once_at) <= Date.now()) {
      setMsg(null);
      setEditor({ editing: s, form: { ...fromSchedule(s), enabled: true } });
      return;
    }
    setToggling(s.id);
    setMsg(null);
    try {
      const input = { ...toInput({ ...fromSchedule(s), enabled: !s.enabled }), run_once_at: s.run_once_at };
      await api.updateSchedule(name, s.id, input);
      setMsg({ kind: "success", text: t(s.enabled ? "toggled_off" : "toggled_on", { name: titleOf(s, t) }) });
      listQ.reload();
    } catch (e) {
      setMsg({ kind: "error", text: humanizeError(e) });
    } finally {
      setToggling(null);
    }
  }


  if (statusQ.loading && !statusQ.data) {
    return (
      <>
        <Loading />
      </>
    );
  }
  if (statusQ.error && !statusQ.data) {
    return (
      <>
        <ErrorState error={statusQ.error} onRetry={statusQ.reload} />
      </>
    );
  }
  if (!statusQ.data) return null;

  const now = Date.now();
  const locale = i18n.language;
  const browser = browserZone();
  const list = listQ.data;
  const full = !!list && list.schedules.length >= list.limit;
  const templates: [string, LucideIcon, () => Partial<Form>][] = [
    ["template_restart", RotateCw, () => ({})],
    ["template_backup", Archive, () => ({ steps: draftsOf([{ type: "backup" }]), time: "05:00" })],
    [
      "template_announce",
      Megaphone,
      () => ({
        steps: draftsOf([{ type: "command", command: t("template_announce_command") }]),
        mode: "interval",
        every: 30,
        warn: 0,
      }),
    ],
  ];

  const header = (
    <TabHeader
      description={t("servers:schedules_link_desc")}
      actions={
        <div className="flex items-center gap-2">
          {owned && list && (
            <Why why={full ? t("limit_reached", { limit: list.limit }) : undefined}>
              <Button size="sm" onClick={() => openCreate()} disabled={full}>
                <Plus className="h-4 w-4" />
                {t("new_task")}
              </Button>
            </Why>
          )}
        </div>
      }
    />
  );

  let body: React.ReactNode;
  if (listQ.error && !list) {
    body =
      (listQ.error as { code?: string }).code === "schedules_unavailable" ? (
        <Card>
          <CardContent className="flex flex-col items-center gap-2 py-12 text-center">
            <CalendarClock className="h-7 w-7 text-muted-foreground" />
            <p className="font-medium">{t("unavailable_title")}</p>
            <p className="max-w-md text-sm text-muted-foreground">{t("unavailable_body")}</p>
          </CardContent>
        </Card>
      ) : (
        <ErrorState error={listQ.error} onRetry={listQ.reload} />
      );
  } else if (!list) {
    body = <Loading />;
  } else {
    body = (
      <>
        {!!listQ.error && <RefreshError error={listQ.error} />}
        {list.schedules.length === 0 ? (
          <EmptyState title={t("empty_title")} hint={t("empty_hint")}>
            <div className="flex flex-wrap justify-center gap-2 px-4">
              {templates.map(([key, Icon, over]) => (
                <Button key={key} size="sm" variant="outline" onClick={() => openCreate(over())}>
                  <Icon className="h-4 w-4" />
                  {t(key)}
                </Button>
              ))}
            </div>
          </EmptyState>
        ) : (
          <Card className="overflow-hidden">
            <ul className="divide-y divide-border">
              {list.schedules.map((s) => (
                <ScheduleRow
                  key={s.id}
                  s={s}
                  now={now}
                  locale={locale}
                  browser={browser}
                  toggling={toggling === s.id}
                  onToggle={() => void toggle(s)}
                  onRun={() => setRunTarget(s)}
                  onEdit={() => {
                    setMsg(null);
                    setEditor({ editing: s, form: fromSchedule(s) });
                  }}
                  onDelete={() => setDeleteTarget(s)}
                />
              ))}
            </ul>
          </Card>
        )}
        <Card className="border-dashed bg-transparent">
          <CardContent className="text-xs text-muted-foreground">
            <p className="mb-2 flex items-center gap-1.5 font-medium text-foreground">
              <Info className="h-3.5 w-3.5" />
              {t("notes_title")}
            </p>
            <ul className="list-disc space-y-1 pl-5">
              <li>{t("note_timing")}</li>
              <li>{t("note_steps")}</li>
              <li>{t("note_skip")}</li>
              <li>{t("note_owner")}</li>
              <li>{t("note_run_now")}</li>
            </ul>
          </CardContent>
        </Card>
      </>
    );
  }

  function renderScheduleBody() {
    if (pending) return <Loading />;
    if (mineQ.error) return <ErrorState error={mineQ.error} onRetry={mineQ.reload} />;
    if (!owned) return <NotYours title={t("not_yours_title")} body={t("not_yours_body")} />;
    return (
      <div className="space-y-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <p className="text-sm text-muted-foreground">{t("subtitle")}</p>
          {list && (
            <span className="text-xs tabular-nums text-muted-foreground">
              {t("count", { count: list.schedules.length, limit: list.limit })}
            </span>
          )}
        </div>
        {msg && <MessageLine kind={msg.kind} message={msg.text} />}
        {body}
      </div>
    );
  }

  return (
    <>
      {header}
      {!!statusQ.error && <RefreshError error={statusQ.error} className="mb-4" />}
      {renderScheduleBody()}

      {editor && (
        <ScheduleDialog
          serverName={name}
          editing={editor.editing}
          initial={editor.form}
          onClose={() => setEditor(null)}
          onSaved={(s) => {
            setMsg({ kind: "success", text: t(editor.editing ? "saved" : "created", { name: titleOf(s, t) }) });
            setEditor(null);
            listQ.reload();
          }}
        />
      )}

      {runTarget && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setRunTarget(null);
          }}
          title={t("run_title", { name: titleOf(runTarget, t) })}
          description={
            <>
              <span className="block">{t("run_body", { steps: stepsText(runTarget.steps, t) })}</span>
              {commandsOf(runTarget.steps).map((command, i) => (
                <code key={i} className="mt-2 block break-all rounded bg-muted px-2 py-1 font-mono text-xs text-foreground">
                  {command}
                </code>
              ))}
              {warns(runTarget.steps) && (
                <span className="mt-3 flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2.5 text-amber-700 dark:text-amber-300">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                  {t("run_kick")}
                </span>
              )}
              {runTarget.max_runs > 0 && (
                <span className="mt-3 block">{t("run_counts", { max: runTarget.max_runs })}</span>
              )}
              <span className="mt-3 block">{t("run_keeps_next")}</span>
            </>
          }
          confirmLabel={t("run_confirm")}
          confirmVariant={warns(runTarget.steps) ? "destructive" : "default"}
          onConfirm={async () => {
            await api.runSchedule(name, runTarget.id);
            setMsg({ kind: "success", text: t("run_started", { name: titleOf(runTarget, t) }) });
            listQ.reload();
          }}
        />
      )}

      {deleteTarget && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setDeleteTarget(null);
          }}
          title={t("delete_title", { name: titleOf(deleteTarget, t) })}
          description={t("delete_body")}
          confirmLabel={t("delete_confirm")}
          onConfirm={async () => {
            await api.deleteSchedule(name, deleteTarget.id);
            setMsg({ kind: "success", text: t("deleted", { name: titleOf(deleteTarget, t) }) });
            listQ.reload();
          }}
        />
      )}
    </>
  );
}
