import { useEffect, useState } from "react";
import { Loader2, RotateCcw, Save, Send } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { MailSettings, MailSettingsRequest } from "@/lib/types";
import { cn } from "@/lib/utils";
import { PORTS, mailDraftOf, type MailDraft, type Port } from "./setupForms.utils";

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
  const fromOk = /^[^\s@]+@[^\s@]+$/.test(draft?.from.trim() ?? "");
  const capOk = /^\d+$/.test(draft?.maxPerHour ?? "") && cap <= 100000;
  const fromBad = !!draft?.from.trim() && !fromOk;
  const capBad = !!draft && !capOk;
  const valid = Boolean(draft) && draft!.host.trim() !== "" && fromOk && capOk;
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
                aria-invalid={fromBad || undefined}
                aria-describedby="setup-mail-from-hint"
              />
              <p id="setup-mail-from-hint" className={cn("text-[11px] leading-relaxed", fromBad ? "text-destructive" : "text-muted-foreground")}>
                {t(fromBad ? "admin:mail_from_invalid" : "admin:mail_from_hint")}
              </p>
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
                aria-invalid={capBad || undefined}
                aria-describedby="setup-mail-cap-hint"
              />
              <p id="setup-mail-cap-hint" className={cn("text-[11px] leading-relaxed", capBad ? "text-destructive" : "text-muted-foreground")}>
                {t("admin:mail_cap_hint")}
              </p>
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
