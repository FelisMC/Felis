import { useEffect, useState } from "react";
import { RotateCw, WifiOff } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { CONNECTION_EVENT, isConnectionLost } from "@/lib/api";
import { isPanelOutdated, refreshConfig } from "@/lib/config";
import { useConfig, useReturnToTab } from "@/lib/hooks";
import { cn } from "@/lib/utils";

/** ConnectionBanner reports a lost connection, or that the server was upgraded while this tab was open. */
export function ConnectionBanner() {
  const { t } = useTranslation("common");
  const outdated = isPanelOutdated(useConfig());
  useReturnToTab(() => void refreshConfig());
  const [lost, setLost] = useState(isConnectionLost);
  useEffect(() => {
    const onChange = (e: Event) => {
      const { ok } = (e as CustomEvent<{ ok: boolean }>).detail;
      setLost(!ok);
      if (ok) void refreshConfig();
    };
    window.addEventListener(CONNECTION_EVENT, onChange);
    return () => window.removeEventListener(CONNECTION_EVENT, onChange);
  }, []);
  if (!lost && !outdated) return null;
  const Icon = lost ? WifiOff : RotateCw;
  return (
    <div
      role="alert"
      className={cn(
        "flex animate-slide-down flex-wrap items-center justify-between gap-2 border-b border-amber-500/30",
        "bg-amber-500/10 px-4 py-2 text-xs text-amber-800 dark:text-amber-200",
      )}
    >
      <span className="flex min-w-0 items-center gap-2">
        <Icon className="h-3.5 w-3.5 shrink-0" />
        {t(lost ? "connection_lost" : "panel_outdated")}
      </span>
      <Button size="sm" variant="outline" onClick={() => window.location.reload()}>
        {t("reload_page")}
      </Button>
    </div>
  );
}
