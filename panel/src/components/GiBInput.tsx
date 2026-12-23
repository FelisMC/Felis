import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { hasExplicitUnit } from "@/components/gib.utils";

export function GiBInput({
  id,
  value,
  onChange,
  invalid,
  describedBy,
  disabled,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  invalid?: boolean;
  describedBy?: string;
  disabled?: boolean;
}) {
  const showSuffix = !hasExplicitUnit(value);
  return (
    <div className="relative">
      <Input
        id={id}
        inputMode="text"
        autoComplete="off"
        value={value}
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={invalid || undefined}
        aria-describedby={describedBy}
        className={cn("tabular-nums", showSuffix && "pr-12")}
      />
      {showSuffix && (
        <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-muted-foreground">
          GiB
        </span>
      )}
    </div>
  );
}
