import { useState } from "react";
import { ChevronDown, ChevronUp, Loader2, Save, ServerCog } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter } from "@/components/ui/card";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Switch } from "@/components/ui/switch";
import { MessageLine } from "@/components/MessageLine";
import { quotaCaps, quotaDraft } from "@/components/quota.utils";
import { QuotaFields } from "@/components/QuotaFields";
import { api, humanizeError } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import type { SelfServiceQuotaSettings } from "@/lib/types";
import { cn } from "@/lib/utils";

const draftOf = (quota: SelfServiceQuotaSettings) => ({ enabled: quota.enabled, ...quotaDraft(quota) });

/** SelfServiceQuotaCard edits the quota of every user without one of their own. */
export function SelfServiceQuotaCard() {
  const { t } = useTranslation("admin");
  const { query, saved, draft, dirty, busy, message, disabled, edit, discard, save } = useSettingsDraft(api.getSelfServiceQuota, draftOf);
  const [expanded, setExpanded] = useState(false);
  const caps = draft && quotaCaps(draft);

  function submit() {
    if (!caps) return;
    void save(
      ({ enabled }, { revision }) => api.setSelfServiceQuota({ enabled, ...caps, revision }),
      t("self_service_saved"),
    );
  }

  return (
    <Card className="overflow-hidden">
      <button
        type="button"
        aria-expanded={expanded}
        onClick={() => setExpanded((v) => !v)}
        className={cn(
          "flex w-full items-center justify-between gap-3 border-b border-border/60 px-3.5 py-2.5 text-left",
          "transition-colors last:border-b-0 hover:bg-accent/40 focus-visible:outline-hidden",
          "focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/40",
        )}
      >
        <span className="flex min-w-0 flex-1 items-center gap-2.5">
          <span className="shrink-0 text-primary"><ServerCog className="h-3.5 w-3.5" /></span>
          <span className="shrink-0 text-xs font-medium leading-5 tracking-tight text-foreground">{t("self_service_title")}</span>
          {saved && (
            <Badge className="shrink-0" variant={saved.enabled ? "default" : "muted"}>
              {t(saved.enabled ? "self_service_on" : "self_service_off")}
            </Badge>
          )}
          {!expanded && (
            <span className="min-w-0 truncate text-xs text-muted-foreground">{t("self_service_description")}</span>
          )}
        </span>
        <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md border border-border bg-card text-muted-foreground">
          {expanded ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
        </span>
      </button>
      {expanded && (
        <>
          <CardContent className="space-y-4">
            <p className="text-xs leading-relaxed text-muted-foreground">{t("self_service_description")}</p>
            {query.loading && (
              <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                {t("self_service_loading")}
              </p>
            )}
            {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
            <SettingToggleRow
              id="self-service-enabled"
              label={t("self_service_enabled")}
              hint={t("self_service_enabled_hint")}
              control={
                <Switch
                  id="self-service-enabled"
                  checked={draft?.enabled ?? false}
                  disabled={disabled}
                  onCheckedChange={(enabled) => edit({ enabled })}
                />
              }
            />
            <div className="grid gap-4 border-t border-border/60 pt-3.5 md:grid-cols-2">
              <QuotaFields idPrefix="self-service" draft={draft} disabled={disabled || !draft?.enabled} onChange={edit} />
            </div>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("self_service_caps_hint")}</p>
            {draft && !caps && <MessageLine kind="error" message={t("self_service_invalid")} />}
            {message && <MessageLine kind={message.kind} message={message.text} />}
          </CardContent>
          <CardFooter className="flex-wrap gap-2">
            <p className="text-xs text-muted-foreground">{t(dirty ? "platform_unsaved" : "settings_live")}</p>
            <div className="flex flex-wrap gap-2">
              {dirty && (
                <Button variant="outline" size="sm" disabled={busy} onClick={discard}>
                  {t("platform_discard")}
                </Button>
              )}
              <Button size="sm" disabled={!dirty || !caps} loading={busy} onClick={submit}>
                {!busy && <Save />}
                {t("self_service_save")}
              </Button>
            </div>
          </CardFooter>
        </>
      )}
    </Card>
  );
}
