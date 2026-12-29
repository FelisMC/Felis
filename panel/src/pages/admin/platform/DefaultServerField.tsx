import { useTranslation } from "react-i18next";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { FleetServer } from "@/lib/types";

const NONE = "__none__";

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
      <Select value={value || NONE} onValueChange={(name) => onChange(name === NONE ? "" : name)}>
        <SelectTrigger id="domain-default-server">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={NONE}>{t("entry_no_default")}</SelectItem>
          {servers.map((server) => (
            <SelectItem key={server.name} value={server.name}>
              {server.displayName || server.name} · {server.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p className="text-xs leading-relaxed text-muted-foreground">{t("domain_default_hint")}</p>
    </div>
  );
}
