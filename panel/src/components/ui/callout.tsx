import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const calloutVariants = cva(
  "grid gap-2 rounded-lg border p-3 text-xs leading-relaxed",
  {
    variants: {
      tone: {
        warning: "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300",
        destructive: "border-destructive/30 bg-destructive/5 text-destructive",
        success: "border-emerald-500/35 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300",
        info: "border-primary/30 bg-primary/5 text-foreground",
        neutral: "border-border bg-muted/40 text-muted-foreground",
      },
    },
    defaultVariants: { tone: "neutral" },
  },
);

export interface CalloutProps
  extends React.HTMLAttributes<HTMLDivElement>,
    VariantProps<typeof calloutVariants> {}

export function Callout({ className, tone = "neutral", role, ...props }: CalloutProps) {
  const defaultRole = tone === "destructive" || tone === "warning" ? "alert" : "status";
  return (
    <div
      role={role ?? defaultRole}
      className={cn(calloutVariants({ tone }), className)}
      {...props}
    />
  );
}
