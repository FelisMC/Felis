import { useState } from "react";
import { useParams } from "react-router-dom";
import { Shield } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card } from "@/components/ui/card";
import { shownPhase, startFailure } from "@/components/PhaseBadge";
import { Loading, ErrorState, NotYours, NotRunning, RefreshError } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { api, humanizeError } from "@/lib/api";
import { STATUS_POLL_SLOW_MS, STATUS_POLL_FAST_MS, useAsync, usePolling } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { canManageRole, ownershipPending, resolveServerAccessRole } from "@/lib/ownership";
import { cn } from "@/lib/utils";
import { LuckPermsGroupsCard } from "./luckperms/LuckPermsGroupsCard";
import { LuckPermsHistoryCard } from "./luckperms/LuckPermsHistoryCard";
import { LuckPermsPermissionsCard } from "./luckperms/LuckPermsPermissionsCard";
import { LuckPermsPlayerSidebar } from "./luckperms/LuckPermsPlayerSidebar";
import { useLuckPermsEditor } from "./luckperms/useLuckPermsEditor";

export function ServerLuckPerms() {
  const { name = "" } = useParams();
  const { t } = useTranslation("servers");
  const { isAdmin, loading: tierLoading } = useTier();

  const { data, error, loading, reload } = useAsync(() => api.status(name), [name]);
  // Switching back to NotRunning relies on periodic polling when the server stops out-of-band.
  usePolling(reload, data && shownPhase(data) === "Running" ? STATUS_POLL_SLOW_MS : STATUS_POLL_FAST_MS);

  const {
    data: mine,
    error: mineError,
    reload: reloadMine,
  } = useAsync(() => (isAdmin ? Promise.resolve([]) : api.myServers()), [isAdmin, name]);

  const running = data?.phase === "Running";
  const { data: playersData, loading: playersLoading } = useAsync(
    () => (running ? api.accessPlayers(name) : Promise.resolve(null)),
    [name, running],
  );
  const onlinePlayers = playersData?.players ?? [];

  const [selectedPlayer, setSelectedPlayer] = useState("");
  const { data: lpInfo, error: lpError, loading: lpLoading, reload: reloadLp } = useAsync(
    () => (selectedPlayer ? api.accessLuckPermsInfo(name, selectedPlayer) : Promise.resolve(null)),
    [name, selectedPlayer],
  );

  // LuckPerms commands finish after RCON flushes; an empty reply does not prove an empty permission set.
  const lpSilent =
    !!lpInfo &&
    !(lpInfo.output ?? "").trim() &&
    (lpInfo.groups?.length ?? 0) === 0 &&
    (lpInfo.permissions?.length ?? 0) === 0;
  // Unknown LuckPerms reads still allow removal by explicit group or node name.
  const lpUnread = lpSilent || !!lpError;

  const editor = useLuckPermsEditor({
    name,
    selectedPlayer,
    onSelectedPlayerChange: setSelectedPlayer,
    lpInfo,
    lpUnread,
    lpLoading,
    reloadLp,
  });

  if (loading && !data) {
    return (
      <>
        <Loading />
      </>
    );
  }
  if (error && !data) {
    return (
      <>
        <ErrorState error={error} onRetry={reload} />
      </>
    );
  }
  if (!data) return null;
  const serverData = data;

  const pending = ownershipPending(tierLoading, isAdmin, mine, mineError);
  const owned = canManageRole(resolveServerAccessRole(isAdmin, data, mine, name));
  const phase = shownPhase(data);
  const failure = startFailure(data);

  const header = <TabHeader description={t("servers:luckperms_desc")} />;

  function renderDirectoryAndEditor() {
    if (pending) return <Loading />;
    if (mineError) return <ErrorState error={mineError} onRetry={reloadMine} />;
    if (!owned) return <NotYours title={t("players_not_yours_title")} body={t("players_not_yours_body")} />;
    if (phase !== "Running") {
      return (
        <NotRunning
          title={t("players_not_running_title")}
          body={t("luckperms_not_running_body")}
          serverName={name}
          phase={serverData.phase}
          desiredState={serverData.desiredState}
          failure={failure}
          autoRestarts={serverData.autoRestarts}
          retiring={serverData.retiring}
          diskFull={serverData.diskFull}
          onWoken={reload}
        />
      );
    }
    return null;
  }

  const blockedView = renderDirectoryAndEditor();
  if (blockedView) {
    return (
      <>
        {header}
        {error && <RefreshError error={error} className="mb-4" />}
        {blockedView}
      </>
    );
  }

  return (
    <>
      {header}
      {error && <RefreshError error={error} className="mb-4" />}
      <div className="grid grid-cols-1 lg:grid-cols-4 gap-6 items-start">
        <LuckPermsPlayerSidebar
          searchQuery={editor.searchQuery}
          onSearchQueryChange={editor.setSearchQuery}
          onSearch={editor.handleSearch}
          submitting={editor.submitting}
          playersLoading={playersLoading}
          onlinePlayers={onlinePlayers}
          selectedPlayer={selectedPlayer}
          onSelectPlayer={editor.selectPlayer}
        />

        <div className="lg:col-span-3 space-y-6">
          {!selectedPlayer ? (
            <Card className="flex flex-col items-center justify-center py-5 lg:py-24 text-center border-dashed lg:min-h-[500px]">
              <Shield className="h-9 w-9 lg:h-14 lg:w-14 text-muted-foreground/15 mb-2 lg:mb-4 animate-pulse" />
              <p className="text-sm text-muted-foreground font-medium max-w-xs leading-normal">
                {t("luckperms_select_player_prompt")}
              </p>
            </Card>
          ) : (
            <>
              <div className="pb-3 border-b border-border/60">
                <span className="text-2xl font-bold font-mono text-foreground tracking-tight">
                  {selectedPlayer}
                </span>
              </div>

              {lpInfo?.output?.trim() && (
                <details className="group/details">
                  <summary
                    className={cn(
                      "cursor-pointer select-none text-[10px] text-muted-foreground/70 hover:text-foreground",
                      "font-mono transition-colors list-none flex items-center gap-1",
                    )}
                  >
                    <span className="transition-transform group-open/details:rotate-90">▶</span>
                    {t("luckperms_rcon_output")}
                  </summary>
                  <pre
                    className={cn(
                      "mt-1.5 p-2 rounded bg-muted/60 border border-border/80 font-mono text-[10px]",
                      "text-foreground/80 overflow-x-auto whitespace-pre-wrap break-all max-h-24",
                    )}
                  >
                    {lpInfo.output}
                  </pre>
                </details>
              )}

              {lpError && (
                <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive">
                  {humanizeError(lpError)}
                </div>
              )}

              {lpSilent && (
                <div className="rounded-md border border-dashed border-border bg-muted/30 p-3 text-xs text-muted-foreground">
                  {t("luckperms_no_reply")}
                </div>
              )}

              {editor.formFeedback && (
                <div
                  role={editor.formFeedback.kind === "ok" ? "status" : "alert"}
                  className={cn(
                    "p-3 rounded-md text-xs whitespace-pre-wrap break-all border transition-all animate-in fade-in duration-200",
                    editor.formFeedback.kind === "ok"
                      ? "bg-emerald-500/10 border-emerald-500/30 text-emerald-600 dark:text-emerald-400"
                      : "bg-destructive/10 border-destructive/30 text-destructive",
                  )}
                >
                  {editor.formFeedback.msg}
                </div>
              )}

              <LuckPermsGroupsCard
                groups={lpInfo?.groups}
                initialLoading={lpLoading && !lpInfo}
                refreshing={lpLoading}
                lpUnread={lpUnread}
                submitting={editor.submitting}
                groupNameInput={editor.groupNameInput}
                onGroupNameInputChange={editor.setGroupNameInput}
                onAddGroup={editor.handleAddGroup}
                onRemoveGroup={editor.handleRemoveGroup}
              />

              <LuckPermsPermissionsCard
                permissions={lpInfo?.permissions}
                initialLoading={lpLoading && !lpInfo}
                refreshing={lpLoading}
                lpUnread={lpUnread}
                submitting={editor.submitting}
                permNodeInput={editor.permNodeInput}
                onPermNodeInputChange={editor.setPermNodeInput}
                permValueInput={editor.permValueInput}
                onPermValueInputChange={editor.setPermValueInput}
                permWorldInput={editor.permWorldInput}
                onPermWorldInputChange={editor.setPermWorldInput}
                onAddPermission={editor.handleAddPermission}
                onRemovePermission={editor.handleRemovePermission}
                onRemoveTypedPermission={editor.handleRemoveTypedPermission}
              />
            </>
          )}

          <LuckPermsHistoryCard
            history={editor.history}
            submitting={editor.submitting}
            onClear={editor.clearHistory}
            onRevert={(item) => void editor.handleRevert(item)}
          />
        </div>
      </div>
    </>
  );
}
