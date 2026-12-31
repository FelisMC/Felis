import { Checkbox } from "@/components/ui/checkbox";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Info } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { EditConflict } from "@/components/EditConflict";
import { InlineError } from "@/components/MessageLine";
import { api, errorCode, humanizeError } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { cn } from "@/lib/utils";
import type { Schedule, ScheduleStepType, ScheduleWarnMinutes } from "@/lib/types";
import { FieldNote, ScheduleStepsFieldset } from "./ScheduleStepsFieldset";
import { ScheduleTimingFields } from "./ScheduleTimingFields";
import {
  browserZone,
  DEFAULT_DELAY_SECONDS,
  draftOf,
  draftsOf,
  EVERY_OPTIONS,
  fromSchedule,
  HOURLY,
  MAX_LABEL,
  MAX_RUNS,
  MAX_STEPS,
  powers,
  problems,
  settle,
  STEP_TYPES,
  toInput,
  WARN_OPTIONS,
  warns,
  zoneList,
  type Form,
  type StepDraft,
} from "./schedule.utils";

/** ScheduleDialog stays open on a refusal and shows the server's reason above its buttons. */
export function ScheduleDialog({
  serverName,
  program,
  editing,
  initial,
  onClose,
  onSaved,
}: {
  serverName: string;
  /** A program has no game console and no players to warn. */
  program: boolean;
  editing: Schedule | null;
  initial: Form;
  onClose: () => void;
  onSaved: (s: Schedule) => void;
}) {
  const { t } = useTranslation("schedules");
  const { t: tc } = useTranslation("common");
  const id = useId();
  const [form, setForm] = useState(initial);
  const [base, setBase] = useState(editing);
  const [busy, setBusy] = useState<"load" | "save" | null>(null);
  const [conflict, setConflict] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const focusAfter = useRef<string | null>(null);
  const browser = browserZone();
  const zones = useMemo(() => zoneList(browser), [browser]);
  const bad = problems(form, t, serverNow(), base?.enabled ? base.run_count : 0);
  const invalid = Object.keys(bad).length > 0;
  const labelLength = [...form.label.trim()].length;
  const stepId = (key: number, part: string) => `${id}-step-${key}-${part}`;

  // Moving or removing a step re-renders the row the keyboard was on, so focus is placed again.
  useEffect(() => {
    const target = focusAfter.current;
    focusAfter.current = null;
    if (target) document.getElementById(target)?.focus();
  }, [form.steps]);

  function set<K extends keyof Form>(key: K, value: Form[K]) {
    setForm((f) => ({ ...f, [key]: value }));
  }

  function setSteps(update: (steps: StepDraft[]) => StepDraft[]) {
    setForm((f) => settle({ ...f, steps: update(f.steps) }));
  }

  function setStep(key: number, patch: Partial<StepDraft>) {
    setSteps((steps) => steps.map((s) => (s.key === key ? { ...s, ...patch } : s)));
  }

  function setType(key: number, type: ScheduleStepType) {
    setSteps((steps) =>
      steps.map((s) => {
        if (s.key !== key) return s;
        return { ...s, type, seconds: type === "delay" && !s.seconds ? DEFAULT_DELAY_SECONDS : s.seconds };
      }),
    );
  }

  function addStep() {
    const step = draftOf(program ? { type: "delay", seconds: Number(DEFAULT_DELAY_SECONDS) } : { type: "command" });
    focusAfter.current = stepId(step.key, "type");
    setSteps((steps) => (steps.length < MAX_STEPS ? [...steps, step] : steps));
  }

  function removeStep(key: number) {
    focusAfter.current = `${id}-add-step`;
    setSteps((steps) => (steps.length > 1 ? steps.filter((s) => s.key !== key) : steps));
  }

  function moveStep(index: number, by: -1 | 1) {
    const to = index + by;
    const last = form.steps.length - 1;
    if (to < 0 || to > last) return;
    // The button just pressed is disabled at the end of the list, so focus takes the opposite one.
    const atEnd = by < 0 ? to === 0 : to === last;
    focusAfter.current = stepId(form.steps[index].key, (by < 0) !== atEnd ? "up" : "down");
    setSteps((steps) => {
      const next = [...steps];
      [next[index], next[to]] = [next[to], next[index]];
      return next;
    });
  }

  const stopBackupStart: [string, () => Partial<Form>] = [
    "tpl_stop_backup_start",
    () => ({ steps: draftsOf([{ type: "stop" }, { type: "backup" }, { type: "start" }]), warn: 5 }),
  ];
  const templates: (typeof stopBackupStart)[] = program ? [stopBackupStart] : [
    [
      "tpl_remind_restart",
      () => ({
        steps: draftsOf([{ type: "command", command: t("tpl_remind_restart_command") }, { type: "delay", seconds: 30 }, { type: "restart" }]),
        warn: 0,
      }),
    ],
    stopBackupStart,
    ["tpl_save_backup", () => ({ steps: draftsOf([{ type: "command", command: "save-all" }, { type: "backup" }]), warn: 5 })],
  ];

  async function save(overwrite = false) {
    setBusy("save");
    setError(null);
    try {
      const input = toInput(program ? { ...form, warn: 0 } : form);
      const update = base && !overwrite ? { ...input, updated_at: base.updated_at } : input;
      onSaved(
        base
          ? await api.updateSchedule(serverName, base.id, update)
          : await api.createSchedule(serverName, input),
      );
    } catch (e) {
      if (errorCode(e) === "schedule_changed") setConflict(true);
      else if (base && errorCode(e) === "not_found") keepAsNew();
      else setError(humanizeError(e));
      setBusy(null);
    }
  }

  // keepAsNew turns an edit of a task deleted meanwhile into a new task.
  function keepAsNew() {
    setBase(null);
    setConflict(false);
    setError(t("conflict_gone"));
  }

  async function loadLatest() {
    setBusy("load");
    setError(null);
    try {
      const { schedules } = await api.listSchedules(serverName);
      const latest = schedules.find((s) => s.id === base?.id);
      if (!latest) {
        keepAsNew();
        return;
      }
      setBase(latest);
      setForm(fromSchedule(latest));
      setConflict(false);
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setBusy(null);
    }
  }

  const stepsWarnHourly = powers(form.steps);
  const everyOptions = stepsWarnHourly ? EVERY_OPTIONS.filter((m) => m >= HOURLY) : EVERY_OPTIONS;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="sm:max-w-xl" hideClose={busy !== null}>
        <DialogHeader>
          <DialogTitle>{base ? t("edit_title") : t("create_title")}</DialogTitle>
          <DialogDescription>{t("dialog_desc")}</DialogDescription>
        </DialogHeader>

        <div className="grid gap-5">
          <ScheduleStepsFieldset
            id={id}
            types={program ? STEP_TYPES.filter((type) => type !== "command") : STEP_TYPES}
            steps={form.steps}
            bad={bad}
            stepId={stepId}
            templates={templates}
            onApplyTemplate={(fields) => setForm((f) => settle({ ...f, ...fields }))}
            onSetType={setType}
            onPatchStep={setStep}
            onMoveStep={moveStep}
            onRemoveStep={removeStep}
            onAddStep={addStep}
          />

          <ScheduleTimingFields
            id={id}
            form={form}
            bad={bad}
            browser={browser}
            zones={zones}
            everyOptions={everyOptions}
            stepsWarnHourly={stepsWarnHourly}
            onSetField={set}
          />

          {form.mode !== "once" && (
            <div className="grid gap-2">
              <Label htmlFor={`${id}-max-runs`}>{t("field_max_runs")}</Label>
              <Input
                id={`${id}-max-runs`}
                type="number"
                inputMode="numeric"
                min={0}
                max={MAX_RUNS}
                step={1}
                className="w-36"
                value={form.maxRuns}
                placeholder={t("max_runs_placeholder")}
                onChange={(e) => set("maxRuns", e.target.value)}
                aria-invalid={!!bad.maxRuns}
              />
              <FieldNote error={bad.maxRuns} hint={t("max_runs_hint")} />
            </div>
          )}

          {!program && warns(form.steps) && (
            <div className="grid gap-2">
              <Label htmlFor={`${id}-warn`}>{t("field_warn")}</Label>
              <Select value={String(form.warn)} onValueChange={(v) => set("warn", Number(v) as ScheduleWarnMinutes)}>
                <SelectTrigger id={`${id}-warn`} className="w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {WARN_OPTIONS.map((m) => (
                    <SelectItem key={m} value={String(m)}>
                      {m === 0 ? t("warn_none") : t("warn_option", { count: m })}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{t("warn_hint")}</p>
            </div>
          )}

          {form.steps.some((s) => s.type === "backup") && (
            <div className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
              <Info className="mt-px h-3.5 w-3.5 shrink-0" />
              <div className="grid gap-1.5">
                <p>{t("backup_note")}</p>
                <p>{t("backup_keep_note")}</p>
              </div>
            </div>
          )}

          <div className="grid gap-2">
            <div className="flex items-baseline justify-between gap-2">
              <Label htmlFor={`${id}-label`}>{t("field_label")}</Label>
              <span className={cn("text-xs tabular-nums", bad.label ? "text-destructive" : "text-muted-foreground")}>
                {labelLength}/{MAX_LABEL}
              </span>
            </div>
            <Input
              id={`${id}-label`}
              value={form.label}
              onChange={(e) => set("label", e.target.value)}
              placeholder={t("label_placeholder")}
              aria-invalid={!!bad.label}
            />
            <FieldNote error={bad.label} />
          </div>

          <label className="flex cursor-pointer items-start gap-3 rounded-md border border-border p-3 text-sm">
            <Checkbox
              className="mt-0.5"
              checked={form.enabled}
              onChange={(e) => set("enabled", e.target.checked)}
              aria-labelledby={`${id}-enabled`}
              aria-describedby={`${id}-enabled-hint`}
            />
            <span className="grid gap-0.5">
              <span id={`${id}-enabled`} className="font-medium">
                {t("field_enabled")}
              </span>
              <span id={`${id}-enabled-hint`} className="text-xs text-muted-foreground">
                {t("enabled_hint")}
              </span>
            </span>
          </label>
        </div>

        {conflict && (
          <EditConflict
            title={t("conflict_title")}
            body={t("conflict_body")}
            busy={busy !== null}
            valid={!invalid}
            onLoadLatest={() => void loadLatest()}
            onOverwrite={() => void save(true)}
          />
        )}
        <InlineError message={error} />
        <ConfirmFooter
          onCancel={onClose}
          onConfirm={() => void save()}
          disabled={invalid || conflict}
          loading={busy === "save"}
          cancelLabel={tc("cancel")}
          confirmLabel={base ? t("save") : t("create")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}
