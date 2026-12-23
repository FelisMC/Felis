import type { ReactNode } from "react";
import { Loader2, Save, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import type { ActionMessage, AsyncState } from "@/lib/hooks";
import { cn } from "@/lib/utils";

/** The part of a settings form its card shows; useSettingsDraft returns one. */
interface SettingsForm {
  query: Pick<AsyncState<unknown>, "loading" | "error">;
  dirty: boolean;
  busy: boolean;
  message: ActionMessage | null;
  discard: () => void;
}

/** SettingsCard is the shell of a card that loads, edits and saves one settings document. */
export function SettingsCard({
  icon: Icon,
  title,
  badge,
  description,
  loadingText,
  form,
  valid = true,
  footnote,
  saveLabel,
  onSave,
  action,
  contentClassName,
  children,
}: {
  icon: LucideIcon;
  title: ReactNode;
  badge?: ReactNode;
  description?: ReactNode;
  loadingText: ReactNode;
  form: SettingsForm;
  valid?: boolean;
  /** Shown beside the buttons while nothing is unsaved. */
  footnote: ReactNode;
  saveLabel: ReactNode;
  onSave: () => void;
  /** One more button beside Save, such as clearing the setting. */
  action?: ReactNode;
  contentClassName?: string;
  children: ReactNode;
}) {
  const { t } = useTranslation("admin");
  const { query, dirty, busy, message, discard } = form;
  return (
    <Card>
      <CardHeader layout="row" className="justify-start gap-3">
        <span className="shrink-0 text-primary">
          <Icon className="h-4 w-4" aria-hidden="true" />
        </span>
        <CardTitle>{title}</CardTitle>
        {badge}
      </CardHeader>
      <CardContent className={cn("space-y-4", contentClassName)} aria-busy={query.loading}>
        {description && <p className="text-sm leading-relaxed text-muted-foreground">{description}</p>}
        {query.loading && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {loadingText}
          </p>
        )}
        {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
        {children}
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter className="flex-wrap gap-2">
        <p className="text-xs text-muted-foreground">{dirty ? t("platform_unsaved") : footnote}</p>
        <div className="flex flex-wrap gap-2">
          {action}
          {dirty && (
            <Button variant="outline" disabled={busy} onClick={discard}>
              {t("platform_discard")}
            </Button>
          )}
          <Button disabled={!dirty || !valid} loading={busy} onClick={onSave}>
            {!busy && <Save />}
            {saveLabel}
          </Button>
        </div>
      </CardFooter>
    </Card>
  );
}
