import { useTranslation } from "react-i18next";
import { ErrorState, Loading } from "@/components/States";
import { Callout } from "@/components/ui/callout";
import { FormField } from "@/components/ui/form-field";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { CollaboratorRole } from "@/lib/types";

interface CollaboratorFieldsProps {
  server: string;
  role: CollaboratorRole;
  disabled: boolean;
  onServerChange: (next: string) => void;
  onRoleChange: (next: CollaboratorRole) => void;
}

/** CollaboratorFields picks the server and role that let a user sign in while the platform is in team mode. */
export function CollaboratorFields({ server, role, disabled, onServerChange, onRoleChange }: CollaboratorFieldsProps) {
  const { t } = useTranslation("admin");
  const fleet = useAsync(api.fleet, []);

  if (fleet.error) return <ErrorState error={fleet.error} onRetry={fleet.reload} />;
  if (!fleet.data) return <Loading />;

  const servers = fleet.data.filter((s) => !s.system && !s.retiring);
  if (servers.length === 0) {
    return (
      <Callout tone="warning">
        <p>{t("users_setup_link_collaborator")}</p>
        <p>{t("users_setup_link_no_servers")}</p>
      </Callout>
    );
  }

  return (
    <div className="space-y-4">
      <p className="text-sm">{t("users_setup_link_collaborator")}</p>
      <FormField id="setup-link-server" label={t("assign_server_label")}>
        <Select value={server} disabled={disabled} onValueChange={onServerChange}>
          <SelectTrigger id="setup-link-server"><SelectValue placeholder={t("entry_select_server")} /></SelectTrigger>
          <SelectContent>
            {servers.map((s) => <SelectItem key={s.name} value={s.name}>{s.displayName || s.name}</SelectItem>)}
          </SelectContent>
        </Select>
      </FormField>
      <FormField id="setup-link-role" label={t("servers:collaborator_role_label")} hint={t(`servers:collaborator_role_${role}_hint`)}>
        <Select value={role} disabled={disabled} onValueChange={(next) => onRoleChange(next as CollaboratorRole)}>
          <SelectTrigger id="setup-link-role"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="operator">{t("servers:collaborator_role_operator")}</SelectItem>
            <SelectItem value="manager">{t("servers:collaborator_role_manager")}</SelectItem>
          </SelectContent>
        </Select>
      </FormField>
    </div>
  );
}
