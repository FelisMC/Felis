import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { PHASE_KEY, phaseColor } from "@/components/phase.utils";
import { isServerTransient } from "@/lib/domain";
import { cn } from "@/lib/utils";
import type { MyServerView } from "@/lib/types";

export function FleetGrid({ servers }: { servers: Pick<MyServerView, "name" | "displayName" | "phase">[] }) {
  const { t } = useTranslation(["dashboard", "servers"]);

  return (
    <div className="flex flex-col gap-3 p-3.5">
      {servers.length === 0 ? (
        <p className="py-4 text-center text-xs text-muted-foreground">{t("dashboard:fleet_flat_empty")}</p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {servers.map((s, idx) => {
            const phase = s.phase ?? "Unknown";
            const color = phaseColor(phase);
            const label = `${s.displayName || s.name} · ${t(PHASE_KEY[phase] ?? PHASE_KEY.Unknown)}`;
            const transient = isServerTransient(phase);
            return (
              <Link
                key={s.name}
                to={`/servers/${s.name}`}
                title={label}
                aria-label={label}
                className={cn(
                  "h-4 w-4 rounded-[3.5px] ring-1 ring-inset ring-black/10 transition-[transform,box-shadow,filter] duration-150 ease-out",
                  "hover:z-10 hover:scale-125 hover:brightness-110 hover:ring-foreground/40 active:scale-95",
                  "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:ring-white/10",
                  transient && "animate-status-breathe",
                )}
                style={{
                  backgroundColor: color,
                  animationDelay: transient ? `${(idx % 5) * 320}ms` : undefined,
                }}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}
