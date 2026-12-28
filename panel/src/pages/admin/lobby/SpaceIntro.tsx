import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import { CopyAddress } from "@/components/CopyAddress";
import { Callout } from "@/components/ui/callout";
import { loginFlowKey, SystemSpace } from "@/lib/capabilities";
import { entryAddress, joinAddress } from "@/lib/config";
import { useCapabilities, useFeatures } from "@/lib/features";
import { useConfig } from "@/lib/hooks";
import { useTier } from "@/lib/tier";

function PlatformSettingsLink({ tab, label }: { tab: "general" | "entry"; label: string }) {
  const { isOwner } = useTier();
  if (!isOwner) return null;
  return (
    <>
      {" "}
      <Link to={`/admin/platform?tab=${tab}`} className="font-medium text-primary hover:underline">
        {label}
      </Link>
    </>
  );
}

function LobbyMissingLine({ installed }: { installed: boolean }) {
  const { t } = useTranslation("lobby");
  if (!installed) return <p>{t("login_lobby_not_installed")}</p>;
  return (
    <p>
      {t("login_lobby_off")}
      <PlatformSettingsLink tab="general" label={t("open_platform_settings")} />
    </p>
  );
}

/** SpaceDescription says what the space is for and, while no lobby runs, how to get one. */
export function SpaceDescription({ name }: { name: SystemSpace }) {
  const { t } = useTranslation("lobby");
  const caps = useCapabilities();
  if (name === SystemSpace.Lobby) return <p className="text-sm text-muted-foreground">{t("lobby_description")}</p>;
  return (
    <div className="space-y-1 text-sm text-muted-foreground">
      {caps.loaded && <p>{t(loginFlowKey(caps))}</p>}
      <p>{t("login_scene")}</p>
      {caps.loaded && !caps.lobbyEnabled && <LobbyMissingLine installed={caps.lobbyInstalled} />}
    </div>
  );
}

/** LobbyAddress shows the platform address while it leads to the lobby. */
export function LobbyAddress() {
  const { t } = useTranslation("lobby");
  const cfg = useConfig();
  const { features } = useFeatures();
  const address = cfg && features.lobbyEntry ? joinAddress(SystemSpace.Login, cfg) || entryAddress(cfg) : "";
  if (!address) return null;
  return (
    <p className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
      {t("lobby_address")}
      <CopyAddress address={address} />
    </p>
  );
}

/** LoginNoticeUnused warns that the login space settings do nothing until players must link an account. */
export function LoginNoticeUnused() {
  const { t } = useTranslation("lobby");
  const caps = useCapabilities();
  if (!caps.loaded || caps.requireAccountLink) return null;
  return (
    <Callout tone="info">
      <p>
        {t("login_notice_unused")}
        <PlatformSettingsLink tab="entry" label={t("open_entry_settings")} />
      </p>
    </Callout>
  );
}
