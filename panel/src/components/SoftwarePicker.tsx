import { useEffect, useMemo, useState } from "react";
import { AlertTriangle, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { RetryNote } from "@/components/RetryNote";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import type { SoftwareType, SoftwareVersionInfo } from "@/lib/types";
import { CustomJarField } from "@/components/CustomJarField";
import {
  EMPTY_SOFTWARE,
  LOADERS,
  type Runtime,
  RUNTIMES,
  SOFTWARE_TYPES,
  type SoftwareChoice,
  WITH_BUILDS,
  forgeClientsBlocked,
} from "@/components/software.utils";

interface Props {
  value: SoftwareChoice;
  onChange: (next: SoftwareChoice) => void;
  idPrefix: string;
  disabled?: boolean;
  /** The dialog uploads the custom jar once the server exists, or on save; without onJarFile no upload is offered. */
  jarFile?: File | null;
  onJarFile?: (file: File | null) => void;
  /** The server whose files are listed for a jar already there. */
  jarServer?: string;
  /** The type marked as the usual choice. */
  recommended?: SoftwareType;
}

export function SoftwarePicker({
  value, onChange, idPrefix, disabled = false, jarFile = null, onJarFile, jarServer, recommended,
}: Props) {
  const { t } = useTranslation("servers");
  const [unstable, setUnstable] = useState(false);
  const type = value.type;
  const versioned = !!type && type !== "custom";

  const versions = useAsync(() => (versioned ? api.softwareVersions(type) : Promise.resolve(null)), [type]);
  const detail = useAsync<SoftwareVersionInfo | null>(
    () => (versioned && value.minecraftVersion ? api.softwareVersion(type, value.minecraftVersion) : Promise.resolve(null)),
    [type, value.minecraftVersion],
  );

  const shown = useMemo(() => {
    const all = versions.data ?? [];
    return unstable ? all : all.filter((v) => v.stable || v.id === value.minecraftVersion);
  }, [versions.data, unstable, value.minecraftVersion]);

  const newestStable = versions.data?.find((v) => v.stable)?.id;
  useEffect(() => {
    if (!disabled && !value.minecraftVersion && newestStable) onChange({ ...value, minecraftVersion: newestStable, build: "", java: 0 });
  }, [disabled, newestStable, value, onChange]);

  // A version's details fill in the build and Java it needs unless the current choice still fits.
  const info = detail.data;
  useEffect(() => {
    if (!info || info.version !== value.minecraftVersion) return;
    let next = value;
    if (WITH_BUILDS.includes(value.type as SoftwareType) && !info.builds.some((b) => b.id === value.build)) {
      const rec = info.builds.find((b) => b.recommended) ?? info.builds[0];
      next = { ...next, build: rec?.id ?? "" };
    }
    const java = (info.java ?? 0) as Runtime | 0;
    if (next.java !== java && (next.java === 0 || next.java < info.requiredJava)) {
      next = { ...next, java };
    }
    if (next !== value) onChange(next);
  }, [info, value, onChange]);

  function pickType(next: SoftwareType) {
    if (next === value.type) return;
    onJarFile?.(null);
    onChange({ ...EMPTY_SOFTWARE, type: next, java: next === "custom" ? 21 : 0 });
  }

  const runtimes = RUNTIMES.filter((r) => type === "custom" || !info || r >= info.requiredJava);
  const buildLabel = LOADERS.includes(type as SoftwareType) ? t("software_build_loader") : t("software_build");

  return (
    <div className="grid gap-4">
      <div className="grid gap-2">
        <Label id={`${idPrefix}-type-label`}>{t("software_title")}</Label>
        <div role="radiogroup" aria-labelledby={`${idPrefix}-type-label`} className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          {SOFTWARE_TYPES.map((st) => {
            const checked = type === st;
            const describedBy = [`${idPrefix}-type-${st}-desc`];
            if (recommended === st) describedBy.unshift(`${idPrefix}-type-recommended`);
            return (
              <button
                key={st}
                type="button"
                role="radio"
                aria-checked={checked}
                aria-labelledby={`${idPrefix}-type-${st}`}
                aria-describedby={describedBy.join(" ")}
                disabled={disabled}
                onClick={() => pickType(st)}
                className={cn(
                  "flex flex-col items-start gap-0.5 rounded-lg border p-2.5 text-left transition-colors",
                  "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60",
                  checked ? "border-primary bg-primary/5 ring-1 ring-primary" : "border-border hover:border-primary/40 hover:bg-accent",
                )}
              >
                <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
                  <span id={`${idPrefix}-type-${st}`} className="text-sm font-medium">{t(`software_type_${st}`)}</span>
                  {recommended === st && <Badge id={`${idPrefix}-type-recommended`} className="py-0">{t("software_type_recommended")}</Badge>}
                </span>
                <span id={`${idPrefix}-type-${st}-desc`} className="text-[11px] leading-snug text-muted-foreground">{t(`software_type_${st}_desc`)}</span>
              </button>
            );
          })}
        </div>
      </div>

      {versioned && (
        <div className="grid gap-2">
          <Label htmlFor={`${idPrefix}-version`}>{t("software_version")}</Label>
          <Select
            value={value.minecraftVersion}
            disabled={disabled || versions.loading || !!versions.error}
            onValueChange={(v) => onChange({ ...value, minecraftVersion: v, build: "", java: 0 })}
          >
            <SelectTrigger id={`${idPrefix}-version`}>
              <SelectValue placeholder={versions.loading ? t("software_version_loading") : t("software_version_choose")} />
            </SelectTrigger>
            <SelectContent>
              {shown.map((v) => (
                <SelectItem key={v.id} value={v.id}>
                  {v.stable ? v.id : t("software_version_unstable", { id: v.id })}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <label className="flex cursor-pointer items-center gap-2 text-xs text-muted-foreground">
            <Checkbox checked={unstable} disabled={disabled} onChange={(e) => setUnstable(e.target.checked)} />
            {t("software_show_unstable")}
          </label>
          {!!versions.error && (
            <RetryNote message={t("software_version_failed", { reason: humanizeError(versions.error) })} onRetry={versions.reload} />
          )}
        </div>
      )}

      {versioned && value.minecraftVersion && WITH_BUILDS.includes(type as SoftwareType) && (
        <div className="grid gap-2">
          <Label htmlFor={`${idPrefix}-build`}>{buildLabel}</Label>
          <Select value={value.build} disabled={disabled || !info} onValueChange={(v) => onChange({ ...value, build: v })}>
            <SelectTrigger id={`${idPrefix}-build`}>
              <SelectValue placeholder={detail.loading ? t("software_version_loading") : ""} />
            </SelectTrigger>
            <SelectContent>
              {(info?.builds ?? []).map((b) => {
                let buildLabelText = b.id;
                if (!b.stable) {
                  buildLabelText = t("software_build_unstable", { id: b.id });
                } else if (b.recommended) {
                  buildLabelText = t("software_build_recommended", { id: b.id });
                }
                return (
                  <SelectItem key={b.id} value={b.id}>
                    {buildLabelText}
                  </SelectItem>
                );
              })}
            </SelectContent>
          </Select>
        </div>
      )}

      {type === "custom" && (
        <div className="grid gap-3">
          <CustomJarField
            idPrefix={idPrefix}
            path={value.jar}
            onPath={(jar) => onChange({ ...value, jar })}
            file={jarFile}
            onFile={onJarFile}
            server={jarServer}
            disabled={disabled}
          />
          <p className="text-xs text-muted-foreground">{t("software_identity_none_custom")}</p>
        </div>
      )}

      {(type === "custom" || (versioned && info)) && (
        <div className="grid gap-2">
          <Label htmlFor={`${idPrefix}-java`}>{t("software_java")}</Label>
          <Select
            value={value.java ? String(value.java) : ""}
            disabled={disabled}
            onValueChange={(v) => onChange({ ...value, java: Number(v) as Runtime })}
          >
            <SelectTrigger id={`${idPrefix}-java`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {runtimes.map((r) => (
                <SelectItem key={r} value={String(r)}>
                  {info && r === info.java ? t("software_java_recommended", { version: r }) : t("software_java_option", { version: r })}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {type === "custom" && <p className="text-xs text-muted-foreground">{t("software_java_custom_hint")}</p>}
          {info && (
            <p className={cn("text-xs", info.java ? "text-muted-foreground" : "text-destructive")}>
              {t(info.java ? "software_java_requirement" : "software_java_unavailable", { version: info.requiredJava })}
            </p>
          )}
        </div>
      )}

      {forgeClientsBlocked(type, value.minecraftVersion) && (
        <p role="note" className="flex items-start gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-700 dark:text-amber-300">
          <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />
          {t("software_forge_modded_clients")}
        </p>
      )}
      {versioned && info && (
        info.forwarding === "velocity" ? (
          <p className="flex items-start gap-1.5 text-xs text-muted-foreground">
            <ShieldCheck className="mt-px h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
            {t("software_forwarding_velocity")}
          </p>
        ) : (
          <p role="note" className="flex items-start gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-700 dark:text-amber-300">
            <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />
            {t(type === "vanilla" ? "software_forwarding_none_vanilla" : "software_forwarding_none")}
          </p>
        )
      )}
      {!!detail.error && <RetryNote message={humanizeError(detail.error)} onRetry={detail.reload} />}
    </div>
  );
}

/** EulaCheckbox records acceptance of the Minecraft EULA, which a server built from server software runs under. */
export function EulaCheckbox({ checked, onChange, disabled }: { checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  const { t } = useTranslation("servers");
  return (
    <label className="flex cursor-pointer items-start gap-2 text-sm">
      <Checkbox className="mt-0.5" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>
        {t("software_eula")}{" "}
        <a href="https://aka.ms/MinecraftEULA" target="_blank" rel="noopener noreferrer" className="text-primary underline-offset-2 hover:underline">
          {t("software_eula_link")}
        </a>
      </span>
    </label>
  );
}
