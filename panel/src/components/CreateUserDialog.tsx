import { useState } from "react";
import { Plus, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { MessageLine } from "@/components/MessageLine";
import { RoleHint } from "@/components/RoleHint";
import { api, errorCode, humanizeError } from "@/lib/api";

interface Props {
  onCreated: (id: string, role: "user" | "admin") => void;
}

export function CreateUserDialog({ onCreated }: Props) {
  const { t } = useTranslation("admin");
  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState("");
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<"user" | "admin">("user");
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  function reset() {
    setUsername("");
    setEmail("");
    setRole("user");
    setErr(null);
  }

  async function handleSubmit(e: React.SubmitEvent) {
    e.preventDefault();
    if (submitting) return;
    setErr(null);

    if (!username.trim()) {
      setErr(t("users_create_validation_username"));
      return;
    }

    setSubmitting(true);
    try {
      const u = await api.createUser({
        username: username.trim(),
        email: email.trim() || undefined,
        role,
      });
      setOpen(false);
      reset();
      onCreated(u.id, role);
    } catch (e) {
      setErr(errorCode(e) === "already_exists" ? t("users_create_validation_username_taken") : humanizeError(e));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (submitting) return;
        setOpen(v);
        if (!v) reset();
      }}
    >
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5">
          <Plus className="h-4 w-4" />
          {t("users_create_btn")}
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-md" hideClose={submitting}>
        <DialogHeader>
          <DialogTitle>{t("users_create_title")}</DialogTitle>
          <DialogDescription>{t("users_create_desc")}</DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="create-user-username">
              {t("users_field_username")} *
            </Label>
            <Input
              id="create-user-username"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder={t("users_create_username_placeholder")}
              className="text-sm"
              autoFocus
              aria-describedby="create-user-username-hint"
            />
            <p id="create-user-username-hint" className="text-xs text-muted-foreground">
              {t("users_username_hint")}
            </p>
          </div>

          <div className="space-y-2">
            <Label htmlFor="create-user-email">
              {t("users_field_email")}
            </Label>
            <Input
              id="create-user-email"
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="user@example.com"
              className="text-sm"
              aria-describedby="create-user-email-hint"
            />
            <p id="create-user-email-hint" className="text-xs text-muted-foreground">
              {t("users_create_email_hint")}
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="create-user-role">
              {t("users_field_role")}
            </Label>
            <Select value={role} onValueChange={(v: "user" | "admin") => setRole(v)}>
              <SelectTrigger id="create-user-role" className="text-sm" aria-describedby="create-user-role-hint">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="user">{t("users_role_user")}</SelectItem>
                <SelectItem value="admin">{t("users_role_admin")}</SelectItem>
              </SelectContent>
            </Select>
            <RoleHint id="create-user-role-hint" role={role} />
          </div>

          {err && <MessageLine kind="error" message={err} />}

          <DialogFooter>
            <Button type="button" variant="outline" disabled={submitting} onClick={() => { setOpen(false); reset(); }}>
              {t("common:cancel")}
            </Button>
            <Button type="submit" disabled={submitting} className="gap-1.5">
              {submitting ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <Plus className="h-4 w-4" />
              )}
              {t("users_create_btn")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
