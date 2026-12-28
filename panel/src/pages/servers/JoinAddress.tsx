import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { CopyAddress } from "@/components/CopyAddress";
import { isSystemServer } from "@/lib/capabilities";
import { joinAddress, type RuntimeConfig } from "@/lib/config";
import type { ServerStatus } from "@/lib/types";

const LINK_CLASS = "font-medium text-primary hover:underline";

/** JoinAddress shows what players enter in Minecraft, and nothing for a server without an address. */
export function JoinAddress({
  server,
  cfg,
  className,
}: {
  server: Pick<ServerStatus, "subdomain" | "entry">;
  cfg: RuntimeConfig;
  className?: string;
}) {
  const { t } = useTranslation("common");
  const address = joinAddress(server.subdomain, cfg, server.entry);
  if (!address) return null;
  return (
    <div className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
      <CopyAddress address={address} className={className} />
      {server.entry?.via === "lobby" && (
        <span className="whitespace-nowrap text-[11px] text-muted-foreground">{t("address_via_lobby")}</span>
      )}
    </div>
  );
}

/** HeaderAddress also says why a server has no address to enter. */
export function HeaderAddress({
  server,
  cfg,
  isOwner,
}: {
  server: Pick<ServerStatus, "name" | "subdomain" | "entry">;
  cfg: RuntimeConfig;
  isOwner: boolean;
}) {
  const { t } = useTranslation("common");
  if (joinAddress(server.subdomain, cfg, server.entry)) return <JoinAddress server={server} cfg={cfg} />;
  if (cfg.rootDomain.trim() || isSystemServer(server.name)) return null;
  if (server.entry) return <span>{t("address_ip_unknown", { port: cfg.gamePort ?? 25565 })}</span>;
  return (
    <div className="flex flex-wrap gap-x-2">
      <span>{t("address_default_only")}</span>
      {isOwner && (
        <>
          <Link to="/admin/platform?tab=entry" className={LINK_CLASS}>{t("address_choose_default")}</Link>
          <Link to="/admin/platform?tab=access" className={LINK_CLASS}>{t("admin:domain_set_first")}</Link>
        </>
      )}
    </div>
  );
}
