import { AlertTriangle, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { ServerSoftware } from "@/lib/types";

/** SoftwareIdentity tells whether players join this server with the identity the proxy passes on. */
export function SoftwareIdentity({ software, legacyForwarding }: { software: ServerSoftware; legacyForwarding: boolean }) {
  const { t } = useTranslation("servers");
  if (legacyForwarding || software.forwarding === "velocity") {
    return (
      <p className="flex items-start gap-1.5 text-xs text-muted-foreground">
        <ShieldCheck className="mt-px h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
        {t(legacyForwarding ? "software_identity_legacy" : "software_identity_velocity")}
      </p>
    );
  }
  return (
    <p role="note" className="flex items-start gap-1.5 text-xs text-amber-700 dark:text-amber-300">
      <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />
      <span>
        <span className="font-medium">{t("software_identity_none_badge")}</span>
        {" · "}
        {t(software.type === "custom" ? "software_identity_none_custom" : "software_identity_none")}
      </span>
    </p>
  );
}
