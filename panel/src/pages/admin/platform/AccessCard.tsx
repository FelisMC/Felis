import { useEffect, useState } from "react";
import { Globe2, Loader2, Save, SearchCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskNotice, HostTaskStatus, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { useUnsavedGuard } from "@/lib/hooks";
import { Choice, DNS_NAME_RE, type HostOverviewState } from "./hostConfig.shared";

export function AccessCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["connection-configure", "domain-check", "domain-set"]);
  const current = overview.data?.connection;
  const [mode, setMode] = useState<"local" | "reverse-proxy" | "cloudflare">("local");
  const [panelHost, setPanelHost] = useState("");
  const [adminHost, setAdminHost] = useState("");
  const [tunnelToken, setTunnelToken] = useState("");
  const [domain, setDomain] = useState("");
  const [confirm, setConfirm] = useState<"connection" | "domain" | null>(null);

  useEffect(() => {
    if (current) {
      setMode(current.mode);
      setPanelHost(current.panelHost);
      setAdminHost(current.adminHost);
    }
  }, [current]);

  const changed =
    !!current &&
    (mode !== current.mode || panelHost !== current.panelHost || adminHost !== current.adminHost || mode === "cloudflare");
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
  const hostsValid =
    (!panelHost || DNS_NAME_RE.test(panelHost)) &&
    (mode === "local" || DNS_NAME_RE.test(adminHost)) &&
    adminSharesPasskeys;
  const cloudflareValid = mode !== "cloudflare" || (tunnelToken.length >= 20 && !/\s/.test(tunnelToken));
  const domainValid = DNS_NAME_RE.test(domain) && domain !== overview.data?.rootDomain;

  async function apply() {
    const params: Record<string, string> = { mode };
    if (panelHost) params.panelHost = panelHost;
    if (adminHost) params.adminHost = adminHost;
    const task = await host.start({
      action: "connection-configure",
      params,
      secrets: mode === "cloudflare" ? { tunnelToken } : undefined,
      confirmMaintenance: true,
    });
    if (task) setTunnelToken("");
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
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="access-admin-host">{t("access_admin_host")}</Label>
            <Input
              id="access-admin-host"
              value={adminHost}
              disabled={host.busy}
              onChange={(e) => setAdminHost(e.target.value.trim().toLowerCase())}
              placeholder="op.console.example.com"
              aria-invalid={!adminSharesPasskeys || undefined}
              aria-describedby={adminSharesPasskeys ? undefined : "access-admin-host-issue"}
            />
            {!adminSharesPasskeys && (
              <p id="access-admin-host-issue" className="text-xs leading-relaxed text-destructive">
                {t("access_admin_host_passkeys", { panel: effectivePanel })}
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
              <div className="mt-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs leading-relaxed text-muted-foreground">
                <p className="font-medium text-foreground">{t("access_cloudflare_access_title")}</p>
                <p className="mt-0.5">
                  {t("access_cloudflare_access_hint", { host: adminHost || "op.console.example.com" })}
                </p>
              </div>
            </div>
          )}
        </div>
        <Button
          disabled={!host.available || host.busy || !changed || !hostsValid || !cloudflareValid}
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
              <Label htmlFor="domain-new">{t("domain_new")}</Label>
              <Input
                id="domain-new"
                value={domain}
                disabled={host.busy}
                onChange={(e) => setDomain(e.target.value.trim().toLowerCase())}
                placeholder="example.com"
                aria-invalid={domain !== "" && !domainValid ? true : undefined}
              />
            </div>
            <Button
              variant="outline"
              disabled={!host.available || host.busy}
              onClick={() => void host.start({ action: "domain-check", confirmMaintenance: false })}
            >
              <SearchCheck />
              {t("domain_check")}
            </Button>
            <Button
              variant="destructive"
              disabled={!host.available || host.busy || !domainValid}
              onClick={() => setConfirm("domain")}
            >
              <Globe2 />
              {t("domain_set")}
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
        title={t(confirm === "domain" ? "domain_confirm_title" : "access_confirm_title")}
        description={confirm === "domain" ? t("domain_confirm", { domain }) : t("access_confirm")}
        confirmLabel={t(confirm === "domain" ? "domain_set" : "access_apply")}
        onConfirm={async () => {
          if (confirm === "domain") {
            await host.start({ action: "domain-set", params: { domain }, confirmMaintenance: true });
          } else {
            await apply();
          }
        }}
      />
      {host.reauth.dialog}
    </Card>
  );
}
