import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import { useTier } from "@/lib/tier";

/** AlertMailNotice tells the signed-in owner why watchdog mail does not reach them. */
export function AlertMailNotice() {
  const { t } = useTranslation("admin");
  const { identity } = useTier();
  const unavailable = identity?.mail_available === false;
  if (!unavailable && identity?.email_verified !== false) return null;
  return (
    <p className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs leading-relaxed text-amber-700 dark:text-amber-300">
      {t(unavailable ? "alert_mail_unavailable" : "alert_mail_unverified")}{" "}
      <Link to={unavailable ? "/admin/platform?tab=notices" : "/account"} className="font-medium text-primary hover:underline">
        {t(unavailable ? "alert_mail_configure" : "alert_mail_verify")}
      </Link>
    </p>
  );
}
