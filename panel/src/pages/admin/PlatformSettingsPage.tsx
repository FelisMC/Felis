import { useSearchParams } from "react-router";
import { useRef, useState } from "react";
import { BellRing, Network, RefreshCw, Route, ShieldCheck, SlidersHorizontal } from "lucide-react";
import { PageTabs } from "@/components/PageTabs";
import { AccessCard } from "./platform/AccessCard";
import { overviewErrorText } from "./platform/hostConfig.utils";
import { ConvergeCard, CredentialsCard, ProxyCard } from "./platform/HostMaintenanceCards";
import { StorageCard } from "./platform/StorageCard";
import { PlayerBlacklistCard } from "./platform/PlayerBlacklistCard";
import { WakePolicyCard } from "./platform/WakePolicyCard";
import { useTranslation } from "react-i18next";
import { PlayerEntrySettings } from "@/components/PlayerEntrySettings";
import { PlatformModeCard } from "@/components/PlatformModeCard";
import { NodeControlPanel } from "@/components/NodeControlPanel";
import { DistributedNodes } from "@/components/DistributedNodes";
import { MailSettingsCard } from "@/components/MailSettingsCard";
import { RetentionCard } from "@/components/RetentionCard";
import { HeartbeatCard } from "@/components/HeartbeatCard";
import { FailoverPolicyCard } from "@/components/FailoverPolicyCard";
import { DefaultLanguageCard } from "@/components/DefaultLanguageCard";
import { BrandingCard } from "@/components/BrandingCard";
import { APITokenSettingsCard } from "@/components/APITokenSettingsCard";
import { PageHeader } from "@/components/PageHeader";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { useCapabilities } from "@/lib/features";
import { RefreshContext, useAsync, usePageRefresh } from "@/lib/hooks";
import type { NodeLifecycleAction } from "@/lib/types";

const platformTabs = [
  { key: "general", icon: SlidersHorizontal },
  { key: "entry", icon: Route },
  { key: "notices", icon: BellRing },
  { key: "access", icon: ShieldCheck },
  { key: "nodes", icon: Network },
] as const;
type PlatformTab = (typeof platformTabs)[number]["key"];

export function PlatformSettingsPage() {
  const { t } = useTranslation("admin");
  const caps = useCapabilities();
  const cards = usePageRefresh();
  const [params, setParams] = useSearchParams();
  const requested = params.get("tab");
  const tab: PlatformTab = platformTabs.find(({ key }) => key === requested)?.key ?? "general";
  const overview = useAsync(api.hostOverview, []);
  const overviewError = overviewErrorText(overview);
  const controlPanelRef = useRef<HTMLDivElement>(null);
  const [nodePreset, setNodePreset] = useState<{ action: NodeLifecycleAction; name?: string; seq: number } | null>(null);

  const openTab = (key: PlatformTab) =>
    setParams((current) => {
      current.set("tab", key);
      return current;
    }, { replace: true });

  const selectNodeAction = (action: NodeLifecycleAction, name?: string) => {
    setNodePreset((prev) => ({ action, name, seq: (prev?.seq ?? 0) + 1 }));
    controlPanelRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  };

  const panel = (key: PlatformTab) => ({
    role: "tabpanel",
    id: `platform-panel-${key}`,
    "aria-labelledby": `platform-tab-${key}`,
    hidden: tab !== key,
    className: "space-y-6",
  });

  return (
    <RefreshContext.Provider value={cards.scope}>
      <div className="flex flex-col gap-6">
        <PageHeader
          title={t("platform_title")}
          subtitle={t("platform_subtitle")}
          actions={
            <Button
              variant="outline"
              size="sm"
              title={cards.dirty ? t("platform_reload_unsaved") : undefined}
              onClick={() => {
                overview.reload();
                cards.refresh();
              }}
            >
              <RefreshCw />
              {t("platform_reload")}
            </Button>
          }
          tabs={
            <PageTabs
              label={t("platform_tabs")}
              idPrefix="platform"
              value={tab}
              tabs={platformTabs.map(({ key, icon }) => ({ key, icon, label: t(`platform_tab_${key}`) }))}
              onChange={openTab}
            />
          }
        />
        <div {...panel("general")}>
          <PlatformModeCard onApplied={cards.refresh} />
          <DefaultLanguageCard />
          <BrandingCard />
        </div>
        <div {...panel("entry")}>
          <PlayerEntrySettings onSaved={cards.refresh} onOpenGeneral={() => openTab("general")} />
          <WakePolicyCard />
          <PlayerBlacklistCard />
        </div>
        <div {...panel("notices")}>
          <MailSettingsCard />
          <HeartbeatCard />
          <RetentionCard />
        </div>
        <div {...panel("access")}>
          {overviewError && <MessageLine kind="error" message={overviewError} />}
          <AccessCard overview={overview} />
          <StorageCard overview={overview} />
          <CredentialsCard overview={overview} />
          <APITokenSettingsCard />
          <ProxyCard overview={overview} />
          <ConvergeCard />
        </div>
        <div {...panel("nodes")}>
          <DistributedNodes
            distributed={caps.distributed}
            controllerHA={caps.controllerHA}
            showModeHeader
            hostOverview={overview.data}
            onSelectAction={selectNodeAction}
          />
          <div ref={controlPanelRef}>
            <NodeControlPanel distributed={caps.distributed} controllerHA={caps.controllerHA} preset={nodePreset} />
          </div>
          {caps.isDistributed && <FailoverPolicyCard />}
        </div>
      </div>
    </RefreshContext.Provider>
  );
}
