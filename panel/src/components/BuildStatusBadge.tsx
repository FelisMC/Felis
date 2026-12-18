import { Badge, type BadgeProps } from "@/components/ui/badge";
import type { BuildStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

const BUILD_STATUS_VARIANT: Record<BuildStatus, NonNullable<BadgeProps["variant"]>> = {
  pending: "warning",
  building: "info",
  succeeded: "success",
  failed: "destructive",
  cancelled: "muted",
};

export function BuildStatusBadge({ status, className, ...props }: Omit<BadgeProps, "variant"> & { status: BuildStatus }) {
  const active = status === "pending" || status === "building";
  return (
    <Badge
      variant={BUILD_STATUS_VARIANT[status]}
      className={cn(active && "animate-status-breathe", className)}
      {...props}
    />
  );
}
