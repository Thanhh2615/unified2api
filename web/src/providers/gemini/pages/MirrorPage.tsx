import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  ExternalLink,
  PanelLeftClose,
  PanelLeftOpen,
  RefreshCw,
  RotateCw,
  Search,
  Settings2,
  Shuffle,
} from "lucide-react";
import { GeminiMark } from "../../../components/BrandMark";
import { MirrorStage } from "../../../components/MirrorStage";
import { SearchableSelect, type SelectOption } from "../../../components/SearchableSelect";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { formatNumber } from "../../../lib/format";
import { launchGeminiMirror, listGeminiMirrorPool } from "../api";
import type { GeminiMirrorAccountView, GeminiMirrorLaunchResponse } from "../types";
import { ChatPage as GeminiChatPage } from "./ChatPage";

type GeminiStageMode = "mirror" | "chat";

function healthScore(acc: GeminiMirrorAccountView): { filled: number; tone: "ok" | "warn" | "bad" | "pending" } {
  if (acc.status !== "enabled" || acc.health === "unknown") return { filled: 0, tone: "pending" };
  if (acc.health === "dead" || acc.fail_count >= 5) return { filled: 1, tone: "bad" };
  if (acc.health === "cooling" || acc.health === "degraded") return { filled: 4, tone: "warn" };
  return { filled: Math.max(2, 10 - Math.min(8, acc.fail_count * 2)), tone: "ok" };
}

function accountStatusTone(acc: GeminiMirrorAccountView): "ok" | "warn" | "bad" | "neutral" {
  if (acc.status !== "enabled" || acc.health === "unknown") return "neutral";
  if (acc.health === "ok") return "ok";
  if (acc.health === "cooling" || acc.health === "degraded") return "warn";
  return "bad";
}

export function GeminiMirrorPage({
  railOpen,
  fullscreen,
  initialMode = "mirror",
  onToggleRail,
  onToggleFullscreen,
  onNavigate,
  onRequestRestart,
}: {
  railOpen: boolean;
  fullscreen: boolean;
  initialMode?: GeminiStageMode;
  onToggleRail: () => void;
  onToggleFullscreen: () => void;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onRequestRestart?: (reason?: string) => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [mode, setMode] = useState<GeminiStageMode>(initialMode);
  const [accounts, setAccounts] = useState<GeminiMirrorAccountView[]>([]);
  const [mirrorEnabled, setMirrorEnabled] = useState<boolean>(true);
  const [restartRequired, setRestartRequired] = useState<boolean>(false);
  const [mirrorListen, setMirrorListen] = useState<string>("127.0.0.1:8790");
  const [selectedId, setSelectedId] = useState<number>(0);
  const [poolSearch, setPoolSearch] = useState("");
  const [poolLoading, setPoolLoading] = useState(true);

  const [launch, setLaunch] = useState<GeminiMirrorLaunchResponse | null>(null);
  const [mirrorOrigin, setMirrorOrigin] = useState("");
  const [reloadNonce, setReloadNonce] = useState(0);
  const [loading, setLoading] = useState(true);
  const [openingNewTabId, setOpeningNewTabId] = useState<number | null>(null);
  const [error, setError] = useState("");
  const launchReqIdRef = useRef(0);

  const launchAccount = useCallback(
    async (accountId?: number) => {
      const reqId = ++launchReqIdRef.current;
      setLoading(true);
      setError("");
      try {
        const res = await launchGeminiMirror(accountId);
        if (reqId !== launchReqIdRef.current) return;
        setLaunch(res);
        setMirrorOrigin(res.mirror_origin);
        setSelectedId(res.account_id);
      } catch (err) {
        if (reqId !== launchReqIdRef.current) return;
        if (err instanceof DOMException && err.name === "AbortError") return;
        setLaunch(null);
        setError(err instanceof Error ? err.message : t("gemini.mirror.disabled"));
      } finally {
        if (reqId === launchReqIdRef.current) {
          setLoading(false);
        }
      }
    },
    [t],
  );

  const fetchPool = useCallback(
    async (bootstrap: boolean) => {
      setPoolLoading(true);
      try {
        const res = await listGeminiMirrorPool();
        const list = res.accounts ?? [];
        const needsRestart = Boolean(res.restart_required || (res.mirror_enabled && res.mirror_listening === false));
        setAccounts(list);
        setMirrorEnabled(res.mirror_enabled);
        setRestartRequired(needsRestart);
        if (res.mirror_listen) setMirrorListen(res.mirror_listen);

        if (bootstrap) {
          const enabled = list.filter((a) => a.status === "enabled");
          const first = enabled.find((a) => a.health === "ok") ?? enabled[0];
          if (!res.mirror_enabled) {
            setLoading(false);
            setError(t("gemini.mirror.disabled"));
            return;
          }
          if (needsRestart) {
            setLaunch(null);
            setLoading(false);
            setError("");
            if (first) setSelectedId(first.id);
            return;
          }
          if (!first) {
            setLoading(false);
            setError(t("gemini.mirror.noAccount"));
            return;
          }
          setSelectedId(first.id);
          await launchAccount(first.id);
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        if (bootstrap) {
          setError(msg);
          setLoading(false);
        } else {
          pushToast(msg, "bad");
        }
      } finally {
        setPoolLoading(false);
      }
    },
    [launchAccount, pushToast, t],
  );

  useEffect(() => {
    void fetchPool(true);
    // Initial pool + mirror bootstrap only once on mount
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (mirrorOrigin && event.origin !== mirrorOrigin) return;
      if (
        typeof event.data === "object" &&
        event.data !== null &&
        "type" in event.data &&
        event.data.type === "unified2api:mirror-auth-needed"
      ) {
        const msg = t("gemini.mirror.authExpiredToast");
        setError(msg);
        pushToast(msg, "bad");
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [mirrorOrigin, pushToast, t]);

  const filteredPool = useMemo(() => {
    const q = poolSearch.trim().toLowerCase();
    if (!q) return accounts;
    return accounts.filter(
      (a) =>
        a.label.toLowerCase().includes(q) ||
        (a.proxy_name?.toLowerCase().includes(q) ?? false) ||
        `/u/${a.authuser}`.includes(q),
    );
  }, [accounts, poolSearch]);

  const accountOptions = useMemo<SelectOption[]>(
    () =>
      accounts
        .filter((a) => a.status === "enabled")
        .map((a) => ({
          value: String(a.id),
          label: a.label,
          meta: `/u/${a.authuser} · ${a.proxy_name || t("gemini.common.direct")}`,
        })),
    [accounts, t],
  );

  const handleSelectAccount = (id: number) => {
    setSelectedId(id);
    if (mode !== "mirror") setMode("mirror");
    void launchAccount(id);
  };

  const handleRandom = () => {
    const enabled = (filteredPool.length > 0 ? filteredPool : accounts).filter((a) => a.status === "enabled");
    if (enabled.length === 0) return;
    const candidates = enabled.length > 1 ? enabled.filter((a) => a.id !== selectedId) : enabled;
    const pick = candidates[Math.floor(Math.random() * candidates.length)] ?? enabled[0];
    if (pick) handleSelectAccount(pick.id);
  };

  const handleOpenNewTab = async (accountId?: number) => {
    const target = accountId ?? selectedId;
    setOpeningNewTabId(target || -1);
    try {
      const fresh = await launchGeminiMirror(target || undefined);
      window.open(fresh.direct_url, "_blank", "noopener,noreferrer");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setOpeningNewTabId(null);
    }
  };

  const handleReloadStage = () => {
    if (loading) return;
    setReloadNonce((n) => n + 1);
    void launchAccount(selectedId || undefined);
  };

  const modeSwitcher = (
    <div
      role="group"
      aria-label="Gemini Mirror Mode"
      className="inline-flex items-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5 text-[11px]"
    >
      <button
        type="button"
        onClick={() => {
          setMode("mirror");
          if (!launch && mirrorEnabled && !restartRequired) void launchAccount(selectedId || undefined);
        }}
        className={`rounded-[var(--r-sm)] px-2 py-0.5 font-medium transition-colors ${
          mode === "mirror"
            ? "bg-[var(--ink)] text-[var(--ink-inv)]"
            : "text-[var(--text-2)] hover:text-[var(--text-1)]"
        }`}
      >
        {t("gemini.mirror.modeMirror")}
      </button>
      <button
        type="button"
        onClick={() => setMode("chat")}
        className={`rounded-[var(--r-sm)] px-2 py-0.5 font-medium transition-colors ${
          mode === "chat"
            ? "bg-[var(--ink)] text-[var(--ink-inv)]"
            : "text-[var(--text-2)] hover:text-[var(--text-1)]"
        }`}
      >
        {t("gemini.mirror.modeChat")}
      </button>
    </div>
  );

  const stageControls = (
    <>
      <button
        type="button"
        onClick={onToggleRail}
        aria-pressed={railOpen}
        className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border px-2 text-xs font-medium transition-colors ${
          railOpen
            ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
            : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-1)] hover:bg-[var(--surface-2)]"
        }`}
        title={t("gemini.mirror.togglePool")}
      >
        {railOpen ? (
          <PanelLeftClose className="h-3.5 w-3.5" strokeWidth={1.75} />
        ) : (
          <PanelLeftOpen className="h-3.5 w-3.5" strokeWidth={1.75} />
        )}
        <span className="hidden sm:inline">{t("gemini.mirror.togglePool")}</span>
        {accounts.length > 0 && (
          <span className="font-mono text-[11px] opacity-80 tabular-nums">{accounts.length}</span>
        )}
      </button>

      <SearchableSelect
        className="w-44 xl:w-52 2xl:w-60"
        value={selectedId ? String(selectedId) : ""}
        options={accountOptions}
        onChange={(next) => {
          const parsed = Number(next);
          if (Number.isFinite(parsed) && parsed > 0) handleSelectAccount(parsed);
        }}
        placeholder={t("gemini.mirror.selectAccount")}
        searchPlaceholder={t("common.search")}
      />

      <button
        type="button"
        disabled={loading || !mirrorEnabled || restartRequired}
        onClick={handleRandom}
        title={t("gemini.mirror.random")}
        aria-label={t("gemini.mirror.random")}
        className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
      >
        <Shuffle className="h-3.5 w-3.5" strokeWidth={1.75} />
        <span className="hidden md:inline">{t("gemini.mirror.random")}</span>
      </button>

      <a
        href="https://gemini.google.com/app"
        target="_blank"
        rel="noopener noreferrer"
        title="https://gemini.google.com/app"
        className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
      >
        <ExternalLink className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.65} />
        <span className="hidden xl:inline">gemini.google.com</span>
      </a>
    </>
  );

  return (
    <>
      {mode === "chat" && (
        <GeminiChatPage
          embedded
          railOpen={railOpen}
          fullscreen={fullscreen}
          headerExtra={modeSwitcher}
          onToggleRail={onToggleRail}
          onToggleFullscreen={onToggleFullscreen}
        />
      )}
      <div
        data-gemini-mirror-pane="true"
        aria-hidden={mode === "chat" || undefined}
        className={mode === "chat" ? "hidden" : "flex-1 min-h-0 flex flex-col lg:flex-row gap-2.5"}
      >
      {railOpen && (
        <aside className="w-full lg:w-[272px] shrink-0 panel-surface flex flex-col min-h-0 max-h-[320px] lg:max-h-none overflow-hidden">
          <div className="shrink-0 border-b border-[var(--border-1)] p-2 space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <GeminiMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-1)]" />
                <h2 className="text-xs font-semibold text-[var(--text-1)] truncate">
                  {t("gemini.mirror.togglePool")}
                </h2>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  {formatNumber(filteredPool.length, locale)}/{formatNumber(accounts.length, locale)}
                </span>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  disabled={poolLoading}
                  onClick={() => void fetchPool(false)}
                  className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                  title={t("common.refresh")}
                  aria-label={t("common.refresh")}
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${poolLoading ? "animate-spin" : ""}`} strokeWidth={1.75} />
                </button>
                <button
                  type="button"
                  disabled={loading}
                  onClick={handleRandom}
                  className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                  title={t("gemini.mirror.random")}
                  aria-label={t("gemini.mirror.random")}
                >
                  <Shuffle className="h-3.5 w-3.5" strokeWidth={1.75} />
                </button>
              </div>
            </div>

            <div className="relative">
              <Search
                className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                strokeWidth={1.75}
              />
              <input
                type="text"
                value={poolSearch}
                onChange={(e) => setPoolSearch(e.target.value)}
                placeholder={t("gemini.mirror.searchPool")}
                className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--bg)] pl-7 pr-2 text-xs text-[var(--text-1)]"
              />
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-1.5 space-y-1.5">
            {filteredPool.length === 0 ? (
              <div className="py-6 text-center text-xs text-[var(--text-3)]">
                {poolLoading ? t("common.loading") : t("gemini.chat.railEmpty")}
              </div>
            ) : (
              filteredPool.map((acc) => {
                const isActive = acc.id === selectedId;
                const isBusy = openingNewTabId === acc.id;
                const score = healthScore(acc);
                const statusToneVal = accountStatusTone(acc);
                return (
                  <div
                    key={acc.id}
                    className={`rounded-[var(--r-md)] border p-2 transition-colors space-y-1.5 ${
                      isActive
                        ? "border-[var(--accent-border)] bg-[var(--accent-soft)]"
                        : "border-[var(--border-1)] bg-[var(--surface)] hover:border-[var(--border-2)] hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <div className="flex items-start justify-between gap-1.5">
                      <button
                        type="button"
                        disabled={acc.status !== "enabled"}
                        onClick={() => handleSelectAccount(acc.id)}
                        className="min-w-0 flex-1 text-left disabled:opacity-50"
                      >
                        <div className="font-mono text-xs font-semibold text-[var(--text-1)] truncate" title={acc.label}>
                          {acc.label}
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-[var(--text-3)]">
                          <span>/u/{acc.authuser}</span>
                          <span>·</span>
                          <span className="truncate">{acc.proxy_name || t("gemini.common.direct")}</span>
                        </div>
                      </button>

                      <div className="flex items-center gap-1 shrink-0">
                        <StatusTag tone={isActive ? "ink" : statusToneVal}>
                          {isActive ? t("gemini.mirror.current") : acc.health.toUpperCase()}
                        </StatusTag>
                        <button
                          type="button"
                          disabled={isBusy || acc.status !== "enabled" || !mirrorEnabled || restartRequired}
                          onClick={(e) => {
                            e.stopPropagation();
                            void handleOpenNewTab(acc.id);
                          }}
                          className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1 text-[var(--text-2)] hover:border-[var(--border-2)] hover:text-[var(--text-1)] disabled:opacity-40"
                          title={t("gemini.mirror.openNewTab")}
                          aria-label={`${t("gemini.mirror.openNewTab")}: ${acc.label}`}
                        >
                          <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                        </button>
                      </div>
                    </div>

                    <button
                      type="button"
                      disabled={acc.status !== "enabled"}
                      onClick={() => handleSelectAccount(acc.id)}
                      className="block w-full text-left space-y-1 disabled:opacity-50"
                    >
                      <div className="flex items-center justify-between font-mono text-[10px] text-[var(--text-3)] tabular-nums">
                        <span>{t("gemini.mirror.sessionLoad")}</span>
                        <span>{t("gemini.chat.cookieCount", acc.cookie_count)}</span>
                      </div>
                      <SegmentedMeter value={score.filled} max={10} segments={10} tone={score.tone} size="xs" />
                    </button>
                  </div>
                );
              })
            )}
          </div>
        </aside>
      )}

      <div className="flex-1 min-h-0 flex flex-col">
        {!mirrorEnabled ? (
          <div className="panel-surface flex flex-1 min-h-[360px] flex-col overflow-hidden">
            <div className="flex min-h-9 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5">
              <div className="flex flex-wrap items-center gap-1.5">{stageControls}</div>
              {modeSwitcher}
            </div>
            <div className="flex flex-1 flex-col items-center justify-center gap-3.5 p-6 text-center">
              <div className="flex h-10 w-10 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-1)]">
                <GeminiMark className="h-5 w-5" />
              </div>
              <div className="max-w-md space-y-1">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("gemini.mirror.title")}</h2>
                <p className="text-xs leading-relaxed text-[var(--text-2)]">{t("gemini.mirror.disabled")}</p>
                <p className="font-mono text-[11px] text-[var(--text-3)]">{mirrorListen}</p>
              </div>
              <div className="flex flex-wrap items-center justify-center gap-2">
                <button
                  type="button"
                  onClick={() => {
                    if (onNavigate) onNavigate("gemini", "config");
                    else window.location.hash = "#gemini/config";
                  }}
                  className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                >
                  <Settings2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("gemini.mirror.openConfig")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setMode("chat")}
                  className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  {t("gemini.mirror.switchToChat")}
                </button>
              </div>
            </div>
          </div>
        ) : restartRequired ? (
          <div className="panel-surface flex flex-1 min-h-[360px] flex-col overflow-hidden">
            <div className="flex min-h-9 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5">
              <div className="flex flex-wrap items-center gap-1.5">{stageControls}</div>
              {modeSwitcher}
            </div>
            <div className="flex flex-1 flex-col items-center justify-center gap-3.5 p-6 text-center">
              <div className="flex h-10 w-10 items-center justify-center rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] text-[var(--warn)]">
                <RotateCw className="h-5 w-5" strokeWidth={1.75} />
              </div>
              <div className="max-w-md space-y-1">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("gemini.mirror.restartTitle")}
                </h2>
                <p className="text-xs leading-relaxed text-[var(--text-2)]">
                  {t("gemini.mirror.restartDesc", mirrorListen)}
                </p>
                <p className="font-mono text-[11px] text-[var(--text-3)]">{mirrorListen}</p>
              </div>
              <div className="flex flex-wrap items-center justify-center gap-2">
                {onRequestRestart && (
                  <button
                    type="button"
                    onClick={() => onRequestRestart(t("gemini.mirror.restartDesc", mirrorListen))}
                    className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                  >
                    <RotateCw className="h-3.5 w-3.5" strokeWidth={1.75} />
                    <span>{t("gemini.mirror.restartNow")}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => setMode("chat")}
                  className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  {t("gemini.mirror.switchToChat")}
                </button>
              </div>
            </div>
          </div>
        ) : error && !launch ? (
          <MirrorStage
            className="flex-1 min-h-[360px]"
            title={t("gemini.mirror.title")}
            origin={mirrorOrigin || mirrorListen}
            src=""
            mark={GeminiMark}
            modeBadge="GEMINI"
            leftControls={stageControls}
            headerExtra={modeSwitcher}
            loadingHint={t("mirror.stage.connecting")}
            errorMessage={error}
            fullscreen={fullscreen}
            onReload={handleReloadStage}
            onOpenExternal={() => void handleOpenNewTab()}
            onToggleFullscreen={onToggleFullscreen}
          />
        ) : launch?.launch_url ? (
          <MirrorStage
            key={`${launch.ticket}-${reloadNonce}`}
            className="flex-1 min-h-[420px] lg:min-h-0"
            title={t("gemini.mirror.title")}
            origin={mirrorOrigin || launch.mirror_origin}
            src={launch.launch_url}
            mark={GeminiMark}
            modeBadge="PROXY LIVE"
            leftControls={stageControls}
            headerExtra={modeSwitcher}
            loadingHint={t("mirror.stage.connecting")}
            errorMessage={error || undefined}
            fullscreen={fullscreen}
            onReload={handleReloadStage}
            onOpenExternal={() => void handleOpenNewTab()}
            onToggleFullscreen={onToggleFullscreen}
          />
        ) : (
          <div className="panel-surface flex flex-1 min-h-[360px] flex-col overflow-hidden">
            <div className="flex min-h-9 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5">
              <div className="flex flex-wrap items-center gap-1.5">{stageControls}</div>
              {modeSwitcher}
            </div>
            {loading ? (
              <div className="flex flex-1 items-center justify-center p-8 text-center text-[13px] text-[var(--text-3)]">
                {t("common.loading")}
              </div>
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
                <p className="text-[13px] text-[var(--text-2)]">{t("mirror.stage.pickAccount")}</p>
                <button
                  type="button"
                  onClick={() => setMode("chat")}
                  className="btn-primary inline-flex h-8 items-center px-3 text-xs font-medium"
                >
                  {t("gemini.mirror.switchToChat")}
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
    </>
  );
}
