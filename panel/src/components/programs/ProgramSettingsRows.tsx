import { useTranslation } from "react-i18next";
import { ImageLabel, SettingRow } from "@/components/server-config/SettingsLayout";
import type { ProgramSpec, ServerStatus } from "@/lib/types";
import { ProgramRunDialog } from "./ProgramRunDialog";

interface ProgramRunRowProps {
  name: string;
  status: ServerStatus;
  program: ProgramSpec;
  onUpdated: () => void;
}

/** ProgramRunRow shows what a program runs and opens the form that changes it. */
export function ProgramRunRow({ name, status, program, onUpdated }: ProgramRunRowProps) {
  const { t } = useTranslation("programs");
  return (
    <SettingRow label={t("run_label")} hint={t("run_hint")}>
      <div className="flex items-center justify-between gap-3 lg:justify-end">
        <span className="min-w-0 break-words text-sm">
          <ImageLabel imageRef={status.image ?? ""} />
          {program.commandLine && (
            <span className="mt-1 line-clamp-3 whitespace-pre-line font-mono text-xs text-muted-foreground">{program.commandLine}</span>
          )}
        </span>
        <ProgramRunDialog name={name} status={status} program={program} onUpdated={onUpdated} />
      </div>
    </SettingRow>
  );
}
