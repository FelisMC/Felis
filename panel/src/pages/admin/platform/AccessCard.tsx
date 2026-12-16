import { useEffect, useState } from "react";
import { Globe2, Loader2, Save, SearchCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskNotice, HostTaskStatus, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { useUnsavedGuard } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import {
  adminHostAfterDomain,
  Choice,
  consoleMovePath,
  DNS_NAME_RE,
  hostnameIssue,
  movesAdminConsole,
  type HostOverviewState,
} from "./hostConfig.shared";

const ACCESS_AUD_RE = /^[A-Za-z0-9_-]{8,256}$/;
const ACCESS_TEAM_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.cloudflareaccess\.com$/;
const PROXY_RE = /^[0-9A-Fa-f:.]+(\/\d{1,3})?$/;

const proxyEntries = (text: string) => text.split(/[\s,]+/).filter(Boolean);

export function AccessCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const navigate = useNavigate();
  const host = useHostTask(["connection-configure", "domain-check", "domain-set"]);
  const current = overview.data?.connection;
  const [mode, setMode] = useState<"local" | "reverse-proxy" | "cloudflare">("local");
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

  const proxyList = proxyEntries(proxies);
  const proxiesChanged = !!current && proxyList.join(",") !== current.trustedProxies.join(",");
  const changed =
    !!current &&
    (mode !== current.mode ||
      panelHost !== current.panelHost ||
      adminHost !== current.adminHost ||
      mode === "cloudflare" ||
      (mode === "reverse-proxy" && proxiesChanged));
  useUnsavedGuard(tunnelToken !== "");

  const rootDomain = overview.data?.rootDomain ?? "";
  const effectivePanel = panelHost || (rootDomain && `console.${rootDomain}`);
  const effectiveAdmin = adminHost || (rootDomain && `op.console.${rootDomain}`);
  // Passkeys are bound to the panel hostname, so the admin console must be that name or one under it.
  const adminSharesPasskeys =
    !effectivePanel ||
    !effectiveAdmin ||
    effectiveAdmin === effectivePanel ||
    effectiveAdmin.endsWith(`.${effectivePanel}`);
  const panelIssue = hostnameIssue(panelHost);
  const adminRequired = mode !== "local" || (!rootDomain && panelHost !== "");
  const adminIssue = hostnameIssue(adminHost, adminRequired) ?? (adminSharesPasskeys ? null : "access_admin_host_passkeys");
  const hostsValid = !panelIssue && !adminIssue;
  const accessApp =
    accessAud === "" && accessTeam === ""
      ? "off"
      : ACCESS_AUD_RE.test(accessAud) && ACCESS_TEAM_RE.test(accessTeam)
        ? "on"
        : "invalid";
  const cloudflareValid =
    mode !== "cloudflare" || (tunnelToken.length >= 20 && !/\s/.test(tunnelToken) && accessApp !== "invalid");
  const proxiesValid = proxyList.every((p) => PROXY_RE.test(p));
  const domainValid = DNS_NAME_RE.test(domain) && domain !== overview.data?.rootDomain;
  const domainAdmin = domainValid ? adminHostAfterDomain(rootDomain, current?.adminHost ?? "", domain) : "";
  const confirmAdmin = confirm === "domain" ? domainAdmin : effectiveAdmin;
  const moveNote = movesAdminConsole(confirmAdmin) ? ` ${t("console_move_note", { host: confirmAdmin })}` : "";
  const firstDomain = overview.data != null && rootDomain === "";
  const domainKeys = firstDomain
    ? { title: "domain_confirm_title_first", body: "domain_confirm_first", action: "domain_set_first" }
    : { title: "domain_confirm_title", body: "domain_confirm", action: "domain_set" };

  // A task that moves the admin console strands this page, so the hand-off page takes over.
  function followMove(adminAfter: string, modeAfter: string, taskId: string) {
    if (movesAdminConsole(adminAfter)) navigate(consoleMovePath(adminAfter, modeAfter, "platform", taskId));
  }

  async function apply() {
    const params: Record<string, string> = { mode };
    if (panelHost) params.panelHost = panelHost;
    if (adminHost) params.adminHost = adminHost;
    if (mode === "cloudflare") {
      params.accessAud = accessAud;
      params.accessTeamDomain = accessTeam;
    }
    if (mode === "reverse-proxy") params.trustedProxies = proxyList.join(",");
    const task = await host.start({
      action: "connection-configure",
      params,
      secrets: mode === "cloudflare" ? { tunnelToken } : undefined,
      confirmMaintenance: true,
    });
    if (task) {
      setTunnelToken("");
      followMove(effectiveAdmin, mode, task.id);
    }
  }

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center gap-3">
        <CardTitle className="flex items-center gap-2">
          <Globe2 className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("access_title")}
        </CardTitle>
        {current && <Badge variant="muted">{t(`access_mode_${current.mode}`)}</Badge>}
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("access_description")}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} />
        {overview.data && (
          <p className="text-sm">{t("access_root_domain", { domain: overview.data.rootDomain || "—" })}</p>
        )}
        <Choice
          value={mode}
          options={["local", "reverse-proxy", "cloudflare"] as const}
          onChange={setMode}
          disabled={host.busy}
          label={t("access_mode")}
          describe={(m) => t(`access_mode_${m}`)}
        />
        <p className="text-xs leading-relaxed text-muted-foreground">{t(`access_mode_${mode}_hint`)}</p>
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
            <div className="space-y-2 md:col-span-2">
              <Label htmlFor="access-tunnel-token">{t("access_tunnel_token")}</Label>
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
              <p className="text-xs leading-relaxed text-muted-foreground">{t("access_tunnel_token_hint")}</p>
            </div>
          )}
          {mode === "cloudflare" && (
            <>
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
              <Callout
                id="access-app-status"
                tone={accessApp === "on" ? "info" : accessApp === "off" ? "warning" : "destructive"}
                className="md:col-span-2"
              >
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
            !host.available || host.busy || !changed || !hostsValid || !cloudflareValid || (mode === "reverse-proxy" && !proxiesValid)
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
              <p className="text-xs leading-relaxed text-muted-foreground">{t("domain_hint")}</p>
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
                onClick={() => void host.start({ action: "domain-check", confirmMaintenance: false })}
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
              {t(domainKeys.action)}
            </Button>
          </div>
          {domain !== "" && !domainValid && (
            <p className="text-xs text-destructive">
              {domain === overview.data?.rootDomain ? t("domain_same_error") : t("domain_invalid_error")}
            </p>
          )}
        </section>
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title={t(confirm === "domain" ? domainKeys.title : "access_confirm_title")}
        description={(confirm === "domain" ? t(domainKeys.body, { domain }) : t("access_confirm")) + moveNote}
        confirmLabel={t(confirm === "domain" ? domainKeys.action : "access_apply")}
        onConfirm={async () => {
          if (confirm === "domain") {
            const task = await host.start({ action: "domain-set", params: { domain }, confirmMaintenance: true });
            if (task) followMove(domainAdmin, current?.mode ?? mode, task.id);
          } else {
            await apply();
          }
        }}
      />
    </Card>
  );
}
