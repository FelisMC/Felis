import { useRef, useCallback } from "react";
import { Lock } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { PhaseBadge, shownPhase, startFailure } from "@/components/PhaseBadge";
import { LogConsole } from "@/components/LogConsole";
import { ConsoleHistory } from "@/components/ConsoleHistory";
import { Loading } from "@/components/States";
import { consoleStreamURL } from "@/lib/api";
import { useConfig } from "@/lib/hooks";
import { canDeleteServer, isReadonlyRole } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import { RetireNotice } from "@/components/Retirement";
import { RecoveryNotice } from "@/components/ServerEvents";
import type { LogWriter } from "@/lib/logstream";
import { useServer } from "@/pages/ServerLayout";
import { CommandInput, FailedStartNotice, HibernationStrip, LiveTelemetryStrip, NotStreaming, StartupStrip, type Echo } from "./console/ConsolePanels";

export function ServerConsole() {
  const { name, data, error, accessRole, canOperate, canManage, actualOwned, reload } = useServer();
  const writer = useRef<LogWriter | null>(null);
  const onWriter = useCallback((write: LogWriter | null) => { writer.current = write; }, []);
  const echo = useCallback<Echo>((raw, input) => {
    if (!writer.current) return false;
    writer.current(raw, input);
    return true;
  }, []);
  const cfg = useConfig();
  const { isAdmin, isOwner } = useTier();
  const { t } = useTranslation("servers");
  const savedLogs = canOperate && !error && data.desiredState === "Stopped" && !data.ready && !["Running", "Starting", "Stopping"].includes(data.phase);
  const commandable = canOperate && !error && data.desiredState === "Running" && ["Starting", "Running"].includes(data.phase);
  const streamable = canOperate && (data.phase === "Running" || data.phase === "Hibernating" || data.phase === "Hibernated" ||
    ((data.phase === "Starting" || data.phase === "Failed") && data.startup?.logsAvailable !== false));
  const failure = startFailure(data);
  const startup = data.startup;
  const startupBlocked = startup?.stage === "failed" || startup?.reason === "Unschedulable";
  const hasTelemetry = !error && (data.phase === "Running" || data.cpuMilli != null || data.memoryBytes != null || data.disk != null);
  const showTelemetry = canOperate && hasTelemetry;
  let canCancelRetire = false;
  if (data.retiring) {
    canCancelRetire = data.retiring.delete
      ? canDeleteServer(isOwner, isAdmin, data.protected)
      : !data.protected && (isOwner || isAdmin || actualOwned);
  }

  function renderConsolePane() {
    if (savedLogs) {
      return <div className="flex min-h-0 flex-1 flex-col"><ConsoleHistory key={name} name={name} /></div>;
    }
    if (!streamable) {
      return (
        <div className="flex flex-1 items-center justify-center px-6 text-center">
          {!error && startup ? (
            <p className="text-sm text-zinc-500">{t("console_waiting_logs")}</p>
          ) : (
            <NotStreaming
              phase={error ? "Unknown" : shownPhase(data)}
              waitingForContainer={!error && data.startup?.logsAvailable === false}
            />
          )}
        </div>
      );
    }
    if (!cfg) {
      return <div className="bg-[#09090b] p-6"><Loading /></div>;
    }
    return (
      <div className="flex min-h-0 flex-1 flex-col bg-[#09090b]">
        {failure && (
          <FailedStartNotice
            name={name}
            data={data}
            failure={failure}
            autoRestarts={data.autoRestarts ?? 0}
            canManage={canManage}
            isOwner={isOwner}
          />
        )}
        <LogConsole
          key={name}
          starting={!error && data.phase === "Starting"}
          url={consoleStreamURL(cfg.apiBase, name)}
          className="rounded-none border-0 bg-transparent"
          onWriter={onWriter}
        />
      </div>
    );
  }

  if (isReadonlyRole(accessRole) || (!!data.protected && !canOperate)) {
    return (
      <div className="flex flex-1 flex-col gap-3.5">
        {data.retiring && (
          <RetireNotice name={name} retiring={data.retiring} isAdmin={isAdmin} canCancel={canCancelRetire} onChanged={reload} />
        )}
        {hasTelemetry && <LiveTelemetryStrip name={name} data={data} interactive={false} />}
        <Card>
          <CardContent className="flex flex-col items-start gap-3 py-6 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex items-start gap-3">
              <Lock className="mt-0.5 h-5 w-5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <div className="space-y-1">
                <p className="text-sm font-medium text-foreground">{t("readonly_console_title")}</p>
                <p className="text-xs text-muted-foreground">{t("readonly_console_body")}</p>
              </div>
            </div>
            <PhaseBadge phase={error ? "Unknown" : shownPhase(data)} failure={failure} autoRestarts={data.autoRestarts} />
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3.5">
      {data.retiring && (
        <RetireNotice name={name} retiring={data.retiring} isAdmin={isAdmin} canCancel={canCancelRetire} onChanged={reload} />
      )}
      {!error && <RecoveryNotice name={name} data={data} canManage={canManage} isOwner={isOwner} />}
      {showTelemetry && <LiveTelemetryStrip name={name} data={data} interactive />}
      <Card className="dark flex min-h-96 flex-1 flex-col overflow-hidden border-zinc-800 bg-[#09090b] text-zinc-50">
        <CardContent className="flex min-h-0 flex-1 flex-col bg-[#09090b] p-0">
          {!error && data.hibernation && data.hibernation.stage !== "Killing" && (
            <HibernationStrip name={name} hibernation={data.hibernation} waking={data.desiredState === "Running"} canManage={canManage} />
          )}
          {!error && startup && !data.hibernation && (
            <StartupStrip
              name={name}
              startup={startup}
              blocked={startupBlocked}
              canManage={canManage}
              isOwner={isOwner}
              showHostRecovery={startup.stage === "failed" && !(streamable && failure === "gaveUp")}
              onRetry={reload}
            />
          )}
          {renderConsolePane()}
          {commandable && (
            <div className="shrink-0 border-t border-zinc-800/90 bg-[#121215] p-2.5">
              <CommandInput key={name} name={name} echo={echo} />
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
