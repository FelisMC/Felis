import { useState } from "react";
import { Link } from "react-router-dom";
import { BookOpen, DoorOpen, Eye, Hand, Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { MigrationDialog } from "@/components/DistributedNodes";
import { startFailure } from "@/components/PhaseBadge";
import { PowerButton } from "@/components/PowerButton";
import { api, humanizeError } from "@/lib/api";
import { useCapabilities } from "@/lib/features";
import { canOperateRole, isReadonlyRole } from "@/lib/ownership";
import { cn } from "@/lib/utils";
import { isClaimable, rowAccessRole, type UnifiedServer } from "./servers.utils";

export function SystemServiceLabel({ className }: { className?: string }) {
  const { t } = useTranslation("servers");
  const { lobbyEnabled } = useCapabilities();
  return (
    <span className={className} title={t(lobbyEnabled ? "system_service_hint" : "system_service_hint_no_lobby")}>
      {t("system_service")}
    </span>
  );
}

export function ClaimAction({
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
  const [linked, setLinked] = useState<boolean | null>(null);

  function openConfirm() {
    setConfirmOpen(true);
    setLinked(null);
    api.listMyLinks().then((r) => setLinked(r.links.length > 0), () => setLinked(null));
  }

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
          onClick={openConfirm}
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
          onClick={openConfirm}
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
          {linked === false && (
            <p className="text-sm text-muted-foreground">
              {ts("claim_needs_link")}{" "}
              <Link to="/account" className="font-medium text-primary hover:underline">{ts("claim_go_link")}</Link>
            </p>
          )}
          {error && (
            <p role="alert" className="text-xs text-destructive">
              {error}
            </p>
          )}
          <ConfirmFooter
            onCancel={() => setConfirmOpen(false)}
            onConfirm={confirmClaim}
            disabled={busy || linked === false}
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

// ServerActions is the action cluster of one server shared by desktop rows and mobile cards.
export function ServerActions({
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
  const { isDistributed } = useCapabilities();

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
          <SystemServiceLabel className="text-sm text-muted-foreground" />
        )}
      </div>
    );
  }

  const role = rowAccessRole(server, isAdmin);
  const readonly = isReadonlyRole(role);
  const canOperate = canOperateRole(role);
  // Unclaimed unprotected servers expose claim to players, while authorized operators keep power controls.
  const claimable = !teamMode && isClaimable(server);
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
          <Button asChild size="sm" variant="outline">
            <Link to={`/servers/${server.name}`}>
              {readonly ? <Eye /> : <Terminal />}
              {ts(readonly ? "view_status" : "console")}
            </Link>
          </Button>
        )}
      </div>
    </div>
  );
}
