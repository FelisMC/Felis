import type { ReactNode } from "react";
import { AlertTriangle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { GiBInput } from "@/components/GiBInput";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { parseGiB } from "@/components/gib.utils";
import { formatBytes } from "@/lib/format";
import { cpuLimitMilli } from "@/lib/resourceUsage";
import type { AutostartPolicy, IdleAction } from "@/lib/types";
import { cn } from "@/lib/utils";
import {
  DEFAULT_IDLE_STOP,
  IDLE_OPTIONS,
  MAX_CRASH_RESTARTS,
  MAX_START_TIMEOUT_MINUTES,
  NOTIFY_KEYS,
  idleLabel,
  type EditServerForm,
} from "./config.utils";
import { roomLine, type ResourceRoom } from "./resourceRoom.utils";
import { SettingRow, SettingsSection } from "./SettingsLayout";

function inMebibytes(gib: string): number | null {
  const value = parseGiB(gib);
  return value === null ? null : value * 1024;
}

function LimitHint({ id, error, hint, line }: {
  id: string;
  error: string | null;
  hint: string;
  line: ReturnType<typeof roomLine>;
}) {
  if (error) return <span id={id} className="text-destructive">{error}</span>;
  return (
    <span id={id}>
      {hint}
      {line && <span className={cn("mt-1 block", line.tone)}>{line.text}</span>}
    </span>
  );
}

/** WakeAndIdleRows decide which players start the server and what happens once nobody is online. */
function WakeAndIdleRows({
  form,
  onSetField,
  policies,
  idleOn,
  currentIdleStop,
  playerCountUnknown,
}: {
  form: EditServerForm;
  onSetField: <K extends keyof EditServerForm>(key: K, value: EditServerForm[K]) => void;
  policies: { value: AutostartPolicy; label: string }[];
  idleOn: boolean;
  currentIdleStop: string;
  playerCountUnknown: boolean;
}) {
  const { t } = useTranslation("servers");
  return (
    <>
      <SettingRow
        label={t("create_server_policy")}
        htmlFor="edit-server-policy"
        hint={
          <>
            {t("settings_policy_hint")}
            {form.autostartPolicy === "ownerOnly" && idleOn && (
              <span className="mt-1 block">{t("settings_policy_owner_idle_hint")}</span>
            )}
            {form.autostartPolicy === "allowlist" && (
              <span className="mt-1 block">{t("create_server_policy_hint_allowlist")}</span>
            )}
          </>
        }
      >
        <Select value={form.autostartPolicy} onValueChange={(v) => onSetField("autostartPolicy", v as AutostartPolicy)}>
          <SelectTrigger id="edit-server-policy">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {policies.map((p) => (
              <SelectItem key={p.value} value={p.value}>
                {p.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </SettingRow>
      <SettingRow
        label={t("edit_server_idle")}
        htmlFor="es-idle"
        hint={
          <>
            {t("edit_server_idle_hint")}
            {playerCountUnknown && idleOn && (
              <span className="mt-1 flex items-start gap-1.5 text-amber-600 dark:text-amber-400">
                <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />
                {t("edit_server_idle_unknown")}
              </span>
            )}
          </>
        }
      >
        <div className="flex items-center gap-3 lg:justify-end">
          {idleOn && (
            <Select value={form.idleStop} onValueChange={(v) => onSetField("idleStop", v)}>
              <SelectTrigger id="edit-server-idle" aria-label={t("settings_idle_after")} className="w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {!IDLE_OPTIONS.includes(form.idleStop) && (
                  <SelectItem value={form.idleStop}>
                    {t("settings_idle_after_value", { duration: idleLabel(t, Number(form.idleStop)) })}
                  </SelectItem>
                )}
                {IDLE_OPTIONS.map((s) => (
                  <SelectItem key={s} value={s}>
                    {t("settings_idle_after_value", { duration: idleLabel(t, Number(s)) })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <Switch
            id="es-idle"
            checked={idleOn}
            onCheckedChange={(on) => {
              const nextIdle = currentIdleStop !== "0" ? currentIdleStop : DEFAULT_IDLE_STOP;
              onSetField("idleStop", on ? nextIdle : "0");
            }}
          />
        </div>
      </SettingRow>
      {idleOn && (
        <SettingRow
          label={t("edit_server_idle_action")}
          htmlFor="es-idle-action"
          hint={t(`edit_server_idle_action_${form.idleAction}_hint`)}
        >
          <div className="flex lg:justify-end">
            <Select value={form.idleAction} onValueChange={(v) => onSetField("idleAction", v as IdleAction)}>
              <SelectTrigger id="es-idle-action" className="w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="hibernate">{t("idle_action_hibernate")}</SelectItem>
                <SelectItem value="stop">{t("idle_action_stop")}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </SettingRow>
      )}
    </>
  );
}

export function RuntimeSettingsSection({
  systemService,
  isProgram,
  form,
  onSetField,
  memoryChanged,
  memoryOk,
  storageChanged,
  storageOk,
  cpuOk,
  policies,
  idleOn,
  currentIdleStop,
  playerCountUnknown,
  maxCrashChanged,
  maxCrash,
  startTimeoutOk,
  resourcesHint,
  room,
  usedDisk,
  notifyHint,
}: {
  systemService: boolean;
  isProgram: boolean;
  form: EditServerForm;
  onSetField: <K extends keyof EditServerForm>(key: K, value: EditServerForm[K]) => void;
  memoryChanged: boolean;
  memoryOk: boolean;
  storageChanged: boolean;
  storageOk: boolean;
  cpuOk: boolean;
  policies: { value: AutostartPolicy; label: string }[];
  idleOn: boolean;
  currentIdleStop: string;
  playerCountUnknown: boolean;
  maxCrashChanged: boolean;
  maxCrash: number | null;
  startTimeoutOk: boolean;
  resourcesHint?: string;
  room: ResourceRoom | null;
  /** The measured size of the world files in bytes. */
  usedDisk?: number;
  notifyHint?: ReactNode;
}) {
  const { t } = useTranslation("servers");

  return (
    <>
      <SettingsSection title={t("settings_section_resources")} description={resourcesHint}>
        <SettingRow
          label={t("create_server_memory")}
          htmlFor="edit-server-memory"
          hint={
            <LimitHint
              id="edit-server-memory-hint"
              error={memoryChanged && !memoryOk ? t("create_server_memory_invalid") : null}
              hint={t("create_server_memory_hint")}
              line={roomLine(room, "memory", inMebibytes(form.memory), t)}
            />
          }
        >
          <GiBInput
            id="edit-server-memory"
            value={form.memory}
            onChange={(v) => onSetField("memory", v)}
            invalid={memoryChanged && !memoryOk}
            describedBy="edit-server-memory-hint"
          />
        </SettingRow>
        <SettingRow
          label={t("create_server_storage")}
          htmlFor="edit-server-storage"
          hint={
            <LimitHint
              id="edit-server-storage-hint"
              error={storageChanged && !storageOk ? t("create_server_storage_invalid") : null}
              hint={
                usedDisk
                  ? t("edit_server_storage_hint_used", { used: formatBytes(usedDisk) })
                  : t("edit_server_storage_hint")
              }
              line={roomLine(room, "storage", inMebibytes(form.storage), t)}
            />
          }
        >
          <GiBInput
            id="edit-server-storage"
            value={form.storage}
            onChange={(v) => onSetField("storage", v)}
            invalid={storageChanged && !storageOk}
            describedBy="edit-server-storage-hint"
          />
        </SettingRow>
        <SettingRow
          label={t("edit_server_cpu")}
          htmlFor="es-cpu"
          hint={
            <LimitHint
              id="es-cpu-hint"
              error={cpuOk ? null : t("edit_server_cpu_invalid")}
              hint={t("settings_cpu_hint")}
              line={roomLine(room, "cpu", cpuLimitMilli(form.cpu.trim()), t)}
            />
          }
        >
          <Input
            id="es-cpu"
            placeholder={t("settings_unlimited")}
            value={form.cpu}
            onChange={(e) => onSetField("cpu", e.target.value)}
            aria-invalid={!cpuOk}
            aria-describedby="es-cpu-hint"
          />
        </SettingRow>
      </SettingsSection>

      {!systemService && (
        <SettingsSection title={t("settings_section_running")}>
          {!isProgram && (
            <WakeAndIdleRows
              form={form}
              onSetField={onSetField}
              policies={policies}
              idleOn={idleOn}
              currentIdleStop={currentIdleStop}
              playerCountUnknown={playerCountUnknown}
            />
          )}
          <SettingRow label={t("edit_server_resume")} hint={t("edit_server_resume_hint")} htmlFor="es-resume">
            <div className="flex lg:justify-end">
              <Switch id="es-resume" checked={form.resume} onCheckedChange={(v) => onSetField("resume", v)} />
            </div>
          </SettingRow>
          {!isProgram && (
            <SettingRow
              label={t("edit_server_start_timeout")}
              htmlFor="es-start-timeout"
              hint={
                <span id="es-start-timeout-hint" className={startTimeoutOk ? undefined : "text-destructive"}>
                  {startTimeoutOk
                    ? t("edit_server_start_timeout_hint")
                    : t("edit_server_start_timeout_invalid", { max: MAX_START_TIMEOUT_MINUTES })}
                </span>
              }
            >
              <div className="flex items-center gap-2 text-sm lg:justify-end">
                <Input
                  id="es-start-timeout"
                  inputMode="numeric"
                  className="w-20 text-center"
                  value={form.startTimeout}
                  onChange={(e) => onSetField("startTimeout", e.target.value)}
                  aria-invalid={!startTimeoutOk}
                  aria-describedby="es-start-timeout-hint"
                />
                <span className="text-muted-foreground">{t("edit_server_start_timeout_unit")}</span>
              </div>
            </SettingRow>
          )}
          <SettingRow
            label={t("edit_server_crash_restart")}
            htmlFor="es-crash-restart"
            hint={form.crashRestart ? t("edit_server_crash_restart_hint") : t("edit_server_crash_off_hint")}
          >
            <div className="flex lg:justify-end">
              <Switch
                id="es-crash-restart"
                checked={form.crashRestart}
                onCheckedChange={(v) => onSetField("crashRestart", v)}
              />
            </div>
          </SettingRow>
          {form.crashRestart && (
            <SettingRow
              label={t("edit_server_crash_max")}
              htmlFor="es-crash-max"
              hint={
                <span id="es-crash-max-hint" className={maxCrashChanged && maxCrash === null ? "text-destructive" : undefined}>
                  {maxCrashChanged && maxCrash === null
                    ? t("edit_server_crash_max_invalid", { max: MAX_CRASH_RESTARTS })
                    : t("edit_server_crash_max_hint")}
                </span>
              }
            >
              <div className="flex items-center gap-2 text-sm lg:justify-end">
                <Input
                  id="es-crash-max"
                  inputMode="numeric"
                  className="w-20 text-center"
                  value={form.maxCrash}
                  onChange={(e) => onSetField("maxCrash", e.target.value)}
                  aria-invalid={maxCrashChanged && maxCrash === null}
                  aria-describedby="es-crash-max-hint"
                />
                <span className="text-muted-foreground">{t("edit_server_crash_max_unit")}</span>
              </div>
            </SettingRow>
          )}
        </SettingsSection>
      )}

      {!systemService && (
        <SettingsSection title={t("edit_server_notify")} description={<>{t("edit_server_notify_hint")}{notifyHint}</>}>
          {NOTIFY_KEYS.map((k) => (
            <SettingRow
              key={k}
              label={t(`edit_server_notify_${k}`)}
              htmlFor={`es-notify-${k}`}
              hint={k === "problems" ? t("edit_server_notify_problems_hint") : undefined}
            >
              <div className="flex lg:justify-end">
                <Switch
                  id={`es-notify-${k}`}
                  checked={form.notify[k]}
                  onCheckedChange={(v) => onSetField("notify", { ...form.notify, [k]: v })}
                />
              </div>
            </SettingRow>
          ))}
        </SettingsSection>
      )}
    </>
  );
}
