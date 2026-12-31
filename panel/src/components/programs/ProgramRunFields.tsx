import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { StartupArgumentList } from "@/components/server-config/SettingsLayout";
import { Checkbox } from "@/components/ui/checkbox";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { MountList } from "./MountList";
import { MAX_ARGS, type RunChoice } from "./program.utils";

interface ProgramRunFieldsProps {
  idPrefix: string;
  run: RunChoice;
  onChange: (change: Partial<RunChoice>) => void;
  /** Shows the settings most programs leave alone from the start. */
  expanded?: boolean;
  /** Further fields among those settings. */
  more?: ReactNode;
  /** Fields between the command and those settings. */
  children?: ReactNode;
}

/** ProgramRunFields edits the image, the command and everything else that decides what a program runs. */
export function ProgramRunFields({ idPrefix, run, onChange, expanded = false, more, children }: ProgramRunFieldsProps) {
  const { t } = useTranslation("programs");
  const ownCommand = run.commandLine.trim() !== "";
  return (
    <>
      <FormField id={`${idPrefix}-image`} label={t("image")} hint={t("image_hint")}>
        <Input
          id={`${idPrefix}-image`}
          className="font-mono"
          placeholder="docker.io/library/nginx:1.29"
          autoComplete="off"
          spellCheck={false}
          value={run.image}
          onChange={(e) => onChange({ image: e.target.value })}
        />
      </FormField>
      <FormField id={`${idPrefix}-command`} label={t("command")} hint={t("command_hint")}>
        <Textarea
          id={`${idPrefix}-command`}
          className="min-h-16 font-mono"
          rows={2}
          placeholder="./my-program --port 8080"
          spellCheck={false}
          value={run.commandLine}
          onChange={(e) => onChange({ commandLine: e.target.value })}
        />
      </FormField>
      {children}
      <details className="group rounded-lg border border-border p-3" open={expanded}>
        <DisclosureSummary>{t("more_settings")}</DisclosureSummary>
        <div className="mt-4 grid min-w-0 gap-4">
          {!ownCommand && (
            <StartupArgumentList
              label={t("args")}
              hint={t("args_hint")}
              values={run.args}
              max={MAX_ARGS}
              onChange={(args) => onChange({ args })}
            />
          )}
          {more}
          <MountList mounts={run.mounts} onChange={(mounts) => onChange({ mounts })} />
          <FormField id={`${idPrefix}-user`} label={t("run_as")} hint={t("run_as_hint")}>
            <Input
              id={`${idPrefix}-user`}
              className="max-w-48 font-mono"
              placeholder="root"
              autoComplete="off"
              value={run.runAs}
              onChange={(e) => onChange({ runAs: e.target.value })}
            />
          </FormField>
          <label className="flex cursor-pointer items-start gap-2 text-sm">
            <Checkbox className="mt-0.5" checked={run.openToServers} onChange={(e) => onChange({ openToServers: e.target.checked })} />
            <span>
              {t("open_to_servers")}
              <span className="block text-xs leading-relaxed text-muted-foreground">{t("open_to_servers_hint")}</span>
            </span>
          </label>
        </div>
      </details>
    </>
  );
}
