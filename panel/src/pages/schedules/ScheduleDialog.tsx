import { Checkbox } from "@/components/ui/checkbox";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Info, Plus, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { SegmentedControl } from "@/components/SegmentedControl";
import { api, humanizeError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { Schedule, ScheduleEveryMinutes, ScheduleStep, ScheduleStepType, ScheduleWarnMinutes } from "@/lib/types";
import {
  browserZone,
  DAY_PRESETS,
  DEFAULT_DELAY_SECONDS,
  draftOf,
  draftsOf,
  EVERY_OPTIONS,
  HOURLY,
  MAX_DELAY_SECONDS,
  MAX_LABEL,
  MAX_RUNS,
  MAX_STEPS,
  optionText,
  powers,
  problems,
  runTimes,
  settle,
  STEP_ICONS,
  STEP_TYPES,
  toInput,
  WARN_OPTIONS,
  warns,
  weekOrder,
  zoneList,
  type Form,
  type StepDraft,
} from "./schedule.utils";

export function Why({ why, children }: { why?: string; children: React.ReactNode }) {
  return (
    <span title={why} className="inline-flex">
      {children}
    </span>
  );
}

function FieldNote({ error, hint }: { error?: string; hint?: string }) {
  if (error) return <p className="text-xs text-destructive">{error}</p>;
  return hint ? <p className="text-xs text-muted-foreground">{hint}</p> : null;
}

/** ScheduleDialog creates a schedule, or edits `editing`. It stays open on a
 *  refusal and shows the server's reason above its buttons. */
export function ScheduleDialog({
  serverName,
  editing,
  initial,
  onClose,
  onSaved,
}: {
  serverName: string;
  editing: Schedule | null;
  initial: Form;
  onClose: () => void;
  onSaved: (s: Schedule) => void;
}) {
  const { t } = useTranslation("schedules");
  const { t: tc } = useTranslation("common");
  const id = useId();
  const [form, setForm] = useState(initial);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const focusAfter = useRef<string | null>(null);
  const browser = browserZone();
  const zones = useMemo(() => zoneList(browser), [browser]);
  const bad = problems(form, t, Date.now(), editing?.enabled ? editing.run_count : 0);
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
    const step = draftOf({ type: "command" });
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

  const templates: [string, () => ScheduleStep[]][] = [
    [
      "tpl_remind_restart",
      () => [{ type: "command", command: t("tpl_remind_restart_command") }, { type: "delay", seconds: 60 }, { type: "restart" }],
    ],
    ["tpl_stop_backup_start", () => [{ type: "stop" }, { type: "backup" }, { type: "start" }]],
    ["tpl_save_backup", () => [{ type: "command", command: "save-all" }, { type: "backup" }]],
  ];

  async function save() {
    setSaving(true);
    setError(null);
    try {
      const input = toInput(form);
      onSaved(
        editing
          ? await api.updateSchedule(serverName, editing.id, input)
          : await api.createSchedule(serverName, input),
      );
    } catch (e) {
      setError(humanizeError(e));
      setSaving(false);
    }
  }

  const everyOptions = powers(form.steps) ? EVERY_OPTIONS.filter((m) => m >= HOURLY) : EVERY_OPTIONS;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl" hideClose={saving}>
        <DialogHeader>
          <DialogTitle>{editing ? t("edit_title") : t("create_title")}</DialogTitle>
          <DialogDescription>{t("dialog_desc")}</DialogDescription>
        </DialogHeader>

        <div className="grid gap-5">
          <fieldset className="grid gap-3">
            <legend className="mb-2 text-sm font-medium">{t("field_steps")}</legend>
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs text-muted-foreground">{t("templates_label")}</span>
              {templates.map(([key, steps]) => (
                <Button key={key} type="button" size="sm" variant="outline" onClick={() => setSteps(() => draftsOf(steps()))}>
                  {t(key)}
                </Button>
              ))}
            </div>
            <ol className="grid gap-2">
              {form.steps.map((step, index) => {
                const n = index + 1;
                const Icon = STEP_ICONS[step.type];
                const note = bad[`step-${step.key}`];
                return (
                  <li
                    key={step.key}
                    className="grid gap-2 rounded-md border border-border p-3 sm:grid-cols-[1.5rem_11rem_minmax(0,1fr)_auto] sm:items-start"
                  >
                    <span className="hidden h-9 items-center text-xs font-medium tabular-nums text-muted-foreground sm:flex" aria-hidden="true">
                      {n}
                    </span>
                    <Select value={step.type} onValueChange={(v) => setType(step.key, v as ScheduleStepType)}>
                      <SelectTrigger id={stepId(step.key, "type")} aria-label={t("step_type_label", { n })}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {STEP_TYPES.map((type) => (
                          <SelectItem key={type} value={type}>
                            {t(`step_${type}`)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <div className="grid gap-1">
                      {step.type === "command" && (
                        <Input
                          className="font-mono"
                          value={step.command}
                          onChange={(e) => setStep(step.key, { command: e.target.value })}
                          placeholder={t("command_placeholder")}
                          aria-label={t("step_command_label", { n })}
                          autoComplete="off"
                          spellCheck={false}
                          aria-invalid={!!note}
                        />
                      )}
                      {step.type === "delay" && (
                        <div className="flex items-center gap-2">
                          <Input
                            type="number"
                            inputMode="numeric"
                            min={1}
                            max={MAX_DELAY_SECONDS}
                            step={1}
                            className="w-28"
                            value={step.seconds}
                            onChange={(e) => setStep(step.key, { seconds: e.target.value })}
                            aria-label={t("step_seconds_label", { n })}
                            aria-invalid={!!note}
                          />
                          <span className="text-sm text-muted-foreground">{t("seconds_unit")}</span>
                        </div>
                      )}
                      {step.type !== "command" && step.type !== "delay" && (
                        <p className="flex items-start gap-1.5 py-2 text-xs text-muted-foreground">
                          <Icon className="mt-px h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                          {t(`step_${step.type}_desc`)}
                        </p>
                      )}
                      <FieldNote error={note} hint={step.type === "command" ? t("command_hint") : undefined} />
                    </div>
                    <div className="flex gap-1 sm:justify-end">
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        id={stepId(step.key, "up")}
                        aria-label={t("step_up", { n })}
                        disabled={index === 0}
                        onClick={() => moveStep(index, -1)}
                      >
                        <ArrowUp />
                      </Button>
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        id={stepId(step.key, "down")}
                        aria-label={t("step_down", { n })}
                        disabled={index === form.steps.length - 1}
                        onClick={() => moveStep(index, 1)}
                      >
                        <ArrowDown />
                      </Button>
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        aria-label={t("step_remove", { n })}
                        disabled={form.steps.length === 1}
                        onClick={() => removeStep(step.key)}
                      >
                        <X />
                      </Button>
                    </div>
                  </li>
                );
              })}
            </ol>
            <FieldNote error={bad.steps} hint={t("steps_hint", { max: MAX_STEPS })} />
            <Why why={form.steps.length >= MAX_STEPS ? t("steps_limit", { max: MAX_STEPS }) : undefined}>
              <Button
                type="button"
                size="sm"
                variant="outline"
                id={`${id}-add-step`}
                disabled={form.steps.length >= MAX_STEPS}
                onClick={addStep}
              >
                <Plus />
                {t("add_step")}
              </Button>
            </Why>
          </fieldset>

          <fieldset className="grid gap-3">
            <legend className="mb-2 text-sm font-medium">{t("field_when")}</legend>
            <SegmentedControl label={t("field_when")} value={form.mode} onChange={(m) => set("mode", m)}
              segments={(["daily", "interval", "once"] as const).map((m) => ({ key: m, label: t(`mode_${m}`) }))} />
            {form.mode === "daily" && (
              <div className="grid gap-2">
                <Label htmlFor={`${id}-time`}>{t("field_time")}</Label>
                <Input
                  id={`${id}-time`}
                  type="time"
                  className="w-36"
                  value={form.time}
                  onChange={(e) => set("time", e.target.value)}
                  aria-invalid={!!bad.time}
                />
                <FieldNote error={bad.time} />
              </div>
            )}
            {form.mode === "interval" && (
              <div className="grid gap-2">
                <Label htmlFor={`${id}-every`}>{t("field_every")}</Label>
                <Select value={String(form.every)} onValueChange={(v) => set("every", Number(v) as ScheduleEveryMinutes)}>
                  <SelectTrigger id={`${id}-every`} className="w-44">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {everyOptions.map((m) => (
                      <SelectItem key={m} value={String(m)}>
                        {optionText(m, t)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <p className="text-xs text-muted-foreground">
                  {t("interval_preview", { times: runTimes(form.every) })}
                  {powers(form.steps) && ` ${t("interval_hourly_limit")}`}
                </p>
              </div>
            )}
            {form.mode === "once" && (
              <div className="grid gap-2">
                <Label htmlFor={`${id}-once`}>{t("field_once")}</Label>
                <Input
                  id={`${id}-once`}
                  type="datetime-local"
                  className="w-56"
                  value={form.once}
                  onChange={(e) => set("once", e.target.value)}
                  aria-invalid={!!bad.once}
                />
                <FieldNote error={bad.once} hint={t("once_hint")} />
              </div>
            )}
          </fieldset>

          {form.mode !== "once" && (
            <fieldset className="grid gap-2">
              <legend className="mb-2 text-sm font-medium">{t("field_days")}</legend>
              <div className="flex flex-wrap gap-1.5">
                {weekOrder(t).map((d) => {
                  const on = (form.weekdays & (1 << d)) !== 0;
                  return (
                    <button
                      key={d}
                      type="button"
                      aria-pressed={on}
                      aria-label={t(`day_full_${d}`)}
                      onClick={() => set("weekdays", form.weekdays ^ (1 << d))}
                      className={cn(
                        "h-9 min-w-10 rounded-md border px-2 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                        on
                          ? "border-primary bg-primary text-primary-foreground"
                          : "border-input text-muted-foreground hover:bg-accent hover:text-foreground",
                      )}
                    >
                      {t(`day_chip_${d}`)}
                    </button>
                  );
                })}
              </div>
              <div className="flex flex-wrap gap-1.5">
                {DAY_PRESETS.map(([mask, key]) => (
                  <Button
                    key={key}
                    type="button"
                    size="sm"
                    variant={form.weekdays === mask ? "default" : "outline"}
                    className="h-7"
                    aria-pressed={form.weekdays === mask}
                    onClick={() => set("weekdays", mask)}
                  >
                    {t(key)}
                  </Button>
                ))}
              </div>
              <FieldNote error={bad.days} />
            </fieldset>
          )}

          <div className="grid gap-2">
            <Label htmlFor={`${id}-zone`}>{t("field_timezone")}</Label>
            <Input
              id={`${id}-zone`}
              list={`${id}-zones`}
              value={form.timezone}
              onChange={(e) => set("timezone", e.target.value)}
              autoComplete="off"
              spellCheck={false}
              aria-invalid={!!bad.timezone}
            />
            <datalist id={`${id}-zones`}>
              {zones.map((z) => (
                <option key={z} value={z} />
              ))}
            </datalist>
            {bad.timezone ? (
              <FieldNote error={bad.timezone} />
            ) : (
              <p className="text-xs text-muted-foreground">{t("timezone_hint", { zone: browser })}</p>
            )}
            {form.timezone !== browser && (
              <button
                type="button"
                className="w-fit text-xs font-medium text-primary underline-offset-2 hover:underline"
                onClick={() => set("timezone", browser)}
              >
                {t("timezone_use_browser")}
              </button>
            )}
          </div>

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

          {warns(form.steps) && (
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
            <p className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
              <Info className="mt-px h-3.5 w-3.5 shrink-0" />
              {t("backup_note")}
            </p>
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

        <InlineError message={error} />
        <ConfirmFooter
          onCancel={onClose}
          onConfirm={() => void save()}
          disabled={Object.keys(bad).length > 0}
          loading={saving}
          cancelLabel={tc("cancel")}
          confirmLabel={editing ? t("save") : t("create")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}

/** ScheduleRow is one schedule: what, when, how the last run went, and its
 *  actions. A run in progress locks it (the API answers 409 schedule_running). */
