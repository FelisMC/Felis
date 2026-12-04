import * as React from "react";
import { cn } from "@/lib/utils";

export const Card = React.forwardRef<
  HTMLDivElement,
  React.HTMLAttributes<HTMLDivElement>
>(({ className, ...props }, ref) => (
  <div
    ref={ref}
    className={cn(
      "rounded-lg border border-border bg-card text-card-foreground shadow-[0_1px_2px_rgba(0,0,0,0.03)]",
      "transition-[border-color,background-color,box-shadow] duration-150 dark:shadow-none",
      className,
    )}
    {...props}
  />
));
Card.displayName = "Card";

export const CardHeader = React.forwardRef<
  HTMLDivElement,
  React.HTMLAttributes<HTMLDivElement> & { layout?: "stack" | "row" }
>(({ className, layout = "stack", ...props }, ref) => (
  <div
    ref={ref}
    className={cn(
      "flex border-b border-border/60 px-3.5 py-2.5 last:border-b-0",
      layout === "row" ? "flex-row flex-wrap items-center justify-between gap-3" : "flex-col gap-1",
      className,
    )}
    {...props}
  />
));
CardHeader.displayName = "CardHeader";

export const CardTitle = React.forwardRef<
  HTMLHeadingElement,
  React.HTMLAttributes<HTMLHeadingElement>
>(({ className, ...props }, ref) => (
  <h3
    ref={ref}
    className={cn("text-xs font-medium leading-5 tracking-tight text-foreground [&_svg]:size-3.5 [&_svg]:shrink-0", className)}
    {...props}
  />
));
CardTitle.displayName = "CardTitle";

export const CardContent = React.forwardRef<
  HTMLDivElement,
  React.HTMLAttributes<HTMLDivElement>
>(({ className, ...props }, ref) => (
  <div ref={ref} className={cn("p-3.5", className)} {...props} />
));
CardContent.displayName = "CardContent";

export const CardFooter = React.forwardRef<
  HTMLDivElement,
  React.HTMLAttributes<HTMLDivElement>
>(({ className, ...props }, ref) => (
  <div ref={ref} className={cn("flex flex-wrap items-center justify-between gap-3 border-t border-border/60 bg-muted/40 px-3.5 py-2.5", className)} {...props} />
));
CardFooter.displayName = "CardFooter";
