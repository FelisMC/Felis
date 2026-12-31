import { useTranslation } from "react-i18next";
import { Checkbox } from "@/components/ui/checkbox";

interface StartCheckboxProps {
  checked: boolean;
  /** Says what the first start still needs, and switches the choice off. */
  missing: string | null;
  onChange: (checked: boolean) => void;
}

export function StartCheckbox({ checked, missing, onChange }: StartCheckboxProps) {
  const { t } = useTranslation("servers");
  return (
    <label className="flex cursor-pointer items-start gap-2 text-sm">
      <Checkbox
        className="mt-0.5"
        checked={checked && !missing}
        disabled={!!missing}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>
        {t("create_server_start")}
        {missing && <span className="block text-xs text-muted-foreground">{missing}</span>}
      </span>
    </label>
  );
}
