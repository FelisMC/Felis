import type { ReactNode } from "react";
import { UserRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { CopyButton } from "@/components/CopyButton";
import { ROLE_LABEL_KEY } from "@/components/RoleBadge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { Identity } from "@/lib/types";

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid gap-1 sm:grid-cols-[8rem_1fr] sm:items-center sm:gap-4">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 items-center gap-1.5">{children}</dd>
    </div>
  );
}

function CopyableValue({ text }: { text: string }) {
  const { t } = useTranslation("common");
  return (
    <>
      <code className="min-w-0 break-all font-mono text-xs text-foreground">{text}</code>
      <CopyButton text={text} label={t("copy")} />
    </>
  );
}

export function ProfileCard({ identity, collaborators }: { identity: Identity; collaborators: boolean }) {
  const { t } = useTranslation("account");
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <UserRound className="h-4 w-4 text-primary" /> {t("profile_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <dl className="space-y-3">
          {identity.username && <Row label={t("profile_username")}><CopyableValue text={identity.username} /></Row>}
          <Row label={t("profile_role")}>{t(`admin:${ROLE_LABEL_KEY[identity.role]}`)}</Row>
          <Row label={t("account_id")}><CopyableValue text={identity.user_id} /></Row>
        </dl>
        <div className="space-y-1 text-xs leading-relaxed text-muted-foreground">
          <p>{t("profile_username_hint")}</p>
          {collaborators && <p>{t("profile_username_collaborator_hint")}</p>}
        </div>
      </CardContent>
    </Card>
  );
}
