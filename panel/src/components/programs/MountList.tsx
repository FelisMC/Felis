import { useId } from "react";
import { Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { ProgramMount } from "@/lib/types";
import { MAX_MOUNTS, mountValid } from "./program.utils";

interface MountListProps {
  mounts: ProgramMount[];
  onChange: (mounts: ProgramMount[]) => void;
}

/** MountList edits which files of the program also appear at another path of the container. */
export function MountList({ mounts, onChange }: MountListProps) {
  const { t } = useTranslation("programs");
  const id = useId();

  function change(index: number, part: Partial<ProgramMount>) {
    onChange(mounts.map((mount, at) => (at === index ? { ...mount, ...part } : mount)));
  }

  return (
    <fieldset className="min-w-0 space-y-3 rounded-md border border-border p-3">
      <legend className="px-1 text-sm font-medium">{t("mounts")}</legend>
      <p id={`${id}-hint`} className="text-xs leading-relaxed text-muted-foreground">{t("mounts_hint")}</p>
      {mounts.map((mount, index) => {
        const invalid = !!mount.path && !!mount.source && !mountValid(mount);
        return (
          <div key={index} className="grid min-w-0 gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-end">
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-source-${index}`} className="block text-xs">{t("mount_source", { number: index + 1 })}</Label>
              <Input
                id={`${id}-source-${index}`}
                className="font-mono"
                placeholder="conf.d"
                autoComplete="off"
                spellCheck={false}
                value={mount.source}
                aria-invalid={invalid || undefined}
                aria-describedby={`${id}-hint`}
                onChange={(e) => change(index, { source: e.target.value })}
              />
            </div>
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-path-${index}`} className="block text-xs">{t("mount_path", { number: index + 1 })}</Label>
              <Input
                id={`${id}-path-${index}`}
                className="font-mono"
                placeholder="/etc/nginx/conf.d"
                autoComplete="off"
                spellCheck={false}
                value={mount.path}
                aria-invalid={invalid || undefined}
                aria-describedby={`${id}-hint`}
                onChange={(e) => change(index, { path: e.target.value })}
              />
            </div>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={t("mount_remove", { number: index + 1 })}
              onClick={() => onChange(mounts.filter((_, at) => at !== index))}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        );
      })}
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={mounts.length >= MAX_MOUNTS}
        onClick={() => onChange([...mounts, { source: "", path: "" }])}
      >
        <Plus className="h-4 w-4" />
        {t("mount_add")}
      </Button>
    </fieldset>
  );
}
