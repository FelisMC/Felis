import { Check, Copy, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { useClipboard } from "@/lib/hooks";

/** CopyButton is the icon button that copies text and shows whether the copy succeeded. */
export function CopyButton({ text, label }: { text: string; label: string }) {
  const { t } = useTranslation("common");
  const { state, copy } = useClipboard();
  const title = state === "failed" ? t("copy_failed") : label;
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      className="shrink-0"
      onClick={() => void copy(text)}
      aria-label={title}
      title={title}
    >
      {state === "idle" && <Copy className="h-3.5 w-3.5" />}
      {state === "copied" && <Check className="h-3.5 w-3.5 text-emerald-500" />}
      {state === "failed" && <X className="h-3.5 w-3.5 text-destructive" />}
    </Button>
  );
}

/** CopyField shows one line of text next to a button that copies it. */
export function CopyField({ text, label }: { text: string; label: string }) {
  return (
    <div className="flex items-center gap-2 rounded-md border border-border/60 bg-muted/40 py-1 pl-3 pr-1">
      <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap py-1 font-mono text-xs text-foreground" title={text}>
        {text}
      </code>
      <CopyButton text={text} label={label} />
    </div>
  );
}
