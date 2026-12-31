import { Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import type { StartupEnvVar } from "@/lib/types";

/** Mirrors maxStartupEnv in internal/api/startup_settings.go. */
export const MAX_ENV = 64;

interface EnvListProps {
  id: string;
  env: StartupEnvVar[];
  onChange: (env: StartupEnvVar[]) => void;
}

/** EnvList edits environment variables, one box for each. */
export function EnvList({ id, env, onChange }: EnvListProps) {
  const { t } = useTranslation("servers");

  function change(index: number, part: Partial<StartupEnvVar>) {
    onChange(env.map((item, at) => (at === index ? { ...item, ...part } : item)));
  }

  return (
    <fieldset className="min-w-0 space-y-3 rounded-md border border-border p-3">
      <legend className="px-1 text-sm font-medium">{t("edit_startup_env")}</legend>
      <p id={`${id}-env-hint`} className="text-xs leading-relaxed text-muted-foreground">{t("edit_startup_env_hint")}</p>
      {env.map((entry, index) => (
        <div key={index} className="min-w-0 space-y-2 rounded-md border border-border p-2">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium">{t("edit_startup_env_item", { number: index + 1 })}</span>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={t("edit_startup_env_remove", { number: index + 1 })}
              onClick={() => onChange(env.filter((_, at) => at !== index))}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
          <div className="grid min-w-0 gap-2 sm:grid-cols-2">
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-env-name-${index}`}>{t("edit_startup_env_name", { number: index + 1 })}</Label>
              <Input
                id={`${id}-env-name-${index}`}
                value={entry.name}
                autoComplete="off"
                spellCheck={false}
                className="font-mono text-base sm:text-sm"
                aria-describedby={`${id}-env-hint`}
                onChange={(e) => change(index, { name: e.target.value })}
              />
            </div>
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-env-value-${index}`}>{t("edit_startup_env_value", { number: index + 1 })}</Label>
              <Textarea
                id={`${id}-env-value-${index}`}
                value={entry.value}
                rows={2}
                className="min-h-16 font-mono text-base sm:text-sm"
                spellCheck={false}
                aria-describedby={`${id}-env-hint`}
                onChange={(e) => change(index, { value: e.target.value })}
              />
            </div>
          </div>
        </div>
      ))}
      <Button type="button" variant="outline" size="sm" disabled={env.length >= MAX_ENV} onClick={() => onChange([...env, { name: "", value: "" }])}>
        <Plus className="h-4 w-4" />
        {t("edit_startup_env_add")}
      </Button>
      <p className="text-xs text-muted-foreground">{t("edit_startup_count", { count: env.length, max: MAX_ENV })}</p>
    </fieldset>
  );
}
