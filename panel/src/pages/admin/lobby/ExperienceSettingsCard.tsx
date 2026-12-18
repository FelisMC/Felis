import { useEffect, useState } from "react";
import { BookOpen, Loader2, MessageSquare, RotateCw, Save, Shield, Sun, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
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
import { api, humanizeError } from "@/lib/api";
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
import type { ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

const GROUP_ICONS: Record<string, LucideIcon> = {
  appearance: MessageSquare,
  players: Shield,
  world: Sun,
  loginBook: BookOpen,
};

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
      <Select value={(value as string) || undefined} onValueChange={onChange} disabled={disabled}>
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
  const [draft, setDraft] = useState<{ values: Experience; original: string; sha256: string; damaged: boolean } | null>(
    null,
  );
  const [saving, setSaving] = useState(false);
  const [needsRestart, setNeedsRestart] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const [confirmRestart, setConfirmRestart] = useState(false);
  const [message, setMessage] = useState<{ kind: "error" | "success"; text: string } | null>(null);
  const running = server?.phase === "Running" && server.desiredState === "Running";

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
    if (query.data && !draft) {
      // Mark damaged files dirty until explicitly re-saved cleanly.
      setDraft({ ...query.data, original: query.data.damaged ? "" : JSON.stringify(query.data.values) });
    }
  }, [query.data, draft]);

  const dirty = draft !== null && JSON.stringify(draft.values) !== draft.original;
  useUnsavedGuard(dirty);
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);

  function setValue(key: string, value: unknown) {
    setDraft((current) => current && { ...current, values: { ...current.values, [key]: value } });
  }

  async function save() {
    if (!draft || saving || !experienceValid(draft.values, groups)) return;
    setSaving(true);
    setMessage(null);
    try {
      const sha256 = await writeExperience(name, draft.values, draft.sha256);
      setDraft({ ...draft, original: JSON.stringify(draft.values), sha256, damaged: false });
      setNeedsRestart(true);
      setMessage({ kind: "success", text: t("saved") });
    } catch (error) {
      setMessage({ kind: "error", text: humanizeError(error) });
    } finally {
      setSaving(false);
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
                        disabled={!draft || saving || restarting}
                        onChange={(next) => setValue(field.key, next)}
                      />
                    </div>
                  );
                })}
              </div>
              <div className={cn("grid gap-x-6 border-t border-border/60", switches.length > 1 && "sm:grid-cols-2")}>
                {switches.map((field) => (
                  <SettingToggleRow
                    key={field.key}
                    id={`experience-${field.key}`}
                    className="py-3"
                    label={t(field.key)}
                    control={
                      <Switch
                        id={`experience-${field.key}`}
                        checked={draft ? ((draft.values[field.key] ?? field.value) as boolean) : false}
                        onCheckedChange={(value) => setValue(field.key, value)}
                        disabled={!draft || saving || restarting}
                      />
                    }
                  />
                ))}
              </div>
            </CardContent>
          </Card>
        );
      })}
      <p className="text-sm text-muted-foreground">
        {t(name === "login" ? "login_settings_hint" : "lobby_settings_hint")}
      </p>
      {message && <MessageLine kind={message.kind} message={message.text} />}
      {draft && !experienceValid(draft.values, groups) && <InlineError message={t("invalid_values")} />}
      <Card className={cn(needsRestart && "border-amber-500/30 bg-amber-500/5")}>
        <CardFooter className="border-t-0">
          <p className={cn("text-xs", needsRestart ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground")}>
            {t(experienceFooterKey(dirty, needsRestart))}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              disabled={!draft || !running || dirty || saving || restarting || server?.diskFull}
              onClick={() => {
                if ((server?.playersOnline ?? 0) > 0 || server?.playerCountUnknown) setConfirmRestart(true);
                else void restart().catch((error) => setMessage({ kind: "error", text: humanizeError(error) }));
              }}
            >
              <RotateCw className={cn(restarting && "animate-spin")} />
              {t(restarting ? "restarting" : "restart")}
            </Button>
            <Button
              onClick={() => void save()}
              disabled={!draft || !dirty || saving || restarting || !experienceValid(draft.values, groups)}
            >
              <Save className="h-4 w-4" />
              {t(saving ? "saving" : "save")}
            </Button>
          </div>
        </CardFooter>
      </Card>
      {server?.diskFull && (
        <p role="status" className="text-xs text-destructive">
          {t("servers:disk_full_blocked")}
        </p>
      )}
      <ConfirmDialog
        open={confirmRestart}
        onOpenChange={setConfirmRestart}
        title={t("restart_title")}
        description={t("restart_hint")}
        confirmLabel={t("restart")}
        confirmDisabled={server?.diskFull}
        onConfirm={restart}
      />
    </div>
  );
}
