import { Navigate, Outlet, useLocation } from "react-router";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SessionEndedDialog } from "@/components/shell/SessionEndedDialog";
import { useTier } from "@/lib/tier";

// Only 401 redirects to login; a transient identity failure keeps user-side access, since the API authorizes every call.
export function RequireAuth() {
  const { identity, loading, unauthenticated, sessionEnded, teamModeBlocked } = useTier();
  const { t } = useTranslation("common");
  const location = useLocation();

  if (loading) {
    return (
      <div className="flex min-h-screen items-center justify-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        {t("loading")}
      </div>
    );
  }
  if (unauthenticated) {
    const back = location.pathname + location.search;
    const to = back === "/" ? "/login" : `/login?next=${encodeURIComponent(back)}`;
    let state: { teamModeBlocked?: boolean; sessionEnded?: boolean } | undefined;
    if (teamModeBlocked) {
      state = { teamModeBlocked: true };
    } else if (sessionEnded) {
      state = { sessionEnded: true };
    }
    return <Navigate to={to} replace state={state} />;
  }
  return (
    <>
      <Outlet />
      {sessionEnded && identity && <SessionEndedDialog />}
    </>
  );
}
