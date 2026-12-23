import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, Outlet, useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { useTier } from "@/lib/tier";
import { useCapabilities } from "@/lib/features";
import { visibleSections } from "@/lib/nav";
import { useBranding } from "@/lib/branding";
import { ConfigBanner, VersionBadge } from "@/components/RuntimeStatus";
import { ErrorBoundary } from "@/components/ErrorBoundary";
import { Loading } from "@/components/States";
import { PoweredBy } from "@/components/PoweredBy";
import { PageHeaderHostContext } from "@/components/PageHeader";
import { MainScrollContext } from "@/components/MainScroll";
import { ShellContext, type ActiveServerMeta } from "@/components/ShellContext";
import { useEnterAnimation, useSlidingIndicator } from "@/lib/motion";
import {
  BrandMark,
  ConnectionBanner,
  LangToggle,
  MobileNav,
  SectionGroup,
  ThemeToggle,
  TopbarBreadcrumb,
  UserStrip,
} from "./shell/ShellParts";
import { routeMotionKey } from "@/lib/nav";

export function AppShell() {
  const [headerHost, setHeaderHost] = useState<HTMLDivElement | null>(null);
  const navRef = useRef<HTMLElement>(null);
  const routeContentRef = useRef<HTMLDivElement>(null);
  const [sidebarSlot, setSidebarSlot] = useState<HTMLDivElement | null>(null);
  const [main, setMain] = useState<HTMLElement | null>(null);
  const [activeServer, setActiveServerState] = useState<ActiveServerMeta | null>(null);
  const { isAdmin, isOwner } = useTier();
  const { pathname } = useLocation();
  const { t, i18n } = useTranslation("navigation");
  const { name } = useBranding();

  const setActiveServer = useCallback((server: ActiveServerMeta | null) => {
    setActiveServerState(server);
  }, []);

  const motionKey = routeMotionKey(pathname);
  useEnterAnimation(routeContentRef, motionKey, -6, 200, 0.4);

  useEffect(() => {
    if (main) main.scrollTop = 0;
  }, [main, pathname]);

  const caps = useCapabilities();
  const sections = visibleSections(isAdmin, isOwner, {
    noLobby: !caps.lobbyEnabled,
    nano: caps.nano,
    customImages: caps.customImages,
    allowSubmissions: caps.allowSubmissions,
  });
  // Feature-gated pages stay reachable by link, so their breadcrumb ignores the gates.
  const crumbSections = visibleSections(isAdmin, isOwner, {
    noLobby: !caps.lobbyEnabled,
    nano: caps.nano,
    customImages: true,
    allowSubmissions: true,
  });
  const navIndicator = useSlidingIndicator(navRef, '[aria-current="page"]', `${pathname}:${sections.length}:${Boolean(activeServer)}`, "y");

  useEffect(() => {
    document.documentElement.lang = i18n.language;
    document.title = t("common:page_title", { brand: name });
  }, [i18n.language, t, name]);

  const shellContext = useMemo(
    () => ({ sidebarSlot, activeServer, setActiveServer }),
    [sidebarSlot, activeServer, setActiveServer],
  );

  return (
    <ShellContext.Provider value={shellContext}>
      <div className="flex h-screen flex-col overflow-hidden bg-background">
        <ConnectionBanner />
        <ConfigBanner />

        <header className="flex h-11 shrink-0 items-center justify-between gap-3 border-b border-border bg-topbar px-3 md:px-4">
          <div className="flex min-w-0 items-center gap-2.5">
            <div className="md:hidden">
              <MobileNav sections={sections} />
            </div>
            <Link
              to="/"
              className="flex shrink-0 items-center gap-2 rounded-md py-0.5 pr-1 transition-opacity hover:opacity-85"
            >
              <BrandMark />
              <span className="text-[13.5px] font-semibold tracking-tight text-foreground">{name}</span>
            </Link>
            <span className="hidden h-3.5 w-px shrink-0 bg-border md:inline-block" aria-hidden="true" />
            <div className="hidden min-w-0 md:block">
              <TopbarBreadcrumb sections={crumbSections} activeServer={activeServer} />
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            <LangToggle />
            <ThemeToggle />
            <span className="hidden h-3.5 w-px shrink-0 bg-border md:inline-block" aria-hidden="true" />
            <div className="hidden md:flex">
              <UserStrip compact />
            </div>
          </div>
        </header>

        <div className="flex min-h-0 flex-1 overflow-hidden">
          <aside className="hidden w-48 shrink-0 flex-col border-r border-border bg-sidebar py-3 md:flex">
            <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
              {/* Contextual slot: ServerLayout portals single-server navigation here. */}
              <div ref={setSidebarSlot} className="empty:hidden [&:not(:empty)+nav]:hidden" />
              <nav ref={navRef} className="relative flex flex-col gap-0.5 px-2">
                {navIndicator.ready && (
                  <span
                    aria-hidden="true"
                    className={cn(
                      "pointer-events-none absolute inset-x-2 top-0 z-0 rounded-md bg-accent",
                      "before:absolute before:inset-y-1.5 before:left-1 before:w-[2.5px] before:rounded-full before:bg-primary",
                      "motion-reduce:transition-none",
                      navIndicator.animate && "transition-glide-y",
                    )}
                    style={{
                      transform: `translateY(${navIndicator.start}px)`,
                      height: `${navIndicator.size}px`,
                    }}
                  />
                )}
                {sections.map((section, i) => (
                  <SectionGroup key={section.id} section={section} isFirst={i === 0} sliding={navIndicator.ready} />
                ))}
              </nav>
            </div>

            <div className="mt-auto border-t border-border/60 px-4 pt-2.5">
              <div className="flex flex-col gap-1">
                <VersionBadge />
                <PoweredBy className="text-left text-[10.5px] leading-tight" />
              </div>
            </div>
          </aside>

          <MainScrollContext.Provider value={main}>
            <PageHeaderHostContext.Provider value={headerHost}>
              <div className="flex min-h-0 min-w-0 flex-1 flex-col">
                <div
                  ref={setHeaderHost}
                  className="shrink-0 bg-background px-4 pt-4 empty:hidden md:px-6 md:pt-5"
                />

                <main
                  ref={setMain}
                  className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 pt-4 md:px-6"
                >
                  <div
                    ref={routeContentRef}
                    className="flex min-h-0 w-full flex-1 flex-col gap-4 after:-mt-4 after:h-6 after:shrink-0 after:content-['']"
                  >
                    <ErrorBoundary resetKey={pathname}>
                      <Suspense fallback={<Loading />}>
                        <Outlet />
                      </Suspense>
                    </ErrorBoundary>
                  </div>
                </main>
              </div>
            </PageHeaderHostContext.Provider>
          </MainScrollContext.Provider>
        </div>
      </div>
    </ShellContext.Provider>
  );
}
