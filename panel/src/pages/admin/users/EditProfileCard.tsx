import { useState } from "react";
import { Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { RoleBadge } from "@/components/RoleBadge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, humanizeError } from "@/lib/api";
import type { PatchUserRequest, UserDetail } from "@/lib/types";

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
      const patch: PatchUserRequest = {};
      if (username !== user.username) patch.username = username;
      if (email !== (user.email ?? "")) patch.email = email;
      if (role !== user.role && (role === "admin" || role === "user")) patch.role = role;
      await api.patchUser(user.id, patch);
      setOk(t("users_save_ok"));
      onSaved();
    } catch (e) {
      if ((e as { code?: string })?.code === "already_exists") {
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
        {/* Self and owner roles are server-protected (self_protected / owner_protected). */}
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
