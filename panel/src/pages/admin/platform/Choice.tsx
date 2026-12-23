import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

interface ChoiceProps<T extends string> {
  value: T;
  options: readonly T[];
  onChange: (v: T) => void;
  disabled?: boolean;
  label: string;
  describe: (v: T) => string;
}

/** Choice is a row of mutually exclusive options that read as one control. */
export function Choice<T extends string>({ value, options, onChange, disabled, label, describe }: ChoiceProps<T>) {
  return (
    <div role="radiogroup" aria-label={label} className="grid gap-2 sm:grid-cols-3">
      {options.map((o) => (
        <Button
          key={o}
          type="button"
          role="radio"
          aria-checked={value === o}
          variant="outline"
          disabled={disabled}
          className={cn(
            "h-auto justify-start whitespace-normal px-3 py-2 text-left active:scale-100",
            value === o && "border-primary/40 bg-primary/5 ring-1 ring-primary/20",
          )}
          onClick={() => onChange(o)}
        >
          {describe(o)}
        </Button>
      ))}
    </div>
  );
}
