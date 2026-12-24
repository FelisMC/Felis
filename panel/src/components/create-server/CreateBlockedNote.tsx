import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import type { ServerQuota } from "@/lib/types";
import { CREATE_BLOCK_TEXT, type CreateBlock } from "./createAccess.utils";

export function CreateBlockedNote({ block, quota }: { block: CreateBlock; quota: ServerQuota | null }) {
  const { t } = useTranslation("servers");
  return (
    <p className="text-xs leading-relaxed text-muted-foreground">
      {t(CREATE_BLOCK_TEXT[block] ?? "self_create_blocked_other", {
        used: quota?.usage.servers,
        limit: quota?.limits?.max_servers,
      })}
      {block === "not_linked" && (
        <>
          {" "}
          <Link to="/account" className="font-medium text-primary hover:underline">{t("claim_go_link")}</Link>
        </>
      )}
    </p>
  );
}
