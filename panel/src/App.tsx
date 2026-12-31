import { Suspense } from "react";
import { createBrowserRouter, Navigate, Route, RouterProvider, Routes } from "react-router";
import { ThemeProvider } from "@/lib/theme";
import { BrandingProvider } from "@/lib/branding";
import { FeaturesProvider } from "@/lib/features";
import { TierProvider } from "@/lib/tier";
import { AppShell } from "@/components/AppShell";
import { ErrorBoundary } from "@/components/ErrorBoundary";
import { RequireAdmin } from "@/components/RequireAdmin";
import { RequireAuth } from "@/components/RequireAuth";
import { RequireOwner } from "@/components/RequireOwner";
import { FullFelisOnly, NanoSwitch } from "@/components/InstallGate";
import { SetupRequiredRedirect } from "@/components/SetupRequiredRedirect";
import { UnsavedPrompt } from "@/components/shell/UnsavedPrompt";
import { Loading } from "@/components/States";
import { ToastProvider } from "@/components/Toaster";
import { ValidParam } from "@/components/ValidParam";
import { APPROVAL_ID_PARAM, SERVER_NAME_PARAM, USER_ID_PARAM } from "@/lib/params";
import { Login } from "@/pages/Login";
import { ConsoleMoved } from "@/pages/ConsoleMoved";
import { Dashboard } from "@/pages/Dashboard";
import { lazyWithReload } from "@/lib/chunk";

// Lazy-load pages beyond sign-in and landing to keep the initial bundle small.
const Setup = lazyWithReload(() => import("@/pages/Setup").then((m) => ({ default: m.Setup })));
const ServersPage = lazyWithReload(() =>
  import("@/pages/servers/ServersPage").then((m) => ({ default: m.ServersPage })),
);
const ServerConsole = lazyWithReload(() =>
  import("@/pages/ServerConsole").then((m) => ({ default: m.ServerConsole })),
);
const ServerPlayers = lazyWithReload(() =>
  import("@/pages/ServerPlayers").then((m) => ({ default: m.ServerPlayers })),
);
const ServerBackups = lazyWithReload(() =>
  import("@/pages/ServerBackups").then((m) => ({ default: m.ServerBackups })),
);
const ServerFiles = lazyWithReload(() =>
  import("@/pages/ServerFiles").then((m) => ({ default: m.ServerFiles })),
);
const ServerExtensions = lazyWithReload(() =>
  import("@/pages/ServerExtensions").then((m) => ({ default: m.ServerExtensions })),
);
const ServerSchedules = lazyWithReload(() =>
  import("@/pages/ServerSchedules").then((m) => ({ default: m.ServerSchedules })),
);
const ServerLuckPerms = lazyWithReload(() =>
  import("@/pages/ServerLuckPerms").then((m) => ({ default: m.ServerLuckPerms })),
);
const ServerLayout = lazyWithReload(() =>
  import("@/pages/ServerLayout").then((m) => ({ default: m.ServerLayout })),
);
const ServerMonitor = lazyWithReload(() =>
  import("@/pages/ServerMonitor").then((m) => ({ default: m.ServerMonitor })),
);
const ServerSettings = lazyWithReload(() =>
  import("@/pages/ServerSettings").then((m) => ({ default: m.ServerSettings })),
);
const ProgramsPage = lazyWithReload(() =>
  import("@/pages/programs/ProgramsPage").then((m) => ({ default: m.ProgramsPage })),
);
const ProgramTunnels = lazyWithReload(() =>
  import("@/pages/programs/ProgramTunnels").then((m) => ({ default: m.ProgramTunnels })),
);
const Account = lazyWithReload(() => import("@/pages/Account").then((m) => ({ default: m.Account })));
const Authorize = lazyWithReload(() => import("@/pages/Authorize").then((m) => ({ default: m.Authorize })));
const ApprovalsPage = lazyWithReload(() =>
  import("@/pages/account/ApprovalsPage").then((m) => ({ default: m.ApprovalsPage })),
);
const ApprovalPage = lazyWithReload(() =>
  import("@/pages/account/ApprovalPage").then((m) => ({ default: m.ApprovalPage })),
);
const MySubmissionsPage = lazyWithReload(() =>
  import("@/pages/MySubmissionsPage").then((m) => ({ default: m.MySubmissionsPage })),
);
const ArchivesPage = lazyWithReload(() => import("@/pages/ArchivesPage").then((m) => ({ default: m.ArchivesPage })));
const ImagesHubPage = lazyWithReload(() =>
  import("@/pages/admin/ImagesHubPage").then((m) => ({ default: m.ImagesHubPage })),
);
const UsersPage = lazyWithReload(() =>
  import("@/pages/admin/UsersPage").then((m) => ({ default: m.UsersPage })),
);
const UserDetailPage = lazyWithReload(() =>
  import("@/pages/admin/UserDetailPage").then((m) => ({ default: m.UserDetailPage })),
);
const LobbyPage = lazyWithReload(() =>
  import("@/pages/admin/LobbyPage").then((m) => ({ default: m.LobbyPage })),
);
const UpdatesPage = lazyWithReload(() =>
  import("@/pages/admin/UpdatesPage").then((m) => ({ default: m.UpdatesPage })),
);
const PlatformSettingsPage = lazyWithReload(() => import("@/pages/admin/PlatformSettingsPage").then((m) => ({ default: m.PlatformSettingsPage })));
const NanoSettingsPage = lazyWithReload(() => import("@/pages/admin/NanoSettingsPage").then((m) => ({ default: m.NanoSettingsPage })));
const AuthSourcesPage = lazyWithReload(() => import("@/pages/admin/AuthSourcesPage").then((m) => ({ default: m.AuthSourcesPage })));
const AuditPage = lazyWithReload(() => import("@/pages/admin/AuditPage").then((m) => ({ default: m.AuditPage })));

// One splat route, because useBlocker in UnsavedPrompt requires a data router.
const router = createBrowserRouter([
  {
    path: "*",
    element: (
      <ErrorBoundary variant="screen">
        <SetupRequiredRedirect />
        <UnsavedPrompt />
        <Routes>
          {/* Outside RequireAuth, which redirects here, and outside AppShell, whose navigation needs a session. */}
          <Route path="/login" element={<Login />} />
          {/* Loaded eagerly and outside RequireAuth: it outlives the control-plane restart and this address losing admin access. */}
          <Route path="/console-moved" element={<ConsoleMoved />} />
          {/* Outside RequireAuth: the visitor arrives from the `felis setup` link without a session, and redeeming its token creates one. */}
          <Route
            path="/setup"
            element={
              <Suspense fallback={<Loading />}>
                <Setup />
              </Suspense>
            }
          />

          <Route element={<RequireAuth />}>
            {/* Outside AppShell: an application opens it, and the answer leads back there. */}
            <Route
              path="/authorize"
              element={
                <Suspense fallback={<Loading />}>
                  <Authorize />
                </Suspense>
              }
            />
            <Route element={<AppShell />}>
              {/* User-Side — app-tier; a Felis-nano panel runs no servers, so FullFelisOnly sends these to /account. */}
              <Route element={<FullFelisOnly />}>
              <Route index element={<Dashboard />} />
              <Route path="servers" element={<ServersPage />} />
              {/* A crafted :name carrying "/", "?" or ".." renders "not found" before any request. */}
              <Route
                path="servers/:name"
                element={<ValidParam param="name" pattern={SERVER_NAME_PARAM} />}
              >
                <Route element={<ServerLayout />}>
                  <Route index element={<ServerConsole />} />
                  <Route path="monitor" element={<ServerMonitor />} />
                  <Route path="players" element={<ServerPlayers />} />
                  <Route path="backups" element={<ServerBackups />} />
                  <Route path="files" element={<ServerFiles />} />
                  <Route path="extensions" element={<ServerExtensions />} />
                  <Route path="schedules" element={<ServerSchedules />} />
                  <Route path="luckperms" element={<ServerLuckPerms />} />
                  <Route path="tunnels" element={<ProgramTunnels />} />
                  <Route path="settings" element={<ServerSettings />} />
                </Route>
              </Route>
              <Route path="submissions" element={<MySubmissionsPage />} />
              <Route path="archives" element={<ArchivesPage />} />
              </Route>
              <Route path="account" element={<Account />} />
              <Route path="account/approvals" element={<RequireAdmin />}>
                <Route index element={<ApprovalsPage />} />
                <Route path=":id" element={<ValidParam param="id" pattern={APPROVAL_ID_PARAM} />}>
                  <Route index element={<ApprovalPage />} />
                </Route>
              </Route>

              {/* /admin has no landing page, so it redirects to the first concrete view. */}
              <Route path="admin" element={<RequireAdmin />}>
                <Route index element={<NanoSwitch nano={<Navigate to="/admin/auth-sources" replace />} full={<Navigate to="/admin/lobby" replace />} />} />
                <Route element={<FullFelisOnly />}>
                  <Route path="programs" element={<ProgramsPage />} />
                  <Route path="lobby" element={<LobbyPage />} />
                  <Route path="images" element={<ImagesHubPage />} />
                  <Route path="builds" element={<Navigate to="/admin/images?tab=builds" replace />} />
                  <Route path="submissions" element={<Navigate to="/admin/images?tab=submissions" replace />} />
                </Route>
                {/* Owner-gated platform settings and user management. */}
                <Route element={<RequireOwner />}>
                  <Route element={<FullFelisOnly />}>
                    <Route path="updates" element={<UpdatesPage />} />
                  </Route>
                  <Route path="platform" element={<NanoSwitch nano={<NanoSettingsPage />} full={<PlatformSettingsPage />} />} />
                  <Route path="auth-sources" element={<AuthSourcesPage />} />
                  <Route path="audit" element={<AuditPage />} />
                  <Route path="users" element={<UsersPage />} />
                  <Route path="users/:id" element={<ValidParam param="id" pattern={USER_ID_PARAM} />}>
                    <Route index element={<UserDetailPage />} />
                  </Route>
                </Route>
              </Route>

              <Route path="*" element={<Navigate to="/" replace />} />
            </Route>
          </Route>
        </Routes>
      </ErrorBoundary>
    ),
  },
]);

// TierProvider fetches /me once at boot.
export default function App() {
  return (
    <ThemeProvider>
      <BrandingProvider>
        <ToastProvider>
          <TierProvider>
            <FeaturesProvider>
              <RouterProvider router={router} />
            </FeaturesProvider>
          </TierProvider>
        </ToastProvider>
      </BrandingProvider>
    </ThemeProvider>
  );
}
