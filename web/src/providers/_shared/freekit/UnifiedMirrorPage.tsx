import { useCallback, useEffect, useMemo, useState } from "react";
import { AlertTriangle, Plug, RefreshCw, ScanSearch } from "lucide-react";
import { ClaudeMark, GeminiMark } from "../../../components/BrandMark";
import { StatusBar } from "../../../components/StatusIndicator";
import { claudeApi } from "../../claude/api";
import { ClaudeMirrorPage } from "../../claude/pages/MirrorPage";
import type { ClaudeAccount } from "../../claude/types";
import { listGeminiCookies } from "../../gemini/api";
import { GeminiMirrorPage } from "../../gemini/pages/MirrorPage";
import type { GeminiCookieAccount } from "../../gemini/types";
import { hubBridgeApi } from "./api";
import { BrowserBridgeModal, type BridgeModalTab } from "./BrowserBridgeModal";
import { useFreeKitI18n } from "./i18n";
import { ProviderTabBar, type ProviderTabItem } from "./ProviderTabBar";

const ACTIVE_MIRROR_STORAGE_KEY = "unified2api.ui.free.activeMirror";
const LEGACY_MIRROR_STORAGE_KEY = "unified2api.ui.free.activeWebMirror";

export type MirrorSurfaceTab = "claude" | "gemini";

export function isMirrorSurfaceTab(id: string): id is MirrorSurfaceTab {
  return id === "claude" || id === "gemini";
}

export function resolveMirrorSurfaceTab(initial?: string, saved?: string | null): MirrorSurfaceTab {
  if (initial && isMirrorSurfaceTab(initial)) {
    return initial;
  }
  if (saved && isMirrorSurfaceTab(saved)) {
    return saved;
  }
  return "gemini";
}

function readInitialMirrorTab(initial?: string): MirrorSurfaceTab {
  if (initial && isMirrorSurfaceTab(initial)) {
    return initial;
  }
  try {
    const saved =
      window.localStorage.getItem(ACTIVE_MIRROR_STORAGE_KEY) ??
      window.localStorage.getItem(LEGACY_MIRROR_STORAGE_KEY);
    return resolveMirrorSurfaceTab(initial, saved);
  } catch {
    return "gemini";
  }
}

function persistMirrorTab(tab: MirrorSurfaceTab): void {
  try {
    window.localStorage.setItem(ACTIVE_MIRROR_STORAGE_KEY, tab);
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
  const { t } = useFreeKitI18n();

  const [activeTab, setActiveTabState] = useState<MirrorSurfaceTab>(() =>
    readInitialMirrorTab(initialProvider),
  );
  const [railOpen, setRailOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 : true,
  );
  const [fullscreen, setFullscreen] = useState(false);

  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeAccount[]>([]);
  const [geminiAccounts, setGeminiAccounts] = useState<GeminiCookieAccount[]>([]);
  const [bridgePaired, setBridgePaired] = useState(false);
  const [loadingCounts, setLoadingCounts] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [bridgeModal, setBridgeModal] = useState<{ open: boolean; tab: BridgeModalTab }>({
    open: false,
    tab: "extension",
  });

  const setActiveTab = useCallback((next: MirrorSurfaceTab) => {
    setActiveTabState(next);
    persistMirrorTab(next);
  }, []);

  useEffect(() => {
    if (!initialProvider) return;
    setActiveTab(resolveMirrorSurfaceTab(initialProvider, null));
  }, [initialProvider, setActiveTab]);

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
        const [claudeRes, geminiRes, bridgeRes] = await Promise.allSettled([
          claudeApi.listAccounts(),
          listGeminiCookies(),
          hubBridgeApi.getStatus(signal),
        ]);
        if (signal?.aborted) return;

        const coreResults = [claudeRes, geminiRes];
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
          setGeminiAccounts(geminiRes.value.items ?? []);
        }
        if (bridgeRes.status === "fulfilled") {
          setBridgePaired(Boolean(bridgeRes.value.paired));
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        setLoadError(err instanceof Error ? err.message : t("status.error"));
      } finally {
        if (!signal?.aborted) setLoadingCounts(false);
      }
    },
    [t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void loadCounts(controller.signal);
    return () => controller.abort();
  }, [loadCounts]);

  const tabItems = useMemo<ProviderTabItem<MirrorSurfaceTab>[]>(() => {
    const claudeActive = claudeAccounts.filter((a) => a.status === "active").length;
    const claudeStatus = claudeActive > 0 ? "ok" : claudeAccounts.length > 0 ? "warn" : "disabled";
    const geminiActive = geminiAccounts.filter(
      (a) => a.status === "enabled" && a.health !== "dead",
    ).length;
    const geminiStatus = geminiActive > 0 ? "ok" : geminiAccounts.length > 0 ? "warn" : "disabled";

    return [
      {
        id: "gemini",
        label: "Gemini",
        title: "Gemini",
        mark: GeminiMark,
        hasWebMirror: true,
        count: geminiAccounts.length,
        status: geminiStatus,
      },
      {
        id: "claude",
        label: "Claude",
        title: "Claude",
        mark: ClaudeMark,
        hasWebMirror: true,
        count: claudeAccounts.length,
        status: claudeStatus,
      },
    ];
  }, [claudeAccounts, geminiAccounts]);

  const handleRefreshAll = () => {
    void loadCounts();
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
          value={activeTab}
          items={tabItems}
          onChange={setActiveTab}
          trailing={
            <>
              <button
                type="button"
                onClick={() => setBridgeModal({ open: true, tab: "extension" })}
                className={`inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium ${
                  bridgePaired ? "btn-soft-emerald" : "btn-secondary"
                }`}
              >
                <StatusBar tone={bridgePaired ? "ok" : "neutral"} size="xs" />
                <Plug className={`h-3.5 w-3.5 ${bridgePaired ? "" : "text-[var(--text-2)]"}`} strokeWidth={1.5} />
                <span className="hidden md:inline">
                  {bridgePaired ? t("freekit.bridge.btnPaired") : t("freekit.bridge.btn")}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setBridgeModal({ open: true, tab: "scan" })}
                title={t("freekit.bridge.scanBtn")}
                className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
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
                className="btn-secondary inline-flex h-7 w-7 shrink-0 items-center justify-center disabled:opacity-50"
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
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span className="truncate">{loadError}</span>
          </span>
          <button
            type="button"
            onClick={handleRefreshAll}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2.5 text-xs font-medium"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      {activeTab === "claude" ? (
        <div className="flex-1 min-h-0 flex flex-col">
          <ClaudeMirrorPage
            initialEmail={initialEmail}
            initialPoolOpen={initialPoolOpen}
            onRequestRestart={onRequestRestart}
          />
        </div>
      ) : (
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
      )}

      <BrowserBridgeModal
        open={bridgeModal.open}
        initialTab={bridgeModal.tab}
        onClose={() => setBridgeModal((prev) => ({ ...prev, open: false }))}
        onSynced={handleRefreshAll}
      />
    </div>
  );
}
