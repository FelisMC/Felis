import { useEffect, useState } from "react";
import { Globe2, KeyRound, Loader2, Save, SearchCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { useHostTask } from "@/components/HostTask";
import { api, type SetupState } from "@/lib/api";
import { DEFAULT_NAMESPACE } from "@/lib/config";
import { isJobFailed } from "@/lib/domain";
import { useAsyncAction, useStable } from "@/lib/hooks";
import { sameValue } from "@/lib/rebase";
import {
  ACCESS_MODES,
  adminHostAfterDomain,
  adminHostForMode,
  consoleHosts,
  consoleMove,
  consoleMovePath,
  domainConfirmKeys,
  newRootDomainValid,
  tunnelTokenValid,
  type AccessMode,
  type HostOverviewState,
} from "@/pages/admin/platform/hostConfig.utils";
import { SetupOptionCard } from "./SetupOptionCard";
import { SetupTaskMessage } from "./SetupTaskMessage";
import type { ReportDirty } from "./useStepLeave";

export function SetupAccessForm({
  overview,
  state,
  onGoToAuth,
  onDirty,
}: {
  overview: HostOverviewState;
  state: SetupState;
  onGoToAuth: () => void;
  onDirty: ReportDirty;
}) {
  const { t } = useTranslation(["auth", "admin"]);
  const navigate = useNavigate();
  const task = useHostTask(["connection-configure", "domain-set", "domain-check"], overview.reload);
  const reread = useAsyncAction();
  const host = {
    ...task,
    starting: task.starting || reread.busy,
    busy: task.busy || reread.busy,
    error: reread.message?.text ?? task.error,
  };
  const conn = useStable(overview.data?.connection);
  const locked = host.busy || !conn;
  const [mode, setMode] = useState<AccessMode>("local");
  const [panelHost, setPanelHost] = useState("");
  const [adminHost, setAdminHost] = useState("");
  const [hostsOpen, setHostsOpen] = useState(false);
  const [tunnelToken, setTunnelToken] = useState("");
  const [domain, setDomain] = useState("");
  const [confirm, setConfirm] = useState<"connection" | "domain" | null>(null);

  const changed =
    conn !== undefined &&
    (mode !== conn.mode || panelHost !== conn.panelHost || adminHost !== conn.adminHost || tunnelToken !== "");
  const failed = host.task && isJobFailed(host.task.state) ? host.task.request : null;
  const canApply = changed || (conn !== undefined && failed?.action === "connection-configure");

  useEffect(() => {
    if (!conn) return;
    setMode(conn.mode);
    setPanelHost(conn.panelHost);
    setAdminHost(conn.adminHost);
    if (conn.panelHost || conn.adminHost) setHostsOpen(true);
  }, [conn]);

  const dirty = changed || domain !== "";
  useEffect(() => {
    onDirty("access", dirty);
  }, [onDirty, dirty]);

  const rootDomain = overview.data?.rootDomain ?? "";
  const firstDomain = overview.data != null && rootDomain === "";
  const domainKeys = domainConfirmKeys(firstDomain);
  const hosts = consoleHosts(rootDomain, mode, panelHost, adminHost, conn);
  const { panel: effectivePanel, admin: effectiveAdmin, panelIssue, adminIssue } = hosts;
  const cloudflareValid = mode !== "cloudflare" || tunnelTokenValid(tunnelToken);
  const domainValid = newRootDomainValid(domain, rootDomain, failed?.action === "domain-set" && failed.params?.domain === domain);
  const domainAdmin = domainValid ? adminHostAfterDomain(rootDomain, conn?.adminHost ?? "", domain) : "";
  const currentMode = conn?.mode ?? mode;
  const move =
    confirm === "domain"
      ? consoleMove(domainAdmin, currentMode, currentMode, conn?.panelPort, domain)
      : consoleMove(effectiveAdmin, currentMode, mode, conn?.panelPort, rootDomain);
  // Mirrors the server's console-move check: passkeys stop working when the address changes.
  const emailSignsIn = state.email_verified && state.mail_available;
  const canSignInElsewhere = Boolean(state.has_totp || state.has_password || emailSignsIn);

  function chooseMode(next: AccessMode) {
    setMode(next);
    if (conn) setAdminHost(adminHostForMode(rootDomain, conn, next, adminHost));
    if (next !== "local") setHostsOpen(true);
  }

  // A task that moves the admin console strands this wizard, so the hand-off page takes over.
  function followMove(taskId: string) {
    if (move) navigate(consoleMovePath(move.address, "setup", taskId), { replace: true, state: { closesAddress: move.closesAddress } });
  }

  /** upToDate rereads the settings and reports whether they are still the ones this form was filled with. */
  async function upToDate() {
    const latest = await reread.run(api.hostOverview);
    if (!latest) return false;
    if (sameValue([latest.connection, latest.rootDomain], [conn, rootDomain])) return true;
    overview.reload();
    reread.setMessage({ kind: "error", text: t("admin:host_settings_changed") });
    return false;
  }

  async function changeDomain() {
    const created = await host.start({ action: "domain-set", params: { domain }, confirmMaintenance: true });
    if (!created) return;
    setDomain("");
    followMove(created.id);
  }

  async function applyConnection() {
    const params = { mode, panelHost, adminHost };
    const secrets = mode === "cloudflare" && tunnelToken ? { tunnelToken } : undefined;
    const created = await host.start({ action: "connection-configure", params, secrets, confirmMaintenance: true });
    if (created) {
      setTunnelToken("");
      followMove(created.id);
    }
  }

  return (
    <div className="space-y-4">
      <Callout tone="info">{t("auth:setup_access_ip_only")}</Callout>

      {!canSignInElsewhere && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-muted/40 px-3 py-2.5">
          <p className="min-w-0 flex-1 text-xs leading-relaxed text-muted-foreground">{t("auth:setup_access_sign_in_first")}</p>
          <Button type="button" variant="outline" size="sm" onClick={onGoToAuth}>
            <KeyRound />
            {t("auth:setup_wizard_jump_auth")}
          </Button>
        </div>
      )}

      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-medium text-foreground">{t("auth:setup_access_mode_section")}</h3>
          {conn?.mode && conn.mode !== mode && (
            <Badge variant="muted">{t("auth:setup_access_current", { mode: t(`admin:access_mode_${conn.mode}`) })}</Badge>
          )}
        </div>
        <div role="radiogroup" aria-label={t("admin:access_mode")} className="grid gap-3 md:grid-cols-3">
          {ACCESS_MODES.map((opt) => (
            <SetupOptionCard
              key={opt}
              active={conn !== undefined && mode === opt}
              title={t(`admin:access_mode_${opt}`)}
              description={t(`auth:setup_access_${opt}_desc`)}
              disabled={locked}
              onSelect={() => chooseMode(opt)}
            />
          ))}
        </div>
        {(mode !== "local" || currentMode !== "local") && (
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t(`admin:access_mode_${mode}_hint`, { namespace: overview.data?.namespace ?? DEFAULT_NAMESPACE })}
          </p>
        )}
        {mode === "cloudflare" && (
          <div className="space-y-1.5">
            <Label htmlFor="access-tunnel-token">{t("admin:access_tunnel_token")}</Label>
            <Input
              id="access-tunnel-token"
              type="password"
              value={tunnelToken}
              autoComplete="off"
              disabled={locked}
              onChange={(e) => setTunnelToken(e.target.value.trim())}
              placeholder="eyJhIjoi..."
              className="font-mono text-xs"
            />
            <p className="text-xs text-muted-foreground">{t("admin:access_tunnel_token_hint")}</p>
            <Callout className="gap-0.5 px-3 py-2">
              <p className="font-medium text-foreground">{t("admin:access_cloudflare_access_title")}</p>
              <p>{t("admin:access_cloudflare_access_hint", { host: adminHost || "op.console.example.com" })}</p>
            </Callout>
          </div>
        )}

        <details open={hostsOpen} onToggle={(e) => setHostsOpen(e.currentTarget.open)} className="group open:space-y-2.5">
          <DisclosureSummary size="sm">{t("auth:setup_access_hosts_section")}</DisclosureSummary>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("auth:setup_access_hosts_policy")}</p>
          {mode === "cloudflare" && (
            <p className="text-xs leading-relaxed text-muted-foreground">{t("admin:access_tunnel_hosts_hint")}</p>
          )}
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="setup-access-panel-host">{t("admin:access_panel_host")}</Label>
              <Input
                id="setup-access-panel-host"
                value={panelHost}
                disabled={locked}
                onChange={(e) => setPanelHost(e.target.value.trim().toLowerCase())}
                placeholder="console.example.com"
                aria-invalid={panelIssue ? true : undefined}
                aria-describedby={panelIssue ? "setup-access-panel-host-issue" : undefined}
              />
              {panelIssue && (
                <p id="setup-access-panel-host-issue" className="text-xs text-destructive">
                  {t(`admin:${panelIssue}`)}
                </p>
              )}
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-access-admin-host">{t("admin:access_admin_host")}</Label>
              <Input
                id="setup-access-admin-host"
                value={adminHost}
                disabled={locked}
                onChange={(e) => setAdminHost(e.target.value.trim().toLowerCase())}
                placeholder="op.console.example.com"
                aria-invalid={adminIssue ? true : undefined}
                aria-describedby={adminIssue ? "setup-access-admin-host-issue" : undefined}
              />
              {adminIssue && (
                <p id="setup-access-admin-host-issue" className="text-xs text-destructive">
                  {t(`admin:${adminIssue}`, { panel: effectivePanel })}
                </p>
              )}
            </div>
          </div>
        </details>

        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="text-xs text-muted-foreground">{t("auth:setup_access_restart_note")}</p>
          <Button
            size="sm"
            disabled={!host.available || host.busy || !canApply || !hosts.valid || !cloudflareValid}
            onClick={() => setConfirm("connection")}
          >
            {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
            {t("admin:access_apply")}
          </Button>
        </div>
      </section>

      <section className="space-y-2.5 border-t border-border/70 pt-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="space-y-0.5">
            <h3 className="text-sm font-medium text-foreground">{t("admin:domain_title")}</h3>
            <p className="text-xs text-muted-foreground">{t("admin:domain_hint")}</p>
          </div>
          {rootDomain && <Badge variant="muted">{rootDomain}</Badge>}
        </div>
        <div className="flex flex-wrap items-end gap-2.5">
          <div className="min-w-56 flex-1 space-y-1.5">
            <Label htmlFor="setup-domain-new">{t(firstDomain ? "admin:domain_root" : "admin:domain_new")}</Label>
            <Input
              id="setup-domain-new"
              value={domain}
              disabled={host.busy}
              onChange={(e) => setDomain(e.target.value.trim().toLowerCase())}
              placeholder="example.com"
              aria-invalid={domain !== "" && !domainValid ? true : undefined}
            />
          </div>
          {rootDomain && (
            <Button
              variant="outline"
              size="sm"
              disabled={!host.available || host.busy}
              onClick={() => {
                reread.clear();
                void host.start({ action: "domain-check", confirmMaintenance: false });
              }}
            >
              <SearchCheck />
              {t("admin:domain_check")}
            </Button>
          )}
          <Button
            variant={firstDomain ? "default" : "destructive"}
            size="sm"
            disabled={!host.available || host.busy || !domainValid}
            onClick={() => setConfirm("domain")}
          >
            <Globe2 />
            {t(domainKeys.action)}
          </Button>
        </div>
        {domain !== "" && !domainValid && (
          <p className="text-xs text-destructive">
            {t(domain === rootDomain ? "admin:domain_same_error" : "admin:domain_invalid_error")}
          </p>
        )}
      </section>

      <SetupTaskMessage host={host} />

      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title={t(confirm === "domain" ? domainKeys.title : "admin:access_confirm_title")}
        description={[
          confirm === "domain" ? t(domainKeys.body, { domain }) : t("admin:access_confirm"),
          move && t("admin:console_move_note", { host: move.address }),
          move && t("auth:setup_access_move_note", { name: state.username }),
          move?.opensPort && t("admin:console_move_port", { port: move.opensPort }),
        ]
          .filter(Boolean)
          .join(" ")}
        confirmLabel={t(confirm === "domain" ? domainKeys.action : "admin:access_apply")}
        onConfirm={async () => {
          if (await upToDate()) await (confirm === "domain" ? changeDomain() : applyConnection());
        }}
      />
    </div>
  );
}
