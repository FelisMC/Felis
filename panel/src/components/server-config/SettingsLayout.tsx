import { createContext, useContext, useId, type ReactNode } from "react";
import { Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { splitImageRef } from "@/lib/format";
import { cn } from "@/lib/utils";

/** ImageLabel shows an image ref as the tag it was picked by, plus the short id of
 *  the build a pinned ref is locked to. */
export function ImageLabel({ imageRef, t }: { imageRef: string; t: (key: string, opts?: Record<string, unknown>) => string }) {
  const { tag, short } = splitImageRef(imageRef);
  return (
    <>
      {tag}
      {short && (
        <span className="ml-2 font-mono text-xs text-muted-foreground">
          {t("edit_server_image_build", { id: short })}
        </span>
      )}
    </>
  );
}


export function StartupArgumentList({ label, hint, values, max, onChange }: {
  label: string; hint: string; values: string[]; max: number; onChange: (values: string[]) => void;
}) {
  const { t } = useTranslation("servers");
  const id = useId();
  return <fieldset className="min-w-0 space-y-2 rounded-md border border-border p-3">
    <legend className="px-1 text-sm font-medium">{label}</legend>
    <p id={`${id}-hint`} className="text-xs leading-relaxed text-muted-foreground">{hint}</p>
    {values.map((value, index) => <div key={index} className="flex min-w-0 items-start gap-2">
      <div className="min-w-0 flex-1 space-y-1">
        <Label htmlFor={`${id}-${index}`} className="text-xs">{t("edit_startup_item", { label, number: index + 1 })}</Label>
        <Textarea id={`${id}-${index}`} rows={2} className="min-h-16 font-mono text-base sm:text-sm" value={value}
          aria-describedby={`${id}-hint`} spellCheck={false}
          onChange={(event) => onChange(values.map((item, at) => at === index ? event.target.value : item))} />
      </div>
      <Button type="button" variant="ghost" size="icon" className="mt-5 shrink-0"
        aria-label={t("edit_startup_remove_item", { label, number: index + 1 })} onClick={() => onChange(values.filter((_, at) => at !== index))}>
        <Trash2 className="h-4 w-4" />
      </Button>
    </div>)}
    <Button type="button" variant="outline" size="sm" disabled={values.length >= max} onClick={() => onChange([...values, ""])}>
      <Plus className="h-4 w-4" />{t("edit_startup_add_item", { label })}
    </Button>
    <p className="text-xs text-muted-foreground">{t("edit_startup_count", { count: values.length, max })}</p>
  </fieldset>;
}

// InDialog stacks every row, since a dialog has no room for the label and control side by side.
export const InDialog = createContext(false);

/** SettingsSection groups related parameters under a title; inside a dialog it drops the card. */
export function SettingsSection({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  const inDialog = useContext(InDialog);
  const titleId = useId();
  const header = (
    <div className={cn("space-y-1", !inDialog && "px-5 py-4", !inDialog && !!children && "border-b border-border")}>
      <h2 id={titleId} className="text-sm font-semibold">{title}</h2>
      {description && <p className="text-xs leading-relaxed text-muted-foreground">{description}</p>}
    </div>
  );
  return inDialog ? (
    <section aria-labelledby={titleId} className="grid gap-3 border-t border-border pt-4 first:border-t-0 first:pt-0">
      {header}
      <div className="grid gap-4">{children}</div>
    </section>
  ) : (
    <Card role="region" aria-labelledby={titleId}>
      {header}
      <div className="divide-y divide-border">{children}</div>
    </Card>
  );
}

/** SettingRow puts a parameter's name and explanation beside its control; block puts the control underneath. */
export function SettingRow({ label, hint, htmlFor, block = false, children }: {
  label: ReactNode; hint?: ReactNode; htmlFor?: string; block?: boolean; children: ReactNode;
}) {
  const inDialog = useContext(InDialog);
  const side = !inDialog && !block;
  return (
    <div className={cn("grid gap-2", !inDialog && "px-5 py-4", side && "lg:grid-cols-[minmax(0,1fr)_minmax(0,24rem)] lg:items-center lg:gap-8")}>
      <div className="min-w-0 space-y-1">
        {htmlFor ? <Label htmlFor={htmlFor} className="text-sm font-medium">{label}</Label> : <p className="text-sm font-medium">{label}</p>}
        {hint && <div className="text-xs leading-relaxed text-muted-foreground">{hint}</div>}
      </div>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

