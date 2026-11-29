import { useTranslation } from "react-i18next";
import { PlatformRoles, type PlatformRoleValue } from "@/lib/domain";
import { cn } from "@/lib/utils";

export const ROLE_LABEL_KEY: Record<PlatformRoleValue, string> = {
  [PlatformRoles.Owner]: "users_role_owner",
  [PlatformRoles.Admin]: "users_role_admin",
  [PlatformRoles.User]: "users_role_user",
};

export function RoleBadge({ role }: { role: PlatformRoleValue }) {
  const { t } = useTranslation("admin");
  return (
    <span
      className={cn(
        "inline-flex items-center text-xs",
        role === PlatformRoles.Owner ? "font-medium text-foreground" : "text-muted-foreground",
      )}
    >
      {t(ROLE_LABEL_KEY[role])}
    </span>
  );
}
