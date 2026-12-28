import { useTranslation } from "react-i18next";
import { useCapabilities } from "@/lib/features";
import type { UserView } from "@/lib/types";

/** RoleHint says what a platform role may do, on installations that manage servers. */
export function RoleHint({ id, role }: { id: string; role: UserView["role"] }) {
  const { t } = useTranslation("admin");
  const { configLoaded, nano, loaded, isTeamMode } = useCapabilities();
  if (!configLoaded || nano) return null;
  const userHint = loaded && isTeamMode ? "users_role_user_hint_team" : "users_role_user_hint";
  return (
    <p id={id} className="text-xs text-muted-foreground">
      {t(role === "admin" ? "users_role_admin_hint" : userHint)}
    </p>
  );
}
