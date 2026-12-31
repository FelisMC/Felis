import { ArrowDown, ArrowUp, Plus, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { ScheduleStepType } from "@/lib/types";
import {
  MAX_DELAY_SECONDS,
  MAX_STEPS,
  STEP_ICONS,
  type Form,
  type StepDraft,
} from "./schedule.utils";

/** Disabled buttons take no pointer events, so the reason sits on a wrapper. */
export function Why({ why, children }: { why?: string; children: React.ReactNode }) {
  return (
    <span title={why} className="inline-flex">
      {children}
    </span>
  );
}

export function FieldNote({ error, hint }: { error?: string; hint?: string }) {
  if (error) return <p className="text-xs text-destructive">{error}</p>;
  return hint ? <p className="text-xs text-muted-foreground">{hint}</p> : null;
}

interface ScheduleStepsFieldsetProps {
  id: string;
  /** The step types on offer. */
  types: ScheduleStepType[];
  steps: StepDraft[];
  bad: Record<string, string>;
  stepId: (key: number, part: string) => string;
  templates: [string, () => Partial<Form>][];
  onApplyTemplate: (fields: Partial<Form>) => void;
  onSetType: (key: number, type: ScheduleStepType) => void;
  onPatchStep: (key: number, patch: Partial<StepDraft>) => void;
  onMoveStep: (index: number, by: -1 | 1) => void;
  onRemoveStep: (key: number) => void;
  onAddStep: () => void;
}

export function ScheduleStepsFieldset({
  id,
  types,
  steps,
  bad,
  stepId,
  templates,
  onApplyTemplate,
  onSetType,
  onPatchStep,
  onMoveStep,
  onRemoveStep,
  onAddStep,
}: ScheduleStepsFieldsetProps) {
  const { t } = useTranslation("schedules");

  return (
    <fieldset className="grid gap-3">
      <legend className="mb-2 text-sm font-medium">{t("field_steps")}</legend>
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="text-xs text-muted-foreground">{t("templates_label")}</span>
        {templates.map(([key, makeFields]) => (
          <Button key={key} type="button" size="sm" variant="outline" onClick={() => onApplyTemplate(makeFields())}>
            {t(key)}
          </Button>
        ))}
      </div>
      <ol className="grid gap-2">
        {steps.map((step, index) => {
          const n = index + 1;
          const Icon = STEP_ICONS[step.type];
          const note = bad[`step-${step.key}`];
          return (
            <li
              key={step.key}
              className="grid gap-2 rounded-md border border-border p-3 sm:grid-cols-[1.5rem_11rem_minmax(0,1fr)_auto] sm:items-start"
            >
              <span
                className="hidden h-9 items-center text-xs font-medium tabular-nums text-muted-foreground sm:flex"
                aria-hidden="true"
              >
                {n}
              </span>
              <Select value={step.type} onValueChange={(v) => onSetType(step.key, v as ScheduleStepType)}>
                <SelectTrigger id={stepId(step.key, "type")} aria-label={t("step_type_label", { n })}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {types.map((type) => (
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
                    onChange={(e) => onPatchStep(step.key, { command: e.target.value })}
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
                      onChange={(e) => onPatchStep(step.key, { seconds: e.target.value })}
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
                  onClick={() => onMoveStep(index, -1)}
                >
                  <ArrowUp />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  id={stepId(step.key, "down")}
                  aria-label={t("step_down", { n })}
                  disabled={index === steps.length - 1}
                  onClick={() => onMoveStep(index, 1)}
                >
                  <ArrowDown />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={t("step_remove", { n })}
                  disabled={steps.length === 1}
                  onClick={() => onRemoveStep(step.key)}
                >
                  <X />
                </Button>
              </div>
            </li>
          );
        })}
      </ol>
      <FieldNote error={bad.steps} hint={t("steps_hint", { max: MAX_STEPS })} />
      <Why why={steps.length >= MAX_STEPS ? t("steps_limit", { max: MAX_STEPS }) : undefined}>
        <Button
          type="button"
          size="sm"
          variant="outline"
          id={`${id}-add-step`}
          disabled={steps.length >= MAX_STEPS}
          onClick={onAddStep}
        >
          <Plus />
          {t("add_step")}
        </Button>
      </Why>
    </fieldset>
  );
}
