import { useCallback, useRef, useState } from "react";
import { Lock } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { PhaseBadge } from "@/components/PhaseBadge";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { LogConsole } from "@/components/LogConsole";
import { ConsoleHistory } from "@/components/ConsoleHistory";
import { Loading, NotYours } from "@/components/States";
import { consoleStreamURL } from "@/lib/api";
import { useConfig } from "@/lib/hooks";
import { canCancelRetire, isReadonlyRole } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import { IdleRemovalNotice, RetireNotice } from "@/components/Retirement";
import { RecoveryNotice } from "@/components/ServerEvents";
import type { LogWriter } from "@/lib/logstream";
import { startupBlocked, startupOverran } from "@/lib/serverDiagnosis";
import { useServer } from "@/pages/ServerLayout";
import { CommandInput, type Echo } from "./console/CommandInput";
import { FailedStartNotice, HibernationStrip, LiveTelemetryStrip, NotStreaming, StartupStrip, StoppingStrip } from "./console/ConsolePanels";

export function ServerConsole() {
  const { name, data, error, accessRole, canOperate, canManage, reload } = useServer();
  const writer = useRef<LogWriter | null>(null);
  const onWriter = useCallback((write: LogWriter | null) => { writer.current = write; }, []);
  const echo = useCallback<Echo>((raw, input) => {
    if (!writer.current) return false;
    writer.current(raw, input);
    return true;
  }, []);
  const [draft, setDraft] = useState("");
  const cfg = useConfig();
  const { isAdmin, isOwner } = useTier();
  const { t } = useTranslation("servers");
  const savedLogs = data.desiredState === "Stopped" && !data.ready && !["Running", "Starting", "Stopping"].includes(data.phase);
  const commandable = !error && !data.program && data.desiredState === "Running" && ["Starting", "Running"].includes(data.phase);
  const streamable = ["Running", "Stopping", "Hibernating", "Hibernated"].includes(data.phase) ||
    ((data.phase === "Starting" || data.phase === "Failed") && data.startup?.logsAvailable !== false);
  const failure = startFailure(data);
  const startup = data.startup;
  const overran = startup !== undefined && startupOverran(startup);
  const hasTelemetry = !error && (data.phase === "Running" || data.cpuMilli != null || data.memoryBytes != null || data.disk != null);
  const removalNotice = data.retiring ? (
    <RetireNotice
      name={name}
      nodeName={data.nodeName}
      retiring={data.retiring}
      canCancel={canCancelRetire(data.retiring, { isOwner, isAdmin, accessRole, isProtected: data.protected, isProgram: !!data.program })}
      onChanged={reload}
    />
  ) : (
    data.removalAt && <IdleRemovalNotice removalAt={data.removalAt} />
  );

  function renderConsolePane() {
    if (savedLogs) {
      return <div className="flex min-h-0 flex-1 flex-col"><ConsoleHistory key={name} name={name} /></div>;
    }
    if (!streamable && (error || !startup)) {
      return (
        <div className="flex flex-1 items-center justify-center px-6 text-center">
          <NotStreaming phase={error ? "Unknown" : shownPhase(data)} />
        </div>
      );
    }
    if (!cfg) {
      return <div className="bg-[#09090b] p-6"><Loading /></div>;
    }
    return (
      <div className="flex min-h-0 flex-1 flex-col bg-[#09090b]">
        {failure && (streamable || overran) && (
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
          live={streamable}
          starting={!error && data.phase === "Starting"}
          url={consoleStreamURL(cfg.apiBase, name)}
          className="rounded-none border-0 bg-transparent"
          onWriter={onWriter}
        />
      </div>
    );
  }

  if (!canOperate && !data.protected && !isReadonlyRole(accessRole)) {
    return <NotYours title={t("console_not_yours_title")} body={t("console_not_yours_body")} />;
  }
  if (!canOperate) {
    return (
      <div className="flex flex-1 flex-col gap-3.5">
        {removalNotice}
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
      {removalNotice}
      {!error && <RecoveryNotice name={name} data={data} canManage={canManage} />}
      {hasTelemetry && <LiveTelemetryStrip name={name} data={data} interactive />}
      <Card className="dark flex min-h-96 flex-1 flex-col overflow-hidden border-zinc-800 bg-[#09090b] text-zinc-50">
        <CardContent className="flex min-h-0 flex-1 flex-col bg-[#09090b] p-0">
          {!error && data.hibernation && data.hibernation.stage !== "Killing" && (
            <HibernationStrip hibernation={data.hibernation} waking={data.desiredState === "Running"} />
          )}
          {!error && startup && !data.hibernation && (
            <StartupStrip
              name={name}
              startup={startup}
              content={data}
              blocked={failure !== null || startupBlocked(startup)}
              canManage={canManage}
              isOwner={isOwner}
              showHostRecovery={startup.stage === "failed" && !(streamable && failure === "gaveUp")}
              onRetry={reload}
            />
          )}
          {!error && data.phase === "Stopping" && (
            <StoppingStrip name={name} countingDown={!!data.stopsInSeconds} canManage={canManage} />
          )}
          {renderConsolePane()}
          {commandable && (
            <div className="shrink-0 space-y-2 border-t border-zinc-800/90 bg-[#121215] p-2.5">
              {data.phase === "Starting" && <p className="text-xs text-zinc-500">{t("command_starting_hint")}</p>}
              <CommandInput
                name={name}
                command={draft}
                setCommand={setDraft}
                echo={echo}
                starting={data.phase === "Starting"}
                onPlatformAction={reload}
              />
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
