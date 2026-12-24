import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export function Card({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      className={cn(
        "rounded-lg border border-border bg-card text-card-foreground shadow-[0_1px_2px_rgba(0,0,0,0.03)]",
        "transition-[border-color,background-color,box-shadow] duration-150 dark:shadow-none",
        className,
      )}
      {...props}
    />
  );
}

export function CardHeader({
  className,
  layout = "stack",
  ...props
}: ComponentProps<"div"> & { layout?: "stack" | "row" }) {
  return (
    <div
      className={cn(
        "flex border-b border-border/60 px-3.5 py-2.5 last:border-b-0",
        layout === "row" ? "flex-row flex-wrap items-center justify-between gap-3" : "flex-col gap-1",
        className,
      )}
      {...props}
    />
  );
}

export function CardTitle({ className, ...props }: ComponentProps<"h3">) {
  return (
    <h3
      className={cn("text-xs font-medium leading-5 tracking-tight text-foreground [&_svg]:size-3.5 [&_svg]:shrink-0", className)}
      {...props}
    />
  );
}

export function CardContent({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("p-3.5", className)} {...props} />;
}

export function CardFooter({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 border-t border-border/60 bg-muted/40 px-3.5 py-2.5",
        className,
      )}
      {...props}
    />
  );
}
