import { ChevronDown, ChevronUp } from "lucide-react";
import { cn } from "@/lib/utils";

export function ExpandToggle({
  expanded,
  onToggle,
  label,
  className,
}: {
  expanded: boolean;
  onToggle: () => void;
  label: string;
  className?: string;
}) {
  const Icon = expanded ? ChevronUp : ChevronDown;
  return (
    <button
      type="button"
      aria-expanded={expanded}
      aria-label={label}
      onClick={(e) => {
        e.stopPropagation();
        onToggle();
      }}
      className={cn(
        "shrink-0 rounded focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
        className,
      )}
    >
      <Icon className="h-4 w-4" />
    </button>
  );
}
