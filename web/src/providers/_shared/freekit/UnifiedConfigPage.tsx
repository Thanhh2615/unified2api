import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { AlertTriangle, Check, ChevronRight, Copy, ExternalLink, Globe, Play, RefreshCw, Save, Shield } from "lucide-react";
import { StatusBar } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { fetchGatewayPublishContext, resolveGatewayOrigin } from "../../../lib/api";
import { copyText, formatBytes } from "../../../lib/format";
import { isFreeMirrorProviderId, isWebMirrorProviderId } from "../../../lib/routing";
import { ClaudeConfigPage } from "../../claude/pages/ConfigPage";
import { ConfigPage as GeminiConfigPage } from "../../gemini/pages/ConfigPage";
import { CodeBuddyConfigLogsPage } from "../../codebuddy/pages/ConfigLogsPage";
import { ChatGPTConfigLogsPage } from "../../chatgpt/pages/ConfigLogsPage";
import { createFreeKitApi } from "./api";
import {
  getFreeProviderMeta,
  isFreeProviderId,
  isManagedPeerProviderId,
  navigateFreeRoute,
  resolveFreeConfigEntryAfterLoad,
  resolveFreeConfigEntryAfterSave,
  useActiveFreeProvider,
  type FreeConfigEntryState,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { ProviderTabBar } from "./ProviderTabBar";
import type {
  FreeKitConfigView,
  FreeMirrorProviderId,
  ProxyMode,
  RotationStrategy,
} from "./types";

const STRATEGIES: readonly RotationStrategy[] = [
  "round_robin",
  "weighted",
  "least_used",
  "fill_first",
  "least_remaining",
  "session_sticky",
];

const PROXY_MODES: readonly ProxyMode[] = ["direct", "sticky", "rotate"];

const QUIRK_KEYS_BY_PROVIDER: Record<string, readonly string[]> = {
  openrouter: [
    "freekit.quirk.openrouter.1",
    "freekit.quirk.openrouter.2",
    "freekit.quirk.openrouter.3",
  ],
  cloudflare: [
    "freekit.quirk.cloudflare.1",
    "freekit.quirk.cloudflare.2",
    "freekit.quirk.cloudflare.3",
  ],
  "nvidia-nim": [
    "freekit.quirk.nvidianim.1",
    "freekit.quirk.nvidianim.2",
    "freekit.quirk.nvidianim.3",
  ],
};

export function UnifiedConfigPage({
  initialProvider,
  onNavigate,
  onRequestRestart,
}: {
  initialProvider?: string;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onRequestRestart?: (reason?: string) => void;
}) {
  const { t } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [activeProvider, setActiveProvider] = useActiveFreeProvider(initialProvider);
  const activeProviderRef = useRef(activeProvider);
  activeProviderRef.current = activeProvider;
  const [configEntry, setConfigEntry] = useState<FreeConfigEntryState | null>(null);
  const [loading, setLoading] = useState(false);
  const [reloadVersion, setReloadVersion] = useState(0);
  const activeEntry = configEntry?.provider === activeProvider ? configEntry : null;
  const config = activeEntry?.value ?? null;
  const loadError = activeEntry?.error ?? "";
  const setConfig = (value: FreeKitConfigView) => {
    setConfigEntry((entry) => entry?.provider === activeProvider ? { ...entry, value } : entry);
  };
  const [saving, setSaving] = useState(false);
  const [copiedRoute, setCopiedRoute] = useState("");

  useEffect(() => {
    if (initialProvider && isFreeMirrorProviderId(initialProvider)) {
      setActiveProvider(initialProvider as FreeMirrorProviderId);
    }
  }, [initialProvider, setActiveProvider]);

  const loadFreeConfig = useCallback(
    async (pid: FreeMirrorProviderId, signal?: AbortSignal) => {
      if (!isFreeProviderId(pid)) {
        setLoading(false);
        return;
      }
      setLoading(true);
      setConfigEntry(null);
      try {
        const res = await createFreeKitApi(pid).getConfig(signal);
        if (signal?.aborted) return;
        setConfigEntry((prev) =>
          resolveFreeConfigEntryAfterLoad(
            activeProviderRef.current,
            pid,
            { value: res, error: "" },
            prev,
          ),
        );
      } catch (err) {
        if (signal?.aborted) return;
        setConfigEntry((prev) =>
          resolveFreeConfigEntryAfterLoad(
            activeProviderRef.current,
            pid,
            { value: null, error: err instanceof Error ? err.message : t("status.error") },
            prev,
          ),
        );
      } finally {
        if (!signal?.aborted && activeProviderRef.current === pid) setLoading(false);
      }
    },
    [t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void loadFreeConfig(activeProvider, controller.signal);
    return () => controller.abort();
  }, [activeProvider, loadFreeConfig, reloadVersion]);

  const reloadConfig = () => {
    setConfigEntry(null);
    setReloadVersion((version) => version + 1);
  };

  const meta = getFreeProviderMeta(activeProvider);

  const handleSave = async (e?: FormEvent) => {
    e?.preventDefault();
    if (saving || loading || !config || !isFreeProviderId(activeProvider)) return;
    const targetProvider = activeProvider;
    setSaving(true);
    try {
      const saved = await createFreeKitApi(targetProvider).saveConfig(config);
      setConfigEntry((prev) =>
        resolveFreeConfigEntryAfterSave(activeProviderRef.current, targetProvider, saved, prev),
      );
      pushToast(t("freekit.common.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleCopyRoute = async (routePath: string) => {
    const gateway = await fetchGatewayPublishContext();
    const origin = resolveGatewayOrigin(gateway.gatewayListen, gateway.publicGatewayUrl, gateway.activeTunnelUrl);
    const full = `${origin}${routePath}`;
    const ok = await copyText(full);
    if (ok) {
      setCopiedRoute(routePath);
      pushToast(`${t("freekit.common.copied")}: ${full}`, "ok");
      window.setTimeout(() => setCopiedRoute((prev) => (prev === routePath ? "" : prev)), 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const quirkKeys = QUIRK_KEYS_BY_PROVIDER[activeProvider] ?? [];

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <ProviderTabBar
        value={activeProvider}
        disabled={saving}
        onChange={(next) => {
          if (!saving && next !== "all") setActiveProvider(next);
        }}
        trailing={
          <>
            {!isManagedPeerProviderId(activeProvider) && (
              <button
                type="button"
                disabled={loading || saving}
                onClick={reloadConfig}
                aria-label={t("common.refresh")}
                title={t("common.refresh")}
                className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
              </button>
            )}

            {isWebMirrorProviderId(activeProvider) ? (
              <button
                type="button"
                onClick={() =>
                  navigateFreeRoute("free", "mirror", { provider: activeProvider }, onNavigate)
                }
                className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              >
                <Globe className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("freekit.config.openMirror")}</span>
              </button>
            ) : (
              <button
                type="button"
                onClick={() =>
                  navigateFreeRoute("hub", "playground", { provider: activeProvider }, onNavigate)
                }
                className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              >
                <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("freekit.config.openPlayground")}</span>
              </button>
            )}

            {!isManagedPeerProviderId(activeProvider) && (
              <button
                type="button"
                disabled={saving || loading || !config}
                onClick={() => void handleSave()}
                className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{saving ? t("freekit.common.saving") : t("freekit.common.save")}</span>
              </button>
            )}
          </>
        }
      />

      {activeProvider === "claude" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <ClaudeConfigPage embedded onRequestRestart={onRequestRestart} />
        </div>
      ) : activeProvider === "gemini" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <GeminiConfigPage embedded onRequestRestart={onRequestRestart} />
        </div>
      ) : activeProvider === "codebuddy" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <CodeBuddyConfigLogsPage embedded />
        </div>
      ) : activeProvider === "chatgpt" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <ChatGPTConfigLogsPage embedded />
        </div>
      ) : loadError && !config ? (
        <div
          role="alert"
          className="panel-surface flex-1 flex flex-col items-center justify-center gap-3 p-8 text-center"
        >
          <AlertTriangle className="h-5 w-5 text-[var(--bad)]" strokeWidth={1.75} />
          <p className="text-xs text-[var(--bad)]">{loadError}</p>
          <button
            type="button"
            onClick={reloadConfig}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      ) : !config ? (
        <div className="panel-surface flex-1 flex items-center justify-center p-8 text-xs text-[var(--text-3)]">
          {t("common.loading")}
        </div>
      ) : (
        <div className="flex-1 min-h-0 overflow-y-auto xl:overflow-hidden">
          <div className="grid grid-cols-1 xl:grid-cols-12 gap-3 items-stretch xl:h-full">
            <form
              onSubmit={(e) => void handleSave(e)}
              className="panel-surface xl:col-span-7 flex flex-col min-h-0 overflow-hidden"
            >
              <div className="shrink-0 flex flex-wrap items-baseline justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("freekit.config.channelTitle", meta.name)}
                </h2>
                <span className="text-[11px] text-[var(--text-3)]">{t("freekit.config.channelSub")}</span>
              </div>

              <div className="flex-1 min-h-0 overflow-y-auto p-3.5 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      checked={config.enabled === true}
                      onChange={(e) => setConfig({ ...config, enabled: e.target.checked })}
                    />
                    <span>{t("freekit.config.enabled")}</span>
                  </label>
                  {activeProvider === "openrouter" && (
                    <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        checked={config.free_only !== false}
                        onChange={(e) => setConfig({ ...config, free_only: e.target.checked })}
                      />
                      <span>{t("freekit.config.freeOnly")}</span>
                    </label>
                  )}
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                  <label className="block space-y-1 sm:col-span-2">
                    <span className="block text-xs text-[var(--text-2)]">
                      {t("freekit.config.baseUrl")}
                    </span>
                    <input
                      type="text"
                      value={config.base_url}
                      onChange={(e) => setConfig({ ...config, base_url: e.target.value })}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 font-mono text-xs text-[var(--text-1)]"
                    />
                  </label>

                  <label className="block space-y-1">
                    <span className="block text-xs text-[var(--text-2)]">
                      {t("freekit.config.strategy")}
                    </span>
                    <select
                      value={config.strategy}
                      onChange={(e) => setConfig({ ...config, strategy: e.target.value })}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)]"
                    >
                      {STRATEGIES.map((s) => (
                        <option key={s} value={s}>
                          {s}
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="block space-y-1">
                    <span className="block text-xs text-[var(--text-2)]">
                      {t("freekit.config.proxyMode")}
                    </span>
                    <select
                      value={config.proxy_mode}
                      onChange={(e) => setConfig({ ...config, proxy_mode: e.target.value })}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)]"
                    >
                      {PROXY_MODES.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                  </label>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
                  <label className="block space-y-1">
                    <span className="flex items-center justify-between gap-1 text-xs text-[var(--text-2)]">
                      <span className="truncate">{t("freekit.config.defaultRpm")}</span>
                      <span className="font-mono text-[10.5px] text-[var(--text-3)] shrink-0">rpm</span>
                    </span>
                    <input
                      type="number"
                      min={1}
                      value={config.default_rpm}
                      onChange={(e) =>
                        setConfig({ ...config, default_rpm: Number(e.target.value) || 1 })
                      }
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums"
                    />
                  </label>

                  <label className="block space-y-1">
                    <span className="flex items-center justify-between gap-1 text-xs text-[var(--text-2)]">
                      <span className="truncate">{t("freekit.config.maxConc")}</span>
                      <span className="font-mono text-[10.5px] text-[var(--text-3)] shrink-0">slots</span>
                    </span>
                    <input
                      type="number"
                      min={1}
                      value={config.max_concurrency}
                      onChange={(e) =>
                        setConfig({ ...config, max_concurrency: Number(e.target.value) || 1 })
                      }
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums"
                    />
                  </label>

                  <label className="block space-y-1">
                    <span className="flex items-center justify-between gap-1 text-xs text-[var(--text-2)]">
                      <span className="truncate">{t("freekit.config.maxBodyBytes")}</span>
                      <span className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums shrink-0">
                        {formatBytes(config.max_body_bytes ?? 8 * 1024 * 1024)}
                      </span>
                    </span>
                    <input
                      type="number"
                      min={1024}
                      value={config.max_body_bytes ?? 8 * 1024 * 1024}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          max_body_bytes: Number(e.target.value) || 8 * 1024 * 1024,
                        })
                      }
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums"
                    />
                  </label>
                </div>

                {activeProvider === "openrouter" && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    <label className="block space-y-1">
                      <span className="block text-xs text-[var(--text-2)]">
                        {t("freekit.config.referer")}
                      </span>
                      <input
                        type="text"
                        value={config.referer ?? ""}
                        onChange={(e) => setConfig({ ...config, referer: e.target.value })}
                        placeholder="https://unified2api.local"
                        className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 font-mono text-xs text-[var(--text-1)]"
                      />
                    </label>
                    <label className="block space-y-1">
                      <span className="block text-xs text-[var(--text-2)]">
                        {t("freekit.config.siteTitle")}
                      </span>
                      <input
                        type="text"
                        value={config.title ?? ""}
                        onChange={(e) => setConfig({ ...config, title: e.target.value })}
                        placeholder="unified2api"
                        className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)]"
                      />
                    </label>
                  </div>
                )}

                {quirkKeys.length > 0 && (
                  <details className="thinking-details group rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)]">
                    <summary className="flex cursor-pointer items-center justify-between gap-2 px-3 py-2 text-xs font-medium text-[var(--text-2)] select-none">
                      <span className="inline-flex items-center gap-1.5">
                        <ChevronRight
                          className="h-3.5 w-3.5 text-[var(--text-3)] transition-transform group-open:rotate-90"
                          strokeWidth={1.75}
                        />
                        <Shield className="h-3.5 w-3.5 text-[var(--text-3)]" strokeWidth={1.75} />
                        <span>{t("freekit.config.quirksTitle")}</span>
                      </span>
                      <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                        {quirkKeys.length}
                      </span>
                    </summary>
                    <ul className="space-y-1 border-t border-[var(--border-1)] px-3 py-2 text-xs text-[var(--text-2)]">
                      {quirkKeys.map((qk) => (
                        <li key={qk} className="flex items-start gap-2">
                          <StatusBar tone="ink" size="xs" className="mt-1" />
                          <span>{t(qk)}</span>
                        </li>
                      ))}
                    </ul>
                  </details>
                )}
              </div>
            </form>

            <section className="panel-surface xl:col-span-5 flex flex-col min-h-0 overflow-hidden">
              <div className="shrink-0 flex items-baseline justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("freekit.config.routesTitle")}
                </h2>
                <span className="text-[11px] text-[var(--text-3)]">{t("freekit.config.routesSub")}</span>
              </div>

              <div className="flex-1 min-h-0 overflow-y-auto p-3.5 flex flex-col justify-between gap-3">
                <div className="space-y-1.5">
                  {meta.routes.map((rt) => (
                    <div
                      key={rt}
                      className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5"
                    >
                      <span className="font-mono text-xs text-[var(--text-1)] truncate">POST {rt}</span>
                      <button
                        type="button"
                        onClick={() => void handleCopyRoute(rt)}
                        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-[var(--r-sm)] px-2 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
                      >
                        {copiedRoute === rt ? (
                          <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
                        ) : (
                          <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
                        )}
                        <span>
                          {copiedRoute === rt ? t("freekit.common.copied") : t("freekit.common.copy")}
                        </span>
                      </button>
                    </div>
                  ))}
                </div>

                <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-1)] pt-2.5">
                  <a
                    href={meta.getKeyUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
                    <span>{t("freekit.common.getApiKey")}</span>
                  </a>
                  <a
                    href={meta.docsUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
                    <span>{t("freekit.common.docs")}</span>
                  </a>
                </div>
              </div>
            </section>
          </div>
        </div>
      )}
    </div>
  );
}
