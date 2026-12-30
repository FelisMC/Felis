import { useState, useCallback } from "react";
import { Link, useNavigate } from "react-router";
import { RoleBadge } from "@/components/RoleBadge";
import { UserStatusBadge } from "@/components/UserStatusBadge";
import { SearchInput } from "@/components/SearchInput";
import {
  Server,
  Mail,
  ChevronRight,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Loading, ErrorState, EmptyState } from "@/components/States";
import { PageHeader } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { accountLabel } from "@/components/assign.utils";
import { PlayerAvatar } from "@/components/players/PlayerAvatar";
import { CreateUserDialog } from "@/components/CreateUserDialog";
import { SelfServiceQuotaCard } from "@/components/SelfServiceQuotaCard";
import { api } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { useAsync, useConfig, useSearchDebounce, useStepBackOnEmptyPage } from "@/lib/hooks";
import { formatAbsolute } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { UserView } from "@/lib/types";

export function UsersPage() {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const navigate = useNavigate();
  const config = useConfig();
  const { features, loaded } = useFeatures();
  const hasServers = config !== null && !config.nano;
  const showOwnership = hasServers && features.mode === "community";

  const [query, setQuery] = useState("");
  const [search, setSearch] = useState("");
  const [roleFilter, setRoleFilter] = useState("");
  const [disabledFilter, setDisabledFilter] = useState("");
  const [page, setPage] = useState(1);
  const pageSize = 20;

  function applySearch(next: string) {
    setSearch(next);
    setPage(1);
  }
  useSearchDebounce(query.trim(), search, applySearch);

  const fetchUsers = useCallback(
    () =>
      api.listUsers({
        query: search || undefined,
        role: (roleFilter || undefined) as "admin" | "user" | undefined,
        disabled: (disabledFilter || undefined) as "true" | "false" | undefined,
        limit: pageSize,
        offset: (page - 1) * pageSize,
      }),
    [search, roleFilter, disabledFilter, page],
  );

  const { data, error, loading, reload } = useAsync(fetchUsers, [fetchUsers], { keepPrevious: true });
  useStepBackOnEmptyPage(!loading && data?.users.length === 0 && page > 1, setPage);

  const handleSearch = (e: React.SubmitEvent) => {
    e.preventDefault();
    const next = query.trim();
    if (next === search && page === 1) {
      reload();
      return;
    }
    applySearch(next);
  };

  const openCreated = (id: string, role: "user" | "admin") => {
    reload();
    const needsCollaborator = role === "user" && hasServers && loaded && features.mode === "team";
    navigate(`/admin/users/${id}`, { state: { offerSetupLink: true, needsCollaborator } });
  };

  const totalPages = data ? Math.max(1, Math.ceil(data.total / pageSize)) : 1;

  return (
    <div className="space-y-4">
      <PageHeader
        title={t("users_title")}
        subtitle={t("users_subtitle")}
        actions={<CreateUserDialog onCreated={openCreated} />}
      />

      {showOwnership && <SelfServiceQuotaCard />}

      <form onSubmit={handleSearch} className="flex flex-wrap items-center gap-2">
        <SearchInput value={query} onChange={setQuery} placeholder={t("users_search_placeholder")} />
        <Select value={roleFilter} onValueChange={(v) => { setRoleFilter(v); setPage(1); }}>
          <SelectTrigger className="w-[124px]" aria-label={t("users_filter_role")}>
            <SelectValue placeholder={t("users_filter_role_all")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="">{t("users_filter_role_all")}</SelectItem>
            <SelectItem value="owner">{t("users_role_owner")}</SelectItem>
            <SelectItem value="admin">{t("users_role_admin")}</SelectItem>
            <SelectItem value="user">{t("users_role_user")}</SelectItem>
          </SelectContent>
        </Select>
        <Select value={disabledFilter} onValueChange={(v) => { setDisabledFilter(v); setPage(1); }}>
          <SelectTrigger className="w-[132px]" aria-label={t("users_filter_status")}>
            <SelectValue placeholder={t("users_filter_status_all")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="">{t("users_filter_status_all")}</SelectItem>
            <SelectItem value="false">{t("users_status_active")}</SelectItem>
            <SelectItem value="true">{t("users_status_disabled")}</SelectItem>
          </SelectContent>
        </Select>
        <Button type="submit" variant="outline">
          {t("users_search_btn")}
        </Button>
      </form>

      {(() => {
        if (loading && !data) return <Loading />;
        if (error) return <ErrorState error={error} onRetry={reload} />;
        if (!data || data.users.length === 0) {
          return (
            <EmptyState
              title={t("users_empty_title")}
              hint={t("users_empty_hint")}
            >
              <CreateUserDialog onCreated={openCreated} />
            </EmptyState>
          );
        }
        return (
          <>
            <Card className="overflow-hidden">
            <CardContent className="p-0">
              <div className="overflow-x-auto">
                <table className="w-full text-xs">
                  <thead>
                    <tr className="border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
                      <th className="px-3.5 py-2 font-normal">{t("users_col_user")}</th>
                      <th className="hidden px-3.5 py-2 font-normal sm:table-cell">{t("users_col_role")}</th>
                      {showOwnership && <th className="hidden px-3.5 py-2 font-normal md:table-cell">{t("users_col_servers")}</th>}
                      <th className="hidden px-3.5 py-2 font-normal lg:table-cell">{t("users_col_status")}</th>
                      <th className="hidden px-3.5 py-2 font-normal lg:table-cell">{t("users_col_created")}</th>
                      <th className="w-0 px-3.5 py-2 font-normal" />
                    </tr>
                  </thead>
                  <tbody>
                    {data.users.map((u: UserView) => (
                      <UserRow key={u.id} user={u} locale={locale} showServers={showOwnership} />
                    ))}
                  </tbody>
                </table>
              </div>
            </CardContent>
          </Card>

          {totalPages > 1 && (
            <Pagination page={page} pageSize={pageSize} total={data.total} onChange={setPage} />
          )}
          </>
        );
      })()}
    </div>
  );
}

function UserRow({ user, locale, showServers }: { user: UserView; locale: string; showServers: boolean }) {
  const { t } = useTranslation("admin");

  return (
    <tr
      className={cn(
        "border-b border-border/50 transition-colors last:border-0 hover:bg-accent/40",
        user.disabled && "opacity-60",
      )}
    >
      <td className="px-3.5 py-2.5">
        <div className="flex items-center gap-2.5">
          <PlayerAvatar uuid={user.mc_uuid} className="h-7 w-7" />
          <div>
            <Link
              to={`/admin/users/${user.id}`}
              className="font-medium text-foreground hover:text-primary hover:underline"
            >
              {accountLabel(user, t)}
            </Link>
            {user.email && (
              <div className="mt-0.5 flex items-center gap-1 text-[11px] text-muted-foreground">
                <Mail className="h-3 w-3 shrink-0 opacity-75" />
                {user.email}
                {!user.email_verified && (
                  <span className="text-amber-600 dark:text-amber-400" title={t("users_email_unverified_hint")}>
                    {t("users_email_unverified")}
                  </span>
                )}
              </div>
            )}
          </div>
        </div>
      </td>
      <td className="hidden px-3.5 py-2.5 sm:table-cell">
        <RoleBadge role={user.role} />
      </td>
      {showServers && (
        <td className="hidden px-3.5 py-2.5 md:table-cell">
          <span className="inline-flex items-center gap-1 font-mono text-muted-foreground tabular-nums">
            <Server className="h-3 w-3 opacity-75" />
            {user.server_count}
          </span>
        </td>
      )}
      <td className="hidden px-3.5 py-2.5 lg:table-cell">
        <UserStatusBadge disabled={user.disabled} />
      </td>
      <td className="hidden px-3.5 py-2.5 font-mono text-[11px] text-muted-foreground tabular-nums lg:table-cell">
        {formatAbsolute(user.created_at, locale)}
      </td>
      <td className="px-3.5 py-2.5 text-right">
        <Button variant="outline" size="sm" asChild>
          <Link to={`/admin/users/${user.id}`}>
            {t("users_view_detail")}
            <ChevronRight className="h-3.5 w-3.5 opacity-65" />
          </Link>
        </Button>
      </td>
    </tr>
  );
}
