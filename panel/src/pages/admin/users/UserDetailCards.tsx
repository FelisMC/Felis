import { useState } from "react";
import { MessageLine, InlineError } from "@/components/MessageLine";
import { RoleBadge } from "@/components/RoleBadge";
import { Clock, Save, Loader2, RefreshCw, Unlink, Link, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Loading, ErrorState } from "@/components/States";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { deviceLabel } from "@/lib/device";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { UserDetail, SessionView } from "@/lib/types";

export function EditProfileCard({ user, onSaved, isSelf }: { user: UserDetail; onSaved: () => void; isSelf: boolean }) {
  const { t } = useTranslation("admin");
  const [username, setUsername] = useState(user.username);
  const [email, setEmail] = useState(user.email ?? "");
  const [role, setRole] = useState(user.role);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [ok, setOk] = useState<string | null>(null);

  const dirty = username !== user.username || email !== (user.email ?? "") || role !== user.role;

  async function handleSave() {
    if (!dirty) return;
    setSaving(true);
    setErr(null);
    setOk(null);
    try {
      const patch: any = {};
      if (username !== user.username) patch.username = username;
      if (email !== (user.email ?? "")) patch.email = email;
      if (role !== user.role) patch.role = role;
      await api.patchUser(user.id, patch);
      setOk(t("users_save_ok"));
      onSaved();
    } catch (e: any) {
      if (e && e.code === "already_exists") {
        setErr(t("users_create_validation_username_taken"));
      } else {
        setErr(humanizeError(e));
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("users_edit_profile")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="space-y-2">
          <Label htmlFor="user-detail-username">{t("users_field_username")}</Label>
          <Input
            id="user-detail-username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            className="text-sm"
          />
        </div>
        <div className="space-y-2">
          <Label htmlFor="user-detail-email">{t("users_field_email")}</Label>
          <Input
            id="user-detail-email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="user@example.com"
            className="text-sm"
          />
        </div>
        {/* Your own role and the owner's are what the server refuses to change
            (self_protected / owner_protected), so they show read-only with why. */}
        {isSelf || user.role === "owner" ? (
          <div className="space-y-2">
            <p className="text-sm font-medium">{t("users_field_role")}</p>
            <RoleBadge role={user.role} />
            <p className="text-xs text-muted-foreground">
              {isSelf ? t("users_role_locked_self") : t("users_role_locked_owner")}
            </p>
          </div>
        ) : (
          <div className="space-y-2">
            <Label htmlFor="user-detail-role">{t("users_field_role")}</Label>
            <Select value={role} onValueChange={(v: "admin" | "user") => setRole(v)}>
              <SelectTrigger id="user-detail-role" className="text-sm">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="user">{t("users_role_user")}</SelectItem>
                <SelectItem value="admin">{t("users_role_admin")}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        )}

        {err && (
          <MessageLine kind="error" message={err} />
        )}
        {ok && (
          <MessageLine kind="success" message={ok} />
        )}

        <Button
          onClick={handleSave}
          disabled={!dirty || saving}
          size="sm"
          className="gap-1.5"
        >
          {saving ? (
            <Loader2 className="h-4 w-4 animate-spin" />
          ) : (
            <Save className="h-4 w-4" />
          )}
          {t("users_save_btn")}
        </Button>
      </CardContent>
    </Card>
  );
}

export function LinkedAccountsCard({ user, onChanged }: { user: UserDetail; onChanged: () => void }) {
  const { t, i18n } = useTranslation("admin");
  // The two sources the link form offers are named; anything else the server
  // reports is shown as is.
  const sourceLabel = (source: string) =>
    source === "mojang" || source === "thirdparty" ? t(`users_link_source_${source}`) : source;
  const accounts = user.linked_accounts ?? [];
  const [unlinking, setUnlinking] = useState<string | null>(null);
  const [unlinkDlg, setUnlinkDlg] = useState<string | null>(null);
  const [showAdd, setShowAdd] = useState(false);
  const [newUUID, setNewUUID] = useState("");
  const [newSource, setNewSource] = useState("mojang");
  const [adding, setAdding] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function handleUnlinkConfirm() {
    if (!unlinkDlg) return;
    const mcUuid = unlinkDlg;
    setUnlinking(mcUuid);
    setErr(null);
    try {
      await api.unlinkAccount(user.id, mcUuid);
      setUnlinkDlg(null);
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setUnlinking(null);
    }
  }

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    if (!newUUID.trim()) return;
    setAdding(true);
    setErr(null);
    try {
      await api.linkAccount(user.id, newUUID.trim(), newSource);
      setNewUUID("");
      setShowAdd(false);
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setAdding(false);
    }
  }

  return (
    <>
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between">
          <CardTitle>
            {t("users_linked_accounts")} ({accounts.length})
        </CardTitle>
        <Button
          variant="outline"
          size="sm"
          className="gap-1 text-xs"
          onClick={() => setShowAdd(!showAdd)}
        >
          <Link className="h-3.5 w-3.5" />
          {showAdd ? t("common:cancel") : t("users_link_add")}
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        {/* Add form */}
        {showAdd && (
          <form onSubmit={handleAdd} className="space-y-3 rounded-md border border-border/50 bg-muted/20 p-3">
            <div className="flex gap-2">
              <div className="flex-1 space-y-2">
                <Label htmlFor="user-detail-uuid">Minecraft UUID</Label>
                <Input
                  id="user-detail-uuid"
                  value={newUUID}
                  onChange={(e) => setNewUUID(e.target.value)}
                  placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
                  className="font-mono"
                />
              </div>
              <div className="w-28 space-y-2">
                <Label htmlFor="user-detail-link-source">{t("users_link_source")}</Label>
                <Select value={newSource} onValueChange={setNewSource}>
                  <SelectTrigger id="user-detail-link-source">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                     <SelectItem value="mojang">{t("users_link_source_mojang")}</SelectItem>
                    <SelectItem value="thirdparty">{t("users_link_source_thirdparty")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <InlineError message={err} className="text-xs" />
            <Button type="submit" disabled={adding || !newUUID.trim()}>
              {adding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Link className="h-3.5 w-3.5" />}
              {t("users_link_confirm")}
            </Button>
          </form>
        )}

        {accounts.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("users_no_linked")}</p>
        ) : (
          <div className="space-y-2">
            {accounts.map((acc) => (
              <div key={acc.mc_uuid} className="flex items-center justify-between rounded-md border border-border/50 bg-muted/20 pl-3 pr-1 py-2 text-sm">
                <div className="min-w-0 flex-1">
                  <span className="font-mono text-xs truncate block">{acc.mc_uuid}</span>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {sourceLabel(acc.auth_source)} &middot; {formatAbsolute(acc.verified_at, i18n.language)}
                  </div>
                </div>
                <Button
                  variant="outline"
                  size="sm"
                  className="h-7 w-7 p-0 text-muted-foreground hover:text-destructive shrink-0 mr-0.5"
                   disabled={unlinking === acc.mc_uuid}
                  onClick={() => setUnlinkDlg(acc.mc_uuid)}
                  aria-label={t("users_unlink_tooltip")}
                  title={t("users_unlink_tooltip")}
                >
                  {unlinking === acc.mc_uuid ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Unlink className="h-3.5 w-3.5" />
                  )}
                </Button>
              </div>
            ))}
          </div>
        )}
      </CardContent>
    </Card>

    {/* Unlink confirmation dialog */}
    <Dialog open={!!unlinkDlg} onOpenChange={() => setUnlinkDlg(null)}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("users_unlink_dlg_title")}</DialogTitle>
          <DialogDescription>{t("users_unlink_dlg_desc")}</DialogDescription>
        </DialogHeader>
        <ConfirmFooter onCancel={() => setUnlinkDlg(null)} onConfirm={handleUnlinkConfirm} cancelLabel={t("common:cancel")} confirmLabel={t("users_unlink_btn")} />
      </DialogContent>
    </Dialog>
    </>
  );
}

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
      // Already over (expired, or the user signed it out meanwhile): the list
      // is stale, and the session is gone as asked.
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
          {revokingAll ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          ) : (
            <RefreshCw className="h-3.5 w-3.5" />
          )}
          {t("users_sessions_revoke_all")}
        </Button>
      </CardHeader>
      <CardContent>
        {ok && (
          <MessageLine kind="success" message={ok} />
        )}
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
                  <span
                    className="block truncate font-medium text-foreground"
                    title={s.user_agent || undefined}
                  >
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

    {/* Revoke one confirmation dialog. A failure is shown inside it: the
        modal hides the card behind it. */}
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

    {/* Revoke all confirmation dialog */}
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

