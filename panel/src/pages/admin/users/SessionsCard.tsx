import { useState } from "react";
import { Clock, Loader2, RefreshCw, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine } from "@/components/MessageLine";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, humanizeError } from "@/lib/api";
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
  const [revokingAll, setRevokingAll] = useState(false);
  const [revokeOneDlg, setRevokeOneDlg] = useState<string | null>(null);
  const [revokeAllDlg, setRevokeAllDlg] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [ok, setOk] = useState<string | null>(null);
  const now = Date.now();

  async function handleRevokeOne() {
    if (!revokeOneDlg) return;
    const hash = revokeOneDlg;
    setRevoking(hash);
    setErr(null);
    try {
      await api.revokeUserSession(userId, hash);
      setRevokeOneDlg(null);
      await reload();
      onChanged();
    } catch (e) {
      // Session already expired or ended concurrently, so closing and reloading removes the stale entry.
      if ((e as { code?: string }).code === "session_not_found") {
        setRevokeOneDlg(null);
        reload();
      } else {
        setErr(humanizeError(e));
      }
    } finally {
      setRevoking(null);
    }
  }

  async function handleRevokeAll() {
    setRevokingAll(true);
    setErr(null);
    setOk(null);
    try {
      await api.revokeUserSessions(userId);
      setRevokeAllDlg(false);
      setOk(t("users_sessions_revoked"));
      await reload();
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setRevokingAll(false);
    }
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
            disabled={!sessions || sessions.length === 0 || revokingAll}
            onClick={() => {
              setErr(null);
              setRevokeAllDlg(true);
            }}
          >
            {revokingAll ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            {t("users_sessions_revoke_all")}
          </Button>
        </CardHeader>
        <CardContent>
          {ok && <MessageLine kind="success" message={ok} />}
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
                        size="sm"
                        className="h-7 w-7 p-0 text-muted-foreground hover:text-destructive shrink-0 ml-2 mr-0.5"
                        disabled={revoking === s.token_hash}
                        onClick={() => {
                          setErr(null);
                          setRevokeOneDlg(s.token_hash);
                        }}
                        aria-label={t("users_session_revoke_device", { device })}
                        title={t("users_session_revoke_device", { device })}
                      >
                        {revoking === s.token_hash ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <X className="h-3.5 w-3.5" />
                        )}
                      </Button>
                    </div>
                  );
                })}
              </div>
            );
          })()}
        </CardContent>
      </Card>

      <Dialog
        open={!!revokeOneDlg}
        onOpenChange={(open) => {
          if (!open && !revoking) setRevokeOneDlg(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("users_session_revoke_one_dlg_title")}</DialogTitle>
            <DialogDescription>{t("users_session_revoke_one_dlg_desc")}</DialogDescription>
          </DialogHeader>
          {err && <MessageLine kind="error" message={err} />}
          <ConfirmFooter
            onCancel={() => setRevokeOneDlg(null)}
            onConfirm={() => void handleRevokeOne()}
            loading={revoking !== null}
            cancelLabel={t("common:cancel")}
            confirmLabel={t("users_session_revoke_confirm")}
          />
        </DialogContent>
      </Dialog>

      <Dialog
        open={revokeAllDlg}
        onOpenChange={(open) => {
          if (!open && !revokingAll) setRevokeAllDlg(false);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("users_session_revoke_all_dlg_title")}</DialogTitle>
            <DialogDescription>{t("users_session_revoke_all_dlg_desc")}</DialogDescription>
          </DialogHeader>
          {err && <MessageLine kind="error" message={err} />}
          <ConfirmFooter
            onCancel={() => setRevokeAllDlg(false)}
            onConfirm={() => void handleRevokeAll()}
            loading={revokingAll}
            cancelLabel={t("common:cancel")}
            confirmLabel={t("users_session_revoke_confirm")}
          />
        </DialogContent>
      </Dialog>
    </>
  );
}
