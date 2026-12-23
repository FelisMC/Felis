import { useTranslation } from "react-i18next";
import type { QuotaDraft } from "@/components/quota.utils";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";

const FIELDS = [
  { id: "servers", key: "servers", label: "self_service_servers" },
  { id: "memory", key: "memoryGB", label: "self_service_memory" },
  { id: "cpu", key: "cpuCores", label: "self_service_cpu" },
  { id: "storage", key: "storageGB", label: "self_service_storage" },
] as const;

export function QuotaFields({
  idPrefix,
  draft,
  disabled,
  onChange,
}: {
  idPrefix: string;
  draft: QuotaDraft | null;
  disabled: boolean;
  onChange: (change: Partial<QuotaDraft>) => void;
}) {
  const { t } = useTranslation("admin");
  return FIELDS.map(({ id, key, label }) => (
    <FormField key={key} id={`${idPrefix}-${id}`} label={t(label)}>
      <Input
        id={`${idPrefix}-${id}`}
        inputMode="decimal"
        placeholder={t("self_service_unlimited")}
        value={draft?.[key] ?? ""}
        disabled={disabled}
        onChange={(e) => onChange({ [key]: e.target.value })}
      />
    </FormField>
  ));
}
