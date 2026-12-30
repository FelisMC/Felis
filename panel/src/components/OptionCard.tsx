import type { LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

/** OptionCard is one choice of a radiogroup, with a line that explains it. */
export function OptionCard({ active, title, description, icon: Icon, disabled, onSelect }: {
  active: boolean;
  title: string;
  description: string;
  icon?: LucideIcon;
  disabled?: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={active}
      disabled={disabled}
      onClick={onSelect}
      className={cn(
        "flex flex-col gap-1.5 rounded-lg border p-3.5 text-left transition-colors disabled:opacity-50",
        active ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
      )}
    >
      <span className="flex items-center gap-2 text-xs font-semibold text-foreground">
        {Icon && <Icon className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
        {title}
      </span>
      <span className="text-[11px] leading-relaxed text-muted-foreground">{description}</span>
    </button>
  );
}
