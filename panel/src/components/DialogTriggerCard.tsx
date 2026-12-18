import * as React from "react";
import { ChevronRight, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

interface DialogTriggerCardProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  icon: LucideIcon;
  label: string;
  description: string;
}

/** DialogTriggerCard is the full-width card button that opens a settings dialog. */
export const DialogTriggerCard = React.forwardRef<HTMLButtonElement, DialogTriggerCardProps>(
  ({ icon: Icon, label, description, className, ...props }, ref) => (
    <button
      ref={ref}
      type="button"
      className={cn(
        "group flex w-full items-center gap-3 rounded-xl border border-border bg-card p-4 text-left",
        "transition-colors hover:border-primary/40 hover:bg-accent focus:outline-none",
        className,
      )}
      {...props}
    >
      <Icon className="h-5 w-5 shrink-0 text-primary" />
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium">{label}</p>
        <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
      </div>
      <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
    </button>
  ),
);
DialogTriggerCard.displayName = "DialogTriggerCard";
