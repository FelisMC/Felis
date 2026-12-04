import { useState, useId } from "react";
import { InlineError } from "@/components/MessageLine";
import { Trash2, Power, PowerOff, AlertTriangle, Fingerprint, Lock } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, humanizeError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { UserDetail } from "@/lib/types";

export function DangerZone({
  user,
  isSelf,
  onChanged,
  navigate,
}: {
  user: UserDetail;
  isSelf: boolean;
  onChanged: () => void;
  navigate: (path: string) => void;
}) {
  const { t } = useTranslation("admin");
  const [dlg, setDlg] = useState<"disable" | "delete" | "passkeys" | null>(null);
  const reasonId = useId();

  // Explain self/owner protection before confirmation; re-enabling a disabled owner remains permitted.
  let reason: string | null = null;
  if (isSelf) {
    reason = t("users_protected_self");
  } else if (user.role === "owner") {
    reason = t("users_protected_owner");
  }
  const blocked = reason ? { reason, id: reasonId } : undefined;
  const toggleBlocked = isSelf || (user.role === "owner" && !user.disabled);

  return (
    <Card className="border-destructive/30">
      <CardHeader>
        <CardTitle className="text-destructive">{t("users_danger_zone")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        {reason && (
          <p
            id={reasonId}
            className="flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-800 dark:text-amber-300"
          >
            <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            {reason}
          </p>
        )}
        {/* Enable / Disable */}
        <DangerRow
          icon={user.disabled ? Power : PowerOff}
          title={user.disabled ? t("users_danger_enable") : t("users_danger_disable")}
          desc={user.disabled ? t("users_danger_enable_desc") : t("users_danger_disable_desc")}
          btnLabel={user.disabled ? t("users_danger_enable_btn") : t("users_danger_disable_btn")}
          btnVariant={user.disabled ? "default" : "destructive"}
          onAction={() => setDlg("disable")}
          blocked={toggleBlocked ? blocked : undefined}
        />

        {/* Delete user */}
        <DangerRow
          icon={Trash2}
          title={t("users_danger_delete")}
          desc={t("users_danger_delete_desc")}
          btnLabel={t("users_danger_delete_btn")}
          btnVariant="destructive"
          onAction={() => setDlg("delete")}
          blocked={blocked}
        />

        {/* Unbind passkeys — credential remediation, not a lockout */}
        <DangerRow
          icon={Fingerprint}
          title={t("users_danger_passkeys")}
          desc={t("users_danger_passkeys_desc")}
          btnLabel={t("users_danger_passkeys_btn")}
          btnVariant="outline"
          onAction={() => setDlg("passkeys")}
        />

        <DangerDialogs dlg={dlg} setDlg={setDlg} user={user} onChanged={onChanged} navigate={navigate} />
      </CardContent>
    </Card>
  );
}

function DangerRow({
  icon: Icon,
  title,
  desc,
  btnLabel,
  btnVariant,
  onAction,
  blocked,
}: {
  icon: typeof Power;
  title: string;
  desc: string;
  btnLabel: string;
  btnVariant: "default" | "destructive" | "outline";
  onAction: () => void;
  /** Why the server would refuse this, with the id of the line saying so. */
  blocked?: { reason: string; id: string };
}) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-md border border-border/50 bg-muted/20 p-4",
        blocked && "opacity-70",
      )}
    >
      <div>
        <p className="text-sm font-medium">{title}</p>
        <p className="text-xs text-muted-foreground mt-0.5">{desc}</p>
      </div>
      {/* A disabled button gets no hover events, so the tooltip sits on a wrapper. */}
      <span title={blocked?.reason} className={cn(blocked && "cursor-not-allowed")}>
        <Button
          variant={btnVariant}
          size="sm"
          onClick={onAction}
          disabled={!!blocked}
          aria-describedby={blocked?.id}
          className="gap-1.5"
        >
          {blocked ? <Lock className="h-4 w-4" /> : <Icon className="h-4 w-4" />}
          {btnLabel}
        </Button>
      </span>
    </div>
  );
}

export function DangerDialogs({
  dlg,
  setDlg,
  user,
  onChanged,
  navigate,
}: {
  dlg: "disable" | "delete" | "passkeys" | null;
  setDlg: (v: null) => void;
  user: UserDetail;
  onChanged: () => void;
  navigate: (path: string) => void;
}) {
  const { t } = useTranslation("admin");
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  function close() {
    setDlg(null);
    setErr(null);
    setLoading(false);
  }

  async function handleDisable() {
    setLoading(true);
    setErr(null);
    try {
      await api.disableUser(user.id, !user.disabled);
      close();
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
      setLoading(false);
    }
  }

  async function handleDelete() {
    setLoading(true);
    setErr(null);
    try {
      await api.deleteUser(user.id);
      navigate("/admin/users");
    } catch (e) {
      setErr(humanizeError(e));
      setLoading(false);
    }
  }

  async function handleUnbindPasskeys() {
    setLoading(true);
    setErr(null);
    try {
      await api.unbindUserPasskeys(user.id);
      close();
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
      setLoading(false);
    }
  }

  return (
    <>
      {/* Disable / Enable dialog */}
      <Dialog open={dlg === "disable"} onOpenChange={(v) => { if (!v) close(); }}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-destructive">
              <AlertTriangle className="h-5 w-5" />
              {user.disabled ? t("users_danger_enable_dlg_title") : t("users_danger_disable_dlg_title")}
            </DialogTitle>
            <DialogDescription>
              {user.disabled ? t("users_danger_enable_dlg_desc") : t("users_danger_disable_dlg_desc")}
            </DialogDescription>
          </DialogHeader>
          <InlineError message={err} />
          <ConfirmFooter
            onCancel={close}
            onConfirm={handleDisable}
            loading={loading}
            cancelLabel={t("common:cancel")}
            confirmLabel={user.disabled ? t("users_danger_enable_btn") : t("users_danger_disable_btn")}
            confirmVariant={user.disabled ? "default" : "destructive"}
          />
        </DialogContent>
      </Dialog>

      {/* Delete user dialog */}
      <Dialog open={dlg === "delete"} onOpenChange={(v) => { if (!v) close(); }}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-destructive">
              <AlertTriangle className="h-5 w-5" />
              {t("users_danger_delete_dlg_title")}
            </DialogTitle>
            <DialogDescription>
              {t("users_danger_delete_dlg_desc")}
            </DialogDescription>
          </DialogHeader>
          <InlineError message={err} />
          <ConfirmFooter onCancel={close} onConfirm={handleDelete} loading={loading} cancelLabel={t("common:cancel")} confirmLabel={t("users_danger_delete_yes")} />
        </DialogContent>
      </Dialog>

      {/* Unbind passkeys dialog */}
      <Dialog open={dlg === "passkeys"} onOpenChange={(v) => { if (!v) close(); }}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-destructive">
              <AlertTriangle className="h-5 w-5" />
              {t("users_danger_passkeys_dlg_title")}
            </DialogTitle>
            <DialogDescription>
              {t("users_danger_passkeys_dlg_desc")}
            </DialogDescription>
          </DialogHeader>
          <InlineError message={err} />
          <ConfirmFooter onCancel={close} onConfirm={handleUnbindPasskeys} loading={loading} cancelLabel={t("common:cancel")} confirmLabel={t("users_danger_passkeys_yes")} />
        </DialogContent>
      </Dialog>
    </>
  );
}
