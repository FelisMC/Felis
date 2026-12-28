import { useTranslation } from "react-i18next";
import { UserPicker, type AssignUser } from "@/components/AssignServerDialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { OwnerChoice } from "./createServer.utils";

interface ServerOwnerFieldProps {
  account?: string;
  canAssignOthers: boolean;
  owner: OwnerChoice;
  ownerUser: AssignUser | null;
  onOwnerChange: (next: OwnerChoice) => void;
  onOwnerUserChange: (next: AssignUser) => void;
}

export function ServerOwnerField({
  account,
  canAssignOthers,
  owner,
  ownerUser,
  onOwnerChange,
  onOwnerUserChange,
}: ServerOwnerFieldProps) {
  const { t } = useTranslation("servers");
  return (
    <div className="grid gap-2">
      <Label htmlFor="cs-owner">{t("create_server_owner")}</Label>
      <Select value={owner} onValueChange={(v) => onOwnerChange(v as OwnerChoice)}>
        <SelectTrigger id="cs-owner" aria-describedby="cs-owner-hint"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="me">{account ? t("create_server_owner_me_named", { account }) : t("create_server_owner_me")}</SelectItem>
          {canAssignOthers && <SelectItem value="other">{t("create_server_owner_other")}</SelectItem>}
          <SelectItem value="none">{t("create_server_owner_none")}</SelectItem>
        </SelectContent>
      </Select>
      {owner === "other" && <UserPicker exclude={account} picked={ownerUser} onPick={onOwnerUserChange} />}
      <p id="cs-owner-hint" className="text-xs text-muted-foreground">
        {t(owner === "none" ? "create_server_owner_none_hint" : "create_server_owner_hint")}
      </p>
    </div>
  );
}
