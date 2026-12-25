import { useTranslation } from "react-i18next";
import { ResourceUsage } from "@/components/ResourceUsage";
import { ServerEventsCard } from "@/components/ServerEvents";
import { EmptyState } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { limitsInForce } from "@/lib/resourceUsage";
import { useServer } from "@/pages/ServerLayout";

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
          running={!error && data.phase === "Running" && data.desiredState === "Running"}
          cpu={limits.cpu}
          memory={limits.memory}
          limitsPending={limits.pending}
          disk={error && data.disk ? { ...data.disk, stale: true } : data.disk}
          diskFull={data.diskFull}
        />
      )}
      {events.length > 0 ? <ServerEventsCard events={events} /> : <EmptyState title={t("events_empty_title")} hint={t("events_empty_hint")} />}
    </div>
  );
}
