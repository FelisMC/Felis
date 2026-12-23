import { useState } from "react";
import { Clock, RefreshCw, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { api, errorCode } from "@/lib/api";
import { deviceLabel } from "@/lib/device";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import type { SessionView } from "@/lib/types";

export function SessionsCard({ userId, onChanged }: { userId: string; onChanged: () => void }) {
  const { t, i18n } = useTranslation("admin");
  const { data: sessions, error, loading, reload } = useAsync(
    () => api.listUserSessions(userId),
    [userId],
  );
  const [revoking, setRevoking] = useState<string | null>(null);
  const [confirmAll, setConfirmAll] = useState(false);
  const [revokedAll, setRevokedAll] = useState(false);
  const now = Date.now();

  async function revokeOne() {
    if (!revoking) return;
    try {
      await api.revokeUserSession(userId, revoking);
    } catch (e) {
      // A session that already ended needs only the reload that drops its row.
      if (errorCode(e) !== "session_not_found") throw e;
    }
    reload();
    onChanged();
  }

  async function revokeAll() {
    setRevokedAll(false);
    await api.revokeUserSessions(userId);
    setRevokedAll(true);
    reload();
    onChanged();
  }

  return (
    <>
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between">
          <CardTitle>
            {t("users_sessions")} ({sessions?.length ?? 0})
          </CardTitle>
          <Button
            variant="outline"
            size="sm"
            className="gap-1 text-xs text-destructive hover:text-destructive hover:bg-destructive/10"
            disabled={!sessions || sessions.length === 0}
            onClick={() => setConfirmAll(true)}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            {t("users_sessions_revoke_all")}
          </Button>
        </CardHeader>
        <CardContent>
          {revokedAll && <MessageLine kind="success" message={t("users_sessions_revoked")} />}
          {(() => {
            if (loading) return <Loading label="" />;
            if (error) return <ErrorState error={error} onRetry={reload} />;
            if (!sessions || sessions.length === 0) {
              return <p className="text-sm text-muted-foreground">{t("users_no_sessions")}</p>;
            }
            return (
              <div className="space-y-2 max-h-[350px] overflow-y-auto">
                {sessions.map((s: SessionView) => {
                  const device = deviceLabel(s.user_agent, t);
                  return (
                    <div
                      key={s.token_hash}
                      className="flex items-center justify-between rounded-md border border-border/50 bg-muted/20 pl-3 pr-1 py-2 text-xs"
                    >
                      <div className="min-w-0 flex-1">
                        <span className="block truncate font-medium text-foreground" title={s.user_agent || undefined}>
                          {device}
                        </span>
                        <div className="mt-0.5 flex flex-wrap gap-x-3 gap-y-0.5 text-muted-foreground/70">
                          {s.client_ip && <span className="font-mono">{s.client_ip}</span>}
                          <span title={formatAbsolute(s.last_seen_at, i18n.language)}>
                            {t("account:session_active", { when: formatRelative(s.last_seen_at, now, i18n.language) })}
                          </span>
                          <span>
                            <Clock className="inline h-3 w-3 mr-0.5" />
                            {t("users_session_expires")}: {formatAbsolute(s.expires_at, i18n.language)}
                          </span>
                        </div>
                      </div>
                      <Button
                        variant="outline"
                        size="icon-sm"
                        className="ml-2 mr-0.5 shrink-0 text-muted-foreground hover:text-destructive"
                        onClick={() => setRevoking(s.token_hash)}
                        aria-label={t("users_session_revoke_device", { device })}
                        title={t("users_session_revoke_device", { device })}
                      >
                        <X />
                      </Button>
                    </div>
                  );
                })}
              </div>
            );
          })()}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(open) => !open && setRevoking(null)}
        title={t("users_session_revoke_one_dlg_title")}
        description={t("users_session_revoke_one_dlg_desc")}
        confirmLabel={t("users_session_revoke_confirm")}
        onConfirm={revokeOne}
      />
      <ConfirmDialog
        open={confirmAll}
        onOpenChange={setConfirmAll}
        title={t("users_session_revoke_all_dlg_title")}
        description={t("users_session_revoke_all_dlg_desc")}
        confirmLabel={t("users_session_revoke_confirm")}
        onConfirm={revokeAll}
      />
    </>
  );
}
