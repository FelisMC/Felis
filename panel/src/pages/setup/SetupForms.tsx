import { useEffect, useState } from "react";
import {
  Boxes,
  DoorOpen,
  Globe2,
  HardDrive,
  Loader2,
  RotateCcw,
  Save,
  SearchCheck,
  Send,
  Shield,
  Users,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { useHostTask } from "@/components/HostTask";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import { MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { api, humanizeError } from "@/lib/api";
import { normalizeFeaturesDraft } from "@/lib/capabilities";
import { useFeatures } from "@/lib/features";
import { useAsync } from "@/lib/hooks";
import type { HostOverview, MailSettings, MailSettingsRequest, PlatformFeaturesSettings } from "@/lib/types";
import { cn } from "@/lib/utils";

type OverviewQuery = ReturnType<typeof useAsync<HostOverview>>;
type AccessMode = "local" | "reverse-proxy" | "cloudflare";
type StorageMode = "local" | "s3";

const HOST_PATTERN = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,63}$/;
const BUCKET_PATTERN = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;
const S3_URL_PATTERN = /^https?:\/\/[^\s"'\\]+$/i;
const PORTS = [587, 465, 25, 2525] as const;
type Port = (typeof PORTS)[number];

function sharesPasskeyOrigin(panel: string, admin: string): boolean {
  if (!admin) return true;
  if (!panel) return false;
  return admin === panel || admin.endsWith(`.${panel}`);
}

export function SetupAccessForm({ overview }: { overview: OverviewQuery }) {
  const { t } = useTranslation(["auth", "admin"]);
  const host = useHostTask(["connection-configure", "domain-set", "domain-check"]);
  const conn = overview.data?.connection;
  const [mode, setMode] = useState<AccessMode>("local");
  const [panelHost, setPanelHost] = useState("");
  const [adminHost, setAdminHost] = useState("");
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
    setHydratedConn(true);
  }, [conn, hydratedConn, changed]);

  useEffect(() => {
    if (triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state)) {
      overview.reload();
    }
  }, [triggeredId, host.task?.id, host.task?.state, overview]);

  const fallbackPanel = overview.data?.rootDomain ? `console.${overview.data.rootDomain}` : "";
  const effectivePanel = panelHost || conn?.panelHost || fallbackPanel;
  const adminSharesPasskeys = sharesPasskeyOrigin(effectivePanel, adminHost);
  const adminHostRequired = mode !== "local";
  const adminHostValid = adminHost === "" ? !adminHostRequired : HOST_PATTERN.test(adminHost);
  const hostsValid = (panelHost === "" || HOST_PATTERN.test(panelHost)) && adminHostValid && adminSharesPasskeys;
  const cloudflareValid = mode !== "cloudflare" || tunnelToken.trim() !== "";
  const domainValid = domain !== "" && HOST_PATTERN.test(domain) && domain !== overview.data?.rootDomain;

  async function applyConnection() {
    const params: Record<string, string> = { mode };
    if (panelHost) params.panelHost = panelHost;
    if (adminHost) params.adminHost = adminHost;
    const secrets = mode === "cloudflare" && tunnelToken ? { tunnelToken } : undefined;
    const created = await host.start({ action: "connection-configure", params, secrets, confirmMaintenance: true });
    if (created) {
      setTriggeredId(created.id);
      setTunnelToken("");
    }
  }

  return (
    <div className="space-y-4">
      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-medium text-foreground">{t("auth:setup_access_mode_section")}</h3>
          {conn?.mode && <Badge variant="muted">{t(`admin:access_mode_${conn.mode}`)}</Badge>}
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
      </section>

      <section className="space-y-2.5 border-t border-border/70 pt-3.5">
        <div className="space-y-1">
          <h3 className="text-sm font-medium text-foreground">{t("auth:setup_access_hosts_section")}</h3>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("auth:setup_access_hosts_policy")}</p>
        </div>
        <div className="grid gap-4 md:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="setup-access-panel-host">{t("admin:access_panel_host")}</Label>
            <Input
              id="setup-access-panel-host"
              value={panelHost}
              disabled={host.busy}
              onChange={(e) => setPanelHost(e.target.value.trim().toLowerCase())}
              placeholder="console.example.com"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-access-admin-host">{t("admin:access_admin_host")}</Label>
            <Input
              id="setup-access-admin-host"
              value={adminHost}
              disabled={host.busy}
              onChange={(e) => setAdminHost(e.target.value.trim().toLowerCase())}
              placeholder="op.console.example.com"
              aria-invalid={!adminSharesPasskeys || undefined}
            />
            {!adminSharesPasskeys && (
              <p className="text-xs text-destructive">{t("admin:access_admin_host_passkeys", { panel: effectivePanel })}</p>
            )}
          </div>
          {mode === "cloudflare" && (
            <div className="space-y-1.5 md:col-span-2">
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
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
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
          {overview.data?.rootDomain && <Badge variant="muted">{overview.data.rootDomain}</Badge>}
        </div>
        <div className="flex flex-wrap items-end gap-2.5">
          <div className="min-w-56 flex-1 space-y-1.5">
            <Label htmlFor="setup-domain-new">{t("admin:domain_new")}</Label>
            <Input
              id="setup-domain-new"
              value={domain}
              disabled={host.busy}
              onChange={(e) => setDomain(e.target.value.trim().toLowerCase())}
              placeholder="example.com"
              aria-invalid={domain !== "" && !domainValid ? true : undefined}
            />
          </div>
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
          <Button
            variant="destructive"
            size="sm"
            disabled={!host.available || host.busy || !domainValid}
            onClick={() => setConfirm("domain")}
          >
            <Globe2 className="mr-1.5 h-3.5 w-3.5" />
            {t("admin:domain_set")}
          </Button>
        </div>
        {domain !== "" && !domainValid && (
          <p className="text-xs text-destructive">
            {domain === overview.data?.rootDomain ? t("admin:domain_same_error") : t("admin:domain_invalid_error")}
          </p>
        )}
      </section>

      {host.error && <MessageLine kind="error" message={host.error} />}
      {triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state) && (
        <MessageLine kind="success" message={t("admin:node_control_stage_complete")} />
      )}
      {triggeredId && host.task?.id === triggeredId && isJobFailed(host.task.state) && (
        <MessageLine kind="error" message={host.task.error || t("admin:node_control_state_failed")} />
      )}

      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title={t(confirm === "domain" ? "admin:domain_confirm_title" : "admin:access_confirm_title")}
        description={confirm === "domain" ? t("admin:domain_confirm", { domain }) : t("admin:access_confirm")}
        confirmLabel={t(confirm === "domain" ? "admin:domain_set" : "admin:access_apply")}
        onConfirm={async () => {
          if (confirm === "domain") {
            const created = await host.start({ action: "domain-set", params: { domain }, confirmMaintenance: true });
            if (created) setTriggeredId(created.id);
          } else {
            await applyConnection();
          }
        }}
      />
      {host.reauth.dialog}
    </div>
  );
}

export function SetupStorageForm({ overview }: { overview: OverviewQuery }) {
  const { t } = useTranslation(["auth", "admin"]);
  const host = useHostTask(["storage-configure"]);
  const current = overview.data?.storage;
  const [mode, setMode] = useState<StorageMode>("local");
  const [endpoint, setEndpoint] = useState("");
  const [bucket, setBucket] = useState("");
  const [region, setRegion] = useState("");
  const [accessKey, setAccessKey] = useState("");
  const [secretKey, setSecretKey] = useState("");
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [triggeredId, setTriggeredId] = useState<string | null>(null);

  const changed =
    current !== undefined &&
    (mode !== current.mode ||
      (mode === "s3" &&
        (endpoint.trim() !== (current.endpoint ?? "") ||
          bucket.trim() !== (current.bucket ?? "") ||
          region.trim() !== (current.region ?? "") ||
          accessKey.trim() !== "" ||
          secretKey.trim() !== "")));
  const [hydratedStorage, setHydratedStorage] = useState(false);

  useEffect(() => {
    if (!current || (hydratedStorage && changed)) return;
    setMode((current.mode as StorageMode) || "local");
    setEndpoint(current.endpoint ?? "");
    setBucket(current.bucket ?? "");
    setRegion(current.region ?? "");
    setHydratedStorage(true);
  }, [current, hydratedStorage, changed]);

  useEffect(() => {
    if (triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state)) {
      overview.reload();
    }
  }, [triggeredId, host.task?.id, host.task?.state, overview]);

  const endpointInvalid = mode === "s3" && endpoint.trim() !== "" && !S3_URL_PATTERN.test(endpoint.trim());
  const bucketInvalid = mode === "s3" && bucket.trim() !== "" && !BUCKET_PATTERN.test(bucket.trim());
  const s3Ready =
    mode === "local" ||
    (S3_URL_PATTERN.test(endpoint.trim()) &&
      BUCKET_PATTERN.test(bucket.trim()) &&
      accessKey.trim() !== "" &&
      secretKey.trim() !== "");

  async function applyStorage() {
    const params: Record<string, string> = { mode };
    let secrets: Record<string, string> | undefined;
    if (mode === "s3") {
      params.endpoint = endpoint.trim();
      params.bucket = bucket.trim();
      if (region.trim()) params.region = region.trim();
      secrets = { accessKey: accessKey.trim(), secretKey: secretKey.trim() };
    }
    const created = await host.start({ action: "storage-configure", params, secrets, confirmMaintenance: true });
    if (created) {
      setTriggeredId(created.id);
      setAccessKey("");
      setSecretKey("");
    }
  }

  return (
    <div className="space-y-5">
      <p className="rounded-md border border-border/80 bg-muted/25 px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
        {t("auth:setup_storage_policy_note")}
      </p>

      <div role="radiogroup" aria-label={t("admin:storage_title")} className="grid gap-3 md:grid-cols-2">
        {(["local", "s3"] as const).map((opt) => {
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
                "flex flex-col gap-1.5 rounded-lg border p-4 text-left transition-colors disabled:opacity-50",
                active ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
              )}
            >
              <span className="flex items-center gap-2 text-xs font-semibold text-foreground">
                <HardDrive className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t(`admin:storage_${opt}`)}
              </span>
              <span className="text-[11px] leading-relaxed text-muted-foreground">
                {t(`auth:setup_storage_${opt}_desc`)}
              </span>
            </button>
          );
        })}
      </div>

      {mode === "s3" && (
        <div className="grid gap-4 border-t border-border/70 pt-5 md:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-endpoint">{t("admin:offsite_endpoint")}</Label>
            <Input
              id="setup-storage-endpoint"
              value={endpoint}
              disabled={host.busy}
              aria-invalid={endpointInvalid || undefined}
              onChange={(e) => setEndpoint(e.target.value)}
              placeholder="https://s3.example.com"
            />
            {endpointInvalid && <p className="text-xs text-destructive">{t("admin:storage_endpoint_invalid")}</p>}
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-bucket">{t("admin:offsite_bucket")}</Label>
            <Input
              id="setup-storage-bucket"
              value={bucket}
              disabled={host.busy}
              aria-invalid={bucketInvalid || undefined}
              onChange={(e) => setBucket(e.target.value)}
              placeholder="felis-uploads"
            />
            {bucketInvalid && <p className="text-xs text-destructive">{t("admin:storage_bucket_invalid")}</p>}
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-region">{t("admin:offsite_region")}</Label>
            <Input
              id="setup-storage-region"
              value={region}
              disabled={host.busy}
              onChange={(e) => setRegion(e.target.value)}
              placeholder="us-east-1"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-ak">{t("admin:offsite_access_key")}</Label>
            <Input
              id="setup-storage-ak"
              value={accessKey}
              autoComplete="off"
              disabled={host.busy}
              onChange={(e) => setAccessKey(e.target.value)}
            />
          </div>
          <div className="space-y-1.5 md:col-span-2">
            <Label htmlFor="setup-storage-sk">{t("admin:offsite_secret_key")}</Label>
            <Input
              id="setup-storage-sk"
              type="password"
              value={secretKey}
              autoComplete="off"
              disabled={host.busy}
              onChange={(e) => setSecretKey(e.target.value)}
            />
          </div>
        </div>
      )}

      <div className="flex justify-end border-t border-border/70 pt-4">
        <Button size="sm" disabled={!host.available || host.busy || !changed || !s3Ready} onClick={() => setConfirmOpen(true)}>
          {host.starting ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Save className="mr-1.5 h-3.5 w-3.5" />}
          {t("admin:storage_apply")}
        </Button>
      </div>

      {host.error && <MessageLine kind="error" message={host.error} />}
      {triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state) && (
        <MessageLine kind="success" message={t("admin:node_control_stage_complete")} />
      )}
      {triggeredId && host.task?.id === triggeredId && isJobFailed(host.task.state) && (
        <MessageLine kind="error" message={host.task.error || t("admin:node_control_state_failed")} />
      )}

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t("admin:storage_confirm_title")}
        description={t("admin:storage_confirm")}
        confirmLabel={t("admin:storage_apply")}
        onConfirm={applyStorage}
      />
      {host.reauth.dialog}
    </div>
  );
}

const INITIAL_FEATURES: PlatformFeaturesSettings = {
  mode: "team",
  useLobby: false,
  lobbyAvailable: false,
  customImages: false,
  allowSubmissions: false,
  requireAccountLink: false,
  revision: "",
};

export function SetupModeForm() {
  const { t } = useTranslation(["auth", "admin"]);
  const { apply } = useFeatures();
  const query = useAsync(api.getFeatures, []);
  const reauth = useReauth();
  const [saved, setSaved] = useState<PlatformFeaturesSettings | null>(null);
  const [draft, setDraft] = useState<PlatformFeaturesSettings>(INITIAL_FEATURES);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState<{ kind: "success" | "error"; text: string } | null>(null);

  useEffect(() => {
    if (!query.data) return;
    setSaved(query.data);
    setDraft(query.data);
  }, [query.data]);

  const dirty =
    saved !== null &&
    (draft.mode !== saved.mode ||
      draft.useLobby !== saved.useLobby ||
      draft.customImages !== saved.customImages ||
      draft.allowSubmissions !== saved.allowSubmissions);
  const busy = query.loading || saving || !saved;

  function patch(update: Partial<PlatformFeaturesSettings>) {
    setDraft((prev) => normalizeFeaturesDraft({ ...prev, ...update }));
    setMessage(null);
  }

  async function save() {
    if (!saved || !dirty || busy) return;
    const normalized = normalizeFeaturesDraft(draft);
    setSaving(true);
    setMessage(null);
    try {
      const next = await reauth.guard(() =>
        api.setFeatures({
          mode: normalized.mode,
          useLobby: saved.lobbyAvailable ? normalized.useLobby : false,
          customImages: normalized.customImages,
          allowSubmissions: normalized.mode === "community" && normalized.customImages ? normalized.allowSubmissions : false,
          syncRequireAccountLink: normalized.mode !== saved.mode,
          revision: saved.revision,
        }),
      );
      setSaved(next);
      setDraft(next);
      apply(next);
      setMessage({ kind: "success", text: t("admin:features_saved") });
    } catch (err) {
      if (!isReauthCancelled(err)) setMessage({ kind: "error", text: humanizeError(err) });
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-5">
      {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
      <div role="radiogroup" aria-label={t("admin:features_title")} className="grid gap-3 md:grid-cols-2">
        {(
          [
            { value: "team" as const, icon: Shield },
            { value: "community" as const, icon: Users },
          ] as const
        ).map(({ value, icon: Icon }) => {
          const active = draft.mode === value;
          return (
            <button
              key={value}
              type="button"
              role="radio"
              aria-checked={active}
              disabled={busy}
              onClick={() => patch({ mode: value })}
              className={cn(
                "flex flex-col gap-1.5 rounded-lg border p-4 text-left transition-colors disabled:opacity-50",
                active ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
              )}
            >
              <span className="flex items-center gap-2 text-xs font-semibold text-foreground">
                <Icon className="h-4 w-4 text-primary" aria-hidden="true" />
                {t(`admin:features_mode_${value}`)}
              </span>
              <span className="text-xs leading-relaxed text-muted-foreground">
                {t(`admin:features_mode_${value}_hint`)}
              </span>
            </button>
          );
        })}
      </div>

      <section className="space-y-2.5 border-t border-border/70 pt-3.5">
        <h3 className="text-sm font-medium text-foreground">{t("auth:setup_mode_components_section")}</h3>
        <div className="grid gap-3 md:grid-cols-2">
          <div className="flex items-start justify-between gap-3 rounded-lg border border-border p-3.5">
            <div className="space-y-1">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <DoorOpen className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t("admin:features_lobby_label")}
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {saved?.lobbyAvailable ? t("admin:features_lobby_hint") : t("admin:features_lobby_unavailable")}
              </p>
            </div>
            <Switch
              checked={saved?.lobbyAvailable ? draft.useLobby : false}
              disabled={busy || !saved?.lobbyAvailable}
              onCheckedChange={(checked) => patch({ useLobby: checked })}
              aria-label={t("admin:features_lobby_label")}
            />
          </div>

          <div className="flex items-start justify-between gap-3 rounded-lg border border-border p-3.5">
            <div className="space-y-1">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <Boxes className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t("admin:features_custom_images_label")}
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {t("admin:features_custom_images_hint")}
              </p>
            </div>
            <Switch
              checked={draft.customImages}
              disabled={busy}
              onCheckedChange={(checked) => patch({ customImages: checked })}
              aria-label={t("admin:features_custom_images_label")}
            />
          </div>
        </div>
      </section>

      {message && <MessageLine kind={message.kind} message={message.text} />}

      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
        <p className="text-xs text-muted-foreground">{t("auth:setup_mode_policy_note")}</p>
        <Button size="sm" disabled={busy || !dirty} onClick={() => void save()}>
          {saving ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Save className="mr-1.5 h-3.5 w-3.5" />}
          {t("admin:features_save")}
        </Button>
      </div>
      {reauth.dialog}
    </div>
  );
}

interface MailDraft {
  host: string;
  port: Port;
  from: string;
  username: string;
  password: string;
  requireTLS: boolean;
  maxPerHour: string;
}

function mailDraftOf(s: MailSettings): MailDraft {
  return {
    host: s.host,
    port: (PORTS as readonly number[]).includes(s.port) ? (s.port as Port) : 587,
    from: s.from,
    username: s.username,
    password: "",
    requireTLS: s.source === "none" ? true : s.require_tls,
    maxPerHour: String(s.max_per_hour),
  };
}

export function SetupMailForm({
  skipped,
  onSkipChange,
  onSaved,
}: {
  skipped: boolean;
  onSkipChange: (next: boolean) => void;
  onSaved?: () => void;
}) {
  const { t } = useTranslation(["auth", "admin"]);
  const query = useAsync(api.getMailSettings, []);
  const reauth = useReauth();
  const [saved, setSaved] = useState<MailSettings | null>(null);
  const [draft, setDraft] = useState<MailDraft | null>(null);
  const [busy, setBusy] = useState<"save" | "test" | "clear" | null>(null);
  const [confirmClear, setConfirmClear] = useState(false);
  const [message, setMessage] = useState<{ kind: "success" | "error"; text: string } | null>(null);

  useEffect(() => {
    if (!query.data) return;
    setSaved(query.data);
    setDraft(mailDraftOf(query.data));
  }, [query.data]);

  const cap = Number(draft?.maxPerHour);
  const valid =
    Boolean(draft) &&
    draft!.host.trim() !== "" &&
    /^[^\s@]+@[^\s@]+$/.test(draft!.from.trim()) &&
    /^\d+$/.test(draft!.maxPerHour) &&
    cap <= 100000;
  const dirty = saved !== null && draft !== null && JSON.stringify(draft) !== JSON.stringify(mailDraftOf(saved));
  const disabled = !draft || busy !== null;

  function setField<K extends keyof MailDraft>(key: K, value: MailDraft[K]) {
    setDraft((prev) => prev && { ...prev, [key]: value });
    setMessage(null);
  }

  function buildRequest(): MailSettingsRequest {
    const d = draft!;
    return {
      host: d.host.trim(),
      port: d.port,
      from: d.from.trim(),
      username: d.username.trim(),
      ...(d.password !== "" ? { password: d.password } : {}),
      require_tls: d.requireTLS,
      max_per_hour: cap,
      revision: saved?.revision ?? "",
    };
  }

  async function run(kind: "save" | "test" | "clear") {
    if (busy || !draft) return;
    setBusy(kind);
    setMessage(null);
    try {
      if (kind === "test") {
        const res = await reauth.guard(() => api.testMailSettings(buildRequest()));
        setMessage({ kind: "success", text: t("admin:mail_test_sent", { to: res.sent_to }) });
      } else {
        const next = await reauth.guard(() =>
          kind === "save" ? api.setMailSettings(buildRequest()) : api.clearMailSettings(),
        );
        setSaved(next);
        setDraft(mailDraftOf(next));
        setConfirmClear(false);
        onSaved?.();
        setMessage({ kind: "success", text: t(kind === "save" ? "admin:mail_saved" : "admin:mail_cleared") });
      }
    } catch (err) {
      if (!isReauthCancelled(err)) setMessage({ kind: "error", text: humanizeError(err) });
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="space-y-5">
      <div role="radiogroup" className="grid gap-3 md:grid-cols-2">
        <button
          type="button"
          role="radio"
          aria-checked={!skipped}
          onClick={() => onSkipChange(false)}
          className={cn(
            "flex flex-col gap-1 rounded-lg border p-3.5 text-left transition-colors",
            !skipped ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
          )}
        >
          <span className="text-xs font-semibold text-foreground">{t("auth:setup_mail_enable_label")}</span>
          <span className="text-[11px] leading-relaxed text-muted-foreground">{t("auth:setup_mail_enable_desc")}</span>
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={skipped}
          onClick={() => onSkipChange(true)}
          className={cn(
            "flex flex-col gap-1 rounded-lg border p-3.5 text-left transition-colors",
            skipped ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
          )}
        >
          <span className="text-xs font-semibold text-foreground">{t("auth:setup_mail_skip_label")}</span>
          <span className="text-[11px] leading-relaxed text-muted-foreground">{t("auth:setup_mail_skip_desc")}</span>
        </button>
      </div>

      {skipped ? (
        <p className="rounded-md border border-border/80 bg-muted/25 px-3.5 py-3 text-xs leading-relaxed text-muted-foreground">
          {t("auth:setup_mail_skipped_notice")}
        </p>
      ) : (
        <div className="space-y-4 border-t border-border/70 pt-5">
          {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-host">{t("admin:mail_host")}</Label>
              <Input
                id="setup-mail-host"
                value={draft?.host ?? ""}
                disabled={disabled}
                onChange={(e) => setField("host", e.target.value)}
                placeholder="smtp.example.com"
                autoComplete="off"
                spellCheck={false}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-port">{t("admin:mail_port")}</Label>
              <Select value={String(draft?.port ?? 587)} disabled={disabled} onValueChange={(v) => setField("port", Number(v) as Port)}>
                <SelectTrigger id="setup-mail-port">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {PORTS.map((port) => (
                    <SelectItem key={port} value={String(port)}>
                      {t(`admin:mail_port_${port}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-from">{t("admin:mail_from")}</Label>
              <Input
                id="setup-mail-from"
                type="email"
                value={draft?.from ?? ""}
                disabled={disabled}
                onChange={(e) => setField("from", e.target.value)}
                placeholder="noreply@example.com"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-user">{t("admin:mail_username")}</Label>
              <Input
                id="setup-mail-user"
                value={draft?.username ?? ""}
                disabled={disabled}
                onChange={(e) => setField("username", e.target.value)}
                autoComplete="off"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-password">{t("admin:mail_password")}</Label>
              <Input
                id="setup-mail-password"
                type="password"
                value={draft?.password ?? ""}
                disabled={disabled}
                onChange={(e) => setField("password", e.target.value)}
                placeholder={saved?.password_set ? t("admin:mail_password_kept") : ""}
                autoComplete="new-password"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-mail-cap">{t("admin:mail_cap")}</Label>
              <Input
                id="setup-mail-cap"
                inputMode="numeric"
                value={draft?.maxPerHour ?? "0"}
                disabled={disabled}
                onChange={(e) => setField("maxPerHour", e.target.value)}
              />
            </div>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg border border-border/80 px-3.5 py-2.5">
            <div className="space-y-0.5">
              <span className="text-xs font-medium text-foreground">{t("admin:mail_tls")}</span>
              <p className="text-[11px] text-muted-foreground">{t("admin:mail_tls_hint")}</p>
            </div>
            <Switch
              checked={draft?.requireTLS ?? true}
              disabled={disabled}
              onCheckedChange={(checked) => setField("requireTLS", checked)}
              aria-label={t("admin:mail_tls")}
            />
          </div>

          {message && <MessageLine kind={message.kind} message={message.text} />}

          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
            <p className="max-w-lg text-xs leading-relaxed text-muted-foreground">{t("auth:setup_mail_policy_note")}</p>
            <div className="flex flex-wrap items-center gap-2">
              {saved?.source === "panel" && (
                <Button type="button" variant="ghost" size="sm" disabled={disabled} onClick={() => setConfirmClear(true)}>
                  <RotateCcw className="mr-1.5 h-3.5 w-3.5" />
                  {t("admin:mail_clear")}
                </Button>
              )}
              <Button type="button" variant="outline" size="sm" disabled={disabled || !valid} onClick={() => void run("test")}>
                {busy === "test" ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Send className="mr-1.5 h-3.5 w-3.5" />}
                {t("admin:mail_test")}
              </Button>
              <Button type="button" size="sm" disabled={disabled || !valid || !dirty} onClick={() => void run("save")}>
                {busy === "save" ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Save className="mr-1.5 h-3.5 w-3.5" />}
                {t("admin:mail_save")}
              </Button>
            </div>
          </div>
        </div>
      )}
      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t("admin:mail_clear")}
        description={t("admin:mail_clear_confirm")}
        confirmLabel={t("admin:mail_clear")}
        onConfirm={() => run("clear")}
      />
      {reauth.dialog}
    </div>
  );
}
