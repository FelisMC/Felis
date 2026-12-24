import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { ChevronRight } from "lucide-react";
import { cn } from "@/lib/utils";

const summaryVariants = cva(
  [
    "flex cursor-pointer list-none items-center font-medium text-muted-foreground transition-colors hover:text-foreground",
    "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden",
  ],
  {
    variants: {
      size: {
        default: "gap-2 text-sm [&_svg]:size-4",
        sm: "gap-1.5 text-xs [&_svg]:size-3.5",
      },
    },
    defaultVariants: { size: "default" },
  },
);

export interface DisclosureSummaryProps
  extends React.HTMLAttributes<HTMLElement>,
    VariantProps<typeof summaryVariants> {}

/** DisclosureSummary is the chevron header of a <details className="group"> section. */
export function DisclosureSummary({ className, size, children, ...props }: DisclosureSummaryProps) {
  return (
    <summary className={cn(summaryVariants({ size }), className)} {...props}>
      <ChevronRight className="shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" />
      {children}
    </summary>
  );
}
