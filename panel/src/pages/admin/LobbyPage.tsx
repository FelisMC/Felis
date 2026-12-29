import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import {
  BookOpen,
  ChevronRight,
  DoorOpen,
  FolderOpen,
  Globe,
  Loader2,
  Map,
  Package,
  Shield,
  Terminal,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EditServerDialog } from "@/components/EditServerDialog";
import { PageHeader } from "@/components/PageHeader";
import { PageTabs } from "@/components/PageTabs";
import { PhaseBadge } from "@/components/PhaseBadge";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { PowerButton } from "@/components/PowerButton";
import { ImageLabel } from "@/components/server-config/SettingsLayout";
import { ErrorState } from "@/components/States";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { api, isNotFound } from "@/lib/api";
import { resolveLobbySpace, SystemSpace } from "@/lib/capabilities";
import { useCapabilities } from "@/lib/features";
import { STATUS_POLL_FAST_MS, useAsync, useConfig, usePolling } from "@/lib/hooks";
import { loginOwnerOnly } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import { ExperienceSettings } from "./lobby/ExperienceSettingsCard";
import { BuilderAccess, MissingSpace } from "./lobby/LobbySystemCards";
import { LobbyAddress, LoginNoticeUnused, SpaceDescription } from "./lobby/SpaceIntro";

export function LobbyPage() {
  const { t } = useTranslation("lobby");
  const [params, setParams] = useSearchParams();
  const cfg = useConfig();
  const caps = useCapabilities();
  const { isOwner } = useTier();
  const noLobby = !caps.lobbyEnabled;
  const name = resolveLobbySpace(params.get("space"), caps);
  const [dirty, setDirty] = useState(false);
  const [nextSpace, setNextSpace] = useState<string | null>(null);
  const status = useAsync(() => api.status(name), [name], { coalesce: true });
  const data = status.data;
  const missing = isNotFound(status.error);
  usePolling(status.reload, missing ? null : STATUS_POLL_FAST_MS);

  function selectSpace(space: string) {
    if (space === name) return;
    if (dirty) setNextSpace(space);
    else setParams({ space }, { replace: true });
  }

  const links = [
    { icon: Map, title: "map_title", hint: name === "login" ? "login_map_hint" : "lobby_map_hint", to: `/servers/${name}/files?path=` },
    { icon: Package, title: "plugins_title", hint: "plugins_hint", to: `/servers/${name}/files?path=plugins` },
    { icon: FolderOpen, title: "files_title", hint: "files_hint", to: `/servers/${name}/files?path=` },
    { icon: Terminal, title: "console_title", hint: name === "login" ? "login_console_hint" : "console_hint", to: `/servers/${name}` },
    { icon: Shield, title: "backups_title", hint: "backups_hint", to: `/servers/${name}/backups` },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t(noLobby ? "title_no_lobby" : "title")}
        subtitle={t(noLobby ? "subtitle_no_lobby" : "subtitle")}
        tabs={
          noLobby ? undefined : (
            <PageTabs
              label={t("space_label")}
              idPrefix="lobby-space"
              value={name}
              onChange={selectSpace}
              tabs={[
                { key: "login", icon: BookOpen, label: t("login") },
                { key: "lobby", icon: DoorOpen, label: t("lobby") },
              ]}
            />
          )
        }
      />
      <Card>
        <CardContent className="flex flex-wrap items-start justify-between gap-4">
          <div className="flex min-w-0 gap-3">
            <Globe className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
            <div className="space-y-1">
              <p className="text-sm font-medium">
                {t("connection_version", { version: cfg?.gameVersion ?? t("unknown_version") })}
              </p>
              <LobbyAddress />
              <p className="max-w-2xl text-xs text-muted-foreground">{t("version_hint")}</p>
            </div>
          </div>
          {caps.customImages && (
            <Link
              to="/admin/images"
              className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
            >
              {t("images_link")}
              <ChevronRight className="h-3.5 w-3.5" />
            </Link>
          )}
        </CardContent>
      </Card>
      <div
        role={noLobby ? undefined : "tabpanel"}
        id={`lobby-space-panel-${name}`}
        aria-labelledby={noLobby ? undefined : `lobby-space-tab-${name}`}
        className="space-y-6"
      >
        <SpaceDescription name={name} />
        {missing ? (
          <MissingSpace name={name} onCreated={status.reload} />
        ) : (
          <>
            {status.error != null && <ErrorState error={status.error} onRetry={status.reload} />}
            <Card className="flex flex-wrap items-center justify-between gap-3 p-5">
              <div className="min-w-0 space-y-2">
                <div className="flex flex-wrap items-center gap-3">
                  <h2 className="text-sm font-semibold">{data?.displayName || t(name)}</h2>
                  {data && <PhaseBadge phase={shownPhase(data)} />}
                  {!data && status.loading && (
                    <span role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      {t("common:loading")}
                    </span>
                  )}
                </div>
                <p className="break-all text-xs text-muted-foreground" title={data?.image}>
                  {data?.image ? <ImageLabel imageRef={data.image} /> : "\u00a0"}
                </p>
              </div>
              {data && (
                <PowerButton
                  name={name}
                  phase={data.phase}
                  desiredState={data.desiredState}
                  failed={startFailure(data) !== null}
                  playersOnline={data.playersOnline}
                  playerCountUnknown={data.playerCountUnknown}
                  stopsInSeconds={data.stopsInSeconds}
                  restartsInSeconds={data.restartsInSeconds}
                  diskFull={data.diskFull}
                  disk={data.disk}
                  onChanged={status.reload}
                />
              )}
            </Card>
            <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
              <div className="space-y-4">
                {name === SystemSpace.Login && <LoginNoticeUnused />}
                <ExperienceSettings key={name} name={name} server={data} onDirtyChange={setDirty} onChanged={status.reload} />
              </div>
              <div className="space-y-4">
                <Card className="overflow-hidden">
                  <CardHeader>
                    <CardTitle>{t("content_tools")}</CardTitle>
                    {loginOwnerOnly(name, isOwner) && (
                      <p className="text-xs leading-relaxed text-muted-foreground">{t("login_owner_only_tools")}</p>
                    )}
                  </CardHeader>
                  <CardContent className="divide-y divide-border/60 p-0">
                    {links.map(({ icon: Icon, title, hint, to }) => (
                      <Link key={title} to={to} className="group flex gap-3 p-4 transition-colors hover:bg-muted/40">
                        <Icon className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
                        <div className="min-w-0 flex-1">
                          <p className="flex items-center justify-between gap-2 text-sm font-medium">
                            {t(title)}
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
                          </p>
                          <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">{t(hint)}</p>
                        </div>
                      </Link>
                    ))}
                  </CardContent>
                </Card>
                {data && (
                  <EditServerDialog
                    serverName={name}
                    currentPhase={data.phase}
                    systemService
                    currentDisplayName={data.displayName}
                    currentPolicy={data.autostartPolicy}
                    currentImage={data.image}
                    currentMemory={data.memory}
                    currentStorage={data.storageSize}
                    currentCpu={data.cpu}
                    currentIdleStopSeconds={0}
                    currentExtraPorts={data.extraPorts}
                    currentExtraPortsPending={data.extraPortsPending}
                    onUpdated={status.reload}
                  />
                )}
                {name === "lobby" && <BuilderAccess ready={data?.ready ?? false} />}
              </div>
            </div>
          </>
        )}
      </div>
      <ConfirmDialog
        open={nextSpace !== null}
        onOpenChange={(open) => {
          if (!open) setNextSpace(null);
        }}
        title={t("discard_title")}
        description={t("discard_hint")}
        confirmLabel={t("discard")}
        onConfirm={async () => {
          if (nextSpace) {
            setParams({ space: nextSpace }, { replace: true });
            setDirty(false);
            setNextSpace(null);
          }
        }}
      />
    </div>
  );
}
