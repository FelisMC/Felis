import { useTranslation } from "react-i18next";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { policyOptions } from "@/components/server-config/config.utils";
import type { AutostartPolicy } from "@/lib/types";

interface ServerPolicyFieldProps {
  policy: AutostartPolicy;
  onChange: (next: AutostartPolicy) => void;
}

export function ServerPolicyField({ policy, onChange }: ServerPolicyFieldProps) {
  const { t } = useTranslation("servers");

  return (
    <div className="grid gap-2">
      <Label htmlFor="create-server-policy">{t("create_server_policy")}</Label>
      <Select value={policy} onValueChange={(v) => onChange(v as AutostartPolicy)}>
        <SelectTrigger id="create-server-policy" aria-describedby="create-server-policy-hint">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {policyOptions(t).map((p) => (
            <SelectItem key={p.value} value={p.value}>
              {p.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p id="create-server-policy-hint" className="text-xs text-muted-foreground">
        {t(policy === "ownerOnly" ? "create_server_policy_hint_owner" : "create_server_policy_hint")}
        {policy === "allowlist" && <span className="mt-1 block">{t("create_server_policy_hint_allowlist")}</span>}
      </p>
    </div>
  );
}
