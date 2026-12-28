import { useState } from "react";
import { Shield } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Card } from "@/components/ui/card";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { NotYours, NotRunning } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { api, errorCode, humanizeError } from "@/lib/api";
import { STATUS_POLL_SLOW_MS, STATUS_POLL_FAST_MS, useAsync, usePolling } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import { useServer } from "@/pages/ServerLayout";
import { LuckPermsGroupsCard } from "./luckperms/LuckPermsGroupsCard";
import { LuckPermsHistoryCard } from "./luckperms/LuckPermsHistoryCard";
import { LuckPermsPermissionsCard } from "./luckperms/LuckPermsPermissionsCard";
import { LuckPermsPlayerSidebar } from "./luckperms/LuckPermsPlayerSidebar";
import { hasOnlyDefaultGroup } from "./luckperms/luckperms.utils";
import { useLuckPermsEditor } from "./luckperms/useLuckPermsEditor";

const LP_UNEDITABLE = ["luckperms_missing", "luckperms_player_unknown"];
const FEEDBACK_TONE = { ok: "success", warn: "warning", err: "destructive" } as const;

export function ServerLuckPerms() {
  const { name, data, reload, canManage } = useServer();
  const { t } = useTranslation("servers");
  const phase = shownPhase(data);
  // Switching back to NotRunning relies on periodic polling when the server stops out-of-band.
  usePolling(reload, phase === "Running" ? STATUS_POLL_SLOW_MS : STATUS_POLL_FAST_MS);

  const running = canManage && phase === "Running";
  const roster = useAsync(
    () => (running ? api.accessPlayers(name) : Promise.resolve(null)),
    [name, running],
  );

  const [selectedPlayer, setSelectedPlayer] = useState("");
  const { data: lpInfo, error: lpError, loading: lpLoading, reload: reloadLp } = useAsync(
    () => (selectedPlayer ? api.accessLuckPermsInfo(name, selectedPlayer) : Promise.resolve(null)),
    [name, selectedPlayer],
  );

  const lpUnread = !!lpError || lpInfo?.read === false;
  const editable = !LP_UNEDITABLE.includes(errorCode(lpError) ?? "");

  const editor = useLuckPermsEditor({
    name,
    selectedPlayer,
    onSelectedPlayerChange: setSelectedPlayer,
    reloadLp,
  });
  const missingGroup = editor.formFeedback?.missingGroup;

  const header = <TabHeader description={t("luckperms_desc")} />;
  if (!canManage) {
    return (
      <>
        {header}
        <NotYours title={t("luckperms_not_yours_title")} body={t("luckperms_not_yours_body")} />
      </>
    );
  }
  if (phase !== "Running") {
    return (
      <>
        {header}
        <NotRunning
          title={t("players_not_running_title")}
          body={t("luckperms_not_running_body")}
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
      </>
    );
  }

  return (
    <>
      {header}
      <div className="grid grid-cols-1 lg:grid-cols-4 gap-6 items-start">
        <LuckPermsPlayerSidebar
          searchQuery={editor.searchQuery}
          onSearchQueryChange={editor.setSearchQuery}
          onSearch={editor.handleSearch}
          submitting={editor.submitting}
          roster={roster}
          selectedPlayer={selectedPlayer}
          onSelectPlayer={editor.selectPlayer}
        />

        <div className="lg:col-span-3 space-y-6">
          {editor.formFeedback && (
            <Callout
              tone={FEEDBACK_TONE[editor.formFeedback.kind]}
              className="justify-items-start whitespace-pre-wrap wrap-anywhere animate-in fade-in duration-200"
            >
              {editor.formFeedback.msg}
              {missingGroup && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={editor.submitting}
                  onClick={() => void editor.handleCreateGroup(missingGroup)}
                >
                  {t("luckperms_create_group_btn")}
                </Button>
              )}
            </Callout>
          )}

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

              {lpInfo?.output && (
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
                <Callout tone="destructive" className="justify-items-start">
                  {humanizeError(lpError)}
                  {errorCode(lpError) === "luckperms_missing" && (
                    <Button asChild size="sm" variant="outline">
                      <Link to={`/servers/${name}/extensions`}>{t("luckperms_open_extensions")}</Link>
                    </Button>
                  )}
                </Callout>
              )}

              {lpInfo?.read === false && (
                <Callout className="border-dashed justify-items-start">
                  {t("luckperms_no_reply")}
                  <Button size="sm" variant="outline" disabled={lpLoading || editor.submitting} onClick={reloadLp}>
                    {t("luckperms_read_again")}
                  </Button>
                </Callout>
              )}

              {lpInfo?.truncated && <Callout>{t("luckperms_truncated")}</Callout>}

              {editable && (
                <>
                  <LuckPermsGroupsCard
                    groups={lpInfo?.groups}
                    defaultKept={hasOnlyDefaultGroup(lpInfo)}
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
