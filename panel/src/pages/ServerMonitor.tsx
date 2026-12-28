import { useTranslation } from "react-i18next";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { ResourceUsage, type UsageState } from "@/components/ResourceUsage";
import { ServerEventsCard } from "@/components/ServerEvents";
import { EmptyState } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { ServerPhase } from "@/lib/domain";
import { limitsInForce } from "@/lib/resourceUsage";
import { startupOverran } from "@/lib/serverDiagnosis";
import type { ServerStatus } from "@/lib/types";
import { useServer } from "@/pages/ServerLayout";

function usageState(data: ServerStatus): UsageState {
  const failure = startFailure(data);
  const stillLoading = failure !== null && data.startup !== undefined && startupOverran(data.startup);
  if (failure === "retrying" || stillLoading) return "starting";
  switch (shownPhase(data)) {
    case ServerPhase.Running:
      return "running";
    case ServerPhase.Starting:
      return "starting";
    case ServerPhase.Hibernating:
    case ServerPhase.Hibernated:
      return "hibernated";
    default:
      return "stopped";
  }
}

/** ServerMonitor shows how hard the server works and what has happened to it lately. */
export function ServerMonitor() {
  const { name, data, error, canOperate } = useServer();
  const { t } = useTranslation("servers");
  const events = data.events ?? [];
  const limits = limitsInForce(data);
  return (
    <div className="flex flex-col gap-4">
      <TabHeader description={t("monitor_link_desc")} />
      {canOperate && (
        <ResourceUsage
          key={name}
          name={name}
          state={error ? "unknown" : usageState(data)}
          cpu={limits.cpu}
          memory={limits.memory}
          limitsPending={limits.pending}
          disk={error && data.disk ? { ...data.disk, stale: true } : data.disk}
          diskFull={data.diskFull}
        />
      )}
      {events.length > 0 ? (
        <ServerEventsCard events={events} lastCrash={canOperate ? data.lastCrash : undefined} />
      ) : (
        <EmptyState title={t("events_empty_title")} hint={t("events_empty_hint")} />
      )}
    </div>
  );
}
