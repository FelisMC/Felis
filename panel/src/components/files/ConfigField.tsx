import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import type { ConfigFieldSpec } from "./configFields";

function fieldOptions(field: ConfigFieldSpec): string[] | null {
  if (field.type === "boolean") return ["true", "false"];
  if (field.type === "enum") return field.options.map(String);
  return null;
}

/** Number pads on phones have no minus sign, so a field that accepts negative values keeps the full keyboard. */
function numberPad(field: ConfigFieldSpec): "decimal" | "numeric" | undefined {
  if (field.type !== "integer" && field.type !== "number") return undefined;
  if (field.min === undefined || field.min < 0) return undefined;
  if (field.type === "integer") return "numeric";
  return field.allowMinusOne ? undefined : "decimal";
}

export function ConfigField({ field, value, onChange, problem, disabled }: {
  field: ConfigFieldSpec;
  value: string;
  onChange: (value: string) => void;
  problem?: string;
  disabled?: boolean;
}) {
  const { t } = useTranslation("files");
  const id = `config-${field.id}`;
  const options = fieldOptions(field);
  const attributes = { id, disabled, "aria-invalid": !!problem, "aria-describedby": `${id}-path${field.hint ? ` ${id}-hint` : ""}${problem ? ` ${id}-error` : ""}` };

  function renderControl() {
    if (options) {
      return (
        <Select value={`value:${value}`} onValueChange={(next) => onChange(next.slice(6))} disabled={disabled}>
          <SelectTrigger {...attributes}><SelectValue /></SelectTrigger>
          <SelectContent>
            {!options.includes(value) && <SelectItem value={`value:${value}`}>{t("properties_current_value", { value: value || t("properties_empty_value") })}</SelectItem>}
            {options.map((option) => (
              <SelectItem key={option} value={`value:${option}`}>
                {field.type === "boolean" ? t(`properties_option_${option}`) : option}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      );
    }
    if (field.type === "text") {
      return <Textarea {...attributes} value={value} onChange={(event) => onChange(event.target.value)} rows={3} />;
    }
    return (
      <Input
        {...attributes}
        value={value}
        inputMode={numberPad(field)}
        onChange={(event) => onChange(event.target.value)}
      />
    );
  }

  return <div className="grid min-w-0 content-start gap-1.5">
    <Label htmlFor={id} className="leading-relaxed">{t(`config_field_${field.id}`)}</Label>
    <code id={`${id}-path`} className="break-all text-[11px] text-muted-foreground">{field.path.join(".")}</code>
    {renderControl()}
    {field.hint && <p id={`${id}-hint`} className="wrap-break-word text-xs leading-relaxed text-muted-foreground">{t(field.hint)}</p>}
    {problem && <p id={`${id}-error`} role="alert" className="text-xs text-destructive">
      {t(`config_invalid_${problem}`, {
        min: "min" in field ? field.min : undefined, max: "max" in field ? field.max : undefined,
        multiple: "multipleOf" in field ? field.multipleOf : undefined, bytes: "maxBytes" in field ? field.maxBytes : undefined,
      })}
    </p>}
  </div>;
}
