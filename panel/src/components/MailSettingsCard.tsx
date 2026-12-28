import { Loader2, Mail } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { AlertMailNotice } from "@/components/AlertMailNotice";
import { MailActions } from "@/components/mail-settings/MailActions";
import { MailFields } from "@/components/mail-settings/MailFields";
import { useMailSettings } from "@/components/mail-settings/useMailSettings";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import { useConfig, useRefreshSignal, useUnsavedGuard } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { MailSettings } from "@/lib/types";

const MAIL_SOURCE_VARIANT: Record<MailSettings["source"], NonNullable<BadgeProps["variant"]>> = {
  none: "warning",
  panel: "default",
  host: "muted",
};

export function MailSettingsCard() {
  const { t } = useTranslation("admin");
  const { identity, revalidate } = useTier();
  const nano = Boolean(useConfig()?.nano);
  const form = useMailSettings(() => void revalidate());
  const { query, saved, dirty, message } = form;
  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center gap-3">
        <span className="shrink-0 text-primary"><Mail className="h-4 w-4" /></span>
        <CardTitle>{t("mail_title")}</CardTitle>
        <Badge variant={saved ? MAIL_SOURCE_VARIANT[saved.source] : "muted"}>
          {t(saved ? `mail_source_${saved.source}` : "mail_source_loading")}
        </Badge>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("mail_description")}</p>
        {!nano && identity?.mail_available && <AlertMailNotice />}
        {query.loading && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("mail_loading")}
          </p>
        )}
        {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
        <MailFields idPrefix="mail" form={form} />
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter className="flex-wrap gap-2">
        <p className="text-xs text-muted-foreground">{t(dirty ? "mail_unsaved" : "mail_save_hint")}</p>
        <MailActions form={form} />
      </CardFooter>
    </Card>
  );
}
