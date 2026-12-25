import { useEffect, useState } from "react";
import { Link } from "react-router";
import { Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { SegmentedControl } from "@/components/SegmentedControl";
import { quotaCaps, quotaDraft, type QuotaDraft } from "@/components/quota.utils";
import { QuotaFields } from "@/components/QuotaFields";
import { ErrorState, Loading } from "@/components/States";
import { api } from "@/lib/api";
import { useAsync, useAsyncAction } from "@/lib/hooks";
import type { QuotaView, SelfServiceQuotaSettings } from "@/lib/types";

type Mode = "default" | "custom";

const modeOf = (quota: QuotaView): Mode => (quota.custom ? "custom" : "default");

/** UserQuotaCard sets a user's own caps, which win over the default quota until they are removed. */
export function UserQuotaCard({ userId }: { userId: string }) {
  const { t } = useTranslation("admin");
  const quotas = useAsync(() => api.getUserQuotas(userId), [userId]);
  const defaults = useAsync(api.getSelfServiceQuota, []);
  const [mode, setMode] = useState<Mode>("default");
  const [draft, setDraft] = useState<QuotaDraft>(() => quotaDraft({}));
  const { run, busy, message, clear } = useAsyncAction();

  const saved = quotas.data;
  useEffect(() => {
    if (!saved) return;
    setMode(modeOf(saved));
    setDraft(quotaDraft(saved));
  }, [saved]);

  const caps = quotaCaps(draft);
  const custom = mode === "custom";
  const capsChanged = !!saved && JSON.stringify(draft) !== JSON.stringify(quotaDraft(saved));
  const dirty = !!saved && (mode !== modeOf(saved) || (custom && capsChanged));

  async function save() {
    if (!saved) return;
    const stored = custom
      ? caps && (await run(() => api.setUserQuotas(userId, caps, saved.revision), t("user_quota_saved")))
      : await run(() => api.clearUserQuotas(userId), t("user_quota_cleared"));
    if (stored) quotas.reload();
  }

  if (quotas.loading && !saved) return <Loading label={t("common:loading")} />;
  if (quotas.error) {
    return (
      <Card>
        <CardHeader><CardTitle>{t("users_quotas")}</CardTitle></CardHeader>
        <CardContent><ErrorState error={quotas.error} onRetry={quotas.reload} /></CardContent>
      </Card>
    );
  }

  return (
    <Card>
      <CardHeader layout="row">
        <CardTitle>{t("users_quotas")}</CardTitle>
        <SegmentedControl
          label={t("user_quota_source")}
          value={mode}
          onChange={(next) => {
            setMode(next);
            clear();
          }}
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
              <QuotaFields
                idPrefix="user-quota"
                draft={draft}
                disabled={busy}
                onChange={(change) => {
                  setDraft((current) => ({ ...current, ...change }));
                  clear();
                }}
              />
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
        <Button size="sm" disabled={!dirty || quotas.loading || (custom && !caps)} loading={busy} onClick={() => void save()}>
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
          cpu: cap(settings.max_cpu_milli, (n) => t("user_quota_cores", { n: n / 1000 })),
          storage: cap(settings.max_storage_gb, (n) => t("user_quota_gb", { n })),
        }),
      })}
    </p>
  );
}
