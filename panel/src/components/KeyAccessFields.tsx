import { Eye, ShieldCheck, Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { OptionCard } from "@/components/OptionCard";
import { SegmentedControl } from "@/components/SegmentedControl";
import { Checkbox } from "@/components/ui/checkbox";
import { expiryOptions, type KeyAccess } from "@/lib/keyAccess";

const SCOPES = [
  { value: "read", icon: Eye },
  { value: "operate", icon: Wrench },
  { value: "full", icon: ShieldCheck },
] as const;

/** KeyAccessFields asks what a new key or application may do and for how long. */
export function KeyAccessFields({ access, onChange, canCreateAdmin, disabled }: {
  access: KeyAccess;
  onChange: (access: KeyAccess) => void;
  canCreateAdmin: boolean;
  disabled: boolean;
}) {
  const { t } = useTranslation("account");
  const { scope, admin, expiry } = access;

  return (
    <>
      <div className="grid gap-2">
        <span className="text-xs font-medium leading-5">{t("key_scope")}</span>
        <div role="radiogroup" aria-label={t("key_scope")} className="grid gap-2">
          {SCOPES.map(({ value, icon }) => (
            <OptionCard
              key={value}
              active={scope === value}
              icon={icon}
              title={t(`key_scope_${value}`)}
              description={t(`key_scope_${value}_desc`)}
              disabled={disabled}
              onSelect={() => onChange({ ...access, scope: value })}
            />
          ))}
        </div>
      </div>
      {canCreateAdmin && (
        <div className="grid gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3">
          <label htmlFor="key-admin" className="flex cursor-pointer items-center gap-2 text-xs font-medium">
            <Checkbox
              id="key-admin"
              checked={admin}
              disabled={disabled}
              onChange={(e) => onChange({ ...access, admin: e.target.checked, expiry: e.target.checked ? "30" : "90" })}
            />
            {t("api_token_admin")}
          </label>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("api_token_admin_risk")}</p>
        </div>
      )}
      <div className="grid gap-2">
        <span className="text-xs font-medium leading-5">{t("api_token_expiry")}</span>
        <SegmentedControl
          label={t("api_token_expiry")}
          value={expiry}
          onChange={(next) => onChange({ ...access, expiry: next })}
          segments={expiryOptions(admin).map((key) => ({ key, label: t(`api_token_expiry_${key}`) }))}
        />
      </div>
    </>
  );
}
