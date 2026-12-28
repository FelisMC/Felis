import { ArrowRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Callout } from "@/components/ui/callout";
import { useTier } from "@/lib/tier";
import { cn } from "@/lib/utils";

/** AdminConsoleLink renders only for admins and owners at an address without administration. */
export function AdminConsoleLink({ className }: { className?: string }) {
  const { t } = useTranslation("common");
  const url = useTier().identity?.admin_url;
  if (!url) return null;
  return (
    <a
      href={url}
      title={url}
      className={cn(
        "inline-flex items-center gap-1 rounded-sm text-xs font-medium text-primary hover:underline",
        "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
        className,
      )}
    >
      {t("admin_console_open")}
      <ArrowRight className="h-3 w-3 shrink-0" aria-hidden="true" />
    </a>
  );
}

/** AdminConsoleNotice explains the missing admin features on the pages a sign-in lands on. */
export function AdminConsoleNotice() {
  const { t } = useTranslation("common");
  const url = useTier().identity?.admin_url;
  if (!url) return null;
  return (
    <Callout tone="info" className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1.5">
      <p className="min-w-0 wrap-anywhere">{t("admin_console_body", { url })}</p>
      <AdminConsoleLink />
    </Callout>
  );
}
