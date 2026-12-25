import { useTranslation } from "react-i18next";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { NotYours, NotRunning } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { OnlineSection } from "@/components/players/OnlineSection";
import { WhitelistSection } from "@/components/players/WhitelistSection";
import { BansSection } from "@/components/players/BansSection";
import { WakeListSection } from "@/components/players/WakeListSection";
import { STATUS_POLL_SLOW_MS, STATUS_POLL_FAST_MS, usePolling } from "@/lib/hooks";
import { useServer } from "@/pages/ServerLayout";

// Direct navigation still requires ownership and readiness checks.
export function ServerPlayers() {
  const { name, data, reload, canOperate } = useServer();
  const { t } = useTranslation("servers");
  const phase = shownPhase(data);
  // The poll switches this page over once a wake lands, and back when the server stops.
  usePolling(reload, phase === "Running" ? STATUS_POLL_SLOW_MS : STATUS_POLL_FAST_MS);

  function renderContent() {
    if (!canOperate) return <NotYours title={t("players_not_yours_title")} body={t("players_not_yours_body")} />;
    if (phase !== "Running") {
      // A fully stopped server reads its list files at the next start, so they stay editable; mid-transition they do not.
      const stopped = phase === "Stopped";
      return (
        <div className="space-y-4">
          <NotRunning
            title={t("players_not_running_title")}
            body={t(stopped ? "players_stopped_body" : "players_not_running_body")}
            note={stopped ? undefined : t("players_lists_note")}
            serverName={name}
            phase={data.phase}
            desiredState={data.desiredState}
            failure={startFailure(data)}
            autoRestarts={data.autoRestarts}
            retiring={data.retiring}
            diskFull={data.diskFull}
            disk={data.disk}
            onWoken={reload}
          />
          {stopped && (
            <>
              <WhitelistSection name={name} />
              <BansSection name={name} />
            </>
          )}
          {/* The wake list stays manageable while the server sleeps, since that is when it decides who may start it. */}
          <WakeListSection name={name} policy={data.autostartPolicy} defaultOpen />
        </div>
      );
    }
    return (
      <div className="space-y-4">
        <OnlineSection name={name} />
        <WhitelistSection name={name} />
        <BansSection name={name} />
        <WakeListSection name={name} policy={data.autostartPolicy} />
      </div>
    );
  }

  return (
    <>
      <TabHeader description={t("players_link_desc")} />
      {renderContent()}
    </>
  );
}
