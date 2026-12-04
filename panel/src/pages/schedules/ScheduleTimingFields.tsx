import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SegmentedControl } from "@/components/SegmentedControl";
import type { ScheduleEveryMinutes } from "@/lib/types";
import { cn } from "@/lib/utils";
import { FieldNote } from "./ScheduleStepsFieldset";
import { DAY_PRESETS, optionText, runTimes, weekOrder, type Form } from "./schedule.utils";

interface ScheduleTimingFieldsProps {
  id: string;
  form: Form;
  bad: Record<string, string>;
  browser: string;
  zones: string[];
  everyOptions: ScheduleEveryMinutes[];
  stepsWarnHourly: boolean;
  onSetField: <K extends keyof Form>(key: K, value: Form[K]) => void;
}

export function ScheduleTimingFields({
  id,
  form,
  bad,
  browser,
  zones,
  everyOptions,
  stepsWarnHourly,
  onSetField,
}: ScheduleTimingFieldsProps) {
  const { t } = useTranslation("schedules");

  return (
    <>
      <fieldset className="grid gap-3">
        <legend className="mb-2 text-sm font-medium">{t("field_when")}</legend>
        <SegmentedControl
          label={t("field_when")}
          value={form.mode}
          onChange={(m) => onSetField("mode", m)}
          segments={(["daily", "interval", "once"] as const).map((m) => ({ key: m, label: t(`mode_${m}`) }))}
        />
        {form.mode === "daily" && (
          <div className="grid gap-2">
            <Label htmlFor={`${id}-time`}>{t("field_time")}</Label>
            <Input
              id={`${id}-time`}
              type="time"
              className="w-36"
              value={form.time}
              onChange={(e) => onSetField("time", e.target.value)}
              aria-invalid={!!bad.time}
            />
            <FieldNote error={bad.time} />
          </div>
        )}
        {form.mode === "interval" && (
          <div className="grid gap-2">
            <Label htmlFor={`${id}-every`}>{t("field_every")}</Label>
            <Select
              value={String(form.every)}
              onValueChange={(v) => onSetField("every", Number(v) as ScheduleEveryMinutes)}
            >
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
              {stepsWarnHourly && ` ${t("interval_hourly_limit")}`}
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
              onChange={(e) => onSetField("once", e.target.value)}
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
                  onClick={() => onSetField("weekdays", form.weekdays ^ (1 << d))}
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
                onClick={() => onSetField("weekdays", mask)}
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
          onChange={(e) => onSetField("timezone", e.target.value)}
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
            onClick={() => onSetField("timezone", browser)}
          >
            {t("timezone_use_browser")}
          </button>
        )}
      </div>
    </>
  );
}
