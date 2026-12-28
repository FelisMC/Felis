import { useEffect, useState } from "react";
import { Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { RoleBadge } from "@/components/RoleBadge";
import { RoleHint } from "@/components/RoleHint";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, errorCode, humanizeError } from "@/lib/api";
import { useConfig, useUnsavedGuard } from "@/lib/hooks";
import type { UserDetail } from "@/lib/types";
import { profileOf, profilePatch, rebaseProfile, type ProfileForm } from "./profile.utils";

export function EditProfileCard({ user, onSaved, isSelf }: { user: UserDetail; onSaved: () => void; isSelf: boolean }) {
  const { t } = useTranslation("admin");
  const config = useConfig();
  const [{ form, stored }, setState] = useState(() => ({ form: profileOf(user), stored: profileOf(user) }));
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [ok, setOk] = useState<string | null>(null);

  useEffect(() => {
    const next = profileOf(user);
    setState((prev) => ({ form: rebaseProfile(prev.form, prev.stored, next), stored: next }));
  }, [user]);

  const patch = profilePatch(form, stored);
  const dirty = Object.keys(patch).length > 0;
  useUnsavedGuard(dirty);
  const emailLocked = isSelf && user.email_verified;
  let emailHint: string | null = null;
  if (emailLocked) {
    emailHint = "users_email_locked_self";
  } else if (patch.email) {
    emailHint = "users_email_change_hint";
  }

  function setField(change: Partial<ProfileForm>) {
    setState((prev) => ({ ...prev, form: { ...prev.form, ...change } }));
  }

  async function handleSave() {
    if (!dirty) return;
    setSaving(true);
    setErr(null);
    setOk(null);
    try {
      const saved = profileOf(await api.patchUser(user.id, patch));
      setState((prev) => ({ form: rebaseProfile(prev.form, form, saved), stored: saved }));
      setOk(t("users_save_ok"));
      onSaved();
    } catch (e) {
      if (errorCode(e) === "already_exists") {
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
            value={form.username}
            onChange={(e) => setField({ username: e.target.value })}
            className="text-sm"
            aria-describedby="user-detail-username-hint"
          />
          <p id="user-detail-username-hint" className="text-xs text-muted-foreground">
            {t("users_username_hint")}
          </p>
        </div>
        <div className="space-y-2">
          <Label htmlFor="user-detail-email">{t("users_field_email")}</Label>
          <Input
            id="user-detail-email"
            value={form.email}
            onChange={(e) => setField({ email: e.target.value })}
            placeholder="user@example.com"
            className="text-sm"
            disabled={emailLocked}
            aria-describedby={emailHint ? "user-detail-email-hint" : undefined}
          />
          {emailHint && (
            <p id="user-detail-email-hint" className="text-xs text-muted-foreground">
              {t(emailHint)}
            </p>
          )}
        </div>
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
            <Select value={form.role} onValueChange={(role: "admin" | "user") => setField({ role })}>
              <SelectTrigger
                id="user-detail-role"
                className="text-sm"
                aria-describedby="user-detail-role-hint user-detail-role-change"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="user">{t("users_role_user")}</SelectItem>
                <SelectItem value="admin">{t("users_role_admin")}</SelectItem>
              </SelectContent>
            </Select>
            <RoleHint id="user-detail-role-hint" role={form.role} />
            {patch.role && (
              <div id="user-detail-role-change" className="space-y-1 text-xs text-amber-700 dark:text-amber-400">
                <p>{t("users_role_change_hint")}</p>
                {config?.nano !== true && <p>{t("users_role_change_schedules_hint")}</p>}
              </div>
            )}
          </div>
        )}

        {err && <MessageLine kind="error" message={err} />}
        {ok && <MessageLine kind="success" message={ok} />}

        <Button onClick={handleSave} disabled={!dirty || saving} size="sm" className="gap-1.5">
          {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
          {t("users_save_btn")}
        </Button>
      </CardContent>
    </Card>
  );
}
