import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { PhaseBadge } from "@/components/PhaseBadge";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { CopyAddress } from "@/components/CopyAddress";
import { joinAddress, type RuntimeConfig } from "@/lib/config";
import { formatAbsolute } from "@/lib/format";
import { cn } from "@/lib/utils";
import { cpuUsage, memoryUsage } from "@/lib/resourceUsage";
import { policyLabelKey, type UnifiedServer } from "./servers.utils";
import { ServerActions } from "./ServerRowActions";
import {
  EndpointLabel,
  OwnerLabel,
  PlayersLabel,
  ProtectedChip,
  RowSelect,
  ServerName,
  TagChips,
  type RowSelection,
} from "./ServerRowCells";

export type { RowSelection };

function RemovalNote({ at }: { at?: string }) {
  const { t, i18n } = useTranslation("servers");
  if (!at) return null;
  return (
    <p className="text-xs text-amber-700 dark:text-amber-300">
      {t("idle_removal_row", { when: formatAbsolute(at, i18n.language) })}
    </p>
  );
}

export function ServerRow({
  server,
  cfg,
  isAdmin,
  isOwner = false,
  teamMode,
  select,
  onChanged,
}: {
  server: UnifiedServer;
  cfg: RuntimeConfig;
  isAdmin: boolean;
  isOwner?: boolean;
  teamMode: boolean;
  select?: RowSelection;
  onChanged: () => void;
}) {
  const { t } = useTranslation("ops");
  const address = server.subdomain ? joinAddress(server.subdomain, cfg) : "";

  const cpu = cpuUsage(t, server.cpuMilli, server.cpu);
  const mem = memoryUsage(server.memoryBytes, server.memory);

  return (
    <tr className="group border-b border-border/50 transition-colors last:border-0 hover:bg-accent/40">
      <td className="w-7 py-2.5 pl-3 pr-0 align-middle">
        <RowSelect server={server} select={select} />
      </td>
      <td className="px-2.5 py-2.5 text-left align-middle 2xl:px-3">
        <div className="flex min-w-0 max-w-56 items-center gap-x-1.5 gap-y-0.5 xl:max-w-[18rem] 2xl:max-w-104">
          <ServerName server={server} isAdmin={isAdmin} compactSlug={isAdmin} />
          <ProtectedChip active={server.protected} />
          <TagChips tags={server.tags} inline />
        </div>
        {address && (
          <CopyAddress
            address={address}
            className={cn(
              "mt-0.5 flex-nowrap",
              isAdmin ? "max-w-52 xl:max-w-68 2xl:max-w-[24rem]" : "max-w-[24rem]",
            )}
          />
        )}
      </td>
      <td className="whitespace-nowrap px-2.5 py-2.5 text-left align-middle 2xl:px-3">
        <PhaseBadge phase={shownPhase(server)} failure={startFailure(server)} autoRestarts={server.autoRestarts} />
        {server.autostartPolicy && (
          <div className="mt-0.5 text-[10.5px] text-muted-foreground/55">
            {t(policyLabelKey(server.autostartPolicy, teamMode))}
          </div>
        )}
        <RemovalNote at={server.removalAt} />
      </td>
      {isAdmin && !teamMode && (
        <td className="whitespace-nowrap px-2.5 py-2.5 text-left align-middle text-muted-foreground 2xl:px-3">
          <OwnerLabel server={server} onChanged={onChanged} inlineClaim />
        </td>
      )}
      <td className="whitespace-nowrap px-2.5 py-2.5 text-left align-middle font-mono 2xl:px-3">
        <PlayersLabel server={server} />
      </td>
      <td
        className={cn(
          "whitespace-nowrap px-2.5 py-2.5 font-mono text-muted-foreground tabular-nums 2xl:px-3",
          isAdmin && "hidden xl:table-cell",
        )}
      >
        {cpu === "—" && mem === "—" ? (
          <span className="text-muted-foreground/35">—</span>
        ) : (
          <div className="flex flex-col leading-snug">
            <span className="text-foreground/90">{cpu}</span>
            <span className="text-[11px] text-muted-foreground/65">{mem}</span>
          </div>
        )}
      </td>
      {isAdmin && (
        <td className="hidden whitespace-nowrap py-2.5 pl-2.5 pr-5 text-left align-middle min-[87.5rem]:table-cell 2xl:pl-3 2xl:pr-6">
          <EndpointLabel server={server} />
        </td>
      )}
      <td className="whitespace-nowrap py-2.5 pl-6 pr-3 align-middle 2xl:pl-8 2xl:pr-3.5">
        <ServerActions
          server={server}
          isAdmin={isAdmin}
          isOwner={isOwner}
          teamMode={teamMode}
          onChanged={onChanged}
          compact
        />
      </td>
    </tr>
  );
}

// Below xl the desktop table would overflow horizontally, so cards show summary fields and thumb-reach actions.
export function ServerMobileCard({
  server,
  cfg,
  isAdmin,
  isOwner = false,
  teamMode,
  select,
  onChanged,
}: {
  server: UnifiedServer;
  cfg: RuntimeConfig;
  isAdmin: boolean;
  isOwner?: boolean;
  teamMode: boolean;
  select?: RowSelection;
  onChanged: () => void;
}) {
  const { t } = useTranslation("ops");
  const address = server.subdomain ? joinAddress(server.subdomain, cfg) : "";

  return (
    <li className="flex min-w-0">
      <Card className="flex min-w-0 flex-1 flex-col border">
        <CardContent className="flex flex-1 flex-col gap-3">
          <div className="space-y-1">
            <div className="flex items-start justify-between gap-3">
              <div className="flex min-w-0 items-center gap-2">
                <RowSelect server={server} select={select} />
                <div className="flex min-w-0 items-baseline gap-2">
                  <ServerName server={server} isAdmin={isAdmin} />
                  <ProtectedChip active={server.protected} />
                </div>
              </div>
              <PhaseBadge phase={shownPhase(server)} failure={startFailure(server)} autoRestarts={server.autoRestarts} />
            </div>
            <TagChips tags={server.tags} />
            <RemovalNote at={server.removalAt} />
            {/* Full-width join address avoids sharing horizontal space with the phase badge. */}
            {address && <CopyAddress address={address} className="flex" />}
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
            {isAdmin && !teamMode && (
              <>
                <dt className="text-xs text-muted-foreground">{t("fleet_col_owner")}</dt>
                <dd className="min-w-0">
                  <OwnerLabel server={server} />
                </dd>
              </>
            )}
            <dt className="text-xs text-muted-foreground">{t("fleet_col_players")}</dt>
            <dd>
              <PlayersLabel server={server} />
            </dd>
            {server.autostartPolicy && (
              <>
                <dt className="text-xs text-muted-foreground">{t("fleet_col_policy")}</dt>
                <dd className="text-xs">{t(policyLabelKey(server.autostartPolicy, teamMode))}</dd>
              </>
            )}
            {isAdmin && (
              <>
                <dt className="text-xs text-muted-foreground">{t("fleet_col_endpoint")}</dt>
                <dd className="min-w-0">
                  <EndpointLabel server={server} />
                </dd>
              </>
            )}
          </dl>
          <div className="mt-auto border-t border-border/50 pt-3">
            <ServerActions
              server={server}
              isAdmin={isAdmin}
              isOwner={isOwner}
              teamMode={teamMode}
              onChanged={onChanged}
            />
          </div>
        </CardContent>
      </Card>
    </li>
  );
}
