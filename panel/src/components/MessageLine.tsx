import { AlertCircle, CheckCircle2 } from "lucide-react";
import { cn } from "@/lib/utils";

interface Props {
  kind: "error" | "success";
  message: string;
  /** Error-only: smaller text without border or icon. */
  compact?: boolean;
  className?: string;
}

const ICON = { error: AlertCircle, success: CheckCircle2 };

const STYLE = {
  error: "border-destructive/20 bg-destructive/10 text-destructive",
  success: "border-emerald-500/20 bg-emerald-500/10 text-emerald-500",
};

const COMPACT_STYLE = "bg-destructive/10 text-destructive";

// A failure interrupts the screen reader (alert); a success waits for it to finish (status).
const ROLE = { error: "alert", success: "status" } as const;

export function MessageLine({ kind, message, compact, className }: Props) {
  if (compact) {
    return (
      <p
        role={ROLE[kind]}
        className={cn(
          "animate-slide-down rounded-md p-2.5 text-xs font-medium",
          COMPACT_STYLE,
          className,
        )}
      >
        {message}
      </p>
    );
  }
  const Icon = ICON[kind];
  return (
    <div
      role={ROLE[kind]}
      className={cn(
        "flex animate-slide-down items-center gap-2 rounded-md border p-3 text-sm",
        STYLE[kind],
        className,
      )}
    >
      <Icon className="h-4 w-4 shrink-0" />
      <p className="min-w-0">{message}</p>
    </div>
  );
}

export function InlineError({ message, className }: { message?: string | null; className?: string }) {
  if (!message) return null;
  return (
    <p role="alert" className={cn("animate-slide-down text-sm text-destructive", className)}>
      {message}
    </p>
  );
}
