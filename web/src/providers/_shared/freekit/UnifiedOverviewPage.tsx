import { useCallback, useEffect, useMemo, useState } from "react";
import { AlertTriangle, CheckCircle2, Globe, Plus, RefreshCw } from "lucide-react";
import { apiRequest } from "../../../lib/api";
import { formatCompact, formatDurationMs, formatNumber, formatPercent } from "../../../lib/format";
import { isWebMirrorProviderId } from "../../../lib/routing";
import { getProviderBrandTileClass } from "../../../components/BrandMark";
import { Badge } from "../../../components/Badge";
import { BarChart, type BarDatum } from "../../../components/Charts";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { useToast } from "../../../components/Toast";
import type { HubOverviewResponse } from "../../../types/hub";
import { claudeApi } from "../../claude/api";
import type { ClaudeAccount } from "../../claude/types";
import { listGeminiCookies } from "../../gemini/api";
import type { GeminiCookieAccount } from "../../gemini/types";
import { codebuddyApi } from "../../codebuddy/api";
import type { CodeBuddyAccount } from "../../codebuddy/types";
import { chatgptApi } from "../../chatgpt/api";
import type { ChatGPTAccount } from "../../chatgpt/types";
import { createFreeKitApi, hubPoolApi } from "./api";
import {
  FREE_MIRROR_PROVIDERS,
  FREE_PROVIDER_IDS,
  formatCooldownCountdown,
  navigateFreeRoute,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { ImportKeysModal } from "./ImportKeysModal";
import {
  computePoolsOverviewMetrics,
  formatClaudeQuotaWindow,
  isClaudeAccountCooling,
  isGeminiAccountCooling,
} from "./overviewMetrics";
import { freekitStatusTone, getFreeKitStatusKey, getProviderMark } from "./ProviderTabBar";
import type {
  FreeKitOverviewBucket,
  FreeKitOverviewSnapshot,
  FreeMirrorProviderId,
  SharedCooldownEntry,
  SharedProxyProfile,
} from "./types";

interface RowView {
  id: FreeMirrorProviderId;
  name: string;
  endpoint: string;
  status: string;
  enabled: boolean;
  sourceLoaded: boolean;
  keysActive: number;
  keysTotal: number;
  keysCooling: number;
  modelsCount: number;
  req60m: number | null;
  trafficText: string;
  totalReqs: number;
  totalTokens: number;
  quotaPct: number;
  quotaTone: "ok" | "warn" | "bad" | "pending";
  quotaSummary: string;
}

function readNum(obj: Record<string, unknown> | undefined, key: string): number {
  const val = obj?.[key];
  return typeof val === "number" && Number.isFinite(val) ? val : 0;
}

function claudeAvgWindowPct(
  accounts: readonly ClaudeAccount[],
  win: "5h" | "7d",
  nowMs: number = Date.now(),
): number | null {
  const vals: number[] = [];
  for (const acc of accounts) {
    const formatted = formatClaudeQuotaWindow(acc.usage?.windows?.[win], nowMs);
    if (formatted.hasData && formatted.displayUtilization !== null) {
      vals.push(Math.round(formatted.displayUtilization * 100));
    }
  }
  if (vals.length === 0) return null;
  return Math.round(vals.reduce((s, v) => s + v, 0) / vals.length);
}

function quotaToneFromPct(pct: number): "ok" | "warn" | "bad" {
  if (pct >= 95) return "bad";
  if (pct >= 75) return "warn";
  return "ok";
}

export function UnifiedOverviewPage({
  onNavigate,
}: {
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [snapshots, setSnapshots] = useState<Partial<Record<string, FreeKitOverviewSnapshot>>>({});
  const [claudeLoaded, setClaudeLoaded] = useState(false);
  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeAccount[]>([]);
  const [geminiLoaded, setGeminiLoaded] = useState(false);
  const [geminiCookies, setGeminiCookies] = useState<GeminiCookieAccount[]>([]);
  const [codebuddyLoaded, setCodebuddyLoaded] = useState(false);
  const [codebuddyAccounts, setCodebuddyAccounts] = useState<CodeBuddyAccount[]>([]);
  const [chatgptLoaded, setChatgptLoaded] = useState(false);
  const [chatgptAccounts, setChatgptAccounts] = useState<ChatGPTAccount[]>([]);
  const [hubOverview, setHubOverview] = useState<HubOverviewResponse | null>(null);
  const [proxiesLoaded, setProxiesLoaded] = useState(false);
  const [proxies, setProxies] = useState<SharedProxyProfile[]>([]);
  const [cooldowns, setCooldowns] = useState<SharedCooldownEntry[]>([]);
  const [importOpen, setImportOpen] = useState(false);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          apiRequest<HubOverviewResponse>("/api/hub/overview", { signal }),
          claudeApi.listAccounts(),
          listGeminiCookies(),
          codebuddyApi.listAccounts(signal),
          chatgptApi.listAccounts(),
          hubPoolApi.getProxies(signal),
          hubPoolApi.getCooldowns(signal),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).getOverview(signal)),
        ]);

        if (signal?.aborted) return;

        const [
          hubRes,
          claudeRes,
          geminiRes,
          codebuddyRes,
          chatgptRes,
          proxiesRes,
          cooldownsRes,
          ...freeResults
        ] = results;
        const anyFulfilled = results.some((r) => r.status === "fulfilled");
        if (!anyFulfilled) {
          const firstRejected = results.find(
            (r): r is PromiseRejectedResult => r.status === "rejected",
          );
          const msg =
            firstRejected?.reason instanceof Error
              ? firstRejected.reason.message
              : t("status.error");
          setLoadError(msg);
          return;
        }

        if (hubRes.status === "fulfilled") setHubOverview(hubRes.value);
        if (claudeRes.status === "fulfilled") {
          setClaudeAccounts(claudeRes.value.accounts ?? []);
          setClaudeLoaded(true);
        } else {
          setClaudeLoaded(false);
        }
        if (geminiRes.status === "fulfilled") {
          setGeminiCookies(geminiRes.value.items ?? []);
          setGeminiLoaded(true);
        } else {
          setGeminiLoaded(false);
        }
        if (codebuddyRes.status === "fulfilled") {
          setCodebuddyAccounts(codebuddyRes.value.accounts ?? []);
          setCodebuddyLoaded(true);
        } else {
          setCodebuddyLoaded(false);
        }
        if (chatgptRes.status === "fulfilled") {
          setChatgptAccounts(chatgptRes.value.accounts ?? []);
          setChatgptLoaded(true);
        } else {
          setChatgptLoaded(false);
        }
        if (proxiesRes.status === "fulfilled") {
          setProxies(proxiesRes.value);
          setProxiesLoaded(true);
        } else {
          setProxiesLoaded(false);
        }
        if (cooldownsRes.status === "fulfilled") {
          setCooldowns(cooldownsRes.value);
        }
        const nextSnaps: Partial<Record<string, FreeKitOverviewSnapshot>> = {};
        FREE_PROVIDER_IDS.forEach((pid, idx) => {
          const item = freeResults[idx];
          if (item && item.status === "fulfilled") {
            nextSnaps[pid] = item.value;
          }
        });
        setSnapshots(nextSnaps);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const metrics = useMemo(
    () =>
      computePoolsOverviewMetrics({
        claudeLoaded,
        claudeAccounts,
        geminiLoaded,
        geminiCookies,
        codebuddyLoaded,
        codebuddyAccounts,
        chatgptLoaded,
        chatgptAccounts,
        proxiesLoaded,
        proxies,
        snapshots,
      }),
    [
      chatgptAccounts,
      chatgptLoaded,
      claudeAccounts,
      claudeLoaded,
      codebuddyAccounts,
      codebuddyLoaded,
      geminiCookies,
      geminiLoaded,
      proxies,
      proxiesLoaded,
      snapshots,
    ],
  );

  const rows = useMemo<RowView[]>(() => {
    const nowMs = Date.now();
    const hubById = new Map((hubOverview?.providers ?? []).map((p) => [p.id, p]));

    return FREE_MIRROR_PROVIDERS.map((meta) => {
      const hubSum = hubById.get(meta.id);
      const summary = hubSum?.summary as Record<string, unknown> | undefined;

      if (meta.id === "claude") {
        const active = claudeAccounts.filter((a) => a.status === "active" && !isClaudeAccountCooling(a, nowMs)).length;
        const total = claudeAccounts.length;
        const avg5h = claudeAvgWindowPct(claudeAccounts, "5h");
        const avg7d = claudeAvgWindowPct(claudeAccounts, "7d");
        return {
          id: meta.id,
          name: meta.name,
          endpoint: meta.endpoint,
          status: hubSum?.status ?? (claudeLoaded ? (active > 0 ? "ok" : "disabled") : "unknown"),
          enabled: hubSum?.enabled ?? total > 0,
          sourceLoaded: claudeLoaded,
          keysActive: active,
          keysTotal: total,
          keysCooling: metrics.claudeCooling,
          modelsCount: hubSum?.models_count ?? 0,
          req60m: null,
          trafficText:
            avg5h !== null || avg7d !== null
              ? `5h ${avg5h !== null ? formatPercent(avg5h, false) : "—"} · 7d ${avg7d !== null ? formatPercent(avg7d, false) : "—"}`
              : "—",
          totalReqs: readNum(summary, "requests_total"),
          totalTokens: 0,
          quotaPct: avg5h ?? 0,
          quotaTone: avg5h === null ? "pending" : quotaToneFromPct(avg5h),
          quotaSummary: !claudeLoaded
            ? t("freekit.overview.sourceUnavailable")
            : avg5h !== null
              ? `5h ${formatPercent(avg5h, false)}${metrics.claudeCooling > 0 ? ` · ${formatNumber(metrics.claudeCooling, locale)} ${t("freekit.status.capped").toLowerCase()}` : ""}`
              : meta.rateLimitSummary,
        };
      }

      if (meta.id === "gemini") {
        const active = geminiCookies.filter((c) => c.status === "enabled" && c.health === "ok" && !isGeminiAccountCooling(c, nowMs)).length;
        const total = geminiCookies.length;
        const pct = total > 0 ? Math.round((active / total) * 100) : 0;
        const req24h = readNum(summary, "requests_24h");
        const successRate = readNum(summary, "success_rate");
        return {
          id: meta.id,
          name: meta.name,
          endpoint: meta.endpoint,
          status: hubSum?.status ?? (geminiLoaded ? (active > 0 ? "ok" : "disabled") : "unknown"),
          enabled: hubSum?.enabled ?? total > 0,
          sourceLoaded: geminiLoaded,
          keysActive: active,
          keysTotal: total,
          keysCooling: metrics.geminiCooling,
          modelsCount: hubSum?.models_count ?? 0,
          req60m: null,
          trafficText:
            req24h > 0
              ? t("freekit.overview.gemini24h", formatNumber(req24h, locale), successRate > 0 ? formatPercent(successRate, false) : "—")
              : "0 req",
          totalReqs: req24h,
          totalTokens: 0,
          quotaPct: pct,
          quotaTone:
            !geminiLoaded || total === 0
              ? "pending"
              : active === 0
                ? "bad"
                : active < total
                  ? "warn"
                  : "ok",
          quotaSummary: !geminiLoaded
            ? t("freekit.overview.sourceUnavailable")
            : total > 0
              ? `${formatNumber(active, locale)}/${formatNumber(total, locale)} ${t("freekit.status.healthy").toLowerCase()}`
              : meta.rateLimitSummary,
        };
      }

      if (meta.id === "codebuddy") {
        const active = codebuddyAccounts.filter((a) => a.enabled && a.status === "active").length;
        const total = codebuddyAccounts.length;
        const pct = total > 0 ? Math.round((active / total) * 100) : 0;
        const reqs = codebuddyAccounts.reduce((sum, a) => sum + (a.total_requests ?? 0), 0);
        const toks = codebuddyAccounts.reduce(
          (sum, a) => sum + (a.prompt_tokens ?? 0) + (a.completion_tokens ?? 0),
          0,
        );
        return {
          id: meta.id,
          name: meta.name,
          endpoint: meta.endpoint,
          status: hubSum?.status ?? (codebuddyLoaded ? (active > 0 ? "ok" : "disabled") : "unknown"),
          enabled: hubSum?.enabled ?? total > 0,
          sourceLoaded: codebuddyLoaded,
          keysActive: active,
          keysTotal: total,
          keysCooling: metrics.codebuddyCooling,
          modelsCount: hubSum?.models_count ?? 0,
          req60m: null,
          trafficText:
            toks > 0
              ? t("freekit.overview.totalReqTok", formatNumber(reqs, locale), formatCompact(toks, locale))
              : `${formatNumber(reqs, locale)} req`,
          totalReqs: reqs,
          totalTokens: toks,
          quotaPct: pct,
          quotaTone:
            !codebuddyLoaded || total === 0
              ? "pending"
              : active === 0
                ? "bad"
                : active < total
                  ? "warn"
                  : "ok",
          quotaSummary: !codebuddyLoaded
            ? t("freekit.overview.sourceUnavailable")
            : total > 0
              ? `${formatNumber(active, locale)}/${formatNumber(total, locale)} ${t("freekit.status.healthy").toLowerCase()}`
              : meta.rateLimitSummary,
        };
      }

      if (meta.id === "chatgpt") {
        const active = chatgptAccounts.filter(
          (a) => a.enabled && a.status.toLowerCase() === "active",
        ).length;
        const total = chatgptAccounts.length;
        const pct = total > 0 ? Math.round((active / total) * 100) : 0;
        const reqs = chatgptAccounts.reduce((sum, a) => sum + (a.total_requests ?? 0), 0);
        const toks = chatgptAccounts.reduce(
          (sum, a) => sum + (a.prompt_tokens ?? 0) + (a.completion_tokens ?? 0),
          0,
        );
        return {
          id: meta.id,
          name: meta.name,
          endpoint: meta.endpoint,
          status: hubSum?.status ?? (chatgptLoaded ? (active > 0 ? "ok" : "disabled") : "unknown"),
          enabled: hubSum?.enabled ?? total > 0,
          sourceLoaded: chatgptLoaded,
          keysActive: active,
          keysTotal: total,
          keysCooling: metrics.chatgptCooling,
          modelsCount: hubSum?.models_count ?? 0,
          req60m: null,
          trafficText:
            toks > 0
              ? t("freekit.overview.totalReqTok", formatNumber(reqs, locale), formatCompact(toks, locale))
              : `${formatNumber(reqs, locale)} req`,
          totalReqs: reqs,
          totalTokens: toks,
          quotaPct: pct,
          quotaTone:
            !chatgptLoaded || total === 0
              ? "pending"
              : active === 0
                ? "bad"
                : active < total
                  ? "warn"
                  : "ok",
          quotaSummary: !chatgptLoaded
            ? t("freekit.overview.sourceUnavailable")
            : total > 0
              ? `${formatNumber(active, locale)}/${formatNumber(total, locale)} ${t("freekit.status.healthy").toLowerCase()}`
              : meta.rateLimitSummary,
        };
      }

      const snap = snapshots[meta.id];
      const loaded = snap !== undefined;
      const keysActive = snap?.keys_active ?? 0;
      const keysTotal = snap?.keys_total ?? 0;
      const keysCooling = snap?.keys_cooling ?? 0;
      const dailyUsed = snap?.daily_used;
      const dailyLimit = snap?.daily_limit;
      const pct =
        !loaded
          ? 0
          : dailyUsed !== undefined && dailyLimit !== undefined && dailyLimit > 0
            ? Math.min(100, Math.round((dailyUsed / dailyLimit) * 100))
            : keysTotal > 0
              ? Math.round((keysCooling / keysTotal) * 100)
              : 0;
      const summaryText = !loaded
        ? t("freekit.overview.sourceUnavailable")
        : (snap.quota_summary ??
          (dailyUsed !== undefined && dailyLimit !== undefined && dailyLimit > 0
            ? `${formatNumber(dailyUsed, locale)} / ${formatNumber(dailyLimit, locale)}`
            : meta.rateLimitSummary));

      return {
        id: meta.id,
        name: meta.name,
        endpoint: meta.endpoint,
        status: snap?.status ?? hubSum?.status ?? (loaded ? "disabled" : "unknown"),
        enabled: snap?.enabled ?? hubSum?.enabled ?? false,
        sourceLoaded: loaded,
        keysActive,
        keysTotal,
        keysCooling,
        modelsCount: snap?.models_count ?? hubSum?.models_count ?? 0,
        req60m: loaded ? snap.requests_60m : null,
        trafficText: loaded ? `${formatNumber(snap.requests_60m, locale)} / 60m` : "—",
        totalReqs: loaded ? snap.requests_60m : 0,
        totalTokens: 0,
        quotaPct: pct,
        quotaTone: !loaded || (keysTotal === 0 && !snap.enabled) ? "pending" : quotaToneFromPct(pct),
        quotaSummary: summaryText,
      };
    });
  }, [
    chatgptAccounts,
    chatgptLoaded,
    claudeAccounts,
    claudeLoaded,
    codebuddyAccounts,
    codebuddyLoaded,
    geminiCookies,
    geminiLoaded,
    hubOverview?.providers,
    locale,
    metrics.chatgptCooling,
    metrics.claudeCooling,
    metrics.codebuddyCooling,
    metrics.geminiCooling,
    snapshots,
    t,
  ]);

  const totals = useMemo(() => {
    let keysActive = 0;
    let keysTotal = 0;
    let modelsCount = 0;
    let enabledProviders = 0;
    let combinedReqs = 0;
    let combinedTokens = 0;
    let anyPoolLoaded = false;

    for (const r of rows) {
      if (r.sourceLoaded) anyPoolLoaded = true;
      if (r.enabled) enabledProviders += 1;
      keysActive += r.keysActive;
      keysTotal += r.keysTotal;
      modelsCount += r.modelsCount;
      combinedReqs += r.totalReqs;
      combinedTokens += r.totalTokens;
    }

    const boundAccounts = proxies.reduce((sum, p) => sum + (p.assigned_count ?? 0), 0);
    const directAccounts = Math.max(0, keysTotal - boundAccounts);
    const hasTrafficData = metrics.trafficSourcesLoaded > 0;
    const failoverRate =
      hasTrafficData && metrics.req60m > 0
        ? formatPercent(metrics.failovers60m / metrics.req60m)
        : "0%";

    return {
      anyPoolLoaded,
      keysActive,
      keysTotal,
      modelsCount,
      enabledProviders,
      combinedReqs,
      combinedTokens,
      boundAccounts,
      directAccounts,
      hasTrafficData,
      failoverRate,
    };
  }, [metrics.failovers60m, metrics.req60m, metrics.trafficSourcesLoaded, proxies, rows]);

  const poolSourcesLoaded = rows.filter((row) => row.sourceLoaded).length;
  const mirrorCount = useMemo(
    () => rows.filter((r) => isWebMirrorProviderId(r.id) && r.enabled).length,
    [rows],
  );

  const chartData = useMemo<BarDatum[]>(() => {
    const merged = new Map<string, FreeKitOverviewBucket>();
    for (const pid of FREE_PROVIDER_IDS) {
      const buckets = snapshots[pid]?.buckets ?? [];
      for (const b of buckets) {
        const key = b.label || b.time || "";
        if (!key) continue;
        const cur = merged.get(key) ?? { label: key, requests: 0, failovers: 0, errors: 0 };
        cur.requests += b.requests;
        cur.failovers = (cur.failovers ?? 0) + (b.failovers ?? 0);
        cur.errors = (cur.errors ?? 0) + (b.errors ?? 0);
        merged.set(key, cur);
      }
    }
    return Array.from(merged.values()).map((b) => ({
      label: b.label ?? "",
      value: b.requests,
      secondary: b.failovers,
      hint: `${b.label ?? ""}: ${formatNumber(b.requests, locale)} ${t("common.requests").toLowerCase()} (${formatNumber(b.failovers ?? 0, locale)} failover)`,
    }));
  }, [locale, snapshots, t]);

  const jump = (tab: string, provider?: FreeMirrorProviderId) => {
    navigateFreeRoute("free", tab, provider ? { provider } : undefined, onNavigate);
  };

  const jumpPlayground = (provider: FreeMirrorProviderId) => {
    navigateFreeRoute("hub", "playground", { provider }, onNavigate);
  };

  const nowMs = Date.now();

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-3 overflow-y-auto pr-0.5">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
          <h1 className="text-[20px] tracking-[-0.02em] leading-tight font-semibold text-[var(--text-1)]">
            {t("freekit.overview.title")}
          </h1>
          <span className="hidden md:inline text-xs text-[var(--text-2)] truncate max-w-xl">
            {t("freekit.overview.subtitle")}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-8 w-8 items-center justify-center disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
          </button>
          <button
            type="button"
            onClick={() => jump("mirror")}
            className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Globe className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.common.openMirror")}</span>
          </button>
          <button
            type="button"
            onClick={() => setImportOpen(true)}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.overview.importBatch")}</span>
          </button>
        </div>
      </header>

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
            onClick={() => void load()}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2.5 text-xs font-medium"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      {/* 4-Card KPI Strip: clean figures, tabular-nums, equal padding on 4px grid */}
      <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3">
        <div className="panel-surface px-4 py-3 flex flex-col justify-between gap-2">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-2)] truncate">
              {t("freekit.overview.kpiKeysReady")}
            </span>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums shrink-0">
              {t("freekit.overview.poolSourceScope", formatNumber(poolSourcesLoaded, locale), formatNumber(rows.length, locale))}
            </span>
          </div>
          <div className="font-mono text-2xl font-semibold text-[var(--text-1)] tabular-nums leading-none">
            {totals.anyPoolLoaded ? (
              <>
                {formatNumber(totals.keysActive, locale)}
                <span className="text-sm font-normal text-[var(--text-3)]">
                  {" "}/ {formatNumber(totals.keysTotal, locale)}
                </span>
              </>
            ) : (
              "—"
            )}
          </div>
          <div className="space-y-1.5">
            <SegmentedMeter
              value={totals.keysActive}
              max={Math.max(1, totals.keysTotal)}
              segments={8}
              tone={!totals.anyPoolLoaded || totals.keysTotal === 0 ? "pending" : totals.keysActive > 0 ? "primary" : "bad"}
              size="xs"
              ariaLabel={t("freekit.overview.kpiKeysReady")}
            />
            <span className="block text-[11px] text-[var(--text-2)] tabular-nums truncate">
              {t("freekit.overview.kpiKeysSub", poolSourcesLoaded > 0 ? formatNumber(metrics.totalCooling, locale) : "—")}
            </span>
          </div>
        </div>

        <div className="panel-surface px-4 py-3 flex flex-col justify-between gap-2">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-2)] truncate">
              {t("freekit.overview.kpiModels")}
            </span>
            <button
              type="button"
              onClick={() => jump("models")}
              className="btn-link-tile inline-flex h-6 items-center px-2 font-mono text-[11px] shrink-0"
            >
              {t("freekit.card.linkModels")}
            </button>
          </div>
          <div className="font-mono text-2xl font-semibold text-[var(--text-1)] tabular-nums leading-none">
            {formatNumber(totals.modelsCount, locale)}
          </div>
          <div className="space-y-1.5">
            <SegmentedMeter
              value={totals.enabledProviders}
              max={rows.length}
              segments={rows.length}
              tone={totals.enabledProviders > 0 ? "ok" : "pending"}
              size="xs"
              ariaLabel={t("freekit.overview.kpiModels")}
            />
            <span className="block text-[11px] text-[var(--text-2)] tabular-nums truncate">
              {t(
                "freekit.overview.kpiModelsSub",
                formatNumber(totals.enabledProviders, locale),
                formatNumber(rows.length, locale),
                formatNumber(mirrorCount, locale),
              )}
            </span>
          </div>
        </div>

        <div className="panel-surface px-4 py-3 flex flex-col justify-between gap-2">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-2)] truncate">
              {t("freekit.overview.kpiTrafficTotal")}
            </span>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums shrink-0">
              {t("freekit.overview.kpiFailover")}: {totals.failoverRate}
            </span>
          </div>
          <div className="font-mono text-2xl font-semibold text-[var(--text-1)] tabular-nums leading-none">
            {formatNumber(totals.combinedReqs, locale)}
          </div>
          <div className="space-y-1">
            <span className="block font-mono text-[11px] text-[var(--text-2)] tabular-nums truncate">
              {t(
                "freekit.overview.kpiTrafficSub",
                formatNumber(metrics.req60m, locale),
                formatNumber(Math.max(0, totals.combinedReqs - metrics.req60m), locale),
                totals.combinedTokens > 0 ? formatCompact(totals.combinedTokens, locale) : "0",
              )}
            </span>
            <span className="block text-[11px] text-[var(--text-3)] tabular-nums truncate">
              {t(
                "freekit.overview.kpiFailoverSub",
                formatNumber(metrics.failovers60m, locale),
                formatNumber(metrics.errors60m, locale),
              )}
            </span>
          </div>
        </div>

        <div className="panel-surface px-4 py-3 flex flex-col justify-between gap-2">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-2)] truncate">
              {t("freekit.overview.kpiProxies")}
            </span>
            <button
              type="button"
              onClick={() => jump("pool")}
              className="btn-link-tile inline-flex h-6 items-center px-2 font-mono text-[11px] shrink-0"
            >
              {t("freekit.overview.managePool")}
            </button>
          </div>
          <div className="font-mono text-2xl font-semibold text-[var(--text-1)] tabular-nums leading-none">
            {proxiesLoaded ? (
              <>
                {formatNumber(metrics.healthyProxies, locale)}
                <span className="text-sm font-normal text-[var(--text-3)]">
                  {" "}/ {formatNumber(metrics.totalProxies, locale)}
                </span>
              </>
            ) : (
              "—"
            )}
          </div>
          <div className="space-y-1">
            <span className="block font-mono text-[11px] text-[var(--text-2)] tabular-nums truncate">
              {t(
                "freekit.overview.kpiProxiesBound",
                formatNumber(totals.boundAccounts, locale),
                formatNumber(totals.directAccounts, locale),
              )}
            </span>
            <span className="block text-[11px] text-[var(--text-3)] tabular-nums truncate">
              {t(
                "freekit.overview.kpiProxiesSub",
                metrics.avgLatencyMs !== null ? formatDurationMs(metrics.avgLatencyMs) : "—",
              )}
            </span>
          </div>
        </div>
      </div>

      {/* Asymmetric 12-Col Telemetry Band: 7-col 60m Traffic + 5-col Distribution & Cooldowns */}
      <div className="shrink-0 grid grid-cols-1 xl:grid-cols-12 gap-3 items-stretch">
        <section className="panel-surface xl:col-span-7 flex flex-col overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-2.5">
            <div className="flex items-baseline gap-2 min-w-0">
              <h2 className="text-sm font-semibold text-[var(--text-1)] truncate">
                {t("freekit.overview.chartTitle")}
              </h2>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums shrink-0">
                {t(
                  "freekit.overview.chartScope",
                  formatNumber(metrics.trafficSourcesLoaded, locale),
                  formatNumber(metrics.trafficSourcesTotal, locale),
                )}
              </span>
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <Badge tone="neutral">{t("freekit.overview.chartSuccess")}</Badge>
              <Badge tone="warn">{t("freekit.overview.chartFailover")}</Badge>
            </div>
          </div>

          <div className="flex-1 flex flex-col justify-between gap-3 px-4 py-3">
            <BarChart
              data={chartData}
              height={120}
              emptyText={loading ? t("common.loading") : t("freekit.overview.sourceUnavailable")}
            />
            {metrics.req60m === 0 && (
              <p className="text-[11px] text-[var(--text-3)]">
                {t("freekit.overview.chartQuietHint")}
              </p>
            )}
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 pt-2 border-t border-[var(--border-1)]">
              {rows
                .filter((r) => r.id === "gemini" || r.id === "codebuddy" || r.id === "chatgpt" || r.id === "claude")
                .map((r) => {
                  const Mark = getProviderMark(r.id);
                  return (
                    <button
                      key={r.id}
                      type="button"
                      onClick={() => jump("keys", r.id)}
                      className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)]/60 px-2.5 py-2 text-left hover:bg-[var(--surface-2)] transition-colors"
                    >
                      <div className="flex items-center gap-1.5 text-[11px] text-[var(--text-2)]">
                        <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
                        <span className="truncate font-medium text-[var(--text-1)]">{r.name}</span>
                      </div>
                      <div className="mt-1 font-mono text-[11px] text-[var(--text-2)] tabular-nums truncate">
                        {r.trafficText}
                      </div>
                    </button>
                  );
                })}
            </div>
          </div>
        </section>

        <section className="panel-surface xl:col-span-5 flex flex-col overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-2.5">
            <div className="flex items-center gap-2 min-w-0">
              <h2 className="text-sm font-semibold text-[var(--text-1)] truncate">
                {t("freekit.overview.providerFeedTitle")}
              </h2>
              <Badge tone={cooldowns.length > 0 ? "warn" : "ok"} dot>
                {t("freekit.overview.providerFeedSub", formatNumber(cooldowns.length, locale))}
              </Badge>
            </div>
            <button
              type="button"
              onClick={() => jump("pool")}
              className="btn-soft-blue inline-flex h-7 shrink-0 items-center gap-1 px-2.5 text-[11px] font-medium"
            >
              <span>{t("freekit.overview.managePool")}</span>
            </button>
          </div>

          <div className="flex flex-col gap-3 p-3">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              {rows.map((r) => {
                const Mark = getProviderMark(r.id);
                const tileCls = getProviderBrandTileClass(r.id);
                const keyBadgeTone = !r.enabled
                  ? "neutral"
                  : r.keysActive > 0
                    ? "ok"
                    : r.keysTotal > 0
                      ? "warn"
                      : "neutral";
                const meterTone = !r.enabled
                  ? "pending"
                  : r.keysActive > 0
                    ? "ok"
                    : r.keysTotal > 0
                      ? "warn"
                      : "pending";
                const readyPct =
                  r.keysTotal > 0 ? `${Math.round((r.keysActive / r.keysTotal) * 100)}%` : "—";
                return (
                  <button
                    key={r.id}
                    type="button"
                    onClick={() => jump("keys", r.id)}
                    className={`${r.enabled ? "" : "opacity-70 hover:opacity-100 "}panel-subtle p-2.5 text-left flex flex-col gap-2 hover:border-[var(--border-strong)] hover:bg-[var(--surface-3)] transition-colors group`}
                  >
                    <div className="flex items-start justify-between gap-2 min-w-0">
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={`inline-flex h-[24px] w-[24px] shrink-0 items-center justify-center rounded-[var(--r-sm)] ${tileCls}`}
                        >
                          <Mark className="h-[14px] w-[14px]" strokeWidth={1.5} />
                        </span>
                        <span className="text-xs font-medium text-[var(--text-1)] leading-snug break-words group-hover:text-[var(--accent-text)] transition-colors">
                          {r.name}
                        </span>
                      </div>
                      <Badge tone={keyBadgeTone} className="px-2 py-0.5 text-[10.5px]">
                        {formatNumber(r.keysActive, locale)}/{formatNumber(r.keysTotal, locale)}
                      </Badge>
                    </div>
                    <SegmentedMeter
                      value={r.keysActive}
                      max={Math.max(1, r.keysTotal)}
                      segments={8}
                      tone={meterTone}
                      size="xs"
                      ariaLabel={`${r.name} ${r.keysActive}/${r.keysTotal}`}
                    />
                    <div className="flex items-center justify-between gap-2 font-mono text-[11px] tabular-nums">
                      <span className="text-[var(--text-2)] truncate">
                        {formatNumber(r.modelsCount, locale)} {t("freekit.overview.colModels")}
                      </span>
                      <span className="text-[var(--text-3)] shrink-0">{readyPct}</span>
                    </div>
                  </button>
                );
              })}
            </div>

            <div className="pt-2.5 border-t border-[var(--border-1)]">
              {cooldowns.length === 0 ? (
                <div className="panel-subtle flex items-center justify-between gap-2 px-3 py-2 text-[11px]">
                  <span className="inline-flex items-center gap-2 min-w-0 text-[var(--text-2)]">
                    <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-[var(--ok)]" strokeWidth={1.5} />
                    <span className="truncate">{t("freekit.overview.noCooldowns")}</span>
                  </span>
                  <Badge tone="neutral">
                    {formatNumber(totals.keysActive, locale)}/{formatNumber(totals.keysTotal, locale)}
                  </Badge>
                </div>
              ) : (
                <div className="space-y-1.5">
                  {cooldowns.slice(0, 3).map((cd, idx) => (
                    <div
                      key={`${cd.provider_id}-${cd.key_id ?? idx}`}
                      className="panel-subtle flex items-center justify-between gap-2 px-3 py-1.5 text-[11px]"
                    >
                      <span className="truncate text-[var(--text-1)]">
                        {cd.provider_name || cd.provider_id} · {cd.key_name || cd.scope}
                      </span>
                      <Badge tone="warn">
                        {cd.remaining_text || formatCooldownCountdown(cd.resets_at ?? cd.remaining_sec, nowMs)}
                      </Badge>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </section>
      </div>

      {/* Unified Provider Operational Matrix */}
      <section className="panel-surface shrink-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-2.5">
          <div className="flex flex-wrap items-baseline gap-2 min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("freekit.overview.tableTitle", formatNumber(rows.length, locale))}
            </h2>
            <span className="text-[11px] text-[var(--text-3)] truncate">{t("freekit.overview.tableSub")}</span>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={() => jump("models")}
              className="btn-secondary inline-flex h-7 items-center px-2.5 text-xs font-medium"
            >
              {t("freekit.card.linkModels")}
            </button>
            <button
              type="button"
              onClick={() => jump("pool")}
              className="btn-soft-blue inline-flex h-7 items-center px-2.5 text-xs font-medium"
            >
              {t("freekit.overview.managePool")}
            </button>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-2)] text-[11px] font-medium text-[var(--text-2)] whitespace-nowrap">
                <th className="px-4 py-2">{t("freekit.overview.colProvider")}</th>
                <th className="px-3 py-2">{t("freekit.overview.colEndpoint")}</th>
                <th className="px-3 py-2">{t("freekit.overview.colStatus")}</th>
                <th className="px-3 py-2 text-right">{t("freekit.overview.colKeys")}</th>
                <th className="px-3 py-2 text-right">{t("freekit.overview.colModels")}</th>
                <th className="px-3 py-2 text-right">{t("freekit.overview.colTraffic")}</th>
                <th className="px-3 py-2 min-w-[200px]">{t("freekit.overview.colQuota")}</th>
                <th className="px-4 py-2 text-right">{t("freekit.overview.colQuickJump")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {rows.map((row) => {
                const Mark = getProviderMark(row.id);
                const tileCls = getProviderBrandTileClass(row.id);
                const hasWebMirror = isWebMirrorProviderId(row.id);
                const meterTone = row.quotaTone === "ok" ? "primary" : row.quotaTone;
                return (
                  <tr
                    key={row.id}
                    onClick={() => jump("keys", row.id)}
                    className="cursor-pointer hover:bg-[var(--surface-2)]/70 transition-colors"
                  >
                    <td className="px-4 py-2.5 whitespace-nowrap">
                      <div className="flex items-center gap-2">
                        <span
                          className={`inline-flex h-[24px] w-[24px] shrink-0 items-center justify-center rounded-[var(--r-sm)] ${tileCls}`}
                        >
                          <Mark className="h-[14px] w-[14px]" strokeWidth={1.5} />
                        </span>
                        <span className="font-medium text-[var(--text-1)]">{row.name}</span>
                        {hasWebMirror && (
                          <span className="rounded-[var(--r-sm)] border border-[var(--btn-blue-border)] bg-[var(--btn-blue-bg)] px-1 font-mono text-[10px] leading-tight text-[var(--btn-blue-text)]">
                            WEB
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-3 py-2.5 font-mono text-xs text-[var(--text-2)] whitespace-nowrap">
                      {row.endpoint}
                    </td>
                    <td className="px-3 py-2.5 whitespace-nowrap">
                      <Badge tone={freekitStatusTone(row.status)} dot>
                        {t(getFreeKitStatusKey(row.status))}
                      </Badge>
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono tabular-nums text-[var(--text-1)] whitespace-nowrap">
                      {row.sourceLoaded
                        ? `${formatNumber(row.keysActive, locale)} / ${formatNumber(row.keysTotal, locale)}`
                        : "—"}
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono tabular-nums text-[var(--text-1)] whitespace-nowrap">
                      {formatNumber(row.modelsCount, locale)}
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                      {row.trafficText}
                    </td>
                    <td className="px-3 py-2.5">
                      <div className="flex items-center gap-2.5">
                        <div className="w-16 shrink-0">
                          <SegmentedMeter
                            value={Math.min(100, Math.max(0, row.quotaPct))}
                            max={100}
                            segments={8}
                            tone={meterTone}
                            size="xs"
                            ariaLabel={`${row.name} quota`}
                          />
                        </div>
                        <span className="font-mono text-[11px] text-[var(--text-2)] tabular-nums truncate">
                          {row.quotaSummary}
                        </span>
                      </div>
                    </td>
                    <td className="px-4 py-2.5 text-right whitespace-nowrap">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            jump("keys", row.id);
                          }}
                          className="btn-secondary inline-flex h-6 items-center px-2 text-[11px] font-medium"
                        >
                          {t("freekit.overview.jumpKeys")}
                        </button>
                        {hasWebMirror ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              jump("mirror", row.id);
                            }}
                            className="btn-soft-blue inline-flex h-6 items-center px-2 text-[11px] font-medium"
                          >
                            {t("freekit.overview.jumpMirror")}
                          </button>
                        ) : (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              jumpPlayground(row.id);
                            }}
                            className="btn-soft-blue inline-flex h-6 items-center px-2 text-[11px] font-medium"
                          >
                            {t("freekit.overview.jumpPlayground")}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            jump("config", row.id);
                          }}
                          className="btn-link-tile inline-flex h-6 items-center px-2 text-[11px] font-medium"
                        >
                          {t("freekit.overview.jumpConfig")}
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>

      <ImportKeysModal
        open={importOpen}
        defaultProvider="all"
        onClose={() => setImportOpen(false)}
        onImported={() => void load()}
      />
    </div>
  );
}
