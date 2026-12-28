import { useTranslation } from "react-i18next";
import { Callout } from "@/components/ui/callout";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { DEFAULT_NAMESPACE } from "@/lib/config";
import type { HostOverview } from "@/lib/types";
import { domainRecordNames, tunnelTokenFrom, tunnelTokenValid, type AccessMode } from "./hostConfig.utils";

const GUIDE_ANCHOR = { "reverse-proxy": "reverse-proxy", cloudflare: "cloudflare-panel" };

export function AccessModeHint({ mode, overview }: { mode: AccessMode; overview: HostOverview | null | undefined }) {
  const { t, i18n } = useTranslation("admin");
  const guide = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/operations/access`;
  const values = { namespace: overview?.namespace ?? DEFAULT_NAMESPACE, port: overview?.connection.panelPort };
  return (
    <p className="text-xs leading-relaxed text-muted-foreground">
      {t(`access_mode_${mode}_hint`, values)}
      {mode !== "local" && (
        <>
          {" "}
          <a
            href={`${guide}#${GUIDE_ANCHOR[mode]}`}
            target="_blank"
            rel="noopener noreferrer"
            className="font-medium text-primary hover:underline"
          >
            {t("access_guide_link")}
          </a>
        </>
      )}
    </p>
  );
}

export function TunnelTokenField({ value, onChange, saved, notKept, disabled, className }: {
  value: string;
  onChange: (token: string) => void;
  /** A token is stored already; the panel never shows it. */
  saved: boolean;
  /** The form was filled in again from a failed change, whose token is not kept. */
  notKept: boolean;
  disabled: boolean;
  className?: string;
}) {
  const { t } = useTranslation("admin");
  const invalid = value !== "" && !tunnelTokenValid(value);
  return (
    <FormField
      id="access-tunnel-token"
      label={t("access_tunnel_token")}
      hint={
        <>
          {notKept && value === "" && <span className="block text-foreground">{t("access_tunnel_token_not_kept")}</span>}
          {t("access_tunnel_token_hint")}
        </>
      }
      error={invalid ? t("access_tunnel_token_invalid") : null}
      className={className}
    >
      <Input
        id="access-tunnel-token"
        type="password"
        value={value}
        autoComplete="off"
        disabled={disabled}
        onChange={(e) => onChange(tunnelTokenFrom(e.target.value))}
        placeholder={saved ? t("access_tunnel_token_saved") : "eyJhIjoi..."}
        className="font-mono text-xs"
        aria-invalid={invalid || undefined}
      />
    </FormField>
  );
}

export function DomainHint({ connection }: { connection: HostOverview["connection"] | undefined }) {
  const { t } = useTranslation("admin");
  return (
    <p className="text-xs leading-relaxed text-muted-foreground">
      {t("domain_hint")}
      {connection?.mode === "local" && ` ${t("domain_hint_port", { port: connection.panelPort })}`}
    </p>
  );
}

/** DomainRecords lists the DNS records a new root domain needs under the chosen access method. */
export function DomainRecords({ domain, rootDomain, connection, mode }: {
  domain: string;
  rootDomain: string;
  connection: HostOverview["connection"];
  mode: AccessMode;
}) {
  const { t } = useTranslation("admin");
  const names = domainRecordNames(domain, rootDomain, connection, mode);
  if (names.length === 0) return null;
  return (
    <Callout role="note">
      <p>{t("domain_records")}</p>
      <ul className="space-y-0.5 font-mono break-all text-foreground">
        {names.map((name) => <li key={name}>{name}</li>)}
      </ul>
      <p>{t(`domain_records_${mode}`)}</p>
    </Callout>
  );
}
