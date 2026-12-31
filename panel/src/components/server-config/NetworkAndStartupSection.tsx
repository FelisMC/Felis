import type { ReactNode } from "react";
import { ChevronRight, Loader2, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { CopyAddress } from "@/components/CopyAddress";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import type { ProgramKind, ServerExtraPort, ServerStartupSettings } from "@/lib/types";
import { cn } from "@/lib/utils";
import { MAX_EXTRA_PORTS, startupLists, type ExtraPortDraft } from "./config.utils";
import { SettingRow, SettingsSection, StartupArgumentList } from "./SettingsLayout";

export function NetworkAndStartupSection({
  inDialog,
  startupHint,
  startupLocked,
  programKind,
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
  programKind?: ProgramKind;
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
  const allocated = (protocol: string, port: string) =>
    currentExtraPorts?.find((entry) => entry.protocol === protocol && String(entry.port) === port);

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
          <fieldset disabled={submitting} className="min-w-0 space-y-3">
            {currentPortsDraft &&
              currentPortsDraft.map((entry, index) => {
                const live = allocated(entry.protocol, entry.port);
                return (
                  <div
                    key={index}
                    className="grid min-w-0 gap-2 sm:grid-cols-[8rem_10rem_minmax(0,1fr)_auto] sm:items-end"
                  >
                    <div className="min-w-0 space-y-1">
                      <Label htmlFor={`${portsId}-protocol-${index}`} className="block text-xs">
                        {t("extra_ports_protocol", { number: index + 1 })}
                      </Label>
                      <Select
                        value={entry.protocol}
                        disabled={submitting}
                        onValueChange={(value) =>
                          onSetPortDraft(
                            currentPortsDraft.map((item, at) =>
                              at === index ? { ...item, protocol: value as ServerExtraPort["protocol"] } : item,
                            ),
                          )
                        }
                      >
                        <SelectTrigger id={`${portsId}-protocol-${index}`} aria-describedby={`${portsId}-hint`}>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="TCP">TCP</SelectItem>
                          <SelectItem value="UDP">UDP</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="min-w-0 space-y-1">
                      <Label htmlFor={`${portsId}-port-${index}`} className="block text-xs">
                        {t("extra_ports_internal", { number: index + 1 })}
                      </Label>
                      <Input
                        id={`${portsId}-port-${index}`}
                        type="number"
                        inputMode="numeric"
                        min={1}
                        max={65535}
                        step={1}
                        value={entry.port}
                        aria-invalid={extraPortsChanged && !extraPortsOk}
                        aria-describedby={`${portsId}-hint${extraPortsChanged && !extraPortsOk ? ` ${portsId}-error` : ""}`}
                        onChange={(event) =>
                          onSetPortDraft(
                            currentPortsDraft.map((item, at) =>
                              at === index ? { ...item, port: event.target.value } : item,
                            ),
                          )
                        }
                      />
                    </div>
                    <div className="min-w-0 pb-2 text-xs text-muted-foreground">
                      {live?.address ? (
                        <CopyAddress address={live.address} />
                      ) : (
                        live?.nodePort !== undefined && t("extra_ports_external", { port: live.nodePort })
                      )}
                    </div>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={t("extra_ports_remove", { number: index + 1 })}
                      onClick={() => onSetPortDraft(currentPortsDraft.filter((_, at) => at !== index))}
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                );
              })}
            <div className="flex flex-wrap items-center gap-3">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!currentPortsDraft || currentPortsDraft.length >= MAX_EXTRA_PORTS}
                onClick={() =>
                  currentPortsDraft && onSetPortDraft([...currentPortsDraft, { protocol: "TCP", port: "" }])
                }
              >
                <Plus className="h-4 w-4" />
                {t("extra_ports_add")}
              </Button>
              <span className="text-xs text-muted-foreground">
                {t("extra_ports_count", { count: currentPortsDraft?.length ?? 0, max: MAX_EXTRA_PORTS })}
              </span>
            </div>
            {extraPortsChanged && !extraPortsOk && (
              <p id={`${portsId}-error`} className="text-xs text-destructive">
                {t("extra_ports_invalid")}
              </p>
            )}
          </fieldset>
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
                  <fieldset disabled={submitting} className="grid min-w-0 gap-3 lg:grid-cols-2">
                    {startupLists(programKind).map(({ key, max }) => (
                      <StartupArgumentList
                        key={key}
                        label={t(`edit_startup_${key}`)}
                        hint={t(`edit_startup_${key}_hint`)}
                        values={currentStartupDraft[key]}
                        max={max}
                        onChange={(value) => onSetStartupField(key, value)}
                      />
                    ))}
                    <fieldset className="min-w-0 space-y-3 rounded-md border border-border p-3">
                      <legend className="px-1 text-sm font-medium">{t("edit_startup_env")}</legend>
                      <p id={`${startupId}-env-hint`} className="text-xs leading-relaxed text-muted-foreground">
                        {t("edit_startup_env_hint")}
                      </p>
                      {currentStartupDraft.env.map((entry, index) => (
                        <div key={index} className="min-w-0 space-y-2 rounded-md border border-border p-2">
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-xs font-medium">{t("edit_startup_env_item", { number: index + 1 })}</span>
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              aria-label={t("edit_startup_env_remove", { number: index + 1 })}
                              onClick={() =>
                                onSetStartupField(
                                  "env",
                                  currentStartupDraft.env.filter((_, at) => at !== index),
                                )
                              }
                            >
                              <Trash2 className="h-4 w-4" />
                            </Button>
                          </div>
                          <div className="grid min-w-0 gap-2 sm:grid-cols-2">
                            <div className="min-w-0 space-y-1">
                              <Label htmlFor={`${startupId}-env-name-${index}`}>
                                {t("edit_startup_env_name", { number: index + 1 })}
                              </Label>
                              <Input
                                id={`${startupId}-env-name-${index}`}
                                value={entry.name}
                                autoComplete="off"
                                spellCheck={false}
                                className="font-mono text-base sm:text-sm"
                                aria-describedby={`${startupId}-env-hint`}
                                onChange={(event) =>
                                  onSetStartupField(
                                    "env",
                                    currentStartupDraft.env.map((item, at) =>
                                      at === index ? { ...item, name: event.target.value } : item,
                                    ),
                                  )
                                }
                              />
                            </div>
                            <div className="min-w-0 space-y-1">
                              <Label htmlFor={`${startupId}-env-value-${index}`}>
                                {t("edit_startup_env_value", { number: index + 1 })}
                              </Label>
                              <Textarea
                                id={`${startupId}-env-value-${index}`}
                                value={entry.value}
                                rows={2}
                                className="min-h-16 font-mono text-base sm:text-sm"
                                spellCheck={false}
                                aria-describedby={`${startupId}-env-hint`}
                                onChange={(event) =>
                                  onSetStartupField(
                                    "env",
                                    currentStartupDraft.env.map((item, at) =>
                                      at === index ? { ...item, value: event.target.value } : item,
                                    ),
                                  )
                                }
                              />
                            </div>
                          </div>
                        </div>
                      ))}
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={currentStartupDraft.env.length >= 64}
                        onClick={() => onSetStartupField("env", [...currentStartupDraft.env, { name: "", value: "" }])}
                      >
                        <Plus className="h-4 w-4" />
                        {t("edit_startup_env_add")}
                      </Button>
                      <p className="text-xs text-muted-foreground">
                        {t("edit_startup_count", { count: currentStartupDraft.env.length, max: 64 })}
                      </p>
                    </fieldset>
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
