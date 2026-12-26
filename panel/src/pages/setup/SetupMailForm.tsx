import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { MailActions } from "@/components/mail-settings/MailActions";
import { MailFields } from "@/components/mail-settings/MailFields";
import { useMailSettings } from "@/components/mail-settings/useMailSettings";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError, isTransient } from "@/lib/api";
import { STATUS_POLL_FAST_MS, useConfig, usePolling } from "@/lib/hooks";
import { SetupOptionCard } from "./SetupOptionCard";
import type { ReportDirty } from "./useStepLeave";

export function SetupMailForm({
  skipped,
  onSkipChange,
  onSaved,
  onDirty,
}: {
  skipped: boolean;
  onSkipChange: (next: boolean) => void;
  onSaved: () => void;
  onDirty: ReportDirty;
}) {
  const { t } = useTranslation("auth");
  const nano = Boolean(useConfig()?.nano);
  const form = useMailSettings(onSaved);
  const { query, message } = form;
  const dirty = form.dirty && !skipped;
  usePolling(query.reload, isTransient(query.error) ? STATUS_POLL_FAST_MS : null);

  useEffect(() => {
    onDirty("mail", dirty);
  }, [onDirty, dirty]);

  return (
    <div className="space-y-5">
      <div role="radiogroup" className="grid gap-3 md:grid-cols-2">
        <SetupOptionCard
          active={!skipped}
          title={t("setup_mail_enable_label")}
          description={t("setup_mail_enable_desc")}
          onSelect={() => onSkipChange(false)}
        />
        <SetupOptionCard
          active={skipped}
          title={t("setup_mail_skip_label")}
          description={t(nano ? "setup_mail_skip_desc_nano" : "setup_mail_skip_desc")}
          onSelect={() => onSkipChange(true)}
        />
      </div>

      {skipped ? (
        <p className="rounded-md border border-border/80 bg-muted/25 px-3.5 py-3 text-xs leading-relaxed text-muted-foreground">
          {t("setup_mail_skipped_notice")}
        </p>
      ) : (
        <div className="space-y-4 border-t border-border/70 pt-5">
          {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
          <MailFields idPrefix="setup-mail" form={form} />
          {message && <MessageLine kind={message.kind} message={message.text} />}
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
            <p className="max-w-lg text-xs leading-relaxed text-muted-foreground">{t("setup_mail_policy_note")}</p>
            <MailActions form={form} />
          </div>
        </div>
      )}
    </div>
  );
}
