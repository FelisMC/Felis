import { useNavigate } from "react-router-dom";
import { ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { useCapabilities } from "@/lib/features";
import { canOperateRole, isReadonlyRole } from "@/lib/ownership";
import { cn } from "@/lib/utils";
import { ClaimAction } from "./ServerRowActions";
import { isLive, rowAccessRole, type UnifiedServer } from "./servers.utils";

export interface RowSelection {
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}

export function OwnerLabel({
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
      <span
        className="text-muted-foreground/70"
        title={ts(!lobbyEnabled ? "system_service_hint_no_lobby" : "system_service_hint")}
      >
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

export function PlayersLabel({ server }: { server: UnifiedServer }) {
  if (!isLive(server.phase)) return <span className="text-muted-foreground/35">—</span>;
  return (
    <span className="inline-flex items-baseline gap-1 whitespace-nowrap tabular-nums">
      <span className="font-medium text-foreground">{server.playersOnline}</span>
      <span className="text-[11px] text-muted-foreground/65">/ {server.playersMax}</span>
    </span>
  );
}

export function EndpointLabel({ server }: { server: UnifiedServer }) {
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

export function RowSelect({ server, select }: { server: UnifiedServer; select?: RowSelection }) {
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

export function TagChips({ tags, inline = false }: { tags?: string[]; inline?: boolean }) {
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

export function ProtectedChip({ active }: { active?: boolean }) {
  const { t } = useTranslation("servers");
  if (!active) return null;
  return (
    <Badge variant="warning" className="shrink-0 gap-1 px-1.5 py-0 text-[10px] leading-4">
      <ShieldCheck className="h-2.5 w-2.5" aria-hidden="true" />
      {t("protected_badge")}
    </Badge>
  );
}

export function ServerName({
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
