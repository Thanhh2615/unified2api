import { useEffect, useRef } from "react";
import {
  Activity,
  ChevronRight,
  Globe,
  KeyRound,
  Layers,
  LogOut,
  Menu,
  Monitor,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Pause,
  Radio,
  RefreshCw,
  Search,
  Settings,
  Sun,
  Terminal,
  X,
} from "lucide-react";
import { useI18n } from "../i18n";
import { formatVersionBadge } from "../lib/format";
import type { ThemeMode } from "../lib/theme";
import type { ProviderModule } from "../providers/registry";
import type { HubOverviewResponse, ProviderHealthState, ProviderSummary } from "../types/hub";

export interface TopTabDef {
  id: string;
  labelKey: string;
  icon: typeof Activity;
}

export const HUB_TABS: readonly TopTabDef[] = [
  { id: "overview", labelKey: "nav.hub.overview", icon: Activity },
  { id: "keys", labelKey: "nav.hub.keys", icon: KeyRound },
  { id: "playground", labelKey: "nav.hub.playground", icon: Terminal },
  { id: "access", labelKey: "nav.hub.access", icon: Layers },
  { id: "settings", labelKey: "nav.hub.settings", icon: Settings },
];

function healthDotClass(state?: ProviderHealthState | string): string {
  switch (state) {
    case "ok":
      return "bg-[var(--ok)]";
    case "degraded":
      return "bg-[var(--warn)]";
    case "error":
      return "bg-[var(--bad)]";
    default:
      return "bg-[var(--text-3)]/40";
  }
}

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

function SidebarNavContent({
  activeSection,
  activeTab,
  modules,
  providerMap,
  collapsed,
  onNavigate,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  providerMap: ReadonlyMap<string, ProviderSummary>;
  collapsed: boolean;
  onNavigate: (section: string, tab: string) => void;
}) {
  const { t } = useI18n();

  return (
    <nav className="flex-1 min-h-0 overflow-y-auto px-2 py-2.5 space-y-3" aria-label="Console navigation">
      <div>
        {!collapsed && (
          <div className="px-2 pb-1 text-[11px] font-semibold text-[var(--text-3)] truncate">
            {t("nav.hub")}
          </div>
        )}
        <div className="space-y-0.5">
          {HUB_TABS.map((tab) => {
            const Icon = tab.icon;
            const isActive = activeSection === "hub" && activeTab === tab.id;
            const label = t(tab.labelKey);
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => onNavigate("hub", tab.id)}
                title={collapsed ? `${t("nav.hub")} · ${label}` : undefined}
                aria-label={collapsed ? label : undefined}
                aria-current={isActive ? "page" : undefined}
                className={`flex items-center rounded-[var(--r-md)] border text-[12.5px] font-medium transition-colors duration-150 ${
                  collapsed ? "mx-auto h-8 w-9 justify-center px-0" : "w-full gap-2 px-2 py-1.5"
                } ${
                  isActive
                    ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "border-transparent text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                }`}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                {!collapsed && <span className="truncate">{label}</span>}
              </button>
            );
          })}
        </div>
      </div>

      {modules.map((mod) => {
        const provStatus = providerMap.get(mod.id);
        const statusKey = provStatus?.status ?? "disabled";
        const dotClass = healthDotClass(statusKey);
        return (
          <div key={mod.id} className="pt-2 border-t border-[var(--border-1)]">
            {collapsed ? (
              <div
                className="flex justify-center pb-1.5"
                title={`${mod.name}: ${t(`status.${statusKey}`)}`}
              >
                <span className={`h-2 w-2 rounded-full ${dotClass}`} />
              </div>
            ) : (
              <div className="flex items-center justify-between gap-2 px-2 pb-1">
                <span className="text-[11px] font-semibold text-[var(--text-3)] truncate">
                  {mod.name}
                </span>
                <span
                  className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`}
                  title={`${mod.name}: ${t(`status.${statusKey}`)}`}
                  aria-label={`${mod.name}: ${t(`status.${statusKey}`)}`}
                />
              </div>
            )}

            <div className="space-y-0.5">
              {mod.tabs.map((tab) => {
                const Icon = tab.icon;
                const isActive = activeSection === mod.id && activeTab === tab.id;
                const label = t(tab.labelKey);
                return (
                  <button
                    key={`${mod.id}-${tab.id}`}
                    type="button"
                    onClick={() => onNavigate(mod.id, tab.id)}
                    title={collapsed ? `${mod.name} · ${label}` : undefined}
                    aria-label={collapsed ? `${mod.name} ${label}` : undefined}
                    aria-current={isActive ? "page" : undefined}
                    className={`flex items-center rounded-[var(--r-md)] border text-[12.5px] font-medium transition-colors duration-150 ${
                      collapsed ? "mx-auto h-8 w-9 justify-center px-0" : "w-full gap-2 px-2 py-1.5"
                    } ${
                      isActive
                        ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                        : "border-transparent text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5 shrink-0" />
                    {!collapsed && <span className="truncate">{label}</span>}
                  </button>
                );
              })}
            </div>
          </div>
        );
      })}
    </nav>
  );
}

export function AppSidebar({
  activeSection,
  activeTab,
  modules,
  overview,
  version,
  collapsed,
  mobileOpen,
  onToggleCollapse,
  onCloseMobile,
  onNavigate,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  overview: HubOverviewResponse | null;
  version: string;
  collapsed: boolean;
  mobileOpen: boolean;
  onToggleCollapse: () => void;
  onCloseMobile: () => void;
  onNavigate: (section: string, tab: string) => void;
}) {
  const { t } = useI18n();
  const badgeVersion = formatVersionBadge(version);
  const mobileDrawerRef = useRef<HTMLDivElement | null>(null);
  const prevFocusRef = useRef<HTMLElement | null>(null);

  const providerMap = new Map<string, ProviderSummary>();
  for (const p of overview?.providers ?? []) {
    providerMap.set(p.id, p);
  }

  useEffect(() => {
    if (!mobileOpen) return;
    prevFocusRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onCloseMobile();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      const prev = prevFocusRef.current;
      prevFocusRef.current = null;
      if (prev && prev.isConnected) prev.focus();
    };
  }, [mobileOpen, onCloseMobile]);

  const handleMobileNavigate = (section: string, tab: string) => {
    onNavigate(section, tab);
    onCloseMobile();
  };

  return (
    <>
      <aside
        className={`hidden lg:flex lg:flex-col shrink-0 h-full border-r border-[var(--border-1)] bg-[var(--sidebar-bg)] sidebar-rail ${
          collapsed ? "w-[56px]" : "w-[216px]"
        }`}
      >
        <div
          className={`h-11 shrink-0 border-b border-[var(--border-1)] flex items-center ${
            collapsed ? "justify-center px-1.5" : "justify-between gap-2 px-2.5"
          }`}
        >
          {!collapsed && (
            <button
              type="button"
              onClick={() => onNavigate("hub", "overview")}
              className="flex items-center gap-2 min-w-0 text-left"
            >
              <img src="/favicon.svg" alt="" className="h-5 w-5 shrink-0" />
              <span className="text-[13px] font-semibold tracking-tight text-[var(--text-1)] truncate">
                {t("app.name")}
              </span>
              <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-mono tabular-nums text-[var(--text-2)] shrink-0">
                {badgeVersion}
              </span>
            </button>
          )}
          <button
            type="button"
            onClick={onToggleCollapse}
            title={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
            aria-label={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
            className="rounded-[var(--r-sm)] p-1.5 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors shrink-0"
          >
            {collapsed ? (
              <PanelLeftOpen className="h-4 w-4" strokeWidth={1.75} />
            ) : (
              <PanelLeftClose className="h-4 w-4" strokeWidth={1.75} />
            )}
          </button>
        </div>

        <SidebarNavContent
          activeSection={activeSection}
          activeTab={activeTab}
          modules={modules}
          providerMap={providerMap}
          collapsed={collapsed}
          onNavigate={onNavigate}
        />
      </aside>

      {mobileOpen && (
        <div
          className="fixed inset-0 z-50 flex lg:hidden bg-[var(--overlay)]"
          role="dialog"
          aria-modal="true"
          aria-label="Mobile navigation"
          onClick={(e) => {
            if (e.target === e.currentTarget) onCloseMobile();
          }}
        >
          <div
            ref={mobileDrawerRef}
            className="flex h-full w-[248px] flex-col border-r border-[var(--border-1)] bg-[var(--sidebar-bg)] shadow-[var(--shadow-md)]"
          >
            <div className="h-11 shrink-0 border-b border-[var(--border-1)] px-3 flex items-center justify-between gap-2">
              <button
                type="button"
                onClick={() => handleMobileNavigate("hub", "overview")}
                className="flex items-center gap-2 min-w-0 text-left"
              >
                <img src="/favicon.svg" alt="" className="h-5 w-5 shrink-0" />
                <span className="text-[13px] font-semibold tracking-tight text-[var(--text-1)] truncate">
                  {t("app.name")}
                </span>
                <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-mono tabular-nums text-[var(--text-2)]">
                  {badgeVersion}
                </span>
              </button>
              <button
                type="button"
                onClick={onCloseMobile}
                className="rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                aria-label={t("common.close")}
              >
                <X className="h-4 w-4" strokeWidth={1.75} />
              </button>
            </div>
            <SidebarNavContent
              activeSection={activeSection}
              activeTab={activeTab}
              modules={modules}
              providerMap={providerMap}
              collapsed={false}
              onNavigate={handleMobileNavigate}
            />
          </div>
        </div>
      )}
    </>
  );
}

export function TopUtilityBar({
  activeSection,
  activeTab,
  modules,
  overview,
  gatewayListen,
  username,
  themeMode,
  livePoll,
  hasUpdates,
  checkingUpdates,
  onToggleMobileMenu,
  onNavigate,
  onOpenCommandPalette,
  onToggleLivePoll,
  onOpenUpdates,
  onCycleTheme,
  onLogout,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  overview: HubOverviewResponse | null;
  gatewayListen: string;
  username: string;
  themeMode: ThemeMode;
  livePoll: boolean;
  hasUpdates: boolean;
  checkingUpdates: boolean;
  onToggleMobileMenu: () => void;
  onNavigate: (section: string, tab: string) => void;
  onOpenCommandPalette: () => void;
  onToggleLivePoll: () => void;
  onOpenUpdates: () => void;
  onCycleTheme: () => void;
  onLogout: () => void;
}) {
  const { t, lang, setLang } = useI18n();

  const activeProvider = modules.find((m) => m.id === activeSection);
  const sectionLabel = activeSection === "hub" ? t("nav.hub") : (activeProvider?.name ?? activeSection);
  const currentTabMeta =
    activeSection === "hub"
      ? HUB_TABS.find((tb) => tb.id === activeTab)
      : activeProvider?.tabs.find((tb) => tb.id === activeTab);
  const tabLabel = currentTabMeta ? t(currentTabMeta.labelKey) : activeTab;

  const opencodeSummary = overview?.providers.find((p) => p.id === "opencode");
  const claudeSummary = overview?.providers.find((p) => p.id === "claude");

  const ocHealthy = readNum(opencodeSummary?.summary, "proxies_healthy");
  const ocTotal = readNum(opencodeSummary?.summary, "proxies_total");
  const clActive = readNum(claudeSummary?.summary, "accounts_active");
  const clTotal = readNum(claudeSummary?.summary, "accounts_total");

  const listenPort = (() => {
    const raw = overview?.listeners?.gateway_listen || gatewayListen;
    const idx = raw.lastIndexOf(":");
    return idx >= 0 ? raw.slice(idx) : raw;
  })();

  const ThemeIcon = themeMode === "dark" ? Moon : themeMode === "light" ? Sun : Monitor;

  return (
    <header className="shrink-0 h-11 border-b border-[var(--border-1)] bg-[var(--surface)] px-3 lg:px-4 flex items-center justify-between gap-2">
      <div className="flex items-center gap-2 min-w-0">
        <button
          type="button"
          onClick={onToggleMobileMenu}
          className="lg:hidden rounded-[var(--r-sm)] p-1.5 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          aria-label="Open navigation"
        >
          <Menu className="h-4 w-4" strokeWidth={1.75} />
        </button>

        <nav className="flex items-center gap-1 text-xs min-w-0" aria-label="Breadcrumb">
          <button
            type="button"
            onClick={() =>
              onNavigate(activeSection, activeSection === "hub" ? "overview" : (activeProvider?.defaultTab ?? "overview"))
            }
            className="text-[var(--text-3)] hover:text-[var(--text-1)] transition-colors truncate"
          >
            {sectionLabel}
          </button>
          <ChevronRight className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
          <span className="font-semibold text-[var(--text-1)] truncate">{tabLabel}</span>
        </nav>

        <span className="hidden xl:block h-4 w-px bg-[var(--border-1)] mx-1 shrink-0" />

        <div className="hidden xl:flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            onClick={() => onNavigate("hub", "overview")}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] font-mono tabular-nums text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--text-1)] transition-colors"
            title={t("hub.overview.health")}
          >
            <span className={`h-1.5 w-1.5 rounded-full ${healthDotClass(overview?.status ?? "ok")}`} />
            <span>GW {listenPort}</span>
          </button>

          {ocHealthy !== null && ocTotal !== null && (
            <button
              type="button"
              onClick={() => onNavigate("opencode", "overview")}
              className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] font-mono tabular-nums text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--text-1)] transition-colors"
              title={`OpenCode: ${t("hub.overview.proxiesSummary", ocHealthy, ocTotal)}`}
            >
              <span className={`h-1.5 w-1.5 rounded-full ${healthDotClass(opencodeSummary?.status)}`} />
              <span>OC {ocHealthy}/{ocTotal}</span>
            </button>
          )}

          {clActive !== null && clTotal !== null && (
            <button
              type="button"
              onClick={() => onNavigate("claude", "accounts")}
              className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] font-mono tabular-nums text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--text-1)] transition-colors"
              title={`Claude: ${t("hub.overview.accountsSummary", clActive, clTotal)}`}
            >
              <span className={`h-1.5 w-1.5 rounded-full ${healthDotClass(claudeSummary?.status)}`} />
              <span>CL {clActive}/{clTotal}</span>
            </button>
          )}
        </div>
      </div>

      <div className="flex items-center gap-1.5 shrink-0">
        <button
          type="button"
          onClick={onOpenCommandPalette}
          className="inline-flex items-center gap-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 h-7 text-xs text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--text-1)] transition-colors"
          title={t("nav.commandPalette")}
          aria-label={t("nav.commandPalette")}
        >
          <Search className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
          <span className="hidden md:inline text-[11.5px]">{t("common.search")}</span>
          <kbd className="kbd-keycap">
            {typeof navigator !== "undefined" && /Mac/i.test(navigator.platform) ? "⌘K" : "Ctrl K"}
          </kbd>
        </button>

        <button
          type="button"
          onClick={onToggleLivePoll}
          className={`inline-flex items-center justify-center rounded-[var(--r-md)] border h-7 w-7 text-xs transition-colors ${
            livePoll
              ? "border-[var(--border-1)] bg-[var(--surface)] text-[var(--ok)] hover:border-[var(--accent-border)]"
              : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-3)] hover:text-[var(--text-1)]"
          }`}
          title={livePoll ? t("nav.livePoll") : t("nav.pollPaused")}
          aria-label={livePoll ? t("nav.livePoll") : t("nav.pollPaused")}
          aria-pressed={livePoll}
        >
          {livePoll ? (
            <Radio className="h-3.5 w-3.5" strokeWidth={1.75} />
          ) : (
            <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
          )}
        </button>

        <button
          type="button"
          onClick={onOpenUpdates}
          className="relative inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 h-7 text-xs font-medium text-[var(--text-1)] hover:border-[var(--accent-border)] transition-colors"
          title={t("nav.checkUpdate")}
          aria-label={t("nav.checkUpdate")}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${checkingUpdates ? "animate-spin" : ""}`} strokeWidth={1.75} />
          <span className="hidden 2xl:inline">
            {checkingUpdates ? t("nav.checkingUpdate") : t("nav.checkUpdate")}
          </span>
          {hasUpdates && (
            <span
              className="h-2 w-2 rounded-full bg-[var(--warn)]"
              aria-label={t("updates.hasUpdate")}
            />
          )}
        </button>

        <button
          type="button"
          onClick={() => setLang(lang === "vi" ? "en" : "vi")}
          className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2 h-7 text-xs font-medium text-[var(--text-2)] hover:text-[var(--text-1)] transition-colors"
          title={lang === "vi" ? "Vietnamese" : "English"}
        >
          <Globe className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>{lang.toUpperCase()}</span>
        </button>

        <button
          type="button"
          onClick={onCycleTheme}
          className="inline-flex items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] w-7 h-7 text-xs text-[var(--text-2)] hover:text-[var(--text-1)] transition-colors"
          title={t(`theme.${themeMode}`)}
          aria-label={t(`theme.${themeMode}`)}
        >
          <ThemeIcon className="h-3.5 w-3.5" strokeWidth={1.75} />
        </button>

        <span className="hidden lg:inline px-1 text-xs text-[var(--text-3)] font-mono">
          {username}
        </span>

        <button
          type="button"
          onClick={onLogout}
          className="inline-flex items-center justify-center rounded-[var(--r-md)] w-7 h-7 text-xs text-[var(--text-2)] hover:bg-[var(--bad-bg)] hover:text-[var(--bad)] transition-colors"
          title={t("nav.logout")}
          aria-label={t("nav.logout")}
        >
          <LogOut className="h-3.5 w-3.5" strokeWidth={1.75} />
        </button>
      </div>
    </header>
  );
}
