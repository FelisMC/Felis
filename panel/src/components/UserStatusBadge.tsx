import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

interface Props {
  disabled: boolean;
  deleted?: boolean;
  className?: string;
}

function statusKey(disabled: boolean, deleted: boolean) {
  if (deleted) return "users_status_deleted";
  return disabled ? "users_status_disabled" : "users_status_active";
}

export function UserStatusBadge({ disabled, deleted = false, className }: Props) {
  const { t } = useTranslation("admin");
  const blocked = disabled || deleted;
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 text-xs",
        blocked ? "text-destructive" : "text-muted-foreground",
        className,
      )}
    >
      <span
        aria-hidden="true"
        className={cn("h-[5.5px] w-[5.5px] shrink-0 rounded-full", blocked ? "bg-destructive" : "bg-primary")}
      />
      {t(statusKey(disabled, deleted))}
    </span>
  );
}
