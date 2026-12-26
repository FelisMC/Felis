import { Activity, Archive, CloudUpload, PackageCheck, RefreshCw, Stethoscope } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import { useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { PageTabs } from "@/components/PageTabs";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { RefreshContext, useAsync, usePageRefresh } from "@/lib/hooks";
import { DBBackupCard } from "./DBBackupCard";
import { UpdateReportCard } from "./UpdateReportCard";
import { DatabaseBundlesCard } from "./maintenance/DatabaseBundlesCard";
import { AuditExportCard, DoctorCard, SupportBundleCard } from "./maintenance/DiagnosticsCards";
import { HostStatusCard } from "./maintenance/HostStatusCard";
import { OffsiteCard, RestoreHostCard } from "./maintenance/OffsiteCard";
import { UpdateWindowSection } from "./maintenance/UpdateWindowSection";
import { WorldBackupCard } from "./maintenance/WorldBackupCard";
import { overviewErrorText } from "./platform/hostConfig.utils";

const tabs = [
  { key: "status", icon: Activity },
  { key: "backups", icon: Archive },
  { key: "offsite", icon: CloudUpload },
  { key: "diagnostics", icon: Stethoscope },
  { key: "updates", icon: PackageCheck },
] as const;
type Tab = (typeof tabs)[number]["key"];

// Keep maintenance tabs mounted so navigation preserves drafts; page refresh reloads every card.
export function UpdatesPage() {
  const { t } = useTranslation("admin");
  const [params, setParams] = useSearchParams();
  const requested = params.get("tab");
  const cards = usePageRefresh();
  const overview = useAsync(api.hostOverview, [], { coalesce: true });
  const overviewError = overviewErrorText(overview);
  function reloadAll() {
    overview.reload();
    cards.refresh();
  }
  const db = useHostTask(["db-backup", "db-verify", "db-delete", "db-restore"], reloadAll);
  const { supports } = db;
  const cluster = !overview.data || overview.data.host === "kubernetes";
  const shown = tabs.filter(
    ({ key }) => (key !== "offsite" || supports("offsite-sync")) && (key !== "diagnostics" || supports("doctor")),
  );
  const tab: Tab = shown.some((x) => x.key === requested) ? (requested as Tab) : "status";
  return (
    <RefreshContext.Provider value={cards.scope}>
      <div className="flex flex-col gap-6">
        <PageHeader
          title={t("updates_title")}
          subtitle={t("updates_subtitle")}
          actions={
            <Button
              variant="outline"
              size="sm"
              disabled={overview.loading && !overview.data}
              title={cards.dirty ? t("platform_reload_unsaved") : undefined}
              onClick={reloadAll}
            >
              <RefreshCw />
              {t("platform_reload")}
            </Button>
          }
          tabs={
            <PageTabs
              label={t("maintenance_tabs")}
              idPrefix="maintenance"
              value={tab}
              tabs={shown.map(({ key, icon }) => ({ key, icon, label: t(`maintenance_tab_${key}`) }))}
              onChange={(key) => setParams((p) => { p.set("tab", key); return p; }, { replace: true })}
            />
          }
        />
        {overviewError && tab !== "status" && <MessageLine kind="error" message={overviewError} />}
        <div role="tabpanel" id="maintenance-panel-status" aria-labelledby="maintenance-tab-status" hidden={tab !== "status"} className="space-y-6">
          <HostStatusCard overview={overview} />
        </div>
        <div role="tabpanel" id="maintenance-panel-backups" aria-labelledby="maintenance-tab-backups" hidden={tab !== "backups"} className="space-y-6">
          <DBBackupCard
            offsite={overview.data?.offsite.configured}
            backupBusy={db.busy}
            cluster={cluster}
            namespace={overview.data?.namespace}
            onBackup={db.available ? () => void db.start({ action: "db-backup", confirmMaintenance: false }) : undefined}
          />
          {!db.unsupported && <DatabaseBundlesCard overview={overview} db={db} />}
          {supports("backup-now") && <WorldBackupCard />}
          <AuditExportCard />
        </div>
        {supports("offsite-sync") && (
          <div role="tabpanel" id="maintenance-panel-offsite" aria-labelledby="maintenance-tab-offsite" hidden={tab !== "offsite"} className="space-y-6">
            <OffsiteCard overview={overview} />
            <RestoreHostCard overview={overview} />
          </div>
        )}
        {supports("doctor") && (
          <div role="tabpanel" id="maintenance-panel-diagnostics" aria-labelledby="maintenance-tab-diagnostics" hidden={tab !== "diagnostics"} className="space-y-6">
            <DoctorCard />
            <SupportBundleCard />
          </div>
        )}
        <div role="tabpanel" id="maintenance-panel-updates" aria-labelledby="maintenance-tab-updates" hidden={tab !== "updates"} className="space-y-6">
          <UpdateReportCard cluster={cluster} namespace={overview.data?.namespace} />
          <UpdateWindowSection cluster={cluster} />
        </div>
      </div>
    </RefreshContext.Provider>
  );
}
