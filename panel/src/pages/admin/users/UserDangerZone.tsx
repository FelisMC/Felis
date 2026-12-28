import { useState, useId } from "react";
import type { NavigateFunction } from "react-router";
import { Trash2, Power, PowerOff, Fingerprint, Lock, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Callout } from "@/components/ui/callout";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { accountLabel } from "@/components/assign.utils";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { UserDetail } from "@/lib/types";

type DangerDialog = "disable" | "delete" | "passkeys" | "totp" | null;

export function DangerZone({
  user,
  isSelf,
  onChanged,
  navigate,
}: {
  user: UserDetail;
  isSelf: boolean;
  onChanged: () => void;
  navigate: NavigateFunction;
}) {
  const { t } = useTranslation("admin");
  const [dlg, setDlg] = useState<DangerDialog>(null);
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
        <DangerRow
          icon={user.disabled ? Power : PowerOff}
          title={user.disabled ? t("users_danger_enable") : t("users_danger_disable")}
          desc={user.disabled ? t("users_danger_enable_desc") : t("users_danger_disable_desc")}
          btnLabel={user.disabled ? t("users_danger_enable_btn") : t("users_danger_disable_btn")}
          btnVariant={user.disabled ? "default" : "destructive"}
          onAction={() => setDlg("disable")}
          blocked={toggleBlocked ? blocked : undefined}
        />

        <DangerRow
          icon={Trash2}
          title={t("users_danger_delete")}
          desc={t("users_danger_delete_desc")}
          btnLabel={t("users_danger_delete_btn")}
          btnVariant="destructive"
          onAction={() => setDlg("delete")}
          blocked={blocked}
        />

        <DangerRow
          icon={Fingerprint}
          title={t("users_danger_passkeys")}
          desc={t("users_danger_passkeys_desc")}
          btnLabel={t("users_danger_passkeys_btn")}
          btnVariant="outline"
          onAction={() => setDlg("passkeys")}
          blocked={isSelf ? blocked : undefined}
        />

        <DangerRow
          icon={Smartphone}
          title={t("users_danger_totp")}
          desc={t("users_danger_totp_desc")}
          btnLabel={t("users_danger_totp_btn")}
          btnVariant="outline"
          onAction={() => setDlg("totp")}
          blocked={isSelf ? blocked : undefined}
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

function DangerDialogs({
  dlg,
  setDlg,
  user,
  onChanged,
  navigate,
}: {
  dlg: DangerDialog;
  setDlg: (v: null) => void;
  user: UserDetail;
  onChanged: () => void;
  navigate: NavigateFunction;
}) {
  const { t } = useTranslation("admin");
  const toggle = user.disabled ? "enable" : "disable";
  // An account created from a binding code is named after the player's UUID.
  const autoCreated = user.linked_accounts?.some((acc) => acc.mc_uuid === user.username) === true;

  return (
    <>
      <ConfirmDialog
        open={dlg === "disable"}
        onOpenChange={() => setDlg(null)}
        title={t(`users_danger_${toggle}_dlg_title`)}
        description={t(`users_danger_${toggle}_dlg_desc`)}
        confirmLabel={t(`users_danger_${toggle}_btn`)}
        confirmVariant={user.disabled ? "default" : "destructive"}
        onConfirm={async () => {
          await api.disableUser(user.id, !user.disabled);
          onChanged();
        }}
      />
      <ConfirmDialog
        open={dlg === "delete"}
        onOpenChange={() => setDlg(null)}
        title={t("users_danger_delete_dlg_title", { username: accountLabel(user, t) })}
        description={t("users_danger_delete_dlg_desc")}
        confirmLabel={t("users_danger_delete_yes")}
        onConfirm={async () => {
          await api.deleteUser(user.id);
          navigate("/admin/users", { replace: true });
        }}
      >
        {user.server_count > 0 && <p className="text-sm">{t("users_danger_delete_dlg_servers", { count: user.server_count })}</p>}
        {autoCreated && <Callout tone="warning">{t("users_danger_delete_dlg_auto_created")}</Callout>}
      </ConfirmDialog>
      <ConfirmDialog
        open={dlg === "passkeys"}
        onOpenChange={() => setDlg(null)}
        title={t("users_danger_passkeys_dlg_title")}
        description={t("users_danger_passkeys_dlg_desc")}
        confirmLabel={t("users_danger_passkeys_yes")}
        onConfirm={async () => {
          await api.unbindUserPasskeys(user.id);
          onChanged();
        }}
      />
      <ConfirmDialog
        open={dlg === "totp"}
        onOpenChange={() => setDlg(null)}
        title={t("users_danger_totp_dlg_title")}
        description={t("users_danger_totp_dlg_desc")}
        confirmLabel={t("users_danger_totp_yes")}
        onConfirm={async () => {
          await api.removeUserTOTP(user.id);
          onChanged();
        }}
      />
    </>
  );
}
