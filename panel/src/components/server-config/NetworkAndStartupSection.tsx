import type { ReactNode } from "react";
import { ChevronRight, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import type { ServerExtraPort, ServerStartupSettings } from "@/lib/types";
import { cn } from "@/lib/utils";
import { STARTUP_LISTS, type ExtraPortDraft } from "./config.utils";
import { EnvList } from "./EnvList";
import { ExtraPortList } from "./ExtraPortList";
import { SettingRow, SettingsSection, StartupArgumentList } from "./SettingsLayout";

export function NetworkAndStartupSection({
  inDialog,
  startupHint,
  startupLocked,
  isProgram,
  network,
  submitting,
  portsId,
  currentExtraPorts,
  currentExtraPortsPending,
  currentPortsDraft,
  extraPortsChanged,
  extraPortsOk,
  onSetPortDraft,
  startupId,
  startupOpen,
  onToggleStartupOpen,
  currentStartupDraft,
  startupLoading,
  startupError,
  onLoadStartup,
  onSetStartupField,
}: {
  inDialog: boolean;
  startupHint: string;
  startupLocked: boolean;
  /** A program has environment variables only; its command and arguments are edited with its image. */
  isProgram: boolean;
  network?: ReactNode;
  submitting: boolean;
  portsId: string;
  currentExtraPorts?: ServerExtraPort[];
  currentExtraPortsPending: boolean;
  currentPortsDraft: ExtraPortDraft[] | null;
  extraPortsChanged: boolean;
  extraPortsOk: boolean;
  onSetPortDraft: (draft: ExtraPortDraft[]) => void;
  startupId: string;
  startupOpen: boolean;
  onToggleStartupOpen: () => void;
  currentStartupDraft: ServerStartupSettings | null;
  startupLoading: boolean;
  startupError: string | null;
  onLoadStartup: () => Promise<void> | void;
  onSetStartupField: <K extends keyof ServerStartupSettings>(key: K, value: ServerStartupSettings[K]) => void;
}) {
  const { t } = useTranslation("servers");
  return (
    <>
      <SettingsSection title={t("settings_network_title")}>
        {network}
        <SettingRow
          label={t("extra_ports_title")}
          block
          hint={
            <>
              <span id={`${portsId}-hint`}>{t("extra_ports_edit_hint")}</span>
              {currentExtraPortsPending && <span role="status" className="mt-1 block">{t("extra_ports_pending")}</span>}
            </>
          }
        >
          <ExtraPortList
            id={portsId}
            ports={currentPortsDraft}
            invalid={extraPortsChanged && !extraPortsOk}
            disabled={submitting}
            allocated={currentExtraPorts}
            onChange={onSetPortDraft}
          />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title={t("edit_startup_title")} description={startupHint}>
        {!startupLocked && (
          <div className={cn(!inDialog && "px-5 py-4")}>
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-expanded={startupOpen}
              aria-controls={startupId}
              onClick={onToggleStartupOpen}
            >
              <ChevronRight className={`h-4 w-4 shrink-0 transition-transform ${startupOpen ? "rotate-90" : ""}`} />
              {t(startupOpen ? "settings_startup_hide" : "settings_startup_show")}
            </Button>
            {startupOpen && (
              <div id={startupId} className="mt-4 min-w-0 space-y-3">
                {startupLoading && (
                  <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {t("edit_startup_loading")}
                  </p>
                )}
                {startupError && (
                  <div className="space-y-2">
                    <InlineError message={startupError} />
                    <Button type="button" variant="outline" size="sm" disabled={startupLoading} onClick={() => void onLoadStartup()}>
                      {t("edit_startup_retry")}
                    </Button>
                  </div>
                )}
                {currentStartupDraft && (
                  <fieldset disabled={submitting} className={cn("grid min-w-0 gap-3", !isProgram && "lg:grid-cols-2")}>
                    {!isProgram && STARTUP_LISTS.map(({ key, max }) => (
                      <StartupArgumentList
                        key={key}
                        label={t(`edit_startup_${key}`)}
                        hint={t(`edit_startup_${key}_hint`)}
                        values={currentStartupDraft[key]}
                        max={max}
                        onChange={(value) => onSetStartupField(key, value)}
                      />
                    ))}
                    <EnvList id={startupId} env={currentStartupDraft.env} onChange={(env) => onSetStartupField("env", env)} />
                  </fieldset>
                )}
              </div>
            )}
          </div>
        )}
      </SettingsSection>
    </>
  );
}
