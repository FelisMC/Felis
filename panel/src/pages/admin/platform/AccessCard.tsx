import { useEffect, useState } from "react";
import { Globe2, Loader2, Save, SearchCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { HostTaskCard, useHostTask } from "@/components/HostTask";
import { api } from "@/lib/api";
import { isJobFailed } from "@/lib/domain";
import { useAsyncAction, useStable, useUnsavedGuard } from "@/lib/hooks";
import { sameValue } from "@/lib/rebase";
import { cn } from "@/lib/utils";
import { AccessConfirmDialog } from "./AccessConfirmDialog";
import { AccessModeHint, DomainHint, DomainRecords, TunnelTokenField } from "./AccessHints";
import { Choice } from "./Choice";
import {
  accessAppState,
  ACCESS_MODES,
  adminHostAfterDomain,
  adminHostForMode,
  consoleHosts,
  consoleMove,
  consoleMovePath,
  newRootDomainValid,
  proxyEntries,
  PROXY_RE,
  tunnelTokenValid,
  type AccessAppState,
  type AccessMode,
  type HostOverviewState,
} from "./hostConfig.utils";
import { useKeptConnection } from "./useKeptConnection";

const ACCESS_APP_TONE: Record<AccessAppState, "info" | "warning" | "destructive"> = {
  on: "info",
  off: "warning",
  invalid: "destructive",
};

export function AccessCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const navigate = useNavigate();
  const task = useHostTask(["connection-configure", "domain-check", "domain-set"], overview.reload);
  const reread = useAsyncAction();
  const host = {
    ...task,
    starting: task.starting || reread.busy,
    busy: task.busy || reread.busy,
    error: reread.message?.text ?? task.error,
  };
  const current = useStable(overview.data?.connection);
  const [mode, setMode] = useState<AccessMode>("local");
  const [panelHost, setPanelHost] = useState("");
  const [adminHost, setAdminHost] = useState("");
  const [tunnelToken, setTunnelToken] = useState("");
  const [accessAud, setAccessAud] = useState("");
  const [accessTeam, setAccessTeam] = useState("");
  const [proxies, setProxies] = useState("");
  const [domain, setDomain] = useState("");
  const [confirm, setConfirm] = useState<"connection" | "domain" | null>(null);

  useEffect(() => {
    if (current) {
      setMode(current.mode);
      setPanelHost(current.panelHost);
      setAdminHost(current.adminHost);
      setAccessAud(current.accessAud);
      setAccessTeam(current.accessTeamDomain);
      setProxies(current.trustedProxies.join("\n"));
    }
  }, [current]);

  const kept = useKeptConnection(host.task);
  const loaded = !!current;
  useEffect(() => {
    if (!loaded || !kept) return;
    setMode(kept.mode as AccessMode);
    setPanelHost(kept.panelHost ?? "");
    setAdminHost(kept.adminHost ?? "");
    if (kept.mode === "cloudflare") {
      setAccessAud(kept.accessAud ?? "");
      setAccessTeam(kept.accessTeamDomain ?? "");
    }
    if (kept.mode === "reverse-proxy") setProxies(proxyEntries(kept.trustedProxies ?? "").join("\n"));
  }, [loaded, kept]);

  const proxyList = proxyEntries(proxies);
  const proxiesChanged = !!current && proxyList.join(",") !== current.trustedProxies.join(",");
  const failed = host.task && isJobFailed(host.task.state) ? host.task.request : null;
  const changed =
    !!current &&
    (failed?.action === "connection-configure" ||
      mode !== current.mode ||
      panelHost !== current.panelHost ||
      adminHost !== current.adminHost ||
      mode === "cloudflare" ||
      (mode === "reverse-proxy" && proxiesChanged));
  useUnsavedGuard(tunnelToken !== "");

  const rootDomain = overview.data?.rootDomain ?? "";
  const hosts = consoleHosts(rootDomain, mode, panelHost, adminHost, current);
  const { panel: effectivePanel, admin: effectiveAdmin, panelIssue, adminIssue } = hosts;
  const accessApp = accessAppState(accessAud, accessTeam);
  const cloudflareValid = mode !== "cloudflare" || (tunnelTokenValid(tunnelToken) && accessApp !== "invalid");
  const proxiesValid = proxyList.every((p) => PROXY_RE.test(p));
  const domainValid = newRootDomainValid(domain, rootDomain, failed?.action === "domain-set" && failed.params?.domain === domain);
  const domainAdmin = domainValid ? adminHostAfterDomain(rootDomain, current?.adminHost ?? "", domain) : "";
  const currentMode = current?.mode ?? mode;
  const move =
    confirm === "domain"
      ? consoleMove(domainAdmin, currentMode, currentMode, current?.panelPort, domain)
      : consoleMove(effectiveAdmin, currentMode, mode, current?.panelPort, rootDomain);
  const firstDomain = overview.data != null && rootDomain === "";

  function chooseMode(next: AccessMode) {
    setMode(next);
    if (current) setAdminHost(adminHostForMode(rootDomain, current, next, adminHost));
  }

  // A task that moves the admin console strands this page, so the hand-off page takes over.
  function followMove(taskId: string) {
    if (move) navigate(consoleMovePath(move.address, "platform", taskId), { replace: true, state: { closesAddress: move.closesAddress } });
  }

  /** upToDate rereads the settings and reports whether they are still the ones this form was filled with. */
  async function upToDate() {
    const latest = await reread.run(api.hostOverview);
    if (!latest) return false;
    if (sameValue([latest.connection, latest.rootDomain], [current, rootDomain])) return true;
    overview.reload();
    reread.setMessage({ kind: "error", text: t("host_settings_changed") });
    return false;
  }

  async function changeDomain(defaultServer: string) {
    const started = await host.start({ action: "domain-set", params: { domain, defaultServer }, confirmMaintenance: true });
    if (!started) return;
    setDomain("");
    followMove(started.id);
  }

  async function apply() {
    const params: Record<string, string> = { mode, panelHost, adminHost };
    if (mode === "cloudflare") {
      params.accessAud = accessAud;
      params.accessTeamDomain = accessTeam;
    }
    if (mode === "reverse-proxy") params.trustedProxies = proxyList.join(",");
    const started = await host.start({
      action: "connection-configure",
      params,
      secrets: mode === "cloudflare" ? { tunnelToken } : undefined,
      confirmMaintenance: true,
    });
    if (!started) return;
    setTunnelToken("");
    followMove(started.id);
  }

  return (
    <>
      <HostTaskCard
        icon={Globe2}
        title={t("access_title")}
        badge={current && <Badge variant="muted">{t(`access_mode_${current.mode}`)}</Badge>}
        description={t("access_description")}
        host={host}
      >
        {overview.data && (
          <p className="text-sm">{t("access_root_domain", { domain: overview.data.rootDomain || "—" })}</p>
        )}
        <Choice
          value={mode}
          options={ACCESS_MODES}
          onChange={chooseMode}
          disabled={host.busy}
          label={t("access_mode")}
          describe={(m) => t(`access_mode_${m}`)}
        />
        <AccessModeHint mode={mode} overview={overview.data} />
        <div className="grid gap-4 md:grid-cols-2">
          <div className="space-y-2">
            <Label htmlFor="access-panel-host">{t("access_panel_host")}</Label>
            <Input
              id="access-panel-host"
              value={panelHost}
              disabled={host.busy}
              onChange={(e) => setPanelHost(e.target.value.trim().toLowerCase())}
              placeholder="console.example.com"
              aria-invalid={panelIssue ? true : undefined}
              aria-describedby={panelIssue ? "access-panel-host-issue" : undefined}
            />
            {panelIssue && (
              <p id="access-panel-host-issue" className="text-xs leading-relaxed text-destructive">
                {t(panelIssue)}
              </p>
            )}
          </div>
          <div className="space-y-2">
            <Label htmlFor="access-admin-host">{t("access_admin_host")}</Label>
            <Input
              id="access-admin-host"
              value={adminHost}
              disabled={host.busy}
              onChange={(e) => setAdminHost(e.target.value.trim().toLowerCase())}
              placeholder="op.console.example.com"
              aria-invalid={adminIssue ? true : undefined}
              aria-describedby={adminIssue ? "access-admin-host-issue" : undefined}
            />
            {adminIssue && (
              <p id="access-admin-host-issue" className="text-xs leading-relaxed text-destructive">
                {t(adminIssue, { panel: effectivePanel })}
              </p>
            )}
          </div>
          {mode === "cloudflare" && (
            <>
              <p className="text-xs leading-relaxed text-muted-foreground md:col-span-2">{t("access_tunnel_hosts_hint")}</p>
              <TunnelTokenField
                value={tunnelToken}
                onChange={setTunnelToken}
                saved={current?.mode === "cloudflare"}
                notKept={kept?.mode === "cloudflare"}
                disabled={host.busy}
                className="md:col-span-2"
              />
              <div className="space-y-2">
                <Label htmlFor="access-app-aud">{t("access_app_aud")}</Label>
                <Input
                  id="access-app-aud"
                  value={accessAud}
                  autoComplete="off"
                  disabled={host.busy}
                  onChange={(e) => setAccessAud(e.target.value.trim())}
                  className="font-mono text-xs"
                  aria-invalid={accessApp === "invalid" || undefined}
                  aria-describedby="access-app-status"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="access-app-team">{t("access_app_team")}</Label>
                <Input
                  id="access-app-team"
                  value={accessTeam}
                  disabled={host.busy}
                  onChange={(e) => setAccessTeam(e.target.value.trim().toLowerCase())}
                  placeholder="your-team.cloudflareaccess.com"
                  aria-invalid={accessApp === "invalid" || undefined}
                  aria-describedby="access-app-status"
                />
              </div>
              <Callout id="access-app-status" tone={ACCESS_APP_TONE[accessApp]} className="md:col-span-2">
                <p className="font-medium">{t(`access_app_${accessApp}_title`)}</p>
                <p>{t(`access_app_${accessApp}_hint`, { host: effectiveAdmin || "op.console.example.com" })}</p>
              </Callout>
            </>
          )}
          {mode === "reverse-proxy" && (
            <div className="space-y-2 md:col-span-2">
              <Label htmlFor="access-trusted-proxies">{t("access_trusted_proxies")}</Label>
              <Textarea
                id="access-trusted-proxies"
                rows={3}
                value={proxies}
                disabled={host.busy}
                onChange={(e) => setProxies(e.target.value)}
                placeholder={"203.0.113.10\n2400:cb00::/32"}
                className="font-mono text-xs"
                aria-invalid={!proxiesValid || undefined}
                aria-describedby="access-trusted-proxies-hint"
              />
              <p
                id="access-trusted-proxies-hint"
                className={cn("text-xs leading-relaxed", proxiesValid ? "text-muted-foreground" : "text-destructive")}
              >
                {t(proxiesValid ? "access_trusted_proxies_hint" : "access_trusted_proxies_invalid")}
              </p>
            </div>
          )}
        </div>
        <Button
          disabled={
            !host.available || host.busy || !changed || !hosts.valid || !cloudflareValid || (mode === "reverse-proxy" && !proxiesValid)
          }
          onClick={() => setConfirm("connection")}
        >
          {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
          {t("access_apply")}
        </Button>

        <section aria-label={t("domain_title")} className="space-y-3 border-t border-border pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="space-y-0.5">
              <h3 className="text-sm font-semibold">{t("domain_title")}</h3>
              <DomainHint connection={current} />
            </div>
            {overview.data?.rootDomain && <Badge variant="muted">{overview.data.rootDomain}</Badge>}
          </div>
          <div className="flex flex-wrap items-end gap-3">
            <div className="min-w-56 flex-1 space-y-1.5">
              <Label htmlFor="domain-new">{t(firstDomain ? "domain_root" : "domain_new")}</Label>
              <Input
                id="domain-new"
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
                disabled={!host.available || host.busy}
                onClick={() => {
                  reread.clear();
                  void host.start({ action: "domain-check", confirmMaintenance: false });
                }}
              >
                <SearchCheck />
                {t("domain_check")}
              </Button>
            )}
            <Button
              variant={firstDomain ? "default" : "destructive"}
              disabled={!host.available || host.busy || !domainValid}
              onClick={() => setConfirm("domain")}
            >
              <Globe2 />
              {t(firstDomain ? "domain_set_first" : "domain_set")}
            </Button>
          </div>
          {domain !== "" && !domainValid && (
            <p className="text-xs text-destructive">
              {t(domain === rootDomain ? "domain_same_error" : "domain_invalid_error")}
            </p>
          )}
          {domainValid && current && <DomainRecords domain={domain} rootDomain={rootDomain} connection={current} mode={mode} />}
        </section>
      </HostTaskCard>
      <AccessConfirmDialog
        kind={confirm}
        onClose={() => setConfirm(null)}
        domain={domain}
        firstDomain={firstDomain}
        from={currentMode}
        to={mode}
        hostsUnchanged={hosts.unchanged}
        move={move}
        onConfirm={async (defaultServer) => {
          if (await upToDate()) await (confirm === "domain" ? changeDomain(defaultServer) : apply());
        }}
      />
    </>
  );
}
