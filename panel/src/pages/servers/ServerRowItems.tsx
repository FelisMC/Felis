import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { BookOpen, DoorOpen, Eye, Terminal, ShieldCheck, Hand } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { PhaseBadge, shownPhase, startFailure } from "@/components/PhaseBadge";
import { PowerButton } from "@/components/PowerButton";
import { MigrationDialog } from "@/components/DistributedNodes";
import { CopyAddress } from "@/components/CopyAddress";
import { api, humanizeError } from "@/lib/api";
import { useCapabilities } from "@/lib/features";
import { canOperateRole, isReadonlyRole } from "@/lib/ownership";
import { joinAddress, type RuntimeConfig } from "@/lib/config";
import { cn } from "@/lib/utils";
import { cpuUsage, memoryUsage } from "@/lib/resourceUsage";
import { isLive, policyLabelKey, rowAccessRole, type UnifiedServer } from "./servers.utils";

export interface RowSelection {
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}

function ClaimAction({
  server,
  onChanged,
  inline = false,
}: {
  server: UnifiedServer;
  onChanged: () => void;
  inline?: boolean;
}) {
  const { t: ts } = useTranslation("servers");
  const [busy, setBusy] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function confirmClaim() {
    setBusy(true);
    setError(null);
    try {
      await api.claim(server.name);
      onChanged();
      setConfirmOpen(false);
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      {inline ? (
        <button
          type="button"
          disabled={busy}
          onClick={() => setConfirmOpen(true)}
          className={cn(
            "rounded px-1.5 py-0.5 text-[11px] font-medium text-primary/90 transition-[color,background-color,transform] duration-150",
            "hover:bg-primary/12 hover:text-primary active:scale-95 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40",
            "disabled:opacity-45",
          )}
        >
          {ts("claim")}
        </button>
      ) : (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => setConfirmOpen(true)}
          className="border-primary/35 text-primary hover:bg-primary/10 hover:text-primary"
        >
          <Hand /> {ts("claim")}
        </Button>
      )}

      <Dialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{ts("claim_server_title")}</DialogTitle>
            <DialogDescription>
              {ts("claim_server_desc", { name: server.displayName || server.name })}
            </DialogDescription>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-xs text-destructive">
              {error}
            </p>
          )}
          <ConfirmFooter
            onCancel={() => setConfirmOpen(false)}
            onConfirm={confirmClaim}
            disabled={busy}
            loading={busy}
            cancelLabel={ts("access_cancel")}
            confirmLabel={ts("claim")}
            confirmVariant="default"
          />
        </DialogContent>
      </Dialog>
    </>
  );
}

// ServerActions is the action cluster of one server — claim, start/stop, console —
// shared by the desktop table row and the phone card so both offer the same things.
function ServerActions({
  server,
  isAdmin,
  isOwner = false,
  teamMode,
  onChanged,
  compact = false,
  className,
}: {
  server: UnifiedServer;
  isAdmin: boolean;
  isOwner?: boolean;
  teamMode: boolean;
  onChanged: () => void;
  compact?: boolean;
  className?: string;
}) {
  const { t: ts } = useTranslation("servers");
  const { lobbyEnabled, isDistributed } = useCapabilities();

  if (server.system) {
    // Staff customize system services in the dedicated lobby view.
    return (
      <div className={cn("flex justify-end", className)}>
        {isAdmin ? (
          <Button asChild variant="outline" size="sm">
            <Link to={`/admin/lobby?space=${server.name}`}>
              {server.name === "login" ? <BookOpen /> : <DoorOpen />}
              {ts(server.name === "login" ? "system_customize_login" : "system_customize")}
            </Link>
          </Button>
        ) : (
          <span className="text-sm text-muted-foreground" title={ts(!lobbyEnabled ? "system_service_hint_no_lobby" : "system_service_hint")}>{ts("system_service")}</span>
        )}
      </div>
    );
  }

  const role = rowAccessRole(server, isAdmin);
  const readonly = isReadonlyRole(role);
  const canOperate = canOperateRole(role);
  // Unclaimed unprotected servers expose claim to players, while authorized operators keep power controls.
  const claimable = !teamMode && server.claimable && !server.owned && !server.protected;
  // In compact admin rows, Claim lives inline beside "Unclaimed" in the Owner column.
  const showClaimHere = claimable && !(compact && isAdmin);
  const showMigrate = isAdmin && isDistributed && !readonly && (!server.protected || isOwner);
  const showPower = canOperate && (!claimable || isAdmin);
  const showConsole = canOperate || readonly;
  const hasLeadingActions = Boolean(showMigrate || showClaimHere || showPower);

  return (
    <div className={cn("flex flex-col items-end gap-1", className)}>
      <div
        className={cn(
          "flex items-center justify-end",
          compact ? "flex-nowrap gap-1.5" : "flex-wrap gap-1.5",
        )}
      >
        {showMigrate && (
          <MigrationDialog
            name={server.name}
            nodeName={server.nodeName}
            stopped={server.phase === "Stopped" && !server.ready && server.desiredState === "Stopped" && !server.retiring}
            onChanged={onChanged}
          />
        )}
        {showClaimHere && <ClaimAction server={server} onChanged={onChanged} />}
        {showPower && (
          <PowerButton
            name={server.name}
            phase={server.phase}
            desiredState={server.desiredState}
            failed={startFailure(server) !== null}
            playersOnline={server.playersOnline}
            playerCountUnknown={server.playerCountUnknown}
            retiring={server.retiring}
            diskFull={server.diskFull}
            quiet={compact}
            onChanged={onChanged}
          />
        )}
        {compact && hasLeadingActions && showConsole && (
          <span aria-hidden="true" className="h-3.5 w-px shrink-0 bg-border/70" />
        )}
        {showConsole && (
          <Link to={`/servers/${server.name}`}>
            <Button size="sm" variant="outline" className={compact ? "h-7 px-2.5 text-xs" : undefined}>
              {readonly ? <Eye /> : <Terminal />} {ts(readonly ? "view_status" : "console")}
            </Button>
          </Link>
        )}
      </div>
    </div>
  );
}

function OwnerLabel({
  server,
  onChanged,
  inlineClaim = false,
}: {
  server: UnifiedServer;
  onChanged?: () => void;
  inlineClaim?: boolean;
}) {
  const { t } = useTranslation("ops");
  const { t: ts } = useTranslation("servers");
  const { lobbyEnabled } = useCapabilities();
  if (server.system) {
    return (
      <span className="text-muted-foreground/70" title={ts(!lobbyEnabled ? "system_service_hint_no_lobby" : "system_service_hint")}>
        {ts("system_service")}
      </span>
    );
  }
  if (server.owner) {
    return (
      <span className="inline-flex min-w-0 max-w-[8rem] items-center gap-1.5 xl:max-w-[11rem] min-[1400px]:max-w-[13rem] 2xl:max-w-[16rem]">
        {server.owned && (
          <span className="shrink-0 rounded bg-primary/12 px-1 text-[10px] font-medium leading-4 text-primary">
            {t("fleet_owner_you")}
          </span>
        )}
        <span className="truncate text-foreground/85" title={server.owner}>
          {server.owner}
        </span>
      </span>
    );
  }
  if (server.ownerUnknown) {
    return (
      <span className="text-muted-foreground/65" title={t("fleet_owner_unknown_hint")}>
        {t("fleet_owner_unknown")}
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className="text-muted-foreground/55">{t("fleet_unclaimed")}</span>
      {inlineClaim && server.claimable && !server.owned && !server.protected && onChanged && (
        <ClaimAction server={server} onChanged={onChanged} inline />
      )}
    </span>
  );
}

function PlayersLabel({ server }: { server: UnifiedServer }) {
  if (!isLive(server.phase)) return <span className="text-muted-foreground/35">—</span>;
  return (
    <span className="inline-flex items-baseline gap-1 whitespace-nowrap tabular-nums">
      <span className="font-medium text-foreground">{server.playersOnline}</span>
      <span className="text-[11px] text-muted-foreground/65">/ {server.playersMax}</span>
    </span>
  );
}

function EndpointLabel({ server }: { server: UnifiedServer }) {
  return (
    <div className="space-y-0.5">
      {server.nodeName && <code className="block text-[11px] text-muted-foreground">{server.nodeName}</code>}
      <EndpointAddress server={server} />
    </div>
  );
}

function EndpointAddress({ server }: { server: UnifiedServer }) {
  const { t } = useTranslation("ops");
  const endpoint = server.ready && server.endpointAddress ? server.endpointAddress : null;
  if (!endpoint) {
    return <span className="text-muted-foreground/40">{t("fleet_endpoint_idle")}</span>;
  }
  return (
    <code className="break-all font-mono text-[11.5px] text-foreground/80 xl:whitespace-nowrap xl:break-normal">
      {endpoint}
    </code>
  );
}

function RowSelect({ server, select }: { server: UnifiedServer; select?: RowSelection }) {
  const { t } = useTranslation("servers");
  if (!select) return null;
  return (
    <Checkbox
      aria-label={t("select_server", { name: server.displayName || server.name })}
      checked={select.checked}
      disabled={select.disabled}
      onChange={(e) => select.onChange(e.target.checked)}
    />
  );
}

const INLINE_TAG_LIMIT = 2;

function TagChips({ tags, inline = false }: { tags?: string[]; inline?: boolean }) {
  const { t } = useTranslation("servers");
  if (!tags?.length) return null;
  const shown = inline ? tags.slice(0, INLINE_TAG_LIMIT) : tags;
  const hidden = inline ? tags.slice(INLINE_TAG_LIMIT) : [];
  return (
    <ul aria-label={t("tags_label")} className={cn("flex shrink-0 flex-wrap gap-1", !inline && "mt-1")}>
      {shown.map((tag) => (
        <li
          key={tag}
          title={tag}
          className={cn(
            "truncate rounded bg-secondary/70 px-1.5 text-[10.5px] leading-4 text-muted-foreground",
            inline ? "max-w-[7rem]" : "max-w-full",
          )}
        >
          {tag}
        </li>
      ))}
      {hidden.length > 0 && (
        <li
          title={hidden.join(", ")}
          className="rounded bg-secondary/70 px-1.5 text-[10.5px] leading-4 text-muted-foreground tabular-nums"
        >
          +{hidden.length}
        </li>
      )}
    </ul>
  );
}

function ProtectedChip({ active }: { active?: boolean }) {
  const { t } = useTranslation("servers");
  if (!active) return null;
  return (
    <Badge variant="warning" className="shrink-0 gap-1 px-1.5 py-0 text-[10px] leading-4">
      <ShieldCheck className="h-2.5 w-2.5" aria-hidden="true" />
      {t("protected_badge")}
    </Badge>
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

  const cpu = cpuUsage(server.cpuMilli, server.cpu);
  const mem = memoryUsage(server.memoryBytes, server.memory);

  return (
    <tr className="group border-b border-border/50 transition-colors last:border-0 hover:bg-accent/40">
      <td className="w-7 py-2.5 pl-3 pr-0 align-middle">
        <RowSelect server={server} select={select} />
      </td>
      <td className="px-2.5 py-2.5 text-left align-middle 2xl:px-3">
        <div className="flex min-w-0 max-w-[14rem] items-center gap-x-1.5 gap-y-0.5 xl:max-w-[18rem] 2xl:max-w-[26rem]">
          <ServerName server={server} isAdmin={isAdmin} compactSlug={isAdmin} />
          <ProtectedChip active={server.protected} />
          <TagChips tags={server.tags} inline />
        </div>
        {address && (
          <CopyAddress
            address={address}
            className={cn("mt-0.5 flex-nowrap", isAdmin ? "max-w-[13rem] xl:max-w-[17rem] 2xl:max-w-[24rem]" : "max-w-[24rem]")}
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
      </td>
      {isAdmin && !teamMode && (
        <td className="whitespace-nowrap px-2.5 py-2.5 text-left align-middle text-muted-foreground 2xl:px-3">
          <OwnerLabel server={server} onChanged={onChanged} inlineClaim />
        </td>
      )}
      <td className="whitespace-nowrap px-2.5 py-2.5 text-left align-middle font-mono 2xl:px-3">
        <PlayersLabel server={server} />
      </td>
      <td className={cn("whitespace-nowrap px-2.5 py-2.5 font-mono text-muted-foreground tabular-nums 2xl:px-3", isAdmin && "hidden xl:table-cell")}>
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
        <td className="hidden whitespace-nowrap py-2.5 pl-2.5 pr-5 text-left align-middle min-[1400px]:table-cell 2xl:pl-3 2xl:pr-6">
          <EndpointLabel server={server} />
        </td>
      )}
      <td className="whitespace-nowrap py-2.5 pl-6 pr-3 align-middle 2xl:pl-8 2xl:pr-3.5">
        <ServerActions server={server} isAdmin={isAdmin} isOwner={isOwner} teamMode={teamMode} onChanged={onChanged} compact />
      </td>
    </tr>
  );
}

// ServerMobileCard is one server below xl, where the table's columns would not
// fit: name and phase on top, the facts as a short list, the actions at the
// bottom within thumb reach.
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
            {/* Its own line: the join address is what a player came for, so it
                gets the card's full width rather than sharing it with the badge. */}
            {address && <CopyAddress address={address} />}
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
            <ServerActions server={server} isAdmin={isAdmin} isOwner={isOwner} teamMode={teamMode} onChanged={onChanged} />
          </div>
        </CardContent>
      </Card>
    </li>
  );
}

// BatchBar acts on the selected servers one after another; a stop or restart asks once for the whole batch.

function ServerName({
  server,
  isAdmin,
  compactSlug = false,
}: {
  server: UnifiedServer;
  isAdmin: boolean;
  compactSlug?: boolean;
}) {
  const navigate = useNavigate();
  const label = server.displayName || server.name;
  const role = rowAccessRole(server, isAdmin);
  const clickable = !server.system && (canOperateRole(role) || isReadonlyRole(role));
  return (
    <>
      {clickable ? (
        <span
          onClick={() => navigate(`/servers/${server.name}`)}
          className="cursor-pointer truncate font-medium text-foreground transition-colors hover:text-primary hover:underline"
        >
          {label}
        </span>
      ) : (
        <span className="truncate font-medium text-foreground">{label}</span>
      )}
      {label !== server.name && (
        <span className={cn("truncate font-mono text-[11px] text-muted-foreground/55", compactSlug && "hidden 2xl:inline")}>
          {server.name}
        </span>
      )}
    </>
  );
}
