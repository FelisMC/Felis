import { AlertTriangle, Archive, CheckCircle2, MinusCircle, OctagonX, Power, PowerOff, RotateCw, Terminal, Timer, XCircle, type LucideIcon } from "lucide-react";
import type { TFunction } from "i18next";
import type { Schedule, ScheduleEveryMinutes, ScheduleInput, ScheduleResult, ScheduleStep, ScheduleStepType, ScheduleWarnMinutes } from "@/lib/types";

// The choices internal/api/schedules.go accepts (scheduleInput.apply).
export const EVERY_OPTIONS: ScheduleEveryMinutes[] = [1, 5, 10, 15, 30, 60, 120, 180, 240, 360, 480, 720];
export const WARN_OPTIONS: ScheduleWarnMinutes[] = [0, 1, 5, 10, 15, 30];
export const MAX_LABEL = 64; // runes
export const MAX_COMMAND_BYTES = 1024; // maxConsoleCommandLen, after the leading "/" goes
export const MAX_STEPS = 10;
export const MAX_DELAY_SECONDS = 3600;
export const MAX_RUNS = 10000;
export const HOURLY = 60; // minPowerEveryMinutes
export const DEFAULT_DELAY_SECONDS = "60";

export const STEP_TYPES: ScheduleStepType[] = ["command", "delay", "start", "stop", "restart", "kill", "backup"];
export const STEP_ICONS: Record<ScheduleStepType, LucideIcon> = {
  command: Terminal,
  delay: Timer,
  start: Power,
  stop: PowerOff,
  restart: RotateCw,
  kill: OctagonX,
  backup: Archive,
};
// A task with one of these steps may warn the players first, and running it by hand skips that warning.
export const WARNS = new Set<ScheduleStepType>(["stop", "restart", "kill", "backup"]);
// A task with one of these steps repeats at most hourly.
export const POWERS = new Set<ScheduleStepType>(["start", "stop", "restart", "kill", "backup"]);

export const warns = (steps: { type: ScheduleStepType }[]) => steps.some((s) => WARNS.has(s.type));
export const powers = (steps: { type: ScheduleStepType }[]) => steps.some((s) => POWERS.has(s.type));

// Weekday bitmask, bit N = Go's time.Weekday N (0 = Sunday).
export const ALL_DAYS = 127;
export const WEEKDAYS = 62;
export const WEEKEND = 65;
export const DAY_PRESETS: [number, string][] = [
  [ALL_DAYS, "days_all"],
  [WEEKDAYS, "days_weekdays"],
  [WEEKEND, "days_weekend"],
];

// The fixed last_detail texts of the runner (schedulerunner.go), shown in the
// panel's language; any other detail (a console reply, an error with its
// cause) is shown as it came.
export const DETAIL_KEYS: Record<string, string> = {
  "the server has a new owner since this schedule was saved; save it again to use it": "owner_changed",
  "the server was not running": "detail_not_running",
  "the server was already stopped": "detail_already_stopped",
  "the server was already running": "detail_already_running",
  "the server no longer exists": "detail_gone",
  "the server has no world yet": "detail_no_world",
  "felis-api was not running at the scheduled time": "detail_missed",
  "someone started the server before the run finished": "detail_started_meanwhile",
  "felis-api stopped in the middle of this run": "detail_interrupted",
  "the backup store is full; ask an administrator to free space": "detail_store_full",
  "the server console could not be reached": "detail_console",
  "the cluster is at its running-server cap": "detail_cap",
  "the server is being given up or deleted": "detail_retiring",
  "the server did not stop within 15 minutes": "detail_stop_timeout",
  "another operation kept the world busy for 15 minutes": "detail_world_busy",
  "the server failed to start": "detail_start_failed",
  "the server did not become ready within 15 minutes": "detail_ready_timeout",
  "the backup did not finish within 45 minutes": "detail_backup_timeout",
  "the backup Job is gone before it could be checked; see the Backups page": "detail_backup_gone",
};
// A failed run's detail ends with this when the run started the server again.
export const RESTARTED = "; the server was started again";

export const RESULT_STYLE: Record<Exclude<ScheduleResult, "">, { icon: LucideIcon; className: string }> = {
  ok: { icon: CheckCircle2, className: "text-emerald-600 dark:text-emerald-400" },
  skipped: { icon: MinusCircle, className: "text-muted-foreground" },
  failed: { icon: XCircle, className: "text-destructive" },
  missed: { icon: AlertTriangle, className: "text-amber-600 dark:text-amber-400" },
};

/** StepDraft is one step of the form; `key` keeps its row steady while steps move. */
export interface StepDraft {
  key: number;
  type: ScheduleStepType;
  command: string;
  seconds: string;
}

/** Form is the create/edit dialog's state; toInput turns it into the wire body. */
export interface Form {
  steps: StepDraft[];
  mode: "daily" | "interval" | "once";
  time: string; // HH:MM, for mode "daily"
  every: ScheduleEveryMinutes; // for mode "interval"
  weekdays: number;
  once: string; // YYYY-MM-DDTHH:MM on the wall clock of `timezone`, for mode "once"
  maxRuns: string; // blank for no limit
  timezone: string;
  warn: ScheduleWarnMinutes;
  label: string;
  enabled: boolean;
}

let lastStepKey = 0;

export function draftOf(step: ScheduleStep): StepDraft {
  return { key: ++lastStepKey, type: step.type, command: step.command ?? "", seconds: step.seconds ? String(step.seconds) : "" };
}

export const draftsOf = (steps: ScheduleStep[]) => steps.map(draftOf);

// toStep sends a command as typed: felis-api trims it and drops a leading "/" itself.
export function toStep(d: StepDraft): ScheduleStep {
  if (d.type === "command") return { type: "command", command: d.command };
  if (d.type === "delay") return { type: "delay", seconds: Number(d.seconds) };
  return { type: d.type };
}

export function browserZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

export function hhmm(minutes: number): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`;
}

export function knownZone(zone: string): boolean {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

// canonicalZone spells a zone as the IANA database does, since the API matches zone names case-sensitively.
export function canonicalZone(zone: string): string {
  try {
    return new Intl.DateTimeFormat("en-US", { timeZone: zone.trim() }).resolvedOptions().timeZone;
  } catch {
    return zone;
  }
}

// wallAsUTC reads the clock of `zone` at an instant as if it were UTC.
export function wallAsUTC(at: number, zone: string): number {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: zone,
    hourCycle: "h23",
    year: "numeric",
    month: "numeric",
    day: "numeric",
    hour: "numeric",
    minute: "numeric",
    second: "numeric",
  }).formatToParts(at);
  const n = (type: string) => Number(parts.find((p) => p.type === type)?.value);
  return Date.UTC(n("year"), n("month") - 1, n("day"), n("hour"), n("minute"), n("second"));
}

// localInput writes an instant as the datetime-local value on the clock of `zone`.
export function localInput(iso: string, zone: string): string {
  const at = Date.parse(iso);
  if (Number.isNaN(at) || !knownZone(zone)) return "";
  const w = new Date(wallAsUTC(at, zone));
  const pad = (n: number, width = 2) => String(n).padStart(width, "0");
  return `${pad(w.getUTCFullYear(), 4)}-${pad(w.getUTCMonth() + 1)}-${pad(w.getUTCDate())}T${pad(w.getUTCHours())}:${pad(w.getUTCMinutes())}`;
}

export const LOCAL_INPUT = /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d)$/;

// instantAt is the instant at which the clock of `zone` reads a datetime-local value; null when it names none.
export function instantAt(local: string, zone: string): number | null {
  const m = LOCAL_INPUT.exec(local);
  if (!m || !knownZone(zone)) return null;
  const [year, month, day, hour, minute] = m.slice(1).map(Number);
  const wall = Date.UTC(year, month - 1, day, hour, minute);
  // A second pass settles the offset when the first guess lands across a DST change.
  const first = wall - (wallAsUTC(wall, zone) - wall);
  const at = wall - (wallAsUTC(first, zone) - first);
  return Number.isFinite(at) ? at : null;
}

export function newForm(over: Partial<Form> = {}): Form {
  return {
    steps: draftsOf([{ type: "restart" }]),
    mode: "daily",
    time: "04:00",
    every: 60,
    weekdays: ALL_DAYS,
    once: "",
    maxRuns: "",
    timezone: browserZone(),
    warn: 5,
    label: "",
    enabled: true,
    ...over,
  };
}

function scheduleMode(s: Schedule): Form["mode"] {
  if (s.run_once_at) return "once";
  if (s.every_minutes) return "interval";
  return "daily";
}

export function fromSchedule(s: Schedule): Form {
  return {
    steps: draftsOf(s.steps),
    mode: scheduleMode(s),
    time: hhmm(s.minute_of_day),
    every: s.every_minutes || 60,
    weekdays: s.weekdays,
    once: s.run_once_at ? localInput(s.run_once_at, s.timezone) : "",
    maxRuns: s.max_runs ? String(s.max_runs) : "",
    timezone: s.timezone,
    warn: s.warn_minutes,
    label: s.label,
    enabled: s.enabled,
  };
}

// settle clears what the steps cannot keep: only a step that takes the server down warns,
// and only a task with no such step repeats more often than hourly.
export function settle(f: Form): Form {
  return {
    ...f,
    warn: warns(f.steps) ? f.warn : 0,
    every: powers(f.steps) && f.every < HOURLY ? HOURLY : f.every,
  };
}

// toInput sends the fields as typed: felis-api trims them and drops a
// command's leading "/" itself, so what it stores is what it validated.
export function toInput(f: Form): ScheduleInput {
  const [h, m] = f.time.split(":").map(Number);
  const once = f.mode === "once";
  const at = once ? instantAt(f.once, f.timezone) : null;
  return {
    label: f.label,
    steps: f.steps.map(toStep),
    every_minutes: f.mode === "interval" ? f.every : 0,
    minute_of_day: f.mode === "daily" ? h * 60 + m : 0,
    weekdays: once ? ALL_DAYS : f.weekdays,
    timezone: canonicalZone(f.timezone),
    run_once_at: at === null ? null : new Date(at).toISOString(),
    max_runs: once ? 0 : Number(f.maxRuns || 0),
    warn_minutes: f.warn,
    enabled: f.enabled,
  };
}

// zoneList is what the time zone field suggests: the browser's zone first.
export function zoneList(browser: string): string[] {
  let all: string[] = [];
  try {
    all = (Intl as unknown as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf?.("timeZone") ?? [];
  } catch {
    // An older browser lists nothing; the field still takes any name.
  }
  return [browser, ...all.filter((z) => z !== browser)];
}

// problems mirrors the server's checks, keyed by field name or step-<key>.
export function problems(f: Form, t: TFunction, now: number, usedRuns: number): Record<string, string> {
  const out: Record<string, string> = {};
  for (const s of f.steps) {
    if (s.type === "command") {
      const command = s.command.trim().replace(/^\//, "").trim();
      if (!command) out[`step-${s.key}`] = t("err_command_required");
      else if (new TextEncoder().encode(command).length > MAX_COMMAND_BYTES) {
        out[`step-${s.key}`] = t("err_command_long", { max: MAX_COMMAND_BYTES });
      } else if (/[\u0000-\u001F]/.test(command)) out[`step-${s.key}`] = t("err_command_line");
    } else if (s.type === "delay") {
      const seconds = Number(s.seconds);
      if (!/^\d+$/.test(s.seconds) || seconds < 1 || seconds > MAX_DELAY_SECONDS) {
        out[`step-${s.key}`] = t("err_delay", { max: MAX_DELAY_SECONDS });
      }
    }
  }
  if (!f.steps.some((s) => s.type !== "delay")) out.steps = t("err_steps_action");
  else if (f.steps.filter((s) => s.type === "backup").length > 1) out.steps = t("err_steps_backup");

  if (f.mode === "daily" && !/^\d\d:\d\d$/.test(f.time)) out.time = t("err_time_required");
  if (f.mode !== "once") {
    if (f.weekdays === 0) out.days = t("err_days");
    const runs = f.maxRuns.trim();
    if (runs && (!/^\d+$/.test(runs) || Number(runs) > MAX_RUNS)) out.maxRuns = t("err_max_runs", { max: MAX_RUNS });
    else if (f.enabled && Number(runs) > 0 && Number(runs) <= usedRuns) out.maxRuns = t("err_max_runs_used", { count: usedRuns });
  }
  const zone = f.timezone.trim();
  if (!zone) out.timezone = t("err_timezone_required");
  else if (!knownZone(zone)) out.timezone = t("err_timezone");
  if (f.mode === "once") {
    const at = out.timezone ? null : instantAt(f.once, zone);
    if (!f.once || (at === null && !out.timezone)) out.once = t("err_once_required");
    else if (at !== null && f.enabled && at <= now) out.once = t("err_once_past");
  }
  const label = f.label.trim();
  if ([...label].length > MAX_LABEL) out.label = t("err_label_long", { max: MAX_LABEL });
  else if (/[\u0000-\u001F\u007F]/.test(label)) out.label = t("err_label_line");
  return out;
}

// weekOrder is the weekdays in the locale's order (Monday first in Chinese).
export function weekOrder(t: TFunction): number[] {
  const first = t("first_day") === "1" ? 1 : 0;
  return [0, 1, 2, 3, 4, 5, 6].map((i) => (i + first) % 7);
}

export function daysText(mask: number, t: TFunction): string {
  const preset = DAY_PRESETS.find(([m]) => m === mask);
  if (preset) return t(preset[1]);
  return weekOrder(t)
    .filter((d) => mask & (1 << d))
    .map((d) => t(`day_${d}`))
    .join(t("day_sep"));
}

export function everyText(minutes: number, t: TFunction): string {
  return minutes < 60 ? t("every_minutes", { count: minutes }) : t("every_hours", { count: minutes / 60 });
}

export function optionText(minutes: number, t: TFunction): string {
  return minutes < 60 ? t("opt_minutes", { count: minutes }) : t("opt_hours", { count: minutes / 60 });
}

// summary is the one-line "when" of a schedule: "Every day at 04:00",
// "Every 30 minutes · Weekdays", "Once on 2026-11-01 04:00".
export function summary(s: Schedule, t: TFunction): string {
  if (s.run_once_at) {
    const when = localInput(s.run_once_at, s.timezone).replace("T", " ");
    return t("when_once", { when: when || s.run_once_at });
  }
  const days = daysText(s.weekdays, t);
  if (!s.every_minutes) return t("when_daily", { days, time: hhmm(s.minute_of_day) });
  const every = everyText(s.every_minutes, t);
  return s.weekdays === ALL_DAYS ? every : t("when_interval_days", { every, days });
}

// runTimes previews an interval's runs: it counts from midnight in its zone.
export function runTimes(every: number): string {
  const times: string[] = [];
  for (let m = 0; m < 24 * 60; m += every) times.push(hhmm(m));
  return times.length <= 4 ? times.join(", ") : `${times.slice(0, 3).join(", ")} … ${times[times.length - 1]}`;
}

export function stepName(step: ScheduleStep, t: TFunction): string {
  return step.type === "delay" ? t("step_delay_of", { count: step.seconds ?? 0 }) : t(`step_${step.type}`);
}

// stepsText is "Console command → Delay 60 seconds → Restart".
export function stepsText(steps: ScheduleStep[], t: TFunction): string {
  return steps.map((step) => stepName(step, t)).join(t("step_sep"));
}

export function titleOf(s: Schedule, t: TFunction): string {
  return s.label || stepsText(s.steps, t);
}

// progress is what a run in progress is doing: "Step 2 of 3: Waiting for the server to stop…".
export function progress(s: Schedule, t: TFunction): string {
  const state = t(`run_state_${s.run_state}`);
  return s.steps.length > 1 ? t("run_progress", { step: s.run_step + 1, total: s.steps.length, state }) : state;
}

// detailText shows a fixed runner detail in the panel's language and any other detail as it came.
export function detailText(s: Schedule, t: TFunction): string {
  const restarted = s.last_detail.endsWith(RESTARTED);
  const base = restarted ? s.last_detail.slice(0, -RESTARTED.length) : s.last_detail;
  const key = DETAIL_KEYS[base];
  if (key) return restarted ? `${t(key)} ${t("detail_restarted")}` : t(key);
  if (restarted) return s.last_detail;
  return s.last_result === "ok" && s.last_detail ? t("reply", { text: s.last_detail }) : s.last_detail;
}

export function commandsOf(steps: ScheduleStep[]): string[] {
  return steps.filter((step) => step.type === "command").map((step) => step.command ?? "");
}

/** Disabled buttons take no pointer events, so the reason rides a wrapper. */
