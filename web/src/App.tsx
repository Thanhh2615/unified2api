import { Suspense, useCallback, useEffect, useState } from "react";
import { apiRequest, bumpSessionVersion, setCsrfToken, setUnauthorizedHandler } from "./lib/api";
import { buildHash, parseDashboardHash, type ParsedRoute } from "./lib/routing";
import { applyThemeMode, getStoredThemeMode, type ThemeMode } from "./lib/theme";
import { I18nProvider, useI18n } from "./i18n";
import { ToastProvider, useToast } from "./components/Toast";
import { LoginView } from "./components/LoginView";
import { AppSidebar, TopUtilityBar } from "./components/TopNav";
import { CommandPalette } from "./components/CommandPalette";
import { UpstreamUpdatesModal } from "./components/UpstreamUpdatesModal";
import { HubOverviewPage } from "./pages/hub/OverviewPage";
import { HubApiKeysPage } from "./pages/hub/ApiKeysPage";
import { HubPlaygroundPage } from "./pages/hub/PlaygroundPage";
import { HubAccessPage } from "./pages/hub/AccessPage";
import { HubSettingsPage } from "./pages/hub/SettingsPage";
import { findProviderModule, getProviderModules, registerProviderModules } from "./providers/registry";
import { opencodeModule } from "./providers/opencode";
import { claudeModule } from "./providers/claude";
import type { HubOverviewResponse, SessionInfo, UpstreamUpdatesSnapshot } from "./types/hub";

registerProviderModules([opencodeModule, claudeModule]);

const SIDEBAR_COLLAPSED_KEY = "unified2api.ui.sidebar.collapsed";

function readSidebarCollapsed(): boolean {
  try {
    return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === "1";
  } catch {
    return false;
  }
}

function DashboardApp() {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [themeMode, setThemeMode] = useState<ThemeMode>(getStoredThemeMode);
  const [session, setSession] = useState<SessionInfo | null>(null);
  const [checkingSession, setCheckingSession] = useState(true);
  const [route, setRoute] = useState<ParsedRoute>(() =>
    parseDashboardHash(window.location.hash, getProviderModules()),
  );
  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(readSidebarCollapsed);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [livePoll, setLivePoll] = useState(true);
  const [overviewSnapshot, setOverviewSnapshot] = useState<HubOverviewResponse | null>(null);
  const [updatesOpen, setUpdatesOpen] = useState(false);
  const [updatesSnapshot, setUpdatesSnapshot] = useState<UpstreamUpdatesSnapshot | null>(null);
  const [checkingUpdates, setCheckingUpdates] = useState(false);

  const cycleTheme = useCallback(() => {
    const order: ThemeMode[] = ["auto", "light", "dark"];
    const next = order[(order.indexOf(themeMode) + 1) % order.length] ?? "auto";
    setThemeMode(next);
    applyThemeMode(next);
  }, [themeMode]);

  const toggleSidebarCollapsed = useCallback(() => {
    setSidebarCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? "1" : "0");
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const navigate = useCallback(
    (section: string, tab: string, query?: Record<string, string | undefined>) => {
      const nextHash = buildHash(section, tab, query);
      if (window.location.hash !== nextHash) {
        window.location.hash = nextHash;
      }
      setRoute(parseDashboardHash(nextHash, getProviderModules()));
    },
    [],
  );

  useEffect(() => {
    const onHash = () => setRoute(parseDashboardHash(window.location.hash, getProviderModules()));
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      bumpSessionVersion();
      setSession(null);
      setOverviewSnapshot(null);
      setPaletteOpen(false);
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  useEffect(() => {
    if (!session) return;
    const onGlobalKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onGlobalKeyDown);
    return () => window.removeEventListener("keydown", onGlobalKeyDown);
  }, [session]);

  const loadUpdates = useCallback(
    async (force: boolean) => {
      setCheckingUpdates(true);
      try {
        const res = await apiRequest<UpstreamUpdatesSnapshot>(
          force ? "/api/hub/updates/check" : "/api/hub/updates",
          force ? { method: "POST", body: "{}" } : undefined,
        );
        setUpdatesSnapshot(res);
      } catch (err) {
        if (force) {
          pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
        }
      } finally {
        setCheckingUpdates(false);
      }
    },
    [pushToast, t],
  );

  const loadOverviewSnapshot = useCallback(async () => {
    try {
      const res = await apiRequest<HubOverviewResponse>("/api/hub/overview");
      setOverviewSnapshot(res);
    } catch {
      // background status pill refresh ignores transient errors
    }
  }, []);

  useEffect(() => {
    void apiRequest<SessionInfo>("/api/hub/auth/session")
      .then((res) => {
        if (res.authenticated) {
          setCsrfToken(res.csrf_token);
          setSession(res);
          void loadUpdates(false);
          void loadOverviewSnapshot();
        }
      })
      .catch(() => setSession(null))
      .finally(() => setCheckingSession(false));
  }, [loadOverviewSnapshot, loadUpdates]);

  useEffect(() => {
    if (!session || !livePoll) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        void loadOverviewSnapshot();
      }
    }, 15000);
    return () => window.clearInterval(timer);
  }, [session, livePoll, loadOverviewSnapshot]);

  const handleLogout = async () => {
    try {
      await apiRequest("/api/hub/auth/logout", { method: "POST", body: "{}" });
    } catch {
      // ignore
    }
    bumpSessionVersion();
    setCsrfToken("");
    setSession(null);
    setOverviewSnapshot(null);
    setPaletteOpen(false);
  };

  if (checkingSession) {
    return (
      <div className="min-h-screen flex items-center justify-center text-[13px] text-[var(--text-3)]">
        {t("common.loading")}
      </div>
    );
  }

  if (!session) {
    return (
      <LoginView
        themeMode={themeMode}
        onCycleTheme={cycleTheme}
        onSuccess={(s) => {
          bumpSessionVersion();
          setSession(s);
          void loadUpdates(false);
          void loadOverviewSnapshot();
        }}
      />
    );
  }

  const modules = getProviderModules();
  const activeProvider = findProviderModule(route.section);
  const ActiveProviderTab = activeProvider?.tabs.find((tb) => tb.id === route.tab)?.component;

  return (
    <div className="min-h-screen lg:h-screen lg:overflow-hidden flex flex-col lg:flex-row bg-[var(--bg)]">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-[60] focus:rounded-[var(--r-md)] focus:border focus:border-[var(--accent-border)] focus:bg-[var(--surface)] focus:px-3 focus:py-1.5 focus:text-xs focus:font-medium focus:text-[var(--text-1)] focus:shadow-[var(--shadow-md)]"
      >
        {t("nav.skipToContent")}
      </a>

      <AppSidebar
        activeSection={route.section}
        activeTab={route.tab}
        modules={modules}
        overview={overviewSnapshot}
        version={session.version}
        collapsed={sidebarCollapsed}
        mobileOpen={mobileMenuOpen}
        onToggleCollapse={toggleSidebarCollapsed}
        onCloseMobile={() => setMobileMenuOpen(false)}
        onNavigate={navigate}
      />

      <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
        <TopUtilityBar
          activeSection={route.section}
          activeTab={route.tab}
          modules={modules}
          overview={overviewSnapshot}
          gatewayListen={session.listeners.gateway_listen}
          username={session.username}
          themeMode={themeMode}
          livePoll={livePoll}
          hasUpdates={Boolean(updatesSnapshot?.any_update)}
          checkingUpdates={checkingUpdates}
          onToggleMobileMenu={() => setMobileMenuOpen(true)}
          onNavigate={navigate}
          onOpenCommandPalette={() => setPaletteOpen(true)}
          onToggleLivePoll={() => setLivePoll((prev) => !prev)}
          onOpenUpdates={() => {
            setUpdatesOpen(true);
            if (!updatesSnapshot) {
              void loadUpdates(false);
            }
          }}
          onCycleTheme={cycleTheme}
          onLogout={() => void handleLogout()}
        />

        <main
          id="main-content"
          tabIndex={-1}
          className="flex-1 min-h-0 flex flex-col overflow-y-auto lg:overflow-hidden px-4 py-3 outline-none"
        >
          {route.section === "hub" && route.tab === "overview" && (
            <HubOverviewPage
              onNavigate={navigate}
              updatesSnapshot={updatesSnapshot}
              onOpenUpdates={() => setUpdatesOpen(true)}
              initialOverview={overviewSnapshot}
              onOverviewLoaded={setOverviewSnapshot}
              livePoll={livePoll}
            />
          )}
          {route.section === "hub" && route.tab === "keys" && <HubApiKeysPage />}
          {route.section === "hub" && route.tab === "playground" && (
            <HubPlaygroundPage
              queryModel={route.query["model"]}
              queryProvider={route.query["provider"]}
            />
          )}
          {route.section === "hub" && route.tab === "access" && <HubAccessPage session={session} />}
          {route.section === "hub" && route.tab === "settings" && (
            <HubSettingsPage
              session={session}
              onAccountUpdated={() => {
                bumpSessionVersion();
                setCsrfToken("");
                setSession(null);
                setOverviewSnapshot(null);
              }}
            />
          )}
          {ActiveProviderTab && (
            <Suspense
              fallback={
                <div className="flex-1 flex items-center justify-center p-8 text-[13px] text-[var(--text-3)]">
                  {t("common.loading")}
                </div>
              }
            >
              <ActiveProviderTab />
            </Suspense>
          )}
        </main>
      </div>

      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        modules={modules}
        gatewayListen={session.listeners.gateway_listen}
        onNavigate={navigate}
        onCycleTheme={cycleTheme}
        onOpenUpdates={() => {
          setUpdatesOpen(true);
          if (!updatesSnapshot) {
            void loadUpdates(false);
          }
        }}
      />

      <UpstreamUpdatesModal
        open={updatesOpen}
        onClose={() => setUpdatesOpen(false)}
        snapshot={updatesSnapshot}
        checking={checkingUpdates}
        onCheckNow={() => void loadUpdates(true)}
      />
    </div>
  );
}

export function App() {
  return (
    <I18nProvider>
      <ToastProvider>
        <DashboardApp />
      </ToastProvider>
    </I18nProvider>
  );
}
