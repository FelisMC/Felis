import { useState } from "react";
import { useLocation, useParams, useNavigate } from "react-router-dom";
import { RoleBadge } from "@/components/RoleBadge";
import { UserStatusBadge } from "@/components/UserStatusBadge";
import { UserRound, Mail, Calendar, CheckCircle2, Server, KeyRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { BackLink } from "@/components/BackLink";
import { Button } from "@/components/ui/button";
import { Loading, ErrorState, NotFound } from "@/components/States";
import { PageHeader } from "@/components/PageHeader";
import { UserQuotaCard } from "@/components/UserQuotaCard";
import { AssignServerDialog, userIdentity } from "@/components/AssignServerDialog";
import { api, isNotFound } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { useAsync, useConfig } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { formatAbsolute } from "@/lib/format";
import { EditProfileCard } from "./users/EditProfileCard";
import { LinkedAccountsCard } from "./users/LinkedAccountsCard";
import { SessionsCard } from "./users/SessionsCard";
import { DangerZone } from "./users/UserDangerZone";
import { SetupLinkDialog } from "./users/SetupLinkDialog";

export function UserDetailPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const { identity } = useTier();

  const { data: user, error, loading, reload } = useAsync(
    () => api.getUser(id!),
    [id],
  );
  const [assigning, setAssigning] = useState(false);
  const [linking, setLinking] = useState(() => (location.state as { offerSetupLink?: boolean } | null)?.offerSetupLink === true);
  const config = useConfig();
  const { features } = useFeatures();
  const hasServers = config !== null && !config.nano;
  const showOwnership = hasServers && features.mode === "community";

  if (loading && !user) return <Loading />;
  if (isNotFound(error)) {
    return (
      <NotFound
        title={t("user_not_found_title")}
        body={t("user_not_found_body")}
        linkTo="/admin/users"
        linkLabel={t("users_back_to_list")}
      />
    );
  }
  if (error) return <ErrorState error={error} onRetry={reload} />;
  if (!user) return <Loading />;

  return (
    <div className="space-y-4">
      <PageHeader
        back={<BackLink to="/admin/users" label={t("users_back_to_list")} />}
        icon={UserRound}
        title={user.username}
        subtitle={(
          <div className="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
            {user.email && (
              <span className="inline-flex items-center gap-1">
                <Mail className="h-3 w-3" />
                {user.email}
                {user.email_verified ? (
                  <CheckCircle2 className="h-3 w-3 text-primary" />
                ) : (
                  <span className="text-amber-600 dark:text-amber-400" title={t("users_email_unverified_hint")}>
                    {t("users_email_unverified")}
                  </span>
                )}
              </span>
            )}
            <span className="inline-flex items-center gap-1 font-mono">
              <Calendar className="h-3 w-3" />
              {formatAbsolute(user.created_at, locale)}
            </span>
          </div>
        )}
        actions={(
          <div className="flex flex-wrap items-center gap-2">
            {/* A disabled button gets no hover events, so the tooltip sits on a wrapper. */}
            {showOwnership && (
              <span title={user.disabled ? t("assign_disabled_user") : undefined}>
                <Button variant="outline" size="sm" className="gap-1.5" disabled={user.disabled} onClick={() => setAssigning(true)}>
                  <Server className="h-3.5 w-3.5" />
                  {t("assign_title")}
                </Button>
              </span>
            )}
            {user.role !== "owner" && !user.disabled && (
              <Button variant="outline" size="sm" className="gap-1.5" onClick={() => setLinking(true)}>
                <KeyRound className="h-3.5 w-3.5" />
                {t("users_setup_link_action")}
              </Button>
            )}
            <UserStatusBadge disabled={user.disabled} />
            <RoleBadge role={user.role} />
          </div>
        )}
      />

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        {/* Edit profile */}
        <EditProfileCard user={user} onSaved={reload} isSelf={identity?.user_id === id} />
        {/* Linked accounts */}
        <LinkedAccountsCard user={user} onChanged={reload} />
        {showOwnership && <UserQuotaCard userId={user.id} />}
        {/* Sessions */}
        <SessionsCard userId={user.id} onChanged={reload} />
      </div>

      {/* Danger zone */}
      <DangerZone user={user} isSelf={identity?.user_id === id} onChanged={reload} navigate={navigate} />

      <SetupLinkDialog
        userId={user.id}
        username={user.username}
        open={linking && user.role !== "owner" && !user.disabled}
        onOpenChange={(v) => {
          setLinking(v);
          if (!v && location.state) navigate(location.pathname, { replace: true });
        }}
      />

      {showOwnership && (
        <AssignServerDialog
          open={assigning}
          onOpenChange={setAssigning}
          user={{ id: user.id, label: user.username, identity: userIdentity(user) }}
          onAssigned={reload}
        />
      )}
    </div>
  );
}

