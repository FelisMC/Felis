import { useState } from "react";
import { CheckCircle2, KeyRound, Smartphone, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { OwnerPasswordForm } from "@/components/OwnerPasswordForm";
import { ErrorState, Loading } from "@/components/States";
import { TOTPEnrollPane } from "@/components/TOTPEnrollPane";
import { api } from "@/lib/api";
import type { AsyncState } from "@/lib/hooks";

type FactorState = AsyncState<{ enabled: boolean }>;

export function AuthFactorsCard({
  username,
  isOwner,
  totp,
  ownerPassword,
  onSessionsInvalidated,
}: {
  username: string;
  isOwner: boolean;
  totp: FactorState;
  ownerPassword: FactorState;
  onSessionsInvalidated: () => void;
}) {
  const { t } = useTranslation(["account", "auth"]);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [replaced, setReplaced] = useState(false);

  async function removeTOTP() {
    await api.totpDelete();
    setReplaced(false);
    totp.reload();
    onSessionsInvalidated();
  }

  function renderAuthenticator() {
    if (totp.error) return <ErrorState error={totp.error} onRetry={totp.reload} />;
    if (!totp.data) return <Loading />;
    if (!totp.data.enabled) return <TOTPEnrollPane onEnrolled={totp.reload} onRecheck={totp.reload} />;
    return (
      <div className="space-y-3 rounded-lg border border-border p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2 text-sm font-medium">
            <CheckCircle2 className="h-4 w-4 text-primary" />
            {t("account:totp_enabled_label")}
          </div>
          <Button variant="outline" size="sm" onClick={() => setConfirmRemove(true)}>
            <Trash2 />
            {t("account:totp_remove_btn")}
          </Button>
        </div>
        <p className="text-xs text-muted-foreground">{t("account:totp_replace_desc")}</p>
        {replaced && <MessageLine kind="success" message={t("account:totp_replaced")} />}
        <TOTPEnrollPane
          beginLabel={t("account:totp_replace_btn")}
          onEnrolled={() => {
            setReplaced(true);
            onSessionsInvalidated();
          }}
          onDraftChange={(draft) => {
            if (draft) setReplaced(false);
          }}
        />
      </div>
    );
  }

  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Smartphone className="h-4 w-4 text-primary" aria-hidden="true" />
            {t("account:totp_card_title")}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <p className="text-sm text-muted-foreground">{t("account:totp_card_desc")}</p>

          {renderAuthenticator()}

          {isOwner && !!ownerPassword.error && <ErrorState error={ownerPassword.error} onRetry={ownerPassword.reload} />}

          {isOwner && ownerPassword.data && (
            <div className="space-y-3 border-t border-border pt-4">
              <h3 className="flex items-center gap-2 text-sm font-medium">
                <KeyRound className="h-4 w-4 text-primary" aria-hidden="true" />
                {t("auth:setup_password_title")}
              </h3>
              <OwnerPasswordForm
                username={username}
                enabled={ownerPassword.data.enabled}
                canRemove
                onChanged={() => {
                  ownerPassword.reload();
                  onSessionsInvalidated();
                }}
              />
            </div>
          )}
        </CardContent>
      </Card>
      <ConfirmDialog
        open={confirmRemove}
        onOpenChange={setConfirmRemove}
        title={t("account:totp_remove_title")}
        description={t("account:totp_remove_desc")}
        confirmLabel={t("account:totp_remove_btn")}
        onConfirm={removeTOTP}
      />
    </>
  );
}
