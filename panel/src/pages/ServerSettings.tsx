import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import { ForwardingDialog } from "@/components/ForwardingDialog";
import { ProgramReachRow, ProgramRunRow } from "@/components/programs/ProgramSettingsRows";
import { DangerZone, IdleRemovalNotice, RetireNotice } from "@/components/Retirement";
import { ServerAccessCard } from "@/components/ServerAccessCard";
import { ServerConfigForm } from "@/components/ServerConfigForm";
import { forwardingLabelKey } from "@/components/server-config/config.utils";
import { SettingRow, SettingsSection } from "@/components/server-config/SettingsLayout";
import { useResourceRoom } from "@/components/server-config/useResourceRoom";
import { EmptyState } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { api } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { isSystemServer } from "@/lib/capabilities";
import { AccessRoles } from "@/lib/domain";
import { useAsync } from "@/lib/hooks";
import { canCancelRetire, canDeleteServer, canReleaseServer } from "@/lib/ownership";
import { limitsInForce, measuredDisk } from "@/lib/resourceUsage";
import { useTier } from "@/lib/tier";
import type { AutostartPolicy, FleetServer } from "@/lib/types";
import { useServer } from "@/pages/ServerLayout";

type NoticeRow = Pick<FleetServer, "name" | "owner" | "owned" | "ownerUnknown">;

/** receivesNotices follows the mail's own rule: the server's owner, or the platform owners while it has none. */
function receivesNotices(server: NoticeRow | undefined, isOwner: boolean): boolean {
  if (!server || server.ownerUnknown) return false;
  return server.owned || (isOwner && !server.owner);
}

/** NotifyStatus says why the notifications of this server cannot arrive now. */
function NotifyStatus({ name, isProgram, ownsAsPlayer }: { name: string; isProgram: boolean; ownsAsPlayer: boolean }) {
  const { t } = useTranslation("servers");
  const { identity, isAdmin, isOwner } = useTier();
  const unavailable = identity?.mail_available === false;
  const unverified = !unavailable && identity?.email_verified === false;
  const lookup = isAdmin && unverified;
  const rows = useAsync<NoticeRow[] | null>(async () => {
    if (!lookup) return null;
    return isProgram ? api.listPrograms() : api.fleet();
  }, [lookup, isProgram]);
  const recipient = ownsAsPlayer || receivesNotices(rows.data?.find((s) => s.name === name), isOwner);
  if (!unavailable && !(unverified && recipient)) return null;
  return (
    <span className="mt-1 block text-amber-700 dark:text-amber-300">
      {t(unavailable ? "edit_server_notify_unavailable" : "edit_server_notify_unverified")}{" "}
      {!unavailable && <Link to="/account" className="font-medium text-primary hover:underline">{t("edit_server_notify_verify")}</Link>}
    </span>
  );
}

function resourceLimitedBy(manages: boolean, ownsWithQuota: boolean): "host" | "quota" | null {
  if (manages) return "host";
  return ownsWithQuota ? "quota" : null;
}

function resourcesHintKey(managesForOwner: boolean, withoutQuota: boolean): string | null {
  if (managesForOwner) return "settings_resources_manager_hint";
  return withoutQuota ? "settings_resources_no_quota" : null;
}

/** ServerSettings edits a server's parameters in place, with the danger zone below them. */
export function ServerSettings() {
  const { name, data, error, reload, canOperate, canManage, accessRole } = useServer();
  const { isAdmin, isOwner } = useTier();
  const { features } = useFeatures();
  const { t } = useTranslation("servers");
  const system = isSystemServer(name);
  const { program } = data;
  const isProgram = program !== undefined;
  const teamMode = features.mode === "team";
  const editable = canManage;
  const forwarding = isOwner && !system && !isProgram;
  const remover = { isOwner, isAdmin, accessRole, isProtected: data.protected, isProgram };
  const showAccessCard = !system && (isOwner || (isAdmin && !data.protected));
  const releaseLocked = !teamMode && !!data.protected && !isOwner && accessRole === AccessRoles.Owner;
  const ownsAsPlayer = !isAdmin && !system && accessRole === AccessRoles.Owner;
  const { room, withoutQuota } = useResourceRoom(data, resourceLimitedBy(isAdmin && canManage, ownsAsPlayer && !teamMode));
  const resourcesHint = resourcesHintKey(!isAdmin && accessRole === AccessRoles.Manager, withoutQuota);

  if (!editable && !forwarding && !showAccessCard) {
    return <EmptyState title={t("settings_none_title")} hint={t("settings_none_hint")} />;
  }

  const forwardingRow = forwarding && (
    <SettingRow label={t("forwarding_title")} hint={t("settings_network_desc")}>
      <div className="flex items-center justify-between gap-3 lg:justify-end">
        <span className="text-sm">{t(forwardingLabelKey(!!data.legacyForwarding, data.software))}</span>
        <ForwardingDialog serverName={name} legacy={!!data.legacyForwarding} onUpdated={reload}
          trigger={<Button size="sm" variant="outline">{t("settings_change_forwarding")}</Button>} />
      </div>
    </SettingRow>
  );

  return (
    <div className="flex flex-col gap-6">
      {editable && limitsInForce(data).pending && (
        <Callout tone="warning" role="status">{t("settings_limits_pending")}</Callout>
      )}

      {editable ? (
        <ServerConfigForm
          serverName={name}
          currentPhase={data.phase}
          mode={isAdmin && canManage ? "admin" : "owner"}
          systemService={system}
          currentDisplayName={data.displayName}
          currentTags={data.tags}
          currentPolicy={data.autostartPolicy as AutostartPolicy}
          currentImage={data.image}
          currentMemory={data.memory}
          currentStorage={data.storageSize}
          currentCpu={data.cpu}
          currentIdleStopSeconds={data.idleStopSeconds}
          currentIdleAction={data.idleAction}
          playerCountUnknown={data.playerCountUnknown}
          currentSoftware={data.software}
          programKind={program?.kind}
          legacyForwarding={data.legacyForwarding}
          currentResume={data.resumeAfterHostRestart}
          currentCrashRestart={data.restartOnCrash}
          currentMaxCrashRestarts={data.maxCrashRestarts}
          currentNotify={data.notify}
          currentStartTimeoutSeconds={data.startTimeoutSeconds}
          currentExtraPorts={data.extraPorts}
          currentExtraPortsPending={data.extraPortsPending}
          onUpdated={reload}
          runContent={program && <ProgramRunRow name={name} status={data} program={program} staff={isAdmin} onUpdated={reload} />}
          network={program ? <ProgramReachRow name={name} program={program} staff={isAdmin} onUpdated={reload} /> : forwardingRow}
          resourcesHint={resourcesHint ? t(resourcesHint) : undefined}
          room={room}
          usedDisk={measuredDisk(data.disk)?.usedBytes}
          notifyHint={<NotifyStatus name={name} isProgram={isProgram} ownsAsPlayer={ownsAsPlayer} />}
        />
      ) : forwardingRow && (
        <SettingsSection title={t("settings_network_title")}>{forwardingRow}</SettingsSection>
      )}

      {showAccessCard && (
        <ServerAccessCard
          serverName={name}
          isProtected={!!data.protected}
          isOwner={isOwner}
          onProtectionChanged={reload}
        />
      )}

      {ownsAsPlayer && !isOwner && (
        <Callout>{t(data.protected ? "collaborators_ask_owner" : "collaborators_ask_admin")}</Callout>
      )}

      {canManage && data.retiring && (
        <RetireNotice
          name={name}
          nodeName={data.nodeName}
          retiring={data.retiring}
          canCancel={canCancelRetire(data.retiring, remover)}
          onChanged={reload}
        />
      )}

      {data.removalAt && <IdleRemovalNotice removalAt={data.removalAt} />}

      {releaseLocked && <Callout>{t("protected_release_note")}</Callout>}

      {canManage && (
        <DangerZone
          name={name}
          label={data.displayName || data.name}
          isAdmin={isAdmin}
          isOwner={isOwner}
          canKill={canOperate && !error && (data.phase !== "Stopped" || data.desiredState === "Running")}
          canRelease={!teamMode && !isProgram && !data.reaperExempt && !data.retiring && canReleaseServer(accessRole, data.protected)}
          canDelete={!data.reaperExempt && !data.retiring && canDeleteServer(remover)}
          onChanged={reload}
        />
      )}
    </div>
  );
}
