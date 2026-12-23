import { isServerTransient, ServerPhase } from "@/lib/domain";
import type { Phase } from "@/lib/types";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { MAX_AUTO_RESTARTS, PHASE_KEY, phaseColor, type StartFailure } from "@/components/phase.utils";

function phaseFailureHint(
  phase: Phase,
  failure: StartFailure | null,
  autoRestarts: number,
  t: ReturnType<typeof useTranslation>["t"],
): string | undefined {
  if (phase !== ServerPhase.Failed || failure === null) return undefined;
  if (failure === "retrying") {
    return t("servers:server_failed_retrying_body", { used: autoRestarts, max: MAX_AUTO_RESTARTS });
  }
  return t("servers:server_failed_body");
}

export function PhaseBadge({
  phase,
  failure = null,
  autoRestarts = 0,
}: {
  phase: Phase;
  failure?: StartFailure | null;
  autoRestarts?: number;
}) {
  const { t } = useTranslation();
  const retrying = phase === ServerPhase.Failed && failure === "retrying";
  const hint = phaseFailureHint(phase, failure, autoRestarts, t);
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap text-xs",
        phase === ServerPhase.Failed ? "text-destructive" : "text-muted-foreground",
      )}
      title={hint}
    >
      <span
        aria-hidden="true"
        className={cn(
          "h-[5.5px] w-[5.5px] shrink-0 rounded-full",
          (isServerTransient(phase) || retrying) && "animate-status-breathe",
        )}
        style={{ backgroundColor: phaseColor(phase) }}
      />
      {retrying ? t("servers:phase_failed_retrying") : t(PHASE_KEY[phase] ?? PHASE_KEY.Unknown)}
    </span>
  );
}
