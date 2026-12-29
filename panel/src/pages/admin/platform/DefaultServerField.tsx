import { useTranslation } from "react-i18next";
import { ServerSelect } from "@/components/ServerSelect";
import { Label } from "@/components/ui/label";
import type { FleetServer } from "@/lib/types";

export function DefaultServerField({
  servers,
  value,
  onChange,
}: {
  servers: FleetServer[];
  /** Empty when no default server is wanted. */
  value: string;
  onChange: (name: string) => void;
}) {
  const { t } = useTranslation("admin");
  return (
    <div className="space-y-2">
      <Label htmlFor="domain-default-server">{t("entry_default")}</Label>
      <ServerSelect id="domain-default-server" servers={servers} value={value} onChange={onChange} none={t("entry_no_default")} />
      <p className="text-xs leading-relaxed text-muted-foreground">{t("domain_default_hint")}</p>
    </div>
  );
}
