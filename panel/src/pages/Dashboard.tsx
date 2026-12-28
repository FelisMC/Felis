import { useMemo, useState } from "react";
import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { AdminConsoleNotice } from "@/components/AdminConsole";
import { CreateBlockedNote } from "@/components/create-server/CreateBlockedNote";
import { createBlock } from "@/components/create-server/createAccess.utils";
import { CreateServerDialog } from "@/components/CreateServerDialog";
import { Loading, ErrorState, RefreshError } from "@/components/States";
import { shownPhase } from "@/components/phase.utils";
import { PageHeader } from "@/components/PageHeader";
import { api } from "@/lib/api";
import { useCapabilities, useFeatures } from "@/lib/features";
import { AccessRoles } from "@/lib/domain";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { MyServerView } from "@/lib/types";
import { PlatformHealthBanner } from "@/components/PlatformHealthBanner";
import { FleetView } from "./dashboard/FleetOverview";
import { isClaimable, rowAccessRole } from "./servers/servers.utils";

const SERVERS_POLL_MS = 10_000;

export function Dashboard() {
  const cfg = useConfig();
  const caps = useCapabilities();
  const { identity, isAdmin, isOwner } = useTier();
  const { features } = useFeatures();
  const servers = useAsync<MyServerView[]>(
    () => (isAdmin ? api.fleet().then((fleet) => fleet.filter((s) => !s.system)) : api.myServers()),
    [isAdmin],
    { coalesce: true },
  );
  const link = useAsync(() => api.linkStatus(), []);
  const images = useAsync(() => (isAdmin && features.customImages ? api.listImages() : Promise.resolve([])), [isAdmin, features.customImages]);
  // Keeps the onboarding card and its dialog mounted while a create or upload is under way.
  const [creating, setCreating] = useState(false);
  const mine = useMemo(() => servers.data?.filter((s) => rowAccessRole(s, isAdmin) !== AccessRoles.None), [servers.data, isAdmin]);
  const shouldCheckQuota = !isAdmin && features.mode !== "team" && (creating || mine?.length === 0);
  const quota = useAsync(() => (shouldCheckQuota ? api.myServerQuota() : Promise.resolve(null)), [shouldCheckQuota]);
  usePolling(() => {
    servers.reload();
    if (quota.error) quota.reload();
  }, SERVERS_POLL_MS);

  const { t } = useTranslation(["dashboard", "admin"]);

  const list = useMemo(
    () =>
      (mine ?? []).map((s) => ({
        ...s,
        phase: shownPhase({ phase: s.phase ?? "Unknown", desiredState: s.desiredState }),
      })),
    [mine],
  );
  const claimable = (servers.data ?? []).filter((s) => isClaimable(s) && rowAccessRole(s, isAdmin) === AccessRoles.None).length;

  const selfCreate = !isAdmin && quota.data?.canCreate ? quota.data : null;
  const showOnboarding = cfg != null && (creating || (list.length === 0 && (isAdmin || selfCreate !== null)));
  const onboarding = showOnboarding && cfg ? (
    <Card className="shrink-0">
      <CardContent className="flex flex-col items-start justify-between gap-3 py-4 sm:flex-row sm:items-center">
        <div className="min-w-0 space-y-1">
          <h2 className="text-sm font-semibold text-foreground">{t("empty_onboarding_title")}</h2>
          <p className="text-xs text-muted-foreground">{t("empty_onboarding_desc")}</p>
        </div>
        <CreateServerDialog
          cfg={cfg}
          self={quota.data ? { quota: quota.data } : undefined}
          triggerLabel={t("empty_onboarding_cta")}
          onOpenChange={setCreating}
          onOutcomeUnknown={() => {
            servers.reload();
            quota.reload();
          }}
        />
      </CardContent>
    </Card>
  ) : null;
  const blocked =
    isAdmin || identity?.admin_url || showOnboarding || list.length > 0 ? null : createBlock(caps.loaded, caps.isTeamMode, quota.data);
  const blockedCard = blocked && (
    <Card className="shrink-0">
      <CardContent className="py-4">
        <CreateBlockedNote block={blocked} quota={quota.data} />
      </CardContent>
    </Card>
  );

  return (
    <div className="flex flex-col gap-4 lg:flex-1">
      <PageHeader
        title={t("title")}
        subtitle={isOwner ? <PlatformHealthBanner inline /> : t("subtitle")}
        actions={
          <>
            {isOwner && (
              <Button variant="outline" size="sm" asChild>
                <Link to="/admin/updates">{t("admin:health_open")}</Link>
              </Button>
            )}
            <Button size="sm" variant={showOnboarding ? "outline" : "default"} asChild>
              <Link to="/servers">{t("go_to_servers_btn")}</Link>
            </Button>
          </>
        }
      />
      <AdminConsoleNotice />

      {(() => {
        if (servers.loading && !servers.data) {
          return <Loading />;
        }
        if (servers.error && !servers.data) {
          return <ErrorState error={servers.error} onRetry={servers.reload} />;
        }
        if (!cfg) {
          return <Loading />;
        }
        return (
          <>
            {servers.error && <RefreshError error={servers.error} />}
            {claimable > 0 && (
              <Link to="/servers" className="w-fit text-xs font-medium text-primary hover:underline">
                {t("claimable_more", { count: claimable })}
              </Link>
            )}
            <FleetView
              cfg={cfg}
              servers={list}
              link={link}
              images={images.error ? null : images.data}
              customImages={features.customImages}
              teamMode={features.mode === "team"}
              isAdmin={isAdmin}
              isOwner={isOwner}
              distributed={caps.isDistributed}
              onboarding={onboarding ?? blockedCard}
            />
          </>
        );
      })()}
    </div>
  );
}
