import { Link } from "react-router";
import { Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { SegmentedControl } from "@/components/SegmentedControl";
import { quotaCaps, quotaDraft } from "@/components/quota.utils";
import { QuotaFields } from "@/components/QuotaFields";
import { ErrorState, Loading } from "@/components/States";
import { api } from "@/lib/api";
import { useAsync, useSettingsDraft } from "@/lib/hooks";
import type { QuotaView, SelfServiceQuotaSettings } from "@/lib/types";

const draftOf = (quota: QuotaView) => ({ custom: quota.custom, ...quotaDraft(quota) });

/** UserQuotaCard sets a user's own caps, which win over the default quota until they are removed. */
export function UserQuotaCard({ userId }: { userId: string }) {
  const { t } = useTranslation("admin");
  const { query, saved, draft, dirty, busy, message, disabled, edit, discard, save } = useSettingsDraft(() => api.getUserQuotas(userId), draftOf);
  const defaults = useAsync(api.getSelfServiceQuota, []);

  if (query.error) {
    return (
      <Card>
        <CardHeader><CardTitle>{t("users_quotas")}</CardTitle></CardHeader>
        <CardContent><ErrorState error={query.error} onRetry={query.reload} /></CardContent>
      </Card>
    );
  }
  if (!saved || !draft) return <Loading label={t("common:loading")} />;

  const { custom } = draft;
  const caps = quotaCaps(draft);

  // Caps typed for a user on the default quota count only while they are set to apply.
  function choose(own: boolean) {
    if (!own && !saved?.custom) discard();
    else edit({ custom: own });
  }

  function submit() {
    void save(
      (_, { revision }) => (custom && caps ? api.setUserQuotas(userId, caps, revision) : api.clearUserQuotas(userId, revision)),
      t(custom ? "user_quota_saved" : "user_quota_cleared"),
    );
  }

  return (
    <Card>
      <CardHeader layout="row">
        <CardTitle>{t("users_quotas")}</CardTitle>
        <SegmentedControl
          label={t("user_quota_source")}
          value={custom ? "custom" : "default"}
          onChange={(next) => choose(next === "custom")}
          segments={[
            { key: "default", label: t("user_quota_mode_default") },
            { key: "custom", label: t("user_quota_mode_custom") },
          ]}
        />
      </CardHeader>
      <CardContent className="space-y-4">
        {custom ? (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <QuotaFields idPrefix="user-quota" draft={draft} disabled={busy} onChange={edit} />
            </div>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("user_quota_custom_hint")}</p>
            {!caps && <MessageLine kind="error" message={t("self_service_invalid")} />}
          </>
        ) : (
          <div className="space-y-2 text-sm leading-relaxed">
            <DefaultSummary settings={defaults.data} loading={defaults.loading} />
            <p className="text-xs text-muted-foreground">
              {t("user_quota_default_where")}{" "}
              <Link to="/admin/users" className="font-medium text-primary underline-offset-4 hover:underline">
                {t("user_quota_default_link")}
              </Link>
            </p>
          </div>
        )}
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter className="justify-end">
        <Button size="sm" disabled={!dirty || disabled || (custom && !caps)} loading={busy} onClick={submit}>
          {!busy && <Save />}
          {t("user_quota_save")}
        </Button>
      </CardFooter>
    </Card>
  );
}

function DefaultSummary({ settings, loading }: { settings: SelfServiceQuotaSettings | null | undefined; loading: boolean }) {
  const { t } = useTranslation("admin");
  if (loading && !settings) return <p className="text-muted-foreground">{t("self_service_loading")}</p>;
  if (!settings) return null;
  if (!settings.enabled) return <p>{t("user_quota_default_off")}</p>;
  const cap = (v: number | null, render: (n: number) => string) => (v == null ? t("self_service_unlimited") : render(v));
  return (
    <p>
      {t("user_quota_default_on", {
        caps: t("user_quota_caps", {
          servers: cap(settings.max_servers, (n) => String(n)),
          memory: cap(settings.max_memory_mb, (n) => t("user_quota_gb", { n: n / 1024 })),
          cpu: cap(settings.max_cpu_milli, (n) => t("user_quota_cores", { n: n / 1000, count: n / 1000 })),
          storage: cap(settings.max_storage_gb, (n) => t("user_quota_gb", { n })),
        }),
      })}
    </p>
  );
}
