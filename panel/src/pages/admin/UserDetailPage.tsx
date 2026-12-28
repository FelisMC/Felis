import { useState } from "react";
import { useLocation, useParams, useNavigate } from "react-router";
import { RoleBadge } from "@/components/RoleBadge";
import { UserStatusBadge } from "@/components/UserStatusBadge";
import { Mail, Calendar, CheckCircle2, Server, KeyRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { BackLink } from "@/components/BackLink";
import { Button } from "@/components/ui/button";
import { Loading, ErrorState, NotFound, RefreshError } from "@/components/States";
import { PageHeader } from "@/components/PageHeader";
import { UserQuotaCard } from "@/components/UserQuotaCard";
import { AssignServerDialog } from "@/components/AssignServerDialog";
import { accountLabel, userIdentity } from "@/components/assign.utils";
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
  const created = location.state as { offerSetupLink?: boolean; needsCollaborator?: boolean } | null;
  const [linking, setLinking] = useState(created?.offerSetupLink === true);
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
  if (error && !user) return <ErrorState error={error} onRetry={reload} />;
  if (!user) return <Loading />;

  const label = accountLabel(user, t);
  const deleted = !!user.deleted_at;
  const canLink = user.role !== "owner" && !user.disabled && !deleted;

  return (
    <div className="space-y-4">
      <PageHeader
        back={<BackLink to="/admin/users" label={t("users_back_to_list")} />}
        title={label}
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
            {showOwnership && !deleted && (
              <span title={user.disabled ? t("assign_disabled_user") : undefined}>
                <Button variant="outline" size="sm" className="gap-1.5" disabled={user.disabled} onClick={() => setAssigning(true)}>
                  <Server className="h-3.5 w-3.5" />
                  {t("assign_title")}
                </Button>
              </span>
            )}
            {canLink && (
              <Button variant="outline" size="sm" className="gap-1.5" onClick={() => setLinking(true)}>
                <KeyRound className="h-3.5 w-3.5" />
                {t("users_setup_link_action")}
              </Button>
            )}
            <UserStatusBadge disabled={user.disabled} deleted={deleted} />
            <RoleBadge role={user.role} />
          </div>
        )}
      />

      {!!error && <RefreshError error={error} />}

      {user.deleted_at ? (
        <p className="text-sm text-muted-foreground">
          {t("users_deleted_note", { time: formatAbsolute(user.deleted_at, locale) })}
        </p>
      ) : (
        <>
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
            <EditProfileCard user={user} onSaved={reload} isSelf={identity?.user_id === id} />
            <LinkedAccountsCard user={user} onChanged={reload} />
            {showOwnership && <UserQuotaCard key={user.id} userId={user.id} />}
            <SessionsCard userId={user.id} onChanged={reload} />
          </div>
          <DangerZone user={user} isSelf={identity?.user_id === id} onChanged={reload} navigate={navigate} />
        </>
      )}

      <SetupLinkDialog
        userId={user.id}
        username={label}
        needsCollaborator={created?.needsCollaborator === true}
        open={linking && canLink}
        onOpenChange={(v) => {
          setLinking(v);
          if (!v && location.state) navigate(location.pathname, { replace: true });
        }}
      />

      {showOwnership && !deleted && (
        <AssignServerDialog
          open={assigning}
          onOpenChange={setAssigning}
          user={{ id: user.id, label, identity: userIdentity(user) }}
          onAssigned={reload}
        />
      )}
    </div>
  );
}
