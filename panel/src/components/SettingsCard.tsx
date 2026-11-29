import type { ReactNode } from "react";
import { Loader2, Save, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { cn } from "@/lib/utils";

export interface SettingsCardMessage {
  kind: "success" | "error";
  text: string;
}

export function SettingsCard({
  icon: Icon,
  title,
  badge,
  description,
  loading,
  loadingText,
  loadError,
  dirty,
  saving,
  saveDisabled,
  statusText,
  discardLabel,
  saveLabel,
  message,
  onDiscard,
  onSave,
  contentClassName,
  extra,
  children,
}: {
  icon: LucideIcon;
  title: ReactNode;
  badge?: ReactNode;
  description?: ReactNode;
  loading?: boolean;
  loadingText?: ReactNode;
  loadError?: string | null;
  dirty: boolean;
  saving: boolean;
  saveDisabled: boolean;
  statusText: ReactNode;
  discardLabel: ReactNode;
  saveLabel: ReactNode;
  message?: SettingsCardMessage | null;
  onDiscard: () => void;
  onSave: () => void;
  contentClassName?: string;
  extra?: ReactNode;
  children: ReactNode;
}) {
  return (
    <Card>
      <CardHeader layout="row" className="justify-start gap-3">
        <span className="shrink-0 text-primary">
          <Icon className="h-4 w-4" aria-hidden="true" />
        </span>
        <CardTitle>{title}</CardTitle>
        {badge}
      </CardHeader>
      <CardContent className={cn("space-y-4", contentClassName)}>
        {description && <p className="text-sm leading-relaxed text-muted-foreground">{description}</p>}
        {loading && loadingText && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {loadingText}
          </p>
        )}
        {loadError && <MessageLine kind="error" message={loadError} />}
        {children}
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter className="flex-wrap gap-2">
        <p className="text-xs text-muted-foreground">{statusText}</p>
        <div className="flex flex-wrap gap-2">
          {dirty && (
            <Button variant="outline" disabled={saving} onClick={onDiscard}>
              {discardLabel}
            </Button>
          )}
          <Button disabled={saveDisabled} loading={saving} onClick={onSave}>
            {!saving && <Save />}
            {saveLabel}
          </Button>
        </div>
      </CardFooter>
      {extra}
    </Card>
  );
}
