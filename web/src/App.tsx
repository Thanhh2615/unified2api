import { lazy, Suspense, useCallback, useEffect, useRef, useState } from "react";
import { apiRequest, bumpSessionVersion, getSessionVersion, setCsrfToken, setUnauthorizedHandler } from "./lib/api";
import {
  buildHash,
  canonicalizeRedirectHash,
  isOpenRouterOAuthCallbackPath,
  parseDashboardHash,
  type ParsedRoute,
} from "./lib/routing";
import { applyThemeMode, getStoredThemeMode, type ThemeMode } from "./lib/theme";
import { SecurityPolicyProvider } from "./lib/securityPolicy";
import { I18nProvider, useI18n } from "./i18n";
import { ToastProvider, useToast } from "./components/Toast";
import { LoginView } from "./components/LoginView";
import { AppSidebar, TopUtilityBar } from "./components/TopNav";
import { UpstreamUpdatesModal } from "./components/UpstreamUpdatesModal";
import { OpenRouterOAuthCallbackPage } from "./pages/hub/OpenRouterOAuthCallbackPage";
import { findProviderModule, getProviderModules, registerProviderModules } from "./providers/registry";
import { opencodeModule } from "./providers/opencode";
import { claudeModule } from "./providers/claude";
import { cmdcodeModule } from "./providers/cmdcode";
import { geminiModule } from "./providers/gemini";
import { codebuddyModule } from "./providers/codebuddy";
import { chatgptModule } from "./providers/chatgpt";
import { openrouterModule } from "./providers/openrouter";
import { cloudflareModule } from "./providers/cloudflare";
import { nvidianimModule } from "./providers/nvidianim";
import type { HubOverviewResponse, SessionInfo, UpstreamUpdatesSnapshot } from "./types/hub";

registerProviderModules([
  opencodeModule,
  claudeModule,
  cmdcodeModule,
  geminiModule,
  codebuddyModule,
  chatgptModule,
  openrouterModule,
  cloudflareModule,
  nvidianimModule,
]);

const HubOverviewPage = lazy(async () => ({ default: (await import("./pages/hub/OverviewPage")).HubOverviewPage }));
const HubApiKeysPage = lazy(async () => ({ default: (await import("./pages/hub/ApiKeysPage")).HubApiKeysPage }));
const HubPlaygroundPage = lazy(async () => ({ default: (await import("./pages/hub/PlaygroundPage")).HubPlaygroundPage }));
const HubAccessPage = lazy(async () => ({ default: (await import("./pages/hub/AccessPage")).HubAccessPage }));
const HubSettingsPage = lazy(async () => ({ default: (await import("./pages/hub/SettingsPage")).HubSettingsPage }));
const HubCompressionPage = lazy(async () => ({ default: (await import("./pages/compression/HubCompressionPage")).HubCompressionPage }));
const CommandPalette = lazy(async () => ({ default: (await import("./components/CommandPalette")).CommandPalette }));
const ReleaseUpdateModal = lazy(async () => ({ default: (await import("./components/ReleaseUpdateModal")).ReleaseUpdateModal }));
const ProcessRestartModal = lazy(async () => ({ default: (await import("./components/ProcessRestartModal")).ProcessRestartModal }));

const UnifiedOverviewLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedOverviewPage")).UnifiedOverviewPage,
}));
const UnifiedKeysLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedKeysPage")).UnifiedKeysPage,
}));
const UnifiedMirrorLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedMirrorPage")).UnifiedMirrorPage,
}));
const UnifiedModelsLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedModelsPage")).UnifiedModelsPage,
}));
const FreePoolLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/FreePoolPage")).FreePoolPage,
}));
const UnifiedLogsLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedLogsPage")).UnifiedLogsPage,
}));
const UnifiedConfigLazy = lazy(async () => ({
  default: (await import("./providers/_shared/freekit/UnifiedConfigPage")).UnifiedConfigPage,
}));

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
  const paletteVisited = useRef(false);
  const updatesVisited = useRef(false);
  const restartVisited = useRef(false);
  if (paletteOpen) paletteVisited.current = true;
  const [livePoll, setLivePoll] = useState(true);
  const [overviewSnapshot, setOverviewSnapshot] = useState<HubOverviewResponse | null>(null);
  const [overviewLoading, setOverviewLoading] = useState(false);
  const [overviewError, setOverviewError] = useState("");
  const overviewRequest = useRef<{ version: number; promise: Promise<void> } | null>(null);
  const statusErrorText = useRef(t("status.error"));
  statusErrorText.current = t("status.error");
  const [updatesOpen, setUpdatesOpen] = useState(false);
  const [updatesSnapshot, setUpdatesSnapshot] = useState<UpstreamUpdatesSnapshot | null>(null);
  const [checkingUpdates, setCheckingUpdates] = useState(false);
  const [updateBusy, setUpdateBusy] = useState(false);
  const [restartBusy, setRestartBusy] = useState(false);
  const [restartModal, setRestartModal] = useState<{ open: boolean; reason?: string }>({ open: false });
  const processBusy = updateBusy || restartBusy;
  if (updatesOpen) updatesVisited.current = true;
  if (restartModal.open) restartVisited.current = true;
  const processBusyRef = useRef(false);
  processBusyRef.current = processBusy;

  const handleUpdateBusyChange = useCallback((busy: boolean) => {
    setUpdateBusy(busy);
  }, []);

  const handleRestartBusyChange = useCallback((busy: boolean) => {
    setRestartBusy(busy);
  }, []);

  const requestRestart = useCallback((reason?: string) => {
    setRestartModal({ open: true, reason });
  }, []);

  const handleSetRequireReauthForReveal = useCallback((next: boolean) => {
    setSession((prev) => (prev ? { ...prev, require_reauth_for_reveal: next } : prev));
  }, []);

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
    const initialHash = window.location.hash;
    const initialCanonical = canonicalizeRedirectHash(
      initialHash,
      parseDashboardHash(initialHash, getProviderModules()),
    );
    if (initialCanonical) {
      window.history.replaceState(null, "", initialCanonical);
    }
    const onHash = () => {
      const rawHash = window.location.hash;
      const parsed = parseDashboardHash(rawHash, getProviderModules());
      const canonical = canonicalizeRedirectHash(rawHash, parsed);
      if (canonical) {
        window.history.replaceState(null, "", canonical);
      }
      setRoute(parsed);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      // During self-update or manual process restart, the restarted process clears in-memory sessions;
      // keep the active modal mounted so its /api/hub/healthz poller triggers a clean page reload.
      if (processBusyRef.current) return;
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

  const loadOverviewSnapshot = useCallback(() => {
    const version = getSessionVersion();
    if (overviewRequest.current?.version === version) return overviewRequest.current.promise;
    setOverviewLoading(true);
    const request = apiRequest<HubOverviewResponse>("/api/hub/overview")
      .then((res) => {
        if (version !== getSessionVersion()) return;
        setOverviewSnapshot(res);
        setOverviewError("");
      })
      .catch((err: unknown) => {
        if (version !== getSessionVersion() || (err instanceof DOMException && err.name === "AbortError")) return;
        setOverviewError(err instanceof Error ? err.message : statusErrorText.current);
      })
      .finally(() => {
        if (overviewRequest.current?.promise !== request) return;
        overviewRequest.current = null;
        setOverviewLoading(false);
      });
    overviewRequest.current = { version, promise: request };
    return request;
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
    if (!session || !livePoll || processBusy) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        void loadOverviewSnapshot();
      }
    }, 15000);
    return () => window.clearInterval(timer);
  }, [session, livePoll, processBusy, loadOverviewSnapshot]);

  const openUpdatesModal = useCallback(() => {
    setUpdatesOpen(true);
    if (!updatesSnapshot) {
      void loadUpdates(false);
    }
  }, [loadUpdates, updatesSnapshot]);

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
  const effectiveChannel = session.channel ?? updatesSnapshot?.channel ?? "dev";
  const restartSupported = Boolean(overviewSnapshot?.restart_supported ?? session.restart_supported);

  return (
    <SecurityPolicyProvider
      requireReauthForReveal={session.require_reauth_for_reveal ?? true}
      setRequireReauthForReveal={handleSetRequireReauthForReveal}
    >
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
        version={session.version}
        channel={effectiveChannel}
        overview={overviewSnapshot}
        gatewayListen={session.listeners.gateway_listen}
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
          restartingProcess={restartBusy}
          onToggleMobileMenu={() => setMobileMenuOpen(true)}
          onNavigate={navigate}
          onOpenCommandPalette={() => setPaletteOpen(true)}
          onToggleLivePoll={() => setLivePoll((prev) => !prev)}
          onOpenUpdates={openUpdatesModal}
          onRequestRestart={() => requestRestart()}
          onCycleTheme={cycleTheme}
          onLogout={() => void handleLogout()}
        />

        <main
          id="main-content"
          tabIndex={-1}
          className="editorial-canvas flex-1 min-h-0 flex flex-col overflow-y-auto lg:overflow-hidden px-4 py-3 lg:px-5 lg:py-2.5 outline-none"
        >
          <Suspense fallback={<div className="p-8 text-[13px] text-[var(--text-3)]">{t("common.loading")}</div>}>
          {route.section === "hub" && route.tab === "overview" && (
            <HubOverviewPage
              onNavigate={navigate}
              data={overviewSnapshot}
              loading={overviewLoading}
              error={overviewError}
              onRefresh={() => void loadOverviewSnapshot()}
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
          {route.section === "hub" && route.tab === "logs" && (
            <UnifiedLogsLazy initialProvider={route.query["provider"]} />
          )}
          {route.section === "hub" && route.tab === "settings" && (
            <HubSettingsPage
              session={session}
              onRequestRestart={requestRestart}
              onTransferBusyChange={handleRestartBusyChange}
              onAccountUpdated={() => {
                bumpSessionVersion();
                setCsrfToken("");
                setSession(null);
                setOverviewSnapshot(null);
              }}
            />
          )}
          {route.section === "hub" && route.tab === "compression" && (
            <HubCompressionPage
              initialTab={route.query["tab"]}
              onNavigate={navigate}
            />
          )}
          </Suspense>
          {route.section === "free" && (
            <Suspense
              fallback={
                <div className="flex-1 flex items-center justify-center p-8 text-[13px] text-[var(--text-3)]">
                  {t("common.loading")}
                </div>
              }
            >
              {route.tab === "overview" && <UnifiedOverviewLazy onNavigate={navigate} />}
              {route.tab === "keys" && (
                <UnifiedKeysLazy
                  initialProvider={route.query["provider"]}
                  onNavigate={navigate}
                />
              )}
              {route.tab === "mirror" && (
                <UnifiedMirrorLazy
                  initialProvider={route.query["provider"] ?? route.query["tab"]}
                  initialEmail={route.query["email"]}
                  initialPoolOpen={route.query["pool"] === "1"}
                  onNavigate={navigate}
                  onRequestRestart={requestRestart}
                />
              )}
              {route.tab === "models" && (
                <UnifiedModelsLazy
                  initialProvider={route.query["provider"]}
                  onNavigate={navigate}
                />
              )}
              {route.tab === "pool" && <FreePoolLazy />}
              {route.tab === "logs" && (
                <UnifiedLogsLazy initialProvider={route.query["provider"]} />
              )}
              {route.tab === "config" && (
                <UnifiedConfigLazy
                  initialProvider={route.query["provider"]}
                  onNavigate={navigate}
                  onRequestRestart={requestRestart}
                />
              )}
            </Suspense>
          )}
          {ActiveProviderTab && (
            <Suspense
              fallback={
                <div className="flex-1 flex items-center justify-center p-8 text-[13px] text-[var(--text-3)]">
                  {t("common.loading")}
                </div>
              }
            >
              <ActiveProviderTab onRequestRestart={requestRestart} />
            </Suspense>
          )}
        </main>
      </div>

      <Suspense fallback={null}>
      {paletteVisited.current && <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        modules={modules}
        gatewayListen={session.listeners.gateway_listen}
        channel={effectiveChannel}
        onNavigate={navigate}
        onCycleTheme={cycleTheme}
        onOpenUpdates={openUpdatesModal}
        onRequestRestart={() => requestRestart()}
      />}

      {restartVisited.current && <ProcessRestartModal
        open={restartModal.open}
        reason={restartModal.reason}
        restartSupported={restartSupported}
        onClose={() => setRestartModal({ open: false })}
        onBusyChange={handleRestartBusyChange}
      />}

      {effectiveChannel === "production" ? (
        updatesVisited.current && <ReleaseUpdateModal
          open={updatesOpen}
          onClose={() => setUpdatesOpen(false)}
          snapshot={updatesSnapshot}
          checking={checkingUpdates}
          currentVersion={session.version}
          channel={effectiveChannel}
          onCheckNow={() => void loadUpdates(true)}
          onBusyChange={handleUpdateBusyChange}
        />
      ) : (
        <UpstreamUpdatesModal
          open={updatesOpen}
          onClose={() => setUpdatesOpen(false)}
          snapshot={updatesSnapshot}
          checking={checkingUpdates}
          onCheckNow={() => void loadUpdates(true)}
        />
      )}
      </Suspense>
    </div>
    </SecurityPolicyProvider>
  );
}

export function App() {
  const [isOAuthCallback, setIsOAuthCallback] = useState<boolean>(() =>
    typeof window !== "undefined" && isOpenRouterOAuthCallbackPath(window.location.pathname),
  );

  const handleOAuthComplete = useCallback(() => {
    window.location.hash = "#free/keys?provider=openrouter";
    setIsOAuthCallback(false);
  }, []);

  return (
    <I18nProvider>
      <ToastProvider>
        {isOAuthCallback ? (
          <OpenRouterOAuthCallbackPage onComplete={handleOAuthComplete} />
        ) : (
          <DashboardApp />
        )}
      </ToastProvider>
    </I18nProvider>
  );
}
