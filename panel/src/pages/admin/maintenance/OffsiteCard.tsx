import { useEffect, useState } from "react";
import { AlertTriangle, CloudUpload, Eye, KeyRound, ListTree, Loader2, Play, Power, Save, ShieldCheck, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyField } from "@/components/CopyButton";
import { HostTaskCard, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { isJobSucceeded } from "@/lib/domain";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { AsyncState } from "@/lib/hooks";
import { useAsyncAction, usePolling, useUnsavedGuard } from "@/lib/hooks";
import { offsiteBadge } from "@/lib/offsite";
import { rebase, sameValue } from "@/lib/rebase";
import type { HostOverview, OffsiteStatus } from "@/lib/types";
import { BUCKET_RE, S3_ENDPOINT_RE } from "@/pages/admin/platform/hostConfig.utils";

const SYNC_POLL_MS = 10_000;

const blank = { endpoint: "", bucket: "", region: "", prefix: "", dbKeep: "", accessKey: "", secretKey: "", key: "" };

function storedForm(offsite: HostOverview["offsite"]): typeof blank {
  return {
    ...blank,
    endpoint: offsite.endpoint ?? "",
    bucket: offsite.bucket ?? "",
    region: offsite.region ?? "",
    prefix: offsite.prefix ?? "",
    dbKeep: offsite.dbKeep ? String(offsite.dbKeep) : "",
  };
}

const keepValid = (keep: string) => /^\d+$/.test(keep) && Number(keep) >= 1 && Number(keep) <= 1000;

/** fieldIssues gives the copy key of what is wrong with each filled field, and with a key whose counterpart is empty. */
function fieldIssues(form: typeof blank): Partial<Record<keyof typeof blank, string>> {
  const issues: Partial<Record<keyof typeof blank, string>> = {};
  if (form.endpoint && !S3_ENDPOINT_RE.test(form.endpoint)) issues.endpoint = "storage_endpoint_invalid";
  if (form.bucket && !BUCKET_RE.test(form.bucket)) issues.bucket = "storage_bucket_invalid";
  if (form.dbKeep && !keepValid(form.dbKeep)) issues.dbKeep = "offsite_db_keep_invalid";
  if (form.accessKey && !form.secretKey) issues.secretKey = "offsite_keys_both";
  if (form.secretKey && !form.accessKey) issues.accessKey = "offsite_keys_both";
  return issues;
}

function writerNoticeKey(displaced: boolean, writerKnown: boolean) {
  if (displaced) return "offsite_displaced";
  return writerKnown ? "offsite_standby" : "offsite_standby_unknown";
}

export function OffsiteCard({ overview }: { overview: AsyncState<HostOverview> }) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const task = useHostTask(
    ["offsite-sync", "offsite-list", "offsite-check-key", "offsite-take-over", "offsite-configure", "offsite-disable"],
    overview.reload,
  );
  const reread = useAsyncAction();
  const host = {
    ...task,
    starting: task.starting || reread.busy,
    busy: task.busy || reread.busy,
    error: reread.message?.text ?? task.error,
  };
  const offsite = overview.data?.offsite;
  const status = offsite?.status as OffsiteStatus | undefined;
  usePolling(overview.reload, offsite?.syncing ? SYNC_POLL_MS : null);
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState(blank);
  const [opened, setOpened] = useState(blank);
  const [key, setKey] = useState<string | null>(null);
  const [keyError, setKeyError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<"take-over" | "disable" | null>(null);
  useUnsavedGuard(editing && !task.running && (form.accessKey !== "" || form.secretKey !== "" || form.key !== ""));

  const finished = task.started && isJobSucceeded(task.started.state) ? task.started.request.action : null;
  useEffect(() => {
    if (finished !== "offsite-configure" && finished !== "offsite-disable") return;
    setEditing(false);
    setForm(blank);
    setKey(null);
  }, [finished]);

  const needsKeys = !offsite?.configured;
  const issues = fieldIssues(form);
  const valid = !!form.endpoint && !!form.bucket && (!needsKeys || !!form.accessKey) && Object.keys(issues).length === 0;
  function edit(current: HostOverview["offsite"]) {
    const stored = storedForm(current);
    setForm(stored);
    setOpened(stored);
    setEditing(true);
  }
  function stopEditing() {
    setEditing(false);
    setForm(blank);
    reread.clear();
  }
  async function save() {
    const latest = await reread.run(api.hostOverview);
    if (!latest) return;
    const stored = storedForm(latest.offsite);
    if (!sameValue(stored, opened)) {
      setForm(rebase(form, opened, stored));
      setOpened(stored);
      overview.reload();
      reread.setMessage({ kind: "error", text: t("host_settings_changed") });
      return;
    }
    const params: Record<string, string> = { endpoint: form.endpoint.trim(), bucket: form.bucket.trim() };
    if (form.region.trim()) params.region = form.region.trim();
    if (form.prefix.trim()) params.prefix = form.prefix.trim();
    if (form.dbKeep) params.dbKeep = form.dbKeep;
    const secrets: Record<string, string> = {};
    if (form.accessKey) secrets.accessKey = form.accessKey.trim();
    if (form.secretKey) secrets.secretKey = form.secretKey.trim();
    if (form.key) secrets.key = form.key.trim();
    await host.start({ action: "offsite-configure", params, secrets, confirmMaintenance: false });
  }
  async function reveal() {
    setKeyError(null);
    try {
      const answer = await api.revealOffsiteKey();
      setKey(answer.key);
    } catch (e) {
      setKeyError(humanizeError(e));
    }
  }
  const field = (name: keyof typeof blank, label: string, extra: { type?: string; placeholder?: string; hint?: string } = {}) => (
    <FormField id={`offsite-${name}`} label={label} hint={extra.hint} error={issues[name] && t(issues[name])}>
      <Input
        id={`offsite-${name}`}
        type={extra.type ?? "text"}
        value={form[name]}
        placeholder={extra.placeholder}
        autoComplete="off"
        spellCheck={false}
        disabled={host.busy}
        aria-invalid={!!issues[name] || undefined}
        onChange={(e) => setForm((f) => ({ ...f, [name]: e.target.value.trim() }))}
      />
    </FormField>
  );
  const badge = offsite && offsiteBadge(offsite);
  return (
    <>
      <HostTaskCard
        icon={CloudUpload}
        title={t("offsite_title")}
        badge={badge && <Badge variant={badge.variant}>{t(badge.key)}</Badge>}
        description={t("offsite_description")}
        host={host}
      >
        {offsite?.configured && !editing && (
          <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
            <div className="min-w-0">
              <dt className="text-[11px] font-medium text-muted-foreground">{t("offsite_bucket")}</dt>
              <dd className="truncate font-mono text-xs">{offsite.bucket}{offsite.prefix ? `/${offsite.prefix}` : ""}</dd>
            </div>
            <div className="min-w-0">
              <dt className="text-[11px] font-medium text-muted-foreground">{t("offsite_endpoint")}</dt>
              <dd className="truncate font-mono text-xs">{offsite.endpoint}</dd>
            </div>
            <div>
              <dt className="text-[11px] font-medium text-muted-foreground">{t("offsite_last_success")}</dt>
              <dd>
                {status?.last_success ? (
                  <span title={formatAbsolute(status.last_success, locale)}>{formatRelative(status.last_success, Date.now(), locale)}</span>
                ) : (
                  t("offsite_never")
                )}
              </dd>
            </div>
            <div>
              <dt className="text-[11px] font-medium text-muted-foreground">{t("offsite_last_attempt")}</dt>
              <dd>
                {status?.last_attempt ? (
                  <span title={formatAbsolute(status.last_attempt, locale)}>{formatRelative(status.last_attempt, Date.now(), locale)}</span>
                ) : (
                  "—"
                )}
              </dd>
            </div>
          </dl>
        )}
        {offsite?.configured && !editing && status?.last_error && status.last_attempt && (!status.last_success || status.last_attempt > status.last_success) && (
          <MessageLine kind="error" message={t("offsite_last_error", { error: status.last_error })} />
        )}
        {status?.key_mismatch && <MessageLine kind="error" message={t("offsite_key_mismatch")} />}
        {(status?.standby || status?.displaced) && (
          <div className="space-y-2 rounded-lg border border-amber-500/30 bg-amber-500/10 p-4 text-sm text-amber-900 dark:text-amber-200">
            <p className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              {t(writerNoticeKey(!!status.displaced, !!status.writer), { host: status.writer?.host })}
            </p>
            <Button size="sm" variant="outline" disabled={host.busy} onClick={() => setConfirm("take-over")}>{t("offsite_take_over")}</Button>
          </div>
        )}
        {offsite?.error && <MessageLine kind="error" message={offsite.error} />}
        {offsite && !offsite.configured && !editing && (
          <p className="rounded-md border border-dashed border-border p-4 text-sm text-muted-foreground">
            {t("offsite_not_configured")}
          </p>
        )}

        {editing ? (
          <section aria-label={t("offsite_configure")} className="space-y-4 rounded-lg border border-border p-4">
            <div className="grid gap-4 md:grid-cols-2">
              {field("endpoint", t("offsite_endpoint"), { placeholder: "https://s3.example.com" })}
              {field("bucket", t("offsite_bucket"), { placeholder: "felis-backup" })}
              {field("region", t("offsite_region"), { placeholder: "auto" })}
              {field("prefix", t("offsite_prefix"), { placeholder: "host-a/", hint: t("offsite_prefix_hint") })}
              {field("accessKey", t("offsite_access_key"), { hint: needsKeys ? undefined : t("offsite_keys_keep") })}
              {field("secretKey", t("offsite_secret_key"), { type: "password" })}
              {field("dbKeep", t("offsite_db_keep"), { type: "number", placeholder: "30" })}
              {field("key", t("offsite_seal_key"), { type: "password", hint: t(offsite?.keyKept ? "offsite_seal_key_change_hint" : "offsite_seal_key_hint") })}
            </div>
            <div className="flex flex-wrap gap-3">
              <Button disabled={!valid || host.busy} onClick={() => void save()}>{host.starting ? <Loader2 className="animate-spin" /> : <Save />}{t("offsite_save")}</Button>
              <Button variant="outline" disabled={host.busy} onClick={stopEditing}>{t("platform_discard")}</Button>
            </div>
          </section>
        ) : (
          <div className="flex flex-wrap gap-2">
            {offsite?.configured && <>
              <Button
                size="sm"
                disabled={host.busy}
                onClick={() => void host.start({ action: "offsite-sync", confirmMaintenance: false })}
              >
                <Play />
                {t("offsite_sync_now")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={host.busy}
                onClick={() => void host.start({ action: "offsite-check-key", confirmMaintenance: false })}
              >
                <ShieldCheck />
                {t("offsite_check_key")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={host.busy}
                onClick={() => void host.start({ action: "offsite-list", confirmMaintenance: false })}
              >
                <ListTree />
                {t("offsite_list")}
              </Button>
            </>}
            {offsite && (
              <Button size="sm" variant="outline" disabled={!host.available || host.busy} onClick={() => edit(offsite)}>
                <CloudUpload />
                {t(offsite.configured ? "offsite_change" : "offsite_configure")}
              </Button>
            )}
            {offsite?.configured && <Button size="sm" variant="outline" disabled={host.busy} onClick={() => setConfirm("disable")}><Power />{t("offsite_disable")}</Button>}
          </div>
        )}

        {offsite?.keyKept && (
          <section aria-label={t("offsite_key_title")} className="space-y-2 rounded-lg border border-border p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h3 className="flex items-center gap-2 text-sm font-semibold"><KeyRound className="h-4 w-4 text-primary" aria-hidden="true" />{t("offsite_key_title")}</h3>
              {key ? <Button size="sm" variant="outline" onClick={() => setKey(null)}><Undo2 />{t("offsite_key_hide")}</Button>
                : <Button size="sm" variant="outline" onClick={() => void reveal()}><Eye />{t("offsite_key_show")}</Button>}
            </div>
            {finished === "offsite-configure" && key === null ? (
              <p role="status" className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 p-4 text-sm text-amber-900 dark:text-amber-200">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                {t("offsite_key_save_now")}
              </p>
            ) : (
              <p className="text-xs leading-relaxed text-muted-foreground">{t("offsite_key_hint")}</p>
            )}
            {key && <CopyField text={key} label={t("offsite_key_copy")} />}
            {keyError && <MessageLine kind="error" message={keyError} />}
          </section>
        )}
      </HostTaskCard>
      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => { if (!open) setConfirm(null); }}
        title={t(confirm === "disable" ? "offsite_disable_title" : "offsite_take_over_title")}
        description={t(confirm === "disable" ? "offsite_disable_confirm" : "offsite_take_over_confirm")}
        confirmLabel={t(confirm === "disable" ? "offsite_disable" : "offsite_take_over")}
        onConfirm={async () => {
          await host.start({ action: confirm === "disable" ? "offsite-disable" : "offsite-take-over", confirmMaintenance: true });
        }}
      />
    </>
  );
}

// Restoring over existing servers requires overwrite confirmation.
export function RestoreHostCard({ overview }: { overview: AsyncState<HostOverview> }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["restore-host"]);
  const [bundle, setBundle] = useState("");
  const [takeOver, setTakeOver] = useState(true);
  const [force, setForce] = useState(false);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const word = t("restore_host_word");
  const validBundle = !bundle || /^felis-db-[0-9]{8}T[0-9]{6}Z-[a-z][a-z-]*\.tar$/.test(bundle);
  const configured = !!overview.data?.offsite.configured;
  return (
    <>
      <HostTaskCard icon={Undo2} title={t("restore_host_title")} description={t("restore_host_description")} host={host}>
        {!configured && overview.data && <p className="text-sm text-muted-foreground">{t("restore_host_needs_offsite")}</p>}
        <div className="grid gap-4 md:grid-cols-2">
          <FormField
            id="restore-bundle"
            label={t("restore_host_bundle")}
            hint={t("restore_host_bundle_hint")}
            error={validBundle ? null : t("restore_host_bundle_invalid")}
            className="md:col-span-2"
          >
            <Input
              id="restore-bundle"
              value={bundle}
              placeholder="felis-db-20261001T033000Z-offsite.tar"
              className="font-mono text-xs"
              disabled={host.busy}
              aria-invalid={!validBundle || undefined}
              onChange={(e) => setBundle(e.target.value.trim())}
            />
          </FormField>
        </div>
        <div className="flex items-start justify-between gap-4 rounded-lg border border-border p-4">
          <div className="space-y-1">
            <Label htmlFor="restore-take-over">{t("restore_host_take_over")}</Label>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("restore_host_take_over_hint")}</p>
          </div>
          <Switch id="restore-take-over" checked={takeOver} disabled={host.busy} onCheckedChange={setTakeOver} />
        </div>
        <div className="flex items-start justify-between gap-4 rounded-lg border border-destructive/30 p-4">
          <div className="space-y-1">
            <Label htmlFor="restore-force">{t("restore_host_force")}</Label>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("restore_host_force_hint")}</p>
          </div>
          <Switch id="restore-force" checked={force} disabled={host.busy} onCheckedChange={setForce} />
        </div>
        <Button variant="destructive" disabled={!configured || !validBundle || host.busy} onClick={() => { setTyped(""); setOpen(true); }}>
          {host.starting ? <Loader2 className="animate-spin" /> : <Undo2 />}{t("restore_host_start")}
        </Button>
      </HostTaskCard>
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title={t("restore_host_confirm_title")}
        description={t("restore_host_confirm")}
        confirmLabel={t("restore_host_start")}
        confirmDisabled={typed.trim() !== word}
        onConfirm={async () => {
          const params: Record<string, string> = { takeOver: String(takeOver), force: String(force) };
          if (bundle) params.bundle = bundle;
          await host.start({ action: "restore-host", params, confirmMaintenance: true });
        }}
      >
        <div className="space-y-2">
          <Label htmlFor="restore-host-confirm">{t("restore_host_type", { word })}</Label>
          <Input id="restore-host-confirm" value={typed} autoComplete="off" onChange={(e) => setTyped(e.target.value)} />
        </div>
      </ConfirmDialog>
    </>
  );
}
