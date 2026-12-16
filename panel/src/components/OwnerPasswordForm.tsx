import { type FormEvent, useId, useState } from "react";
import { CheckCircle2, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";

const MIN_PASSWORD_LENGTH = 12;

export function OwnerPasswordForm({
  enabled,
  canRemove,
  onChanged,
}: {
  enabled: boolean;
  canRemove: boolean;
  onChanged: () => Promise<void> | void;
}) {
  const { t } = useTranslation("auth");
  const id = useId();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const ready = Array.from(password).length >= MIN_PASSWORD_LENGTH && password === confirm;

  async function run(action: () => Promise<unknown>, afterSave: boolean) {
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      await action();
      if (afterSave) {
        setPassword("");
        setConfirm("");
        // A first password is confirmed by the enabled line that replaces the description.
        setSaved(enabled);
      }
      await onChanged();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  function save(e: FormEvent) {
    e.preventDefault();
    if (busy || !ready) return;
    void run(() => api.ownerPasswordSet(password), true);
  }

  return (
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
      <p className="text-xs text-muted-foreground">{t("setup_password_policy")}</p>
      {confirm !== "" && password !== confirm && <InlineError message={t("setup_password_mismatch")} />}
      {saved && <p className="text-xs text-primary">{t("setup_password_saved")}</p>}
      <InlineError message={error} />
      <div className="flex flex-wrap gap-2">
        <Button type="submit" size="sm" disabled={busy || !ready}>
          {busy && <Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />}
          {t(enabled ? "setup_password_change" : "setup_password_submit")}
        </Button>
        {enabled && canRemove && (
          <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => void run(() => api.ownerPasswordDisable(), false)}>
            {t("setup_password_disable")}
          </Button>
        )}
      </div>
    </form>
  );
}
