import { useEffect, useState } from "react";
import { Loader2, MessageSquare, MessageSquareText, RotateCw, Save, Shield, Sun, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EditConflict } from "@/components/EditConflict";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { SUBMITTED_HOLD_MS } from "@/components/PowerButton";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api, errorCode, humanizeError } from "@/lib/api";
import { SystemSpace } from "@/lib/capabilities";
import { diskBlockedText } from "@/lib/diskRefusal";
import {
  experienceValid,
  LOBBY_GROUPS,
  LOGIN_GROUPS,
  readExperience,
  writeExperience,
  type Experience,
  type ExperienceField,
} from "@/lib/experience";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { sameValue } from "@/lib/rebase";
import type { Phase, ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";
import { rebaseExperience } from "./experience.utils";

const GROUP_ICONS: Record<string, LucideIcon> = {
  appearance: MessageSquare,
  players: Shield,
  world: Sun,
  loginNotice: MessageSquareText,
};

/** Switches whose effect depends on another setting. */
const HINTED_SWITCHES: ReadonlySet<string> = new Set(["protectBuild", "pvp", "spawnMobs"]);

const NOT_RUNNING_PHASES: ReadonlySet<Phase> = new Set(["Stopped", "Stopping", "Failed"]);

function ExperienceFieldControl({
  id,
  field,
  value,
  loading,
  disabled,
  onChange,
}: {
  id: string;
  field: ExperienceField;
  value: unknown;
  loading: boolean;
  disabled: boolean;
  onChange: (value: unknown) => void;
}) {
  const { t } = useTranslation("lobby");
  const placeholder = loading ? t("common:loading") : undefined;

  if (field.choices) {
    return (
      <Select value={(value as string) || ""} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger id={id}>
          <SelectValue placeholder={loading ? t("common:loading") : "—"} />
        </SelectTrigger>
        <SelectContent>
          {field.choices.map((choice) => (
            <SelectItem key={choice} value={choice}>
              {t(choice)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    );
  }
  if (field.multiline) {
    return (
      <Textarea
        id={id}
        value={value as string}
        placeholder={placeholder}
        maxLength={512}
        onChange={(e) => onChange(e.target.value)}
        disabled={disabled}
        className="h-32"
      />
    );
  }
  const isNumber = typeof field.value === "number";
  return (
    <Input
      id={id}
      type={isNumber ? "number" : "text"}
      value={value as string | number}
      placeholder={placeholder}
      min={field.min}
      max={field.max}
      step={1}
      maxLength={512}
      onChange={(e) => {
        if (!isNumber) {
          onChange(e.target.value);
          return;
        }
        onChange(e.target.value === "" ? "" : Number(e.target.value));
      }}
      disabled={disabled}
    />
  );
}

function experienceFooterKey(dirty: boolean, needsRestart: boolean): string {
  if (dirty) return "unsaved";
  if (needsRestart) return "restart_required";
  return "apply_on_start";
}

export function ExperienceSettings({
  name,
  server,
  onDirtyChange,
  onChanged,
}: {
  name: string;
  server: ServerStatus | null;
  onDirtyChange: (dirty: boolean) => void;
  onChanged: () => void;
}) {
  const { t } = useTranslation("lobby");
  const groups = name === "login" ? LOGIN_GROUPS : LOBBY_GROUPS;
  const query = useAsync(() => readExperience(name, groups), [name]);
  const [draft, setDraft] = useState<{ values: Experience; base: Experience; sha256: string; damaged: boolean } | null>(
    null,
  );
  const [busy, setBusy] = useState<"read" | "save" | null>(null);
  const [conflict, setConflict] = useState(false);
  const [needsRestart, setNeedsRestart] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const [confirmRestart, setConfirmRestart] = useState(false);
  const [message, setMessage] = useState<{ kind: "error" | "success"; text: string } | null>(null);
  const running = server?.phase === "Running" && server.desiredState === "Running";
  const restartNeedsConfirm =
    name === SystemSpace.Login || (server?.playersOnline ?? 0) > 0 || server?.playerCountUnknown === true;
  const readsOnNextStart = server !== null && NOT_RUNNING_PHASES.has(server.phase);

  useEffect(() => {
    if (readsOnNextStart && needsRestart) setNeedsRestart(false);
  }, [readsOnNextStart, needsRestart]);

  useEffect(() => {
    if (!restarting) return;
    if (!running) {
      setRestarting(false);
      return;
    }
    const hold = window.setTimeout(() => setRestarting(false), SUBMITTED_HOLD_MS);
    return () => window.clearTimeout(hold);
  }, [running, restarting]);

  useEffect(() => {
    if (query.data && !draft) setDraft({ ...query.data, base: query.data.values });
  }, [query.data, draft]);

  const edited = draft !== null && !sameValue(draft.values, draft.base);
  // A damaged file stays unsaved until a save replaces it.
  const dirty = edited || draft?.damaged === true;
  const valid = draft !== null && experienceValid(draft.values, groups);
  const locked = !draft || busy !== null || restarting;
  useUnsavedGuard(edited);
  useEffect(() => onDirtyChange(edited), [edited, onDirtyChange]);

  function setValue(key: string, value: unknown) {
    setDraft((current) => current && { ...current, values: { ...current.values, [key]: value } });
  }

  async function save(overwrite = false) {
    if (!draft || busy || !valid) return;
    setBusy("save");
    setMessage(null);
    try {
      const latest = overwrite ? await readExperience(name, groups) : null;
      const values = latest ? rebaseExperience(draft.values, draft.base, latest.values) : draft.values;
      const sha256 = await writeExperience(name, values, latest ? latest.sha256 : draft.sha256);
      setDraft({ values, base: values, sha256, damaged: false });
      setConflict(false);
      setNeedsRestart(true);
      setMessage({ kind: "success", text: t("saved") });
    } catch (error) {
      if (["file_changed", "file_exists"].includes(errorCode(error) ?? "")) setConflict(true);
      else setMessage({ kind: "error", text: humanizeError(error) });
    } finally {
      setBusy(null);
    }
  }

  async function loadLatest() {
    if (busy) return;
    setBusy("read");
    setMessage(null);
    try {
      const latest = await readExperience(name, groups);
      setDraft({ ...latest, base: latest.values });
      setConflict(false);
    } catch (error) {
      setMessage({ kind: "error", text: humanizeError(error) });
    } finally {
      setBusy(null);
    }
  }

  async function restart() {
    if (server?.diskFull) return;
    setRestarting(true);
    setMessage(null);
    try {
      await api.restart(name);
      setNeedsRestart(false);
      setMessage({ kind: "success", text: t("restart_requested") });
      onChanged();
    } catch (error) {
      setRestarting(false);
      throw error;
    }
  }

  return (
    <div aria-busy={query.loading} className="space-y-4">
      {query.loading && (
        <p
          role="status"
          className="flex items-center gap-2 rounded-lg border border-border bg-muted/20 px-3 py-2.5 text-sm text-muted-foreground"
        >
          <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
          {t("loading_settings")}
        </p>
      )}
      {draft?.damaged && (
        <p
          role="alert"
          className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2.5 text-sm text-amber-800 dark:text-amber-200"
        >
          {t("damaged_file")}
        </p>
      )}
      {query.error != null && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/30 bg-destructive/5 p-3">
          <InlineError message={t("read_failed", { reason: humanizeError(query.error) })} />
          <Button variant="outline" size="sm" onClick={query.reload}>
            {t("common:try_again")}
          </Button>
        </div>
      )}
      {groups.map((group) => {
        const Icon = GROUP_ICONS[group.key];
        const fields = group.fields.filter((field) => typeof field.value !== "boolean");
        const switches = group.fields.filter((field) => typeof field.value === "boolean");
        return (
          <Card key={group.key} className="overflow-hidden">
            <CardHeader className="flex-row flex-wrap items-center gap-3">
              <span className="shrink-0 text-primary">
                <Icon className="h-4 w-4" />
              </span>
              <CardTitle>{t(group.key)}</CardTitle>
            </CardHeader>
            <CardContent className="space-y-5">
              <div className="grid items-start gap-x-5 gap-y-4 sm:grid-cols-2">
                {fields.map((field) => {
                  const value = draft ? draft.values[field.key] ?? field.value : "";
                  const id = `experience-${field.key}`;
                  return (
                    <div key={id} className="min-w-0 space-y-2">
                      <Label htmlFor={id} className="block">
                        {t(field.key)}
                      </Label>
                      <ExperienceFieldControl
                        id={id}
                        field={field}
                        value={value}
                        loading={!draft && query.loading}
                        disabled={locked}
                        onChange={(next) => setValue(field.key, next)}
                      />
                    </div>
                  );
                })}
              </div>
              {switches.length > 0 && (
                <div className={cn("grid gap-x-6 border-t border-border/60", switches.length > 1 && "sm:grid-cols-2")}>
                  {switches.map((field) => (
                    <SettingToggleRow
                      key={field.key}
                      id={`experience-${field.key}`}
                      className="py-3"
                      label={t(field.key)}
                      hint={HINTED_SWITCHES.has(field.key) ? t(`${field.key}_hint`) : undefined}
                      control={
                        <Switch
                          id={`experience-${field.key}`}
                          checked={draft ? ((draft.values[field.key] ?? field.value) as boolean) : false}
                          onCheckedChange={(value) => setValue(field.key, value)}
                          disabled={locked}
                        />
                      }
                    />
                  ))}
                </div>
              )}
            </CardContent>
          </Card>
        );
      })}
      <p className="text-sm text-muted-foreground">
        {t(name === "login" ? "login_settings_hint" : "lobby_settings_hint")}
      </p>
      {conflict && (
        <EditConflict
          title={t("files:conflict_title")}
          body={t("files:paper_global_conflict")}
          busy={locked}
          valid={valid}
          onLoadLatest={() => void loadLatest()}
          onOverwrite={() => void save(true)}
        />
      )}
      {message && <MessageLine kind={message.kind} message={message.text} />}
      {draft && !valid && <InlineError message={t("invalid_values")} />}
      <Card className={cn(needsRestart && "border-amber-500/30 bg-amber-500/5")}>
        <CardFooter className="border-t-0">
          <p className={cn("text-xs", needsRestart ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground")}>
            {t(experienceFooterKey(dirty, needsRestart))}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              disabled={locked || !running || dirty || server?.diskFull}
              onClick={() => {
                if (restartNeedsConfirm) setConfirmRestart(true);
                else void restart().catch((error) => setMessage({ kind: "error", text: humanizeError(error) }));
              }}
            >
              <RotateCw className={cn(restarting && "animate-spin")} />
              {t(restarting ? "restarting" : "restart")}
            </Button>
            <Button onClick={() => void save()} disabled={locked || conflict || !dirty || !valid}>
              <Save className="h-4 w-4" />
              {t(busy === "save" ? "saving" : "save")}
            </Button>
          </div>
        </CardFooter>
      </Card>
      {server?.diskFull && (
        <p role="status" className="text-xs text-destructive">
          {diskBlockedText(server.disk, t)}
        </p>
      )}
      <ConfirmDialog
        open={confirmRestart}
        onOpenChange={setConfirmRestart}
        title={t("restart_title")}
        description={t(name === SystemSpace.Login ? "login_restart_hint" : "restart_hint")}
        confirmLabel={t("restart")}
        confirmDisabled={server?.diskFull}
        onConfirm={restart}
      />
    </div>
  );
}
