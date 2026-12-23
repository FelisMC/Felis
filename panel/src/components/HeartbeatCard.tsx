import { useState } from "react";
import { Activity, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { SettingsCard } from "@/components/SettingsCard";
import { api } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import { cn } from "@/lib/utils";

/** looksLikeURL mirrors the server's check: an http(s) URL with a host and no spaces. */
function looksLikeURL(s: string): boolean {
  try {
    const u = new URL(s);
    return (u.protocol === "http:" || u.protocol === "https:") && u.host !== "" && !/\s/.test(s);
  } catch {
    return false;
  }
}

// The stored address never comes back in full because its path contains the check secret.
const emptyDraft = () => ({ url: "" });

export function HeartbeatCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getHeartbeat, emptyDraft);
  const { saved, disabled } = form;
  const [confirmClear, setConfirmClear] = useState(false);
  const typed = form.draft?.url.trim() ?? "";
  const valid = looksLikeURL(typed);
  const invalid = typed !== "" && !valid;

  return (
    <>
      <SettingsCard
        icon={Activity}
        title={t("heartbeat_title")}
        badge={saved && <Badge variant={saved.set ? "default" : "muted"}>{t(saved.set ? "heartbeat_set" : "heartbeat_unset")}</Badge>}
        description={t("heartbeat_description")}
        loadingText={t("heartbeat_loading")}
        form={form}
        valid={valid}
        footnote={t("heartbeat_footer")}
        saveLabel={t("heartbeat_save")}
        onSave={() => void form.save((_, { revision }) => api.setHeartbeat(typed, revision), t("heartbeat_saved"))}
        action={
          saved?.set && (
            <Button variant="outline" disabled={disabled} onClick={() => setConfirmClear(true)}>
              <Trash2 />
              {t("heartbeat_clear")}
            </Button>
          )
        }
      >
        {saved?.set && <p className="text-sm">{t("heartbeat_current", { url: saved.display })}</p>}
        <div className="space-y-2">
          <Label htmlFor="heartbeat-url">{t(saved?.set ? "heartbeat_replace" : "heartbeat_url")}</Label>
          <Input
            id="heartbeat-url"
            type="url"
            inputMode="url"
            value={form.draft?.url ?? ""}
            disabled={disabled}
            placeholder="https://hc-ping.com/…"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={invalid}
            onChange={(e) => form.edit({ url: e.target.value })}
          />
          <p className={cn("text-xs leading-relaxed", invalid ? "text-destructive" : "text-muted-foreground")}>{t("heartbeat_url_hint")}</p>
        </div>
      </SettingsCard>
      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t("heartbeat_clear")}
        description={t("heartbeat_clear_confirm")}
        confirmLabel={t("heartbeat_clear")}
        onConfirm={async () => form.replace(await api.clearHeartbeat(), t("heartbeat_cleared"))}
      />
    </>
  );
}
