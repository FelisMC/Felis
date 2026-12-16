import { useEffect, useState } from "react";
import { ChevronRight, Globe2, KeyRound, Loader2, Save, SearchCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskStatus, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import type { SetupState } from "@/lib/api";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import { cn } from "@/lib/utils";
import {
  adminHostAfterDomain,
  consoleMovePath,
  hostnameIssue,
  movesAdminConsole,
} from "@/pages/admin/platform/hostConfig.shared";
import { HOST_PATTERN, sharesPasskeyOrigin, type AccessMode, type OverviewQuery } from "./setupForms.utils";

export function SetupAccessForm({
  overview,
  state,
  onGoToAuth,
}: {
  overview: OverviewQuery;
  state: SetupState;
  onGoToAuth: () => void;
}) {
  const { t } = useTranslation(["auth", "admin"]);
  const navigate = useNavigate();
  const host = useHostTask(["connection-configure", "domain-set", "domain-check"]);
  const conn = overview.data?.connection;
  const [mode, setMode] = useState<AccessMode>("local");
  const [panelHost, setPanelHost] = useState("");
  const [adminHost, setAdminHost] = useState("");
  const [hostsOpen, setHostsOpen] = useState(false);
  const [tunnelToken, setTunnelToken] = useState("");
  const [domain, setDomain] = useState("");
  const [confirm, setConfirm] = useState<"connection" | "domain" | null>(null);
  const [triggeredId, setTriggeredId] = useState<string | null>(null);

  const changed =
    conn !== undefined &&
    (mode !== conn.mode || panelHost !== conn.panelHost || adminHost !== conn.adminHost || tunnelToken !== "");
  const [hydratedConn, setHydratedConn] = useState(false);

  useEffect(() => {
    if (!conn || (hydratedConn && changed)) return;
    setMode((conn.mode as AccessMode) || "local");
    setPanelHost(conn.panelHost);
    setAdminHost(conn.adminHost);
    if (conn.panelHost || conn.adminHost) setHostsOpen(true);
    setHydratedConn(true);
  }, [conn, hydratedConn, changed]);

  const triggered = triggeredId && host.task?.id === triggeredId ? host.task : null;
  const triggeredCheck = triggered?.request.action === "domain-check";
  const reloadOverview = overview.reload;
  const triggeredDone = triggered !== null && isJobSucceeded(triggered.state);
  useEffect(() => {
    if (triggeredDone) reloadOverview();
  }, [triggeredDone, reloadOverview]);

  const rootDomain = overview.data?.rootDomain ?? "";
  const firstDomain = overview.data != null && rootDomain === "";
  const domainKeys = firstDomain
    ? { title: "admin:domain_confirm_title_first", body: "admin:domain_confirm_first", action: "admin:domain_set_first" }
    : { title: "admin:domain_confirm_title", body: "admin:domain_confirm", action: "admin:domain_set" };
  const fallbackPanel = rootDomain ? `console.${rootDomain}` : "";
  const effectivePanel = panelHost || conn?.panelHost || fallbackPanel;
  const effectiveAdmin = adminHost || (rootDomain && `op.console.${rootDomain}`);
  const panelIssue = hostnameIssue(panelHost);
  const adminIssue =
    hostnameIssue(adminHost, mode !== "local" || (!rootDomain && panelHost !== "")) ??
    (sharesPasskeyOrigin(effectivePanel, adminHost) ? null : "access_admin_host_passkeys");
  const hostsValid = !panelIssue && !adminIssue;
  const cloudflareValid = mode !== "cloudflare" || tunnelToken.trim() !== "";
  const domainValid = domain !== "" && HOST_PATTERN.test(domain) && domain !== rootDomain;
  const domainAdmin = domainValid ? adminHostAfterDomain(rootDomain, conn?.adminHost ?? "", domain) : "";
  const confirmAdmin = confirm === "domain" ? domainAdmin : effectiveAdmin;
  const moveNote = movesAdminConsole(confirmAdmin) ? ` ${t("admin:console_move_note", { host: confirmAdmin })}` : "";
  // Mirrors the server's console-move check: passkeys stay behind when the address changes.
  const canSignInElsewhere = Boolean(state.has_totp || state.has_password || (state.email_verified && state.mail_available));

  // A task that moves the admin console strands this wizard, so the hand-off page takes over.
  function followMove(adminAfter: string, modeAfter: string, taskId: string) {
    if (movesAdminConsole(adminAfter)) navigate(consoleMovePath(adminAfter, modeAfter, "setup", taskId));
  }

  async function applyConnection() {
    const params: Record<string, string> = { mode };
    if (panelHost) params.panelHost = panelHost;
    if (adminHost) params.adminHost = adminHost;
    const secrets = mode === "cloudflare" && tunnelToken ? { tunnelToken } : undefined;
    const created = await host.start({ action: "connection-configure", params, secrets, confirmMaintenance: true });
    if (created) {
      setTriggeredId(created.id);
      setTunnelToken("");
      followMove(effectiveAdmin, mode, created.id);
    }
  }

  return (
    <div className="space-y-4">
      {!canSignInElsewhere && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-muted/40 px-3 py-2.5">
          <p className="min-w-0 flex-1 text-xs leading-relaxed text-muted-foreground">{t("auth:setup_access_sign_in_first")}</p>
          <Button type="button" variant="outline" size="sm" onClick={onGoToAuth}>
            <KeyRound className="mr-1.5 h-3.5 w-3.5" />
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
          {(["local", "reverse-proxy", "cloudflare"] as const).map((opt) => {
            const active = mode === opt;
            return (
              <button
                key={opt}
                type="button"
                role="radio"
                aria-checked={active}
                disabled={host.busy}
                onClick={() => setMode(opt)}
                className={cn(
                  "flex flex-col gap-1 rounded-lg border p-2.5 text-left transition-colors disabled:opacity-50",
                  active ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
                )}
              >
                <span className="text-xs font-semibold text-foreground">{t(`admin:access_mode_${opt}`)}</span>
                <span className="text-[11px] leading-relaxed text-muted-foreground">{t(`admin:access_mode_${opt}_hint`)}</span>
              </button>
            );
          })}
        </div>
        {mode === "cloudflare" && (
          <div className="space-y-1.5">
            <Label htmlFor="access-tunnel-token">{t("admin:access_tunnel_token")}</Label>
            <Input
              id="access-tunnel-token"
              type="password"
              value={tunnelToken}
              autoComplete="off"
              disabled={host.busy}
              onChange={(e) => setTunnelToken(e.target.value.trim())}
              placeholder="eyJhIjoi..."
              className="font-mono text-xs"
            />
            <p className="text-xs text-muted-foreground">{t("admin:access_tunnel_token_hint")}</p>
            <div className="mt-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs leading-relaxed text-muted-foreground">
              <p className="font-medium text-foreground">{t("admin:access_cloudflare_access_title")}</p>
              <p className="mt-0.5">
                {t("admin:access_cloudflare_access_hint", { host: adminHost || "op.console.example.com" })}
              </p>
            </div>
          </div>
        )}

        <details open={hostsOpen} onToggle={(e) => setHostsOpen(e.currentTarget.open)} className="group space-y-2.5">
          <summary className="flex cursor-pointer list-none items-center gap-1.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
            <ChevronRight className="h-3.5 w-3.5 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" />
            {t("auth:setup_access_hosts_section")}
          </summary>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("auth:setup_access_hosts_policy")}</p>
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="setup-access-panel-host">{t("admin:access_panel_host")}</Label>
              <Input
                id="setup-access-panel-host"
                value={panelHost}
                disabled={host.busy}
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
                disabled={host.busy}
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
            disabled={!host.available || host.busy || !changed || !hostsValid || !cloudflareValid}
            onClick={() => setConfirm("connection")}
          >
            {host.starting ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Save className="mr-1.5 h-3.5 w-3.5" />}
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
              onClick={async () => {
                const created = await host.start({ action: "domain-check", confirmMaintenance: false });
                if (created) setTriggeredId(created.id);
              }}
            >
              <SearchCheck className="mr-1.5 h-3.5 w-3.5" />
              {t("admin:domain_check")}
            </Button>
          )}
          <Button
            variant={firstDomain ? "default" : "destructive"}
            size="sm"
            disabled={!host.available || host.busy || !domainValid}
            onClick={() => setConfirm("domain")}
          >
            <Globe2 className="mr-1.5 h-3.5 w-3.5" />
            {t(domainKeys.action)}
          </Button>
        </div>
        {domain !== "" && !domainValid && (
          <p className="text-xs text-destructive">
            {domain === rootDomain ? t("admin:domain_same_error") : t("admin:domain_invalid_error")}
          </p>
        )}
      </section>

      {host.error && <MessageLine kind="error" message={host.error} />}
      {triggered && triggeredCheck && <HostTaskStatus task={triggered} />}
      {triggered && !triggeredCheck && isJobSucceeded(triggered.state) && (
        <MessageLine kind="success" message={t("admin:node_control_stage_complete")} />
      )}
      {triggered && !triggeredCheck && isJobFailed(triggered.state) && (
        <MessageLine kind="error" message={triggered.error || t("admin:node_control_state_failed")} />
      )}

      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title={t(confirm === "domain" ? domainKeys.title : "admin:access_confirm_title")}
        description={(confirm === "domain" ? t(domainKeys.body, { domain }) : t("admin:access_confirm")) + moveNote}
        confirmLabel={t(confirm === "domain" ? domainKeys.action : "admin:access_apply")}
        onConfirm={async () => {
          if (confirm === "domain") {
            const created = await host.start({ action: "domain-set", params: { domain }, confirmMaintenance: true });
            if (created) {
              setTriggeredId(created.id);
              followMove(domainAdmin, conn?.mode || mode, created.id);
            }
          } else {
            await applyConnection();
          }
        }}
      />
    </div>
  );
}
