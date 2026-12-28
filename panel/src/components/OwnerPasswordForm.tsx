import { type SubmitEvent, useEffect, useId, useState } from "react";
import { CheckCircle2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { InlineError } from "@/components/MessageLine";
import { api } from "@/lib/api";
import { useAsyncAction } from "@/lib/hooks";

const MIN_PASSWORD_LENGTH = 12;

export function OwnerPasswordForm({
  username,
  enabled,
  canRemove,
  onChanged,
  onDraftChange,
}: {
  username: string;
  enabled: boolean;
  canRemove: boolean;
  onChanged: () => Promise<void> | void;
  onDraftChange?: (draft: boolean) => void;
}) {
  const { t } = useTranslation("auth");
  const id = useId();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const { run, busy, message, clear } = useAsyncAction();
  const [saved, setSaved] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const ready = Array.from(password).length >= MIN_PASSWORD_LENGTH && password === confirm;
  const draft = password !== "" || confirm !== "";

  useEffect(() => {
    onDraftChange?.(draft);
  }, [onDraftChange, draft]);

  function save(e: SubmitEvent) {
    e.preventDefault();
    if (busy || !ready) return;
    setSaved(false);
    void run(async () => {
      await api.ownerPasswordSet(password);
      setPassword("");
      setConfirm("");
      // A first password is confirmed by the enabled line that replaces the description.
      setSaved(enabled);
      await onChanged();
    });
  }

  async function disable() {
    await api.ownerPasswordDisable();
    clear();
    setSaved(false);
    await onChanged();
  }

  return (
    <>
      <form onSubmit={save} className="space-y-3.5">
        {enabled ? (
          <p className="flex items-center gap-1.5 text-xs text-primary">
            <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
            {t("setup_password_enabled_desc")}
          </p>
        ) : (
          <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_desc")}</p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1.5 sm:col-span-2">
            <Label htmlFor={`${id}-username`}>{t("account:profile_username")}</Label>
            <Input id={`${id}-username`} name="username" autoComplete="username" value={username} readOnly />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor={`${id}-password`}>{t("setup_password_input")}</Label>
            <Input
              id={`${id}-password`}
              type="password"
              autoComplete="new-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              disabled={busy}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor={`${id}-confirm`}>{t("setup_password_confirm")}</Label>
            <Input
              id={`${id}-confirm`}
              type="password"
              autoComplete="new-password"
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
              disabled={busy}
            />
          </div>
        </div>
        <p className="text-xs text-muted-foreground">
          {t("setup_password_policy")} {enabled && t("setup_password_change_desc")}
        </p>
        {confirm !== "" && password !== confirm && <InlineError message={t("setup_password_mismatch")} />}
        {saved && <p className="text-xs text-primary">{t("setup_password_saved")}</p>}
        <InlineError message={message?.text} />
        <div className="flex flex-wrap gap-2">
          <Button type="submit" size="sm" loading={busy} disabled={!ready}>
            {t(enabled ? "setup_password_change" : "setup_password_submit")}
          </Button>
          {enabled && canRemove && (
            <Button variant="outline" size="sm" disabled={busy} onClick={() => setConfirmRemove(true)}>
              {t("setup_password_disable")}
            </Button>
          )}
        </div>
      </form>
      <ConfirmDialog
        open={confirmRemove}
        onOpenChange={setConfirmRemove}
        title={t("setup_password_disable_title")}
        description={t("setup_password_disable_desc")}
        confirmLabel={t("setup_password_disable")}
        onConfirm={disable}
      />
    </>
  );
}
