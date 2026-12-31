import { useContext, useEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { Link, Navigate, NavLink, Outlet, useLocation, useMatch, useOutletContext, useParams } from "react-router";
import { Activity, Archive, ArrowLeft, CalendarClock, FolderOpen, Lock, Puzzle, Settings, Shield, ShieldCheck, Terminal, Users, Waypoints } from "lucide-react";
import i18next from "i18next";
import { I18nextProvider, useTranslation } from "react-i18next";
import programI18n from "@/i18n/programPages";
import { Badge } from "@/components/ui/badge";
import { BackLink } from "@/components/BackLink";
import { softwareSummary } from "@/components/server-config/config.utils";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { AlertDot, LinkTabs, type LinkTab } from "@/components/PageTabs";
import { PhaseBadge } from "@/components/PhaseBadge";
import { pendingPower, phaseColor, shownPhase, startFailure } from "@/components/phase.utils";
import { PowerButton } from "@/components/PowerButton";
import { RailIndicator } from "@/components/shell/ShellParts";
import { ShellContext } from "@/components/ShellContext";
import { programSummary, runsFrpClient } from "@/components/programs/program.utils";
import { ErrorState, Loading } from "@/components/States";
import { TechnicalDetails } from "@/components/TechnicalDetails";
import { Button } from "@/components/ui/button";
import { api, humanizeError } from "@/lib/api";
import { isDisabledLobbyServer } from "@/lib/capabilities";
import { useCapabilities } from "@/lib/features";
import { AccessRoles, isServerTransient } from "@/lib/domain";
import { STATUS_POLL_FAST_MS, STATUS_POLL_SLOW_MS, useAsync, useConfig, usePolling } from "@/lib/hooks";
import { canManageRole, canOperateRole, isReadonlyRole, type EffectiveAccessRole } from "@/lib/ownership";
import { extractErrorTechnicalDetails, startupBlocked, startupHeld } from "@/lib/serverDiagnosis";
import { serverListPath } from "@/lib/serverListView";
import { useTier } from "@/lib/tier";
import type { ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";
import { useEnterAnimation, useSlidingIndicator } from "@/lib/motion";
import { useScheduleAlert } from "./schedules/useScheduleAlert";
import { HeaderAddress } from "./servers/JoinAddress";

/** ServerContext is what every tab of one server shares: its polled status and who may manage it. */
export interface ServerContext {
  name: string;
  data: ServerStatus;
  /** error is the last refresh failure while data still holds the previous answer. */
  error: unknown;
  reload: () => void;
  accessRole: EffectiveAccessRole;
  canOperate: boolean;
  canManage: boolean;
}

export function useServer(): ServerContext {
  return useOutletContext<ServerContext>();
}

const GAME_TABS = ["players", "extensions", "luckperms"];
const TUNNELS_TAB = "tunnels";

/** absentTabs names the tabs that do not apply to what the server runs. */
function absentTabs({ program, image = "" }: ServerStatus): string[] {
  if (!program) return [TUNNELS_TAB];
  return runsFrpClient(image, program.commandLine) ? GAME_TABS : [...GAME_TABS, TUNNELS_TAB];
}

function ServerSidebarRail({
  data,
  tabs,
  backTo,
  backLabel,
  navLabel,
}: {
  data: ServerStatus;
  tabs: LinkTab[];
  backTo: string;
  backLabel: string;
  navLabel: string;
}) {
  const { t } = useTranslation("servers");
  const { pathname } = useLocation();
  const navRef = useRef<HTMLElement>(null);
  const indicator = useSlidingIndicator(navRef, '[aria-current="page"]', `${pathname}:${tabs.length}`, "y");
  const shown = shownPhase(data);
  return (
    <div className="flex animate-fade-in flex-col">
      <Link
        to={backTo}
        className={cn(
          "group -mt-1 mb-1.5 flex items-center gap-1.5 border-b border-border/60 px-4 py-2 text-xs text-muted-foreground",
          "transition-colors duration-150 hover:bg-accent/55 hover:text-foreground",
        )}
      >
        <ArrowLeft className="h-3.5 w-3.5 shrink-0 transition-transform duration-150 ease-out group-hover:-translate-x-0.5" />
        <span className="truncate">{backLabel}</span>
      </Link>
      <div className="px-4 py-2">
        <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-foreground">
          <span
            aria-hidden="true"
            className="h-[5.5px] w-[5.5px] shrink-0 rounded-full transition-colors duration-200"
            style={{ backgroundColor: phaseColor(shown) }}
          />
          <span className="truncate">{data.displayName || data.name}</span>
        </div>
        <div className="mt-0.5 truncate font-mono text-[10.5px] text-muted-foreground">
          {data.name}
          {data.phase === "Running" && !data.program && !data.playerCountUnknown
            ? ` · ${t("header_players", { online: data.playersOnline, max: data.playersMax })}`
            : ""}
        </div>
      </div>
      <nav ref={navRef} aria-label={navLabel} className="relative mt-1 flex flex-col gap-0.5 px-2">
        <RailIndicator indicator={indicator} />
        {tabs.map(({ to, label, icon: Icon, end, alert }) => (
          <NavLink
            key={to}
            to={to}
            end={end}
            className={({ isActive }) =>
              cn(
                "group relative z-10 flex items-center gap-2.5 rounded-md px-3 py-[6.5px] text-[12.5px]",
                "transition-[color,background-color,scale] duration-150 ease-out active:scale-[0.98]",
                isActive
                  ? cn(
                      "font-medium text-foreground",
                      !indicator.ready &&
                        "bg-accent before:absolute before:inset-y-1.5 before:left-1 before:w-[2.5px] before:rounded-full before:bg-primary",
                    )
                  : "text-muted-foreground hover:bg-accent/55 hover:text-foreground",
              )
            }
          >
            {({ isActive }) => (
              <>
                {Icon && (
                  <Icon
                    className={cn(
                      "h-3.5 w-3.5 shrink-0 transition-[color,opacity] duration-150",
                      isActive ? "text-foreground opacity-95" : "opacity-65 group-hover:opacity-90",
                    )}
                    strokeWidth={1.7}
                  />
                )}
                <span className="truncate">{label}</span>
                {alert && <AlertDot text={alert} />}
              </>
            )}
          </NavLink>
        ))}
      </nav>
    </div>
  );
}

/** ServerLayout frames a server's pages with its header, power controls and section tabs. */
export function ServerLayout() {
  const { name = "" } = useParams();
  const { pathname } = useLocation();
  const outletRef = useRef<HTMLDivElement>(null);
  const cfg = useConfig();
  const caps = useCapabilities();
  const lobbyDisabled = isDisabledLobbyServer(name, caps);
  const { isOwner } = useTier();
  const shell = useContext(ShellContext);
  const setActiveServer = shell?.setActiveServer;
  const { data, error, loading, reload, updatedAt } = useAsync(() => api.status(name), [name], { coalesce: true });
  const program = !!data?.program;
  const texts = program ? programI18n : i18next;
  const { t } = useTranslation("servers", { i18n: texts });
  useEnterAnimation(outletRef, pathname, -6, 200, 0.4);
  // Poll faster during power transitions and retry backoff.
  const moving = !!data && (isServerTransient(data.phase) ||
    (!!data.hibernation && data.hibernation.stage !== "Frozen") || pendingPower(data) !== null || startFailure(data) === "retrying");
  usePolling(reload, moving ? STATUS_POLL_FAST_MS : STATUS_POLL_SLOW_MS);
  const accessRole = data?.accessRole ?? AccessRoles.None;
  const canOperate = canOperateRole(accessRole);
  const canManage = canManageRole(accessRole);
  const scheduleAlert = useScheduleAlert(name, canManage);
  const readonly = isReadonlyRole(accessRole);
  // Only the console fills the window; the other tabs grow with their content so the page keeps its bottom spacing.
  const onConsole = useMatch({ path: "/servers/:name", end: true }) !== null;

  const currentPhase = data ? shownPhase(data) : undefined;
  const displayName = data?.displayName;
  useEffect(() => {
    if (!setActiveServer) return;
    setActiveServer({ name, displayName, phase: currentPhase, program });
    return () => setActiveServer(null);
  }, [setActiveServer, name, displayName, currentPhase, program]);

  const listPath = program ? "/admin/programs" : serverListPath();
  const backLink = <BackLink to={listPath} label={t("my_servers_breadcrumb")} />;
  const back = <div>{backLink}</div>;
  const errorDetails = extractErrorTechnicalDetails(error);
  if (loading && !data) return <div className="flex flex-col gap-4">{back}<Loading /></div>;
  if (!data) {
    return (
      <div className="flex flex-col gap-4">
        {back}
        <div className="space-y-3">
          <ErrorState error={error} onRetry={reload} />
          <TechnicalDetails entries={errorDetails} hostRecoveryServer={isOwner ? name : undefined} />
        </div>
      </div>
    );
  }
  const serverData = data;

  const failure = startFailure(data);
  const startup = data.startup;
  const base = `/servers/${name}`;
  const absent = absentTabs(data).map((tab) => `${base}/${tab}`);
  if (absent.includes(pathname)) return <Navigate to={base} replace />;
  const allTabs: LinkTab[] = readonly ? [{ to: base, end: true, label: t("tab_overview"), icon: Terminal }] : [
    { to: base, end: true, label: t("tab_console"), icon: Terminal },
    { to: `${base}/monitor`, label: t("tab_monitor"), icon: Activity },
    ...(canManage ? [
      { to: `${base}/${TUNNELS_TAB}`, label: t("programs:tunnels"), icon: Waypoints },
      { to: `${base}/files`, label: t("tab_files"), icon: FolderOpen },
    ] : []),
    { to: `${base}/players`, label: t("tab_players"), icon: Users },
    { to: `${base}/backups`, label: t("tab_backups"), icon: Archive },
    ...(canManage ? [
      { to: `${base}/schedules`, label: t("tab_schedules"), icon: CalendarClock, alert: scheduleAlert ? t("schedules:alert_recent_failure") : undefined },
      { to: `${base}/extensions`, label: t("tab_extensions"), icon: Puzzle },
      { to: `${base}/luckperms`, label: t("tab_luckperms"), icon: Shield },
      { to: `${base}/settings`, label: t("tab_settings"), icon: Settings },
    ] : []),
  ];
  const tabs = allTabs.filter(({ to }) => !absent.includes(to));
  const facts = [
    data.software && softwareSummary(t, data.software),
    data.program && programSummary(data.program, data.image),
    data.phase === "Running" && !program && !data.playerCountUnknown && t("header_players", { online: data.playersOnline, max: data.playersMax }),
  ].filter(Boolean);
  const context: ServerContext = {
    name,
    data,
    error,
    reload,
    accessRole,
    canOperate,
    canManage,
  };
  const inShellRail = Boolean(shell?.sidebarSlot);

  function renderPhaseStatus() {
    if (error != null) {
      return <span role="status" className="text-xs font-medium text-destructive">{t("status_stale")}</span>;
    }
    if (startup && startupBlocked(startup)) {
      const problem = startup.stage === "failed" || startupHeld(startup);
      return <Badge variant="warning">{t(problem ? "startup_problem" : "startup_waiting_resources")}</Badge>;
    }
    return <PhaseBadge phase={shownPhase(serverData)} failure={failure} autoRestarts={serverData.autoRestarts} />;
  }

  const page = (
    <div className={cn("flex flex-col gap-4", onConsole && "min-h-0 flex-1")}>
      {shell?.sidebarSlot &&
        createPortal(
          <ServerSidebarRail
            data={data}
            tabs={tabs}
            backTo={listPath}
            backLabel={t("my_servers_breadcrumb")}
            navLabel={t("server_tabs")}
          />,
          shell.sidebarSlot,
        )}
      {error != null && (
        <div className="space-y-2">
          <MessageLine kind="error" message={t("status_stale_detail", { time: updatedAt ? new Date(updatedAt).toLocaleTimeString() : "—", error: humanizeError(error) })} />
          <TechnicalDetails entries={errorDetails} hostRecoveryServer={isOwner ? name : undefined} />
        </div>
      )}
      {readonly && (
        <div
          role="status"
          className="flex items-start gap-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3.5 py-2.5 text-sm"
        >
          <Lock className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          <div className="space-y-0.5">
            <p className="font-medium text-foreground">{t("protected_readonly_title")}</p>
            <p className="text-xs text-muted-foreground">{t("protected_readonly_body")}</p>
          </div>
        </div>
      )}
      {lobbyDisabled && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3.5 py-2.5 text-sm"
        >
          <div className="space-y-0.5">
            <p className="font-medium text-foreground">{t("lobby_disabled_banner_title")}</p>
            <p className="text-xs text-muted-foreground">{t("lobby_disabled_banner_body")}</p>
          </div>
          {isOwner && (
            <Button variant="outline" size="sm" asChild>
              <Link to="/admin/platform">{t("lobby_disabled_open_settings")}</Link>
            </Button>
          )}
        </div>
      )}
      <PageHeader
        title={data.displayName || data.name}
        subtitle={
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            {cfg && !program && <HeaderAddress server={data} cfg={cfg} isOwner={isOwner} />}
            {facts.map((fact) => <span key={String(fact)} className="text-xs">{fact}</span>)}
          </div>
        }
        actions={
          <div className="flex min-w-0 max-w-full flex-wrap items-center justify-end gap-2">
            {data.protected && (
              <Badge variant="warning" className="gap-1">
                <ShieldCheck className="h-3 w-3" aria-hidden="true" />
                {t("protected_badge")}
              </Badge>
            )}
            {renderPhaseStatus()}
            {error == null && canOperate && (
              <PowerButton
                name={name}
                phase={data.phase}
                desiredState={data.desiredState}
                failed={failure !== null}
                playersOnline={data.playersOnline}
                playerCountUnknown={data.playerCountUnknown}
                stopsInSeconds={data.stopsInSeconds}
                restartsInSeconds={data.restartsInSeconds}
                retiring={data.retiring}
                diskFull={data.diskFull}
                disk={data.disk}
                allowRestart={canOperate}
                onChanged={reload}
              />
            )}
          </div>
        }
        tabs={inShellRail ? <div className="md:hidden"><LinkTabs tabs={tabs} label={t("server_tabs")} /></div> : <LinkTabs tabs={tabs} label={t("server_tabs")} />}
        back={inShellRail ? <div className="md:hidden">{backLink}</div> : backLink}
      />
      <div ref={outletRef} className={cn("flex flex-col gap-4", onConsole && "min-h-0 flex-1")}>
        <Outlet context={context} />
      </div>
    </div>
  );
  return <I18nextProvider i18n={texts}>{page}</I18nextProvider>;
}
