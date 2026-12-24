import type { ComponentProps } from "react";
import * as LabelPrimitive from "@radix-ui/react-label";
import { cn } from "@/lib/utils";

export function Label({ className, ...props }: ComponentProps<typeof LabelPrimitive.Root>) {
  return (
    <LabelPrimitive.Root
      className={cn(
        "block text-xs font-medium leading-5 text-foreground peer-disabled:cursor-not-allowed peer-disabled:opacity-65",
        className,
      )}
      {...props}
    />
  );
}
