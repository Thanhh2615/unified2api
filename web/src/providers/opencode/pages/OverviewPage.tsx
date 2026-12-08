import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertCircle,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Clock,
  Layers,
  RefreshCw,
} from "lucide-react";
import { opencodeApi } from "../api";
import type { OpenCodeConfigView, OpenCodeMonitorResponse, OpenCodeOAuthView } from "../types";
import { computeReadinessChecks, statusCodeTone } from "../helpers";
import { OverviewRuntimePanels, OverviewUsagePanels } from "./OverviewRuntimePanels";
import { useI18n } from "../../../i18n";
import { MetricCard } from "../../../components/MetricCard";
import { Badge } from "../../../components/Badge";
import { MiniBarChart } from "../../../components/Charts";
import {
  formatCompact,
  formatDurationMs,
  formatNumber,
  formatPercent,
  formatTimeOnly,
  formatUptime,
} from "../../../lib/format";

const BREAKDOWN_PAGE_SIZE = 4;

type BreakdownKey = "endpoint" | "status" | "model" | "tier";
type PollCadenceMs = 3000 | 15000 | 0;

export function OpenCodeOverviewPage() {
  const { t, locale } = useI18n();

  const [tab, setTab] = useState<"summary" | "usage">("summary");
  const [usagePeriod, setUsagePeriod] = useState<"last_hour" | "lifetime">("last_hour");
  const [usageRightTab, setUsageRightTab] = useState<"model" | "session">("model");
  const [breakdownTab, setBreakdownTab] = useState<BreakdownKey>("endpoint");
  const [breakdownPage, setBreakdownPage] = useState(1);
  const [pollMs, setPollMs] = useState<PollCadenceMs>(15000);

  const [monitor, setMonitor] = useState<OpenCodeMonitorResponse | null>(null);
  const [config, setConfig] = useState<OpenCodeConfigView | null>(null);
  const [oauthStatus, setOAuthStatus] = useState<{
    go: OpenCodeOAuthView | null;
    zen: OpenCodeOAuthView | null;
  }>({ go: null, zen: null });
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [showChecklist, setShowChecklist] = useState<boolean | null>(null);
  const [proxySearch, setProxySearch] = useState("");
  const [proxyPage, setProxyPage] = useState(1);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError("");
    try {
      const [mon, cfg, goAuth, zenAuth] = await Promise.all([
        opencodeApi.getMonitor(signal),
        opencodeApi.getConfig(signal),
        opencodeApi.getOAuthStatus("go", signal).catch(() => null),
        opencodeApi.getOAuthStatus("zen", signal).catch(() => null),
      ]);
      if (signal?.aborted) return;
      setMonitor(mon);
      setConfig(cfg);
      setOAuthStatus({ go: goAuth, zen: zenAuth });
    } catch (err) {
      if (signal?.aborted) return;
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  useEffect(() => {
    if (pollMs === 0) return undefined;
    const id = window.setInterval(() => {
      if (!document.hidden) void load();
    }, pollMs);
    return () => window.clearInterval(id);
  }, [load, pollMs]);

  const readiness = useMemo(
    () => computeReadinessChecks(config, monitor, oauthStatus),
    [config, monitor, oauthStatus],
  );
  const readyCount = useMemo(
    () => readiness.steps.filter((step) => step.done).length,
    [readiness.steps],
  );
  const checklistVisible =
    showChecklist === null ? Boolean(config) && !readiness.allReady : showChecklist;

  const metrics = monitor?.metrics;
  const lastHour = metrics?.last_hour;
  const lifetime = metrics?.lifetime;
  const resources = monitor?.resources;

  const ratePct = (lastHour?.success_rate ?? 0) * 100;
  const rateTone: "default" | "ok" | "warn" | "bad" =
    (lastHour?.total ?? 0) === 0
      ? "default"
      : ratePct >= 95
        ? "ok"
        : ratePct >= 80
          ? "warn"
          : "bad";

  const lifetimeLatencyTooltip = lifetime
    ? t(
        "oc.overview.lifetimeP50P95P99",
        formatDurationMs(lifetime.p50_ms ?? 0),
        formatDurationMs(lifetime.p95_ms ?? 0),
        formatDurationMs(lifetime.p99_ms ?? 0),
      )
    : undefined;

  // 60-min throughput chart
  const throughputItems = useMemo(() => {
    const series = metrics?.series ?? [];
    const maxVal = Math.max(0, ...series.map((p) => p.total ?? 0));
    return series.map((p, idx) => ({
      key: `${p.minute}-${idx}`,
      label: formatTimeOnly(p.minute, locale),
      value: p.total ?? 0,
      secondary: p.errors ?? 0,
      isPeak: maxVal > 0 && (p.total ?? 0) === maxVal,
      detail: t(
        "oc.overview.throughputPoint",
        formatTimeOnly(p.minute, locale),
        formatNumber(p.total ?? 0),
        formatNumber(p.success ?? 0),
        formatNumber(p.errors ?? 0),
      ),
    }));
  }, [locale, metrics?.series, t]);

  const peakThroughput = useMemo(
    () => Math.max(0, ...(metrics?.series ?? []).map((p) => p.total ?? 0)),
    [metrics?.series],
  );

  // Active breakdown data (4 segmented tabs inside one clean card)
  const breakdownEntries = useMemo(() => {
    const activeMap =
      breakdownTab === "endpoint"
        ? metrics?.endpoints
        : breakdownTab === "status"
          ? metrics?.statuses
          : breakdownTab === "model"
            ? metrics?.models
            : metrics?.tiers;
    return Object.entries(activeMap ?? {}).sort((a, b) => b[1] - a[1]);
  }, [breakdownTab, metrics?.endpoints, metrics?.models, metrics?.statuses, metrics?.tiers]);
  const breakdownTotalPages = Math.max(1, Math.ceil(breakdownEntries.length / BREAKDOWN_PAGE_SIZE));
  const safeBreakdownPage = Math.min(breakdownPage, breakdownTotalPages);
  const visibleBreakdownEntries = useMemo(
    () =>
      breakdownEntries.slice(
        (safeBreakdownPage - 1) * BREAKDOWN_PAGE_SIZE,
        safeBreakdownPage * BREAKDOWN_PAGE_SIZE,
      ),
    [breakdownEntries, safeBreakdownPage],
  );

  // Usage tab data
  const activeUsage =
    usagePeriod === "last_hour" ? monitor?.usage?.last_hour : monitor?.usage?.lifetime;
  const usageTokens = activeUsage?.tokens;

  const tokenTrendItems = useMemo(() => {
    const series = metrics?.series ?? [];
    const maxVal = Math.max(0, ...series.map((p) => p.total_tokens ?? 0));
    return series.map((p, idx) => ({
      key: `tok-${p.minute}-${idx}`,
      label: formatTimeOnly(p.minute, locale),
      value: p.total_tokens ?? 0,
      isPeak: maxVal > 0 && (p.total_tokens ?? 0) === maxVal,
      detail: t(
        "oc.overview.usage.trendPoint",
        formatTimeOnly(p.minute, locale),
        formatNumber(p.input_tokens ?? 0),
        formatNumber(p.output_tokens ?? 0),
        formatNumber(p.total_tokens ?? 0),
      ),
    }));
  }, [locale, metrics?.series, t]);

  const peakTokens = useMemo(
    () => Math.max(0, ...(metrics?.series ?? []).map((p) => p.total_tokens ?? 0)),
    [metrics?.series],
  );

  const serverKeyStep = readiness.steps.find((s) => s.id === "server_key");
  const stepMeta: Record<string, { title: string; desc: string }> = {
    server_key: {
      title: t("oc.overview.step.serverKey"),
      desc: serverKeyStep?.hubManaged
        ? t("oc.overview.step.hubManaged")
        : t("oc.overview.step.serverKeyDesc"),
    },
    upstream: {
      title: t("oc.overview.step.upstream"),
      desc: t("oc.overview.step.upstreamDesc"),
    },
    proxy: {
      title: t("oc.overview.step.proxy"),
      desc: t("oc.overview.step.proxyDesc"),
    },
    models: {
      title: t("oc.overview.step.models"),
      desc: resources?.models?.stale
        ? t("oc.overview.step.modelsCached", resources.models.cache_source || t("oc.common.disk"))
        : t("oc.overview.step.modelsReady"),
    },
  };

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      {/* Toolbar: Sub-tabs + Lifetime Strip + Readiness Pill + Polling Cadence + Refresh */}
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
            {(["summary", "usage"] as const).map((key) => (
              <button
                key={key}
                type="button"
                onClick={() => setTab(key)}
                className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                  tab === key
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t(`oc.overview.tab.${key}`)}
              </button>
            ))}
          </div>

          {tab === "usage" && (
            <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
              {(["last_hour", "lifetime"] as const).map((period) => (
                <button
                  key={period}
                  type="button"
                  onClick={() => setUsagePeriod(period)}
                  className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                    usagePeriod === period
                      ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                      : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {period === "last_hour"
                    ? t("oc.overview.period.1h")
                    : t("oc.overview.period.lifetime")}
                </button>
              ))}
            </div>
          )}

          {tab === "summary" && lifetime && (
            <span
              title={lifetimeLatencyTooltip}
              className="hidden xl:inline text-[11px] text-[var(--text-2)] tabular-nums truncate max-w-[460px]"
            >
              {t(
                "oc.overview.lifetimeStrip",
                formatNumber(lifetime.total),
                formatNumber(lifetime.success),
                formatNumber(lifetime.errors),
                formatUptime(metrics?.uptime_seconds ?? 0),
              )}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {/* Compact Clickable Readiness Pill */}
          <button
            type="button"
            onClick={() => setShowChecklist(!checklistVisible)}
            aria-expanded={checklistVisible}
            title={checklistVisible ? t("oc.common.hideChecklist") : t("oc.common.showChecklist")}
            className={`inline-flex items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 py-1 text-xs font-medium tabular-nums transition-colors ${
              readiness.allReady
                ? "border-transparent bg-[var(--ok-bg)] text-[var(--ok)] hover:opacity-90"
                : "border-transparent bg-[var(--warn-bg)] text-[var(--warn)] hover:opacity-90"
            }`}
          >
            {readiness.allReady ? (
              <CheckCircle2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <AlertCircle className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>{t("oc.overview.readinessBadge", readyCount, readiness.steps.length)}</span>
            {checklistVisible ? (
              <ChevronUp className="h-3 w-3" strokeWidth={1.75} />
            ) : (
              <ChevronDown className="h-3 w-3" strokeWidth={1.75} />
            )}
          </button>

          {/* Live Polling Cadence Switcher */}
          <div
            className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5"
            role="group"
            aria-label={t("nav.livePoll")}
          >
            {(
              [
                { value: 3000 as const, label: t("oc.common.live3s") },
                { value: 15000 as const, label: t("oc.common.live15s") },
                { value: 0 as const, label: t("oc.common.paused") },
              ] as const
            ).map((opt) => (
              <button
                key={opt.value}
                type="button"
                onClick={() => setPollMs(opt.value)}
                className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                  pollMs === opt.value
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("oc.common.refresh")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]"
        >
          {error}
        </div>
      )}

      {/* Collapsible Readiness Checklist Strip (auto-hidden when 4/4 ready) */}
      {checklistVisible && (
        <div className="panel-surface shrink-0 flex flex-col gap-1.5 px-3 py-2">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">
              {t("oc.overview.checklistTitle")}
            </h2>
            {readiness.allReady && <Badge tone="ok">{t("oc.overview.checklistReady")}</Badge>}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2">
            {readiness.steps.map((step) => {
              const info = stepMeta[step.id];
              return (
                <div key={step.id} className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
                  <div className="flex items-center justify-between gap-1.5">
                    <div className="text-xs font-semibold text-[var(--text-1)] truncate">
                      {info?.title}
                    </div>
                    <Badge tone={step.done ? "ok" : "warn"}>
                      {step.hubManaged
                        ? t("oc.common.embeddedManaged")
                        : step.done
                          ? t("oc.common.ready")
                          : t("oc.common.pending")}
                    </Badge>
                  </div>
                  <p className="text-[11px] text-[var(--text-2)] truncate" title={info?.desc}>
                    {info?.desc}
                  </p>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {tab === "summary" ? (
        <div className="flex-1 min-h-0 flex flex-col gap-2.5">
          {/* Row 1: 4 KPI Cards */}
          <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
            <MetricCard
              label={t("oc.overview.requests1h")}
              value={formatNumber(lastHour?.total ?? 0)}
              sub={t(
                "oc.overview.avgP50P99",
                formatDurationMs(lastHour?.average_ms ?? 0),
                formatDurationMs(lastHour?.p50_ms ?? 0),
                formatDurationMs(lastHour?.p99_ms ?? 0),
              )}
              icon={<Activity className="h-4 w-4" strokeWidth={1.75} />}
            />
            <MetricCard
              label={t("oc.overview.successRate1h")}
              value={formatPercent(lastHour?.success_rate ?? 0, true)}
              tone={rateTone}
              sub={`${formatNumber(lastHour?.success ?? 0)} / ${formatNumber(lastHour?.errors ?? 0)}`}
              icon={<CheckCircle2 className="h-4 w-4" strokeWidth={1.75} />}
            />
            <MetricCard
              label={t("oc.overview.p95Latency")}
              value={formatDurationMs(lastHour?.p95_ms ?? 0)}
              sub={lifetimeLatencyTooltip}
              title={lifetimeLatencyTooltip}
              icon={<Clock className="h-4 w-4" strokeWidth={1.75} />}
            />
            <MetricCard
              label={t("oc.overview.activeTraffic")}
              value={`${formatNumber(metrics?.active_requests ?? 0)} / ${formatNumber(metrics?.active_streams ?? 0)}`}
              sub={
                resources?.models
                  ? `${formatNumber(resources.models.exposed)} / ${formatNumber(resources.models.total)} models`
                  : undefined
              }
              icon={<Layers className="h-4 w-4" strokeWidth={1.75} />}
            />
          </div>

          {/* Row 2: 60-min Throughput (7 cols) + Compact 4-tab Breakdown Panel (5 cols) */}
          <div className="shrink-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5">
            <div className="xl:col-span-7 panel-surface flex flex-col justify-between gap-1.5 p-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-xs font-semibold text-[var(--text-1)]">
                  {t("oc.overview.throughput")}
                </h3>
                <span className="text-[11px] text-[var(--text-3)] tabular-nums">
                  {throughputItems.length > 0
                    ? t(
                        "oc.overview.throughputPeak",
                        formatNumber(peakThroughput),
                        throughputItems.length,
                      )
                    : t("oc.overview.noTrend")}
                </span>
              </div>
              <MiniBarChart
                items={throughputItems}
                height={56}
                emptyText={t("oc.overview.noTrend")}
                hoverHint={t("oc.overview.throughputHint")}
              />
            </div>

            <div className="xl:col-span-5 panel-surface flex flex-col gap-1.5 p-2.5">
              <div className="flex flex-wrap items-center justify-between gap-1.5">
                <div className="inline-flex rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
                  {(["endpoint", "status", "model", "tier"] as const).map((bdKey) => (
                    <button
                      key={bdKey}
                      type="button"
                      onClick={() => {
                        setBreakdownTab(bdKey);
                        setBreakdownPage(1);
                      }}
                      className={`rounded-[4px] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                        breakdownTab === bdKey
                          ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                          : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                      }`}
                    >
                      {t(`oc.overview.bd.${bdKey}`)}
                    </button>
                  ))}
                </div>

                {breakdownTotalPages > 1 && (
                  <div className="inline-flex items-center gap-1 text-[11px] text-[var(--text-3)] tabular-nums">
                    <button
                      type="button"
                      disabled={safeBreakdownPage <= 1}
                      onClick={() => setBreakdownPage((p) => Math.max(1, p - 1))}
                      aria-label={t("oc.common.prev")}
                      className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-0.5 hover:bg-[var(--surface-2)] disabled:opacity-35"
                    >
                      <ChevronLeft className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                    <span>
                      {safeBreakdownPage}/{breakdownTotalPages}
                    </span>
                    <button
                      type="button"
                      disabled={safeBreakdownPage >= breakdownTotalPages}
                      onClick={() =>
                        setBreakdownPage((p) => Math.min(breakdownTotalPages, p + 1))
                      }
                      aria-label={t("oc.common.next")}
                      className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-0.5 hover:bg-[var(--surface-2)] disabled:opacity-35"
                    >
                      <ChevronRight className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                  </div>
                )}
              </div>

              <div className="panel-subtle flex-1 overflow-x-auto">
                <table className="w-full border-collapse text-xs">
                  <tbody className="divide-y divide-[var(--border-1)]">
                    {visibleBreakdownEntries.length === 0 ? (
                      <tr>
                        <td
                          colSpan={2}
                          className="px-2.5 py-5 text-center text-[11px] text-[var(--text-3)]"
                        >
                          {t("oc.overview.bd.empty")}
                        </td>
                      </tr>
                    ) : (
                      visibleBreakdownEntries.map(([k, v]) => {
                        const tone = breakdownTab === "status" ? statusCodeTone(k) : "neutral";
                        const toneClass =
                          tone === "ok"
                            ? "text-[var(--ok)] font-medium"
                            : tone === "warn"
                              ? "text-[var(--warn)] font-medium"
                              : tone === "bad"
                                ? "text-[var(--bad)] font-medium"
                                : "text-[var(--text-1)]";
                        return (
                          <tr key={k} className="hover:bg-[var(--surface)]">
                            <td
                              className={`px-2.5 py-1 font-mono text-[11px] truncate max-w-[240px] ${toneClass}`}
                              title={k}
                            >
                              {k}
                            </td>
                            <td className="px-2.5 py-1 text-right font-mono text-[11px] tabular-nums text-[var(--text-2)] whitespace-nowrap">
                              {formatNumber(v)}
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          </div>

          <OverviewRuntimePanels
            resources={resources}
            proxySearch={proxySearch}
            onProxySearchChange={setProxySearch}
            proxyPage={proxyPage}
            onProxyPageChange={setProxyPage}
          />
        </div>
      ) : (
        /* Token Usage Tab (Full-Viewport) */
        <div className="flex-1 min-h-0 flex flex-col gap-2.5">
          {/* 4 Usage KPIs */}
          <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
            <MetricCard
              label={t("oc.overview.usage.coverage")}
              value={formatPercent(activeUsage?.coverage ?? 0, true)}
              sub={t(
                "oc.overview.usage.coverageSub",
                formatNumber(activeUsage?.reported ?? 0),
                formatNumber(activeUsage?.requests ?? 0),
              )}
            />
            <MetricCard
              label={t("oc.overview.usage.total")}
              value={formatCompact(usageTokens?.total_tokens ?? 0)}
              sub={t(
                "oc.overview.usage.inOut",
                formatCompact(usageTokens?.input_tokens ?? 0),
                formatCompact(usageTokens?.output_tokens ?? 0),
              )}
            />
            <MetricCard
              label={t("oc.overview.usage.cached")}
              value={formatCompact(usageTokens?.cached_tokens ?? 0)}
            />
            <MetricCard
              label={t("oc.overview.usage.reasoning")}
              value={formatCompact(usageTokens?.reasoning_tokens ?? 0)}
            />
          </div>

          {/* 60-min Token MiniBarChart */}
          <div className="panel-surface shrink-0 flex flex-col gap-1 p-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-xs font-semibold text-[var(--text-1)]">
                {t("oc.overview.usage.tokenTrend")}
              </h3>
              <span className="text-[11px] text-[var(--text-3)] tabular-nums">
                {tokenTrendItems.length > 0
                  ? t(
                      "oc.overview.usage.trendPeak",
                      formatNumber(peakTokens),
                      tokenTrendItems.length,
                    )
                  : t("oc.overview.noTrend")}
              </span>
            </div>
            <MiniBarChart
              items={tokenTrendItems}
              height={54}
              emptyText={t("oc.overview.noTrend")}
              hoverHint={t("oc.overview.usage.trendHint")}
            />
          </div>

          <OverviewUsagePanels
            activeUsage={activeUsage}
            usageRightTab={usageRightTab}
            onUsageRightTabChange={setUsageRightTab}
          />
        </div>
      )}
    </div>
  );
}
