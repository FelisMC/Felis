import { useTranslation } from "react-i18next";
import { Checkbox } from "@/components/ui/checkbox";

interface StartCheckboxProps {
  checked: boolean;
  /** A custom server without its jar cannot start yet. */
  jarMissing: boolean;
  onChange: (checked: boolean) => void;
}

export function StartCheckbox({ checked, jarMissing, onChange }: StartCheckboxProps) {
  const { t } = useTranslation("servers");
  return (
    <label className="flex cursor-pointer items-start gap-2 text-sm">
      <Checkbox
        className="mt-0.5"
        checked={checked && !jarMissing}
        disabled={jarMissing}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>
        {t("create_server_start")}
        {jarMissing && <span className="block text-xs text-muted-foreground">{t("create_server_start_needs_jar")}</span>}
      </span>
    </label>
  );
}
