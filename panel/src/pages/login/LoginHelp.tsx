import { useTranslation } from "react-i18next";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { useConfig } from "@/lib/hooks";

export function LoginHelp() {
  const { t, i18n } = useTranslation("auth");
  const cfg = useConfig();
  const steps = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/operations/owner-recovery`;

  return (
    <details className="group px-1">
      <DisclosureSummary size="sm">{t("sign_in_help")}</DisclosureSummary>
      <div className="mt-2 space-y-2 text-xs leading-relaxed text-muted-foreground">
        {cfg?.nano === false && (
          <>
            <p>{t("sign_in_help_owner")}</p>
            <code className="block select-all rounded bg-muted px-2 py-1.5 font-mono text-foreground">sudo felis break-glass</code>
            <a href={steps} target="_blank" rel="noopener noreferrer" className="inline-block font-medium text-primary hover:underline">
              {t("sign_in_help_steps")}
            </a>
          </>
        )}
        <p>{t("sign_in_help_others")}</p>
      </div>
    </details>
  );
}
