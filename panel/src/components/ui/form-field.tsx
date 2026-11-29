import * as React from "react";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { cn } from "@/lib/utils";

export function FormField({
  id,
  label,
  hint,
  error,
  className,
  children,
}: {
  id: string;
  label: React.ReactNode;
  hint?: React.ReactNode;
  error?: string | null;
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <div className={cn("space-y-2", className)}>
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint && <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p>}
      {error && <InlineError message={error} />}
    </div>
  );
}

export function SettingToggleRow({
  id,
  label,
  hint,
  className,
  control,
}: {
  id: string;
  label: React.ReactNode;
  hint?: React.ReactNode;
  className?: string;
  control: React.ReactNode;
}) {
  return (
    <label
      htmlFor={id}
      className={cn("flex min-h-12 cursor-pointer items-center justify-between gap-4 text-sm", className)}
    >
      <span className="space-y-1">
        <span className="block">{label}</span>
        {hint && <span className="block text-xs leading-relaxed text-muted-foreground">{hint}</span>}
      </span>
      {control}
    </label>
  );
}
