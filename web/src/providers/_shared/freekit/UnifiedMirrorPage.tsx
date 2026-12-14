import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  KeyRound,
  Play,
  Plug,
  Plus,
  RefreshCw,
  ScanSearch,
  Search,
  Shield,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { formatNumber } from "../../../lib/format";
import {
  FREE_MIRROR_PROVIDER_IDS,
  isFreeMirrorProviderId,
} from "../../../lib/routing";
import { chatgptApi } from "../../chatgpt/api";
import { ChatGPTMirrorPage } from "../../chatgpt/pages/MirrorPage";
import type { ChatGPTAccount } from "../../chatgpt/types";
import { claudeApi } from "../../claude/api";
import { ClaudeMirrorPage } from "../../claude/pages/MirrorPage";
import type { ClaudeAccount } from "../../claude/types";
import { codebuddyApi } from "../../codebuddy/api";
import { CodeBuddyMirrorPage } from "../../codebuddy/pages/MirrorPage";
import type { CodeBuddyAccount } from "../../codebuddy/types";
import { listGeminiCookies } from "../../gemini/api";
import { GeminiMirrorPage } from "../../gemini/pages/MirrorPage";
import type { GeminiCookieAccount } from "../../gemini/types";
import { CloudflareDetectModal } from "./CloudflareDetectModal";
import { FreeMirrorChatStage } from "./FreeMirrorChatStage";
import { OAuthPKCEModal } from "./OAuthPKCEModal";
import { createFreeKitApi, hubBridgeApi } from "./api";
import { BrowserBridgeModal, type BridgeModalTab } from "./BrowserBridgeModal";
import {
  detectProviderByKeyPrefix,
  FREE_PROVIDER_IDS,
  getFreeProviderMeta,
  isFreeProviderId,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import type { ApiChatMirrorProviderId } from "./mirrorChat";
import {
  freekitStatusTone,
  getFreeKitStatusKey,
  getProviderMark,
  ProviderTabBar,
} from "./ProviderTabBar";
import type {
  FreeKitKeyView,
  FreeKitModelEntry,
  FreeKitOverviewSnapshot,
  FreeMirrorProviderId,
  FreeProviderId,
} from "./types";

const ACTIVE_MIRROR_STORAGE_KEY = "unified2api.ui.free.activeMirror";
const LEGACY_MIRROR_STORAGE_KEY = "unified2api.ui.free.activeWebMirror";

function readInitialMirrorProvider(initial?: string): FreeMirrorProviderId {
  if (initial && isFreeMirrorProviderId(initial)) {
    return initial as FreeMirrorProviderId;
  }
  try {
    const saved =
      window.localStorage.getItem(ACTIVE_MIRROR_STORAGE_KEY) ??
      window.localStorage.getItem(LEGACY_MIRROR_STORAGE_KEY);
    if (saved && isFreeMirrorProviderId(saved)) {
      return saved as FreeMirrorProviderId;
    }
  } catch {
    // Ignore storage read errors.
  }
  return "claude";
}

function persistMirrorProvider(id: FreeMirrorProviderId): void {
  try {
    window.localStorage.setItem(ACTIVE_MIRROR_STORAGE_KEY, id);
  } catch {
    // Ignore storage write errors.
  }
}

export function UnifiedMirrorPage({
  initialProvider,
  initialEmail,
  initialPoolOpen,
  onNavigate,
  onRequestRestart,
}: {
  initialProvider?: string;
  initialEmail?: string;
  initialPoolOpen?: boolean;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onRequestRestart?: (reason?: string) => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [activeProvider, setActiveProviderState] = useState<FreeMirrorProviderId>(() =>
    readInitialMirrorProvider(initialProvider),
  );
  const [railOpen, setRailOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 : true,
  );
  const [fullscreen, setFullscreen] = useState(false);

  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeAccount[]>([]);
  const [geminiCookies, setGeminiCookies] = useState<GeminiCookieAccount[]>([]);
  const [chatgptAccounts, setChatgptAccounts] = useState<ChatGPTAccount[]>([]);
  const [codebuddyAccounts, setCodebuddyAccounts] = useState<CodeBuddyAccount[]>([]);
  const [freeOverviews, setFreeOverviews] = useState<
    Partial<Record<FreeProviderId, FreeKitOverviewSnapshot>>
  >({});
  const [freeKeys, setFreeKeys] = useState<Partial<Record<FreeProviderId, FreeKitKeyView[]>>>({});
  const [freeModels, setFreeModels] = useState<Partial<Record<FreeProviderId, FreeKitModelEntry[]>>>(
    {},
  );
  const [freeModelsLoading, setFreeModelsLoading] = useState(false);

  const [bridgePaired, setBridgePaired] = useState(false);
  const [loadingCounts, setLoadingCounts] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [enablingProvider, setEnablingProvider] = useState(false);

  const [railSearch, setRailSearch] = useState("");
  const [quickPaste, setQuickPaste] = useState("");
  const [quickSaving, setQuickSaving] = useState(false);
  const [testingKeyId, setTestingKeyId] = useState("");

  const [bridgeModal, setBridgeModal] = useState<{ open: boolean; tab: BridgeModalTab }>({
    open: false,
    tab: "extension",
  });
  const [oauthModalOpen, setOauthModalOpen] = useState(false);
  const [cfDetectModal, setCfDetectModal] = useState<{ open: boolean; token: string }>({
    open: false,
    token: "",
  });

  const setActiveProvider = useCallback((next: FreeMirrorProviderId) => {
    setActiveProviderState(next);
    persistMirrorProvider(next);
    setRailSearch("");
    setQuickPaste("");
  }, []);

  useEffect(() => {
    if (initialProvider && isFreeMirrorProviderId(initialProvider)) {
      setActiveProvider(initialProvider as FreeMirrorProviderId);
    }
  }, [initialProvider, setActiveProvider]);

  useEffect(() => {
    if (!fullscreen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFullscreen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [fullscreen]);

  const loadCounts = useCallback(
    async (signal?: AbortSignal) => {
      setLoadingCounts(true);
      setLoadError("");
      try {
        const [
          claudeRes,
          geminiRes,
          chatgptRes,
          codebuddyRes,
          bridgeRes,
          ...freeOverviewSettled
        ] = await Promise.allSettled([
          claudeApi.listAccounts(),
          listGeminiCookies(),
          chatgptApi.listAccounts(),
          codebuddyApi.listAccounts(signal),
          hubBridgeApi.getStatus(signal),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).getOverview(signal)),
        ]);
        if (signal?.aborted) return;

        const coreResults = [
          claudeRes,
          geminiRes,
          chatgptRes,
          codebuddyRes,
          ...freeOverviewSettled,
        ];
        if (coreResults.every((r) => r.status === "rejected")) {
          const firstErr = coreResults.find(
            (r): r is PromiseRejectedResult => r.status === "rejected",
          );
          setLoadError(
            firstErr?.reason instanceof Error ? firstErr.reason.message : t("status.error"),
          );
          return;
        }

        if (claudeRes.status === "fulfilled") {
          setClaudeAccounts(claudeRes.value.accounts ?? []);
        }
        if (geminiRes.status === "fulfilled") {
          setGeminiCookies(geminiRes.value.items ?? []);
        }
        if (chatgptRes.status === "fulfilled") {
          setChatgptAccounts(chatgptRes.value.accounts ?? []);
        }
        if (codebuddyRes.status === "fulfilled") {
          setCodebuddyAccounts(codebuddyRes.value.accounts ?? []);
        }
        if (bridgeRes.status === "fulfilled") {
          setBridgePaired(Boolean(bridgeRes.value.paired));
        }

        const nextOverviews: Partial<Record<FreeProviderId, FreeKitOverviewSnapshot>> = {};
        FREE_PROVIDER_IDS.forEach((pid, idx) => {
          const res = freeOverviewSettled[idx];
          if (res?.status === "fulfilled") {
            nextOverviews[pid] = res.value;
          }
        });
        setFreeOverviews((prev) => ({ ...prev, ...nextOverviews }));
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        setLoadError(err instanceof Error ? err.message : t("status.error"));
      } finally {
        if (!signal?.aborted) setLoadingCounts(false);
      }
    },
    [t],
  );

  const loadFreeProviderDetail = useCallback(
    async (pid: FreeProviderId, signal?: AbortSignal) => {
      setFreeModelsLoading(true);
      try {
        const api = createFreeKitApi(pid);
        const [keysRes, modelsRes] = await Promise.allSettled([
          api.listKeys(signal),
          api.listModels(signal),
        ]);
        if (signal?.aborted) return;
        if (keysRes.status === "fulfilled") {
          setFreeKeys((prev) => ({ ...prev, [pid]: keysRes.value }));
        }
        if (modelsRes.status === "fulfilled") {
          setFreeModels((prev) => ({ ...prev, [pid]: modelsRes.value }));
        }
      } finally {
        if (!signal?.aborted) setFreeModelsLoading(false);
      }
    },
    [],
  );

  useEffect(() => {
    const controller = new AbortController();
    void loadCounts(controller.signal);
    return () => controller.abort();
  }, [loadCounts]);

  useEffect(() => {
    if (!isFreeProviderId(activeProvider)) return;
    const controller = new AbortController();
    void loadFreeProviderDetail(activeProvider, controller.signal);
    return () => controller.abort();
  }, [activeProvider, loadFreeProviderDetail]);

  const tabCounts = useMemo<Partial<Record<FreeMirrorProviderId, number>>>(() => {
    return {
      claude: claudeAccounts.length,
      gemini: geminiCookies.length,
      chatgpt: chatgptAccounts.length,
      codebuddy: codebuddyAccounts.length,
      openrouter: freeKeys.openrouter?.length ?? freeOverviews.openrouter?.keys_total ?? 0,
      cloudflare: freeKeys.cloudflare?.length ?? freeOverviews.cloudflare?.keys_total ?? 0,
      "nvidia-nim":
        freeKeys["nvidia-nim"]?.length ?? freeOverviews["nvidia-nim"]?.keys_total ?? 0,
    };
  }, [
    claudeAccounts.length,
    geminiCookies.length,
    chatgptAccounts.length,
    codebuddyAccounts.length,
    freeKeys,
    freeOverviews,
  ]);

  const tabStatuses = useMemo<Partial<Record<FreeMirrorProviderId, string>>>(() => {
    const claudeActive = claudeAccounts.filter((a) => a.status === "active").length;
    const geminiHealthy = geminiCookies.filter(
      (c) => c.status === "enabled" && c.health === "ok",
    ).length;
    const chatgptActive = chatgptAccounts.filter((a) => a.enabled && a.status === "active").length;
    const codebuddyActive = codebuddyAccounts.filter(
      (a) => a.enabled && a.status === "active",
    ).length;

    const mapFreeStatus = (pid: FreeProviderId): string => {
      const ov = freeOverviews[pid];
      if (!ov) return "disabled";
      if (!ov.enabled) return "disabled";
      return ov.keys_active > 0 ? "ok" : ov.keys_total > 0 ? "warn" : "disabled";
    };

    return {
      claude: claudeActive > 0 ? "ok" : claudeAccounts.length > 0 ? "warn" : "disabled",
      gemini: geminiHealthy > 0 ? "ok" : geminiCookies.length > 0 ? "warn" : "disabled",
      chatgpt: chatgptActive > 0 ? "ok" : chatgptAccounts.length > 0 ? "warn" : "disabled",
      codebuddy: codebuddyActive > 0 ? "ok" : codebuddyAccounts.length > 0 ? "warn" : "disabled",
      openrouter: mapFreeStatus("openrouter"),
      cloudflare: mapFreeStatus("cloudflare"),
      "nvidia-nim": mapFreeStatus("nvidia-nim"),
    };
  }, [claudeAccounts, geminiCookies, chatgptAccounts, codebuddyAccounts, freeOverviews]);

  const activeFreeMeta = useMemo(
    () => (isFreeProviderId(activeProvider) ? getFreeProviderMeta(activeProvider) : null),
    [activeProvider],
  );
  const activeFreeKeys = useMemo(
    () => (isFreeProviderId(activeProvider) ? (freeKeys[activeProvider] ?? []) : []),
    [activeProvider, freeKeys],
  );
  const activeFreeModels = useMemo(
    () => (isFreeProviderId(activeProvider) ? (freeModels[activeProvider] ?? []) : []),
    [activeProvider, freeModels],
  );
  const activeFreeOverview = isFreeProviderId(activeProvider)
    ? freeOverviews[activeProvider]
    : undefined;

  const filteredRailKeys = useMemo(() => {
    const q = railSearch.trim().toLowerCase();
    if (!q) return activeFreeKeys;
    return activeFreeKeys.filter(
      (k) =>
        k.name.toLowerCase().includes(q) ||
        k.masked_key.toLowerCase().includes(q) ||
        (k.quota_group ?? "").toLowerCase().includes(q),
    );
  }, [activeFreeKeys, railSearch]);

  const handleQuickPasteSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!isFreeProviderId(activeProvider)) return;
    const raw = quickPaste.trim();
    if (!raw) return;

    const detected = detectProviderByKeyPrefix(raw);
    const targetPid: FreeProviderId =
      detected && isFreeProviderId(detected) ? detected : activeProvider;

    if (targetPid === "cloudflare") {
      setCfDetectModal({ open: true, token: raw });
      return;
    }

    setQuickSaving(true);
    try {
      const api = createFreeKitApi(targetPid);
      const created = await api.addKey({
        name: `${targetPid}-${Date.now().toString(36).slice(-4)}`,
        api_key: raw,
      });
      await api.testKey(created.id).catch(() => null);
      setQuickPaste("");
      pushToast(t("freekit.mirror.savedTo", getFreeProviderMeta(targetPid).name), "ok");
      await Promise.all([loadCounts(), loadFreeProviderDetail(activeProvider)]);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setQuickSaving(false);
    }
  };

  const handleTestKey = async (pid: FreeProviderId, key: FreeKitKeyView) => {
    setTestingKeyId(key.id);
    try {
      const res = await createFreeKitApi(pid).testKey(key.id);
      if (res.ok) {
        pushToast(
          res.status !== undefined
            ? t("freekit.keys.detail.testOk", res.status, res.latency_ms)
            : t("freekit.keys.detail.updated"),
          "ok",
        );
      } else {
        pushToast(t("freekit.keys.detail.testFail", res.error || t("common.unknown")), "bad");
      }
      await loadFreeProviderDetail(pid);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setTestingKeyId("");
    }
  };

  const handleEnableFreeProvider = async (pid: FreeProviderId) => {
    setEnablingProvider(true);
    try {
      await createFreeKitApi(pid).saveConfig({ enabled: true });
      pushToast(t("freekit.mirror.chat.providerEnabledToast", getFreeProviderMeta(pid).name), "ok");
      await Promise.all([loadCounts(), loadFreeProviderDetail(pid)]);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setEnablingProvider(false);
    }
  };

  const handleRefreshAll = () => {
    void loadCounts();
    if (isFreeProviderId(activeProvider)) {
      void loadFreeProviderDetail(activeProvider);
    }
  };

  return (
    <div
      className={
        fullscreen
          ? "fixed inset-0 z-50 flex flex-col gap-2 bg-[var(--bg)] p-2.5"
          : "flex-1 min-h-0 flex flex-col gap-2.5"
      }
    >
      {!fullscreen && (
        <ProviderTabBar
          value={activeProvider}
          providers={FREE_MIRROR_PROVIDER_IDS}
          onChange={(next) => {
            if (isFreeMirrorProviderId(next)) {
              setActiveProvider(next as FreeMirrorProviderId);
            }
          }}
          counts={tabCounts}
          statuses={tabStatuses}
          trailing={
            <>
              <button
                type="button"
                onClick={() => setBridgeModal({ open: true, tab: "extension" })}
                className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
              >
                <StatusBar tone={bridgePaired ? "ok" : "neutral"} size="xs" />
                <Plug className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                <span className="hidden md:inline">
                  {bridgePaired ? t("freekit.bridge.btnPaired") : t("freekit.bridge.btn")}
                </span>
                {bridgePaired && <StatusTag tone="ok">OK</StatusTag>}
              </button>

              <button
                type="button"
                onClick={() => setBridgeModal({ open: true, tab: "scan" })}
                title={t("freekit.bridge.scanBtn")}
                className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
              >
                <ScanSearch className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                <span className="hidden lg:inline">{t("freekit.bridge.scanBtn")}</span>
              </button>

              <button
                type="button"
                disabled={loadingCounts}
                onClick={handleRefreshAll}
                aria-label={t("common.refresh")}
                title={t("common.refresh")}
                className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50 transition-colors"
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${loadingCounts ? "animate-spin" : ""}`}
                  strokeWidth={1.5}
                />
              </button>
            </>
          }
        />
      )}

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span className="truncate">{loadError}</span>
          </span>
          <button
            type="button"
            onClick={handleRefreshAll}
            className="inline-flex h-7 shrink-0 items-center rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      {activeProvider === "claude" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <ClaudeMirrorPage
            initialEmail={initialEmail}
            initialPoolOpen={initialPoolOpen}
            onRequestRestart={onRequestRestart}
          />
        </div>
      ) : activeProvider === "gemini" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <GeminiMirrorPage
            railOpen={railOpen}
            fullscreen={fullscreen}
            onToggleRail={() => setRailOpen((v) => !v)}
            onToggleFullscreen={() => setFullscreen((v) => !v)}
            onNavigate={onNavigate}
            onRequestRestart={onRequestRestart}
          />
        </div>
      ) : activeProvider === "chatgpt" ? (
        <ChatGPTMirrorPage
          embedded
          railOpen={railOpen}
          fullscreen={fullscreen}
          onToggleRail={() => setRailOpen((v) => !v)}
          onToggleFullscreen={() => setFullscreen((v) => !v)}
          onNavigate={onNavigate}
          onAccountsChanged={setChatgptAccounts}
        />
      ) : activeProvider === "codebuddy" ? (
        <CodeBuddyMirrorPage
          embedded
          railOpen={railOpen}
          fullscreen={fullscreen}
          onToggleRail={() => setRailOpen((v) => !v)}
          onToggleFullscreen={() => setFullscreen((v) => !v)}
          onNavigate={onNavigate}
          onAccountsChanged={setCodebuddyAccounts}
        />
      ) : (
        activeFreeMeta &&
        isFreeProviderId(activeProvider) && (
          <div className="flex-1 min-h-0 flex flex-col lg:flex-row gap-2.5">
            {railOpen && (
              <aside className="panel-surface flex w-full lg:w-72 shrink-0 flex-col overflow-hidden max-h-[40vh] lg:max-h-none">
                <div className="shrink-0 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2 space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {(() => {
                        const ActiveMark = getProviderMark(activeProvider);
                        return <ActiveMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-1)]" />;
                      })()}
                      <span className="text-xs font-semibold text-[var(--text-1)] truncate">
                        {t("freekit.mirror.railTitle", activeFreeMeta.shortName)}
                      </span>
                      <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                        ({activeFreeKeys.filter((k) => k.enabled).length}/{activeFreeKeys.length})
                      </span>
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() =>
                          onNavigate?.("free", "keys", { provider: activeProvider })
                        }
                        title={t("freekit.mirror.openKeys")}
                        className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
                      >
                        <Plus className="h-3 w-3" strokeWidth={1.75} />
                        <span>{t("common.add")}</span>
                      </button>
                      <button
                        type="button"
                        disabled={freeModelsLoading}
                        onClick={() => void loadFreeProviderDetail(activeProvider)}
                        title={t("common.refresh")}
                        aria-label={t("common.refresh")}
                        className="inline-flex h-6 w-6 items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                      >
                        <RefreshCw
                          className={`h-3 w-3 ${freeModelsLoading ? "animate-spin" : ""}`}
                          strokeWidth={1.75}
                        />
                      </button>
                    </div>
                  </div>

                  <form onSubmit={(e) => void handleQuickPasteSubmit(e)} className="flex gap-1">
                    <input
                      type="text"
                      value={quickPaste}
                      disabled={quickSaving}
                      onChange={(e) => setQuickPaste(e.target.value)}
                      placeholder={t(
                        "freekit.mirror.quickPastePlaceholder",
                        activeFreeMeta.keyPrefix || activeFreeMeta.shortName,
                      )}
                      aria-label={t(
                        "freekit.mirror.quickPastePlaceholder",
                        activeFreeMeta.shortName,
                      )}
                      className="h-7 min-w-0 flex-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 font-mono text-[11px] text-[var(--text-1)] placeholder:text-[var(--text-3)]"
                    />
                    <button
                      type="submit"
                      disabled={quickSaving || !quickPaste.trim()}
                      className="btn-primary inline-flex h-7 shrink-0 items-center px-2 text-[11px] font-medium disabled:opacity-45"
                    >
                      <KeyRound className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                  </form>

                  {activeProvider === "openrouter" && (
                    <button
                      type="button"
                      onClick={() => setOauthModalOpen(true)}
                      className="flex h-7 w-full items-center justify-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--bg)] transition-colors"
                    >
                      <Shield className="h-3.5 w-3.5 text-[var(--accent-text)]" strokeWidth={1.5} />
                      <span>{t("freekit.mirror.oauthCardTitle")}</span>
                    </button>
                  )}

                  {activeProvider === "cloudflare" && (
                    <button
                      type="button"
                      onClick={() => setCfDetectModal({ open: true, token: quickPaste.trim() })}
                      className="flex h-7 w-full items-center justify-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--bg)] transition-colors"
                    >
                      <ScanSearch className="h-3.5 w-3.5 text-[var(--accent-text)]" strokeWidth={1.5} />
                      <span>{t("freekit.mirror.cfCardTitle")}</span>
                    </button>
                  )}

                  <div className="relative">
                    <Search
                      className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                      strokeWidth={1.75}
                    />
                    <input
                      type="text"
                      value={railSearch}
                      onChange={(e) => setRailSearch(e.target.value)}
                      placeholder={t("freekit.mirror.railSearch")}
                      className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-7 pr-2 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
                    />
                  </div>
                </div>

                <div className="flex-1 min-h-0 overflow-y-auto p-1.5 space-y-1.5">
                  {filteredRailKeys.length === 0 ? (
                    <div className="py-8 text-center text-xs text-[var(--text-3)]">
                      {freeModelsLoading ? t("common.loading") : t("freekit.mirror.railEmpty")}
                    </div>
                  ) : (
                    filteredRailKeys.map((key) => {
                      const isBusy = testingKeyId === key.id;
                      return (
                        <div
                          key={key.id}
                          className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2 space-y-1"
                        >
                          <div className="flex items-start justify-between gap-1.5">
                            <div className="min-w-0 flex-1">
                              <div className="text-xs font-semibold text-[var(--text-1)] truncate">
                                {key.name}
                              </div>
                              <div className="font-mono text-[11px] text-[var(--text-3)] truncate">
                                {key.masked_key}
                              </div>
                            </div>
                            <button
                              type="button"
                              disabled={isBusy}
                              onClick={() => void handleTestKey(activeProvider, key)}
                              title={t("freekit.keys.detail.test")}
                              aria-label={`${t("freekit.keys.detail.test")}: ${key.name}`}
                              className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40 shrink-0"
                            >
                              <Play className="h-3 w-3" strokeWidth={1.75} />
                            </button>
                          </div>
                          <div className="flex items-center justify-between gap-1.5">
                            <div className="flex flex-wrap items-center gap-1">
                              <Badge tone={freekitStatusTone(key.status)}>
                                {t(getFreeKitStatusKey(key.status))}
                              </Badge>
                              {key.quota_group && <Badge tone="neutral">{key.quota_group}</Badge>}
                            </div>
                            <span className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                              {formatNumber(key.requests, locale)} req
                            </span>
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>
              </aside>
            )}

            <FreeMirrorChatStage
              providerId={activeProvider as ApiChatMirrorProviderId}
              meta={activeFreeMeta}
              mark={getProviderMark(activeProvider)}
              keys={activeFreeKeys}
              models={activeFreeModels}
              modelsLoading={freeModelsLoading}
              providerEnabled={activeFreeOverview?.enabled ?? true}
              enablingProvider={enablingProvider}
              bridgePaired={bridgePaired}
              railOpen={railOpen}
              fullscreen={fullscreen}
              onToggleRail={() => setRailOpen((v) => !v)}
              onToggleFullscreen={() => setFullscreen((v) => !v)}
              onOpenPortal={() =>
                window.open(activeFreeMeta.portalUrl, "_blank", "noopener,noreferrer")
              }
              onOpenOAuth={
                activeProvider === "openrouter" ? () => setOauthModalOpen(true) : undefined
              }
              onOpenBridge={(tab) => setBridgeModal({ open: true, tab })}
              onEnableProvider={() => handleEnableFreeProvider(activeProvider)}
              onOpenPlayground={(model) => {
                if (onNavigate) {
                  onNavigate("hub", "playground", { provider: activeProvider, model });
                } else {
                  window.location.hash = `#hub/playground?provider=${encodeURIComponent(activeProvider)}${model ? `&model=${encodeURIComponent(model)}` : ""}`;
                }
              }}
            />
          </div>
        )
      )}

      <BrowserBridgeModal
        open={bridgeModal.open}
        initialTab={bridgeModal.tab}
        onClose={() => setBridgeModal((prev) => ({ ...prev, open: false }))}
        onSynced={handleRefreshAll}
      />

      <OAuthPKCEModal
        open={oauthModalOpen}
        onClose={() => setOauthModalOpen(false)}
        onSuccess={() => {
          void loadCounts();
          if (activeProvider === "openrouter") {
            void loadFreeProviderDetail("openrouter");
          }
        }}
      />

      <CloudflareDetectModal
        open={cfDetectModal.open}
        initialToken={cfDetectModal.token}
        onClose={() => setCfDetectModal({ open: false, token: "" })}
        onSavedKey={() => {
          setQuickPaste("");
          void loadCounts();
          if (activeProvider === "cloudflare") {
            void loadFreeProviderDetail("cloudflare");
          }
        }}
      />
    </div>
  );
}
