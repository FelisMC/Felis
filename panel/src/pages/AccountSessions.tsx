import { useState } from "react";
import { Loader2, LogOut, Monitor, MonitorSmartphone, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Loading, ErrorState } from "@/components/States";
import { MessageLine } from "@/components/MessageLine";
import { api, errorCode, humanizeError } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { deviceLabel, guessDevice } from "@/lib/device";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsync, type ActionMessage } from "@/lib/hooks";
import { useSignOut } from "@/lib/tier";
import type { SessionView } from "@/lib/types";

// The server records activity at most once a minute, so a device seen within two minutes counts as active.
const ACTIVE_NOW_MS = 2 * 60_000;

/** AccountSessionsCard lists the signed-in devices; a new version reloads the list after a change that ended sessions. */
export function AccountSessionsCard({ version, onSessionsInvalidated }: { version: number; onSessionsInvalidated: () => void }) {
  const { t } = useTranslation("account");
  const sessions = useAsync(() => api.listMySessions(), [version]);
  const { signOut, signingOut, error: signOutError } = useSignOut();
  const [revoking, setRevoking] = useState<string | null>(null);
  const [confirmOthers, setConfirmOthers] = useState(false);
  const [message, setMessage] = useState<ActionMessage | null>(null);
  const list = sessions.data ?? [];

  async function revoke(s: SessionView) {
    const signedOut: ActionMessage = {
      kind: "success",
      text: t("session_signed_out_device", { device: deviceLabel(s.user_agent, t) }),
    };
    setRevoking(s.token_hash);
    setMessage(null);
    try {
      await api.revokeMySession(s.token_hash);
      setMessage(signedOut);
    } catch (err) {
      // A session that expired or was ended elsewhere is already in the requested state.
      setMessage(errorCode(err) === "session_not_found" ? signedOut : { kind: "error", text: humanizeError(err) });
    } finally {
      setRevoking(null);
      sessions.reload();
    }
  }

  async function revokeOthers() {
    try {
      const { revoked } = await api.revokeMyOtherSessions();
      setMessage({ kind: "success", text: t("sessions_signed_out_others", { count: revoked }) });
    } finally {
      onSessionsInvalidated();
    }
  }

  function renderSessions() {
    if (sessions.loading && !sessions.data) return <Loading label={t("loading_sessions")} />;
    if (sessions.error && !sessions.data) return <ErrorState error={sessions.error} onRetry={sessions.reload} />;
    if (list.length === 0) return <p className="py-2 text-xs italic text-muted-foreground">{t("sessions_empty")}</p>;
    return (
      <ul className="divide-y rounded-md border bg-background/50">
        {list.map((s) => (
          <SessionRow
            key={s.token_hash}
            session={s}
            revoking={revoking === s.token_hash}
            disabled={revoking !== null}
            onRevoke={() => void revoke(s)}
          />
        ))}
      </ul>
    );
  }

  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <MonitorSmartphone className="h-4 w-4 text-primary" /> {t("sessions_title")}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4 text-sm">
          <div className="space-y-1 text-muted-foreground">
            <p>{t("sessions_desc")}</p>
            <p className="text-xs">{t("sessions_expiry")}</p>
          </div>
          {message && <MessageLine kind={message.kind} message={message.text} />}
          {renderSessions()}
          {signOutError && <MessageLine kind="error" message={signOutError} />}
          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setMessage(null);
                setConfirmOthers(true);
              }}
              disabled={list.every((s) => s.current) || revoking !== null}
            >
              <MonitorSmartphone />
              {t("sessions_sign_out_others")}
            </Button>
            <Button variant="outline" size="sm" onClick={() => void signOut()} disabled={signingOut}>
              <LogOut />
              {signingOut ? t("signing_out") : t("sign_out")}
            </Button>
          </div>
        </CardContent>
      </Card>
      <ConfirmDialog
        open={confirmOthers}
        onOpenChange={setConfirmOthers}
        title={t("sessions_sign_out_others_title")}
        description={t("sessions_sign_out_others_desc")}
        confirmLabel={t("sessions_sign_out_others")}
        onConfirm={revokeOthers}
      />
    </>
  );
}

function SessionRow({ session: s, revoking, disabled, onRevoke }: {
  session: SessionView;
  revoking: boolean;
  disabled: boolean;
  onRevoke: () => void;
}) {
  const { t, i18n } = useTranslation("account");
  const locale = i18n.language;
  const now = serverNow();
  const device = deviceLabel(s.user_agent, t);
  const Icon = guessDevice(s.user_agent).mobile ? Smartphone : Monitor;
  const activeNow = s.current || now - new Date(s.last_seen_at).getTime() < ACTIVE_NOW_MS;
  return (
    <li className="flex items-center justify-between gap-3 p-3">
      <div className="flex min-w-0 items-start gap-3">
        <Icon className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 space-y-1">
          <p className="flex flex-wrap items-center gap-2 font-medium text-foreground">
            <span className="truncate" title={s.user_agent || undefined}>
              {device}
            </span>
            {s.current && <Badge>{t("session_this_device")}</Badge>}
          </p>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            <span className={activeNow ? "text-emerald-500" : undefined} title={formatAbsolute(s.last_seen_at, locale)}>
              {activeNow
                ? t("session_active_now")
                : t("session_active", { when: formatRelative(s.last_seen_at, now, locale) })}
            </span>
            {s.client_ip && <span className="font-mono">{s.client_ip}</span>}
            <span title={formatAbsolute(s.created_at, locale)}>
              {t("session_signed_in", { when: formatRelative(s.created_at, now, locale) })}
            </span>
          </div>
        </div>
      </div>
      {!s.current && (
        <Button
          size="sm"
          variant="outline"
          onClick={onRevoke}
          disabled={disabled}
          aria-label={t("session_sign_out_aria", { device })}
          className="shrink-0 text-muted-foreground hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
        >
          {revoking ? <Loader2 className="animate-spin" /> : <LogOut />}
          <span className="hidden sm:inline">{t("sign_out")}</span>
        </Button>
      )}
    </li>
  );
}
