import { useCallback, useEffect, useMemo, useState } from "react";
import { Activity, AlertTriangle, Play, RefreshCw, ShieldCheck } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { TrendChart, type TrendSeries } from "../../../components/Charts";
import { MetricCard } from "../../../components/MetricCard";
import { useI18n } from "../../../i18n";
import { formatDurationMs, formatNumber, formatPercent, formatShortDate } from "../../../lib/format";
import { getGeminiStats, getGeminiTimeseries, runGeminiTestProbe } from "../api";
import type {
  GeminiStats,
  GeminiTestResult,
  GeminiTimeseries,
  GeminiTimeseriesRange,
} from "../types";

const RANGES: readonly GeminiTimeseriesRange[] = ["24h", "7d", "30d"];

function formatBucketLabel(bucketSec: number, range: GeminiTimeseriesRange, locale: string): string {
  const d = new Date(bucketSec * 1000);
  if (Number.isNaN(d.getTime())) return String(bucketSec);
  if (range === "24h") {
    return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false });
  }
  return d.toLocaleDateString(locale, { month: "2-digit", day: "2-digit" });
}

export function OverviewPage() {
  const { t, locale } = useI18n();
  const [range, setRange] = useState<GeminiTimeseriesRange>("24h");
  const [stats, setStats] = useState<GeminiStats | null>(null);
  const [series, setSeries] = useState<GeminiTimeseries | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [probePrompt, setProbePrompt] = useState("");
  const [probing, setProbing] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [probeResult, setProbeResult] = useState<GeminiTestResult | null>(null);

  const load = useCallback(async (targetRange: GeminiTimeseriesRange) => {
    setLoading(true);
    setError(null);
    try {
      const hours = targetRange === "30d" ? 720 : targetRange === "7d" ? 168 : 24;
      const [nextStats, nextSeries] = await Promise.all([
        getGeminiStats(hours),
        getGeminiTimeseries(targetRange),
      ]);
      setStats(nextStats);
      setSeries(nextSeries);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load(range);
  }, [load, range]);

  const handleProbe = async () => {
    setProbing(true);
    setProbeError(null);
    try {
      const res = await runGeminiTestProbe({
        prompt: probePrompt.trim() || undefined,
      });
      setProbeResult(res);
    } catch (err) {
      setProbeError(err instanceof Error ? err.message : String(err));
    } finally {
      setProbing(false);
    }
  };

  const successPct = useMemo(() => {
    if (!stats) return null;
    if (stats.total_requests > 0) {
      return (stats.success / stats.total_requests) * 100;
    }
    return stats.success_rate <= 1 && stats.success_rate > 0
      ? stats.success_rate * 100
      : stats.success_rate;
  }, [stats]);

  const chartData = useMemo(() => {
    const pts = series?.series ?? [];
    const labels = pts.map((p) => formatBucketLabel(p.bucket, range, locale));
    const trendSeries: TrendSeries[] = [
      {
        name: t("gemini.overview.chartRequests"),
        color: "var(--accent)",
        values: pts.map((p) => p.requests),
        fill: true,
      },
      {
        name: t("gemini.overview.chartSuccesses"),
        color: "var(--ok)",
        values: pts.map((p) => p.successes),
      },
      {
        name: t("gemini.overview.chartP95"),
        color: "var(--warn)",
        values: pts.map((p) => Math.round(p.p95_ms)),
        dashed: true,
        axis: "right",
      },
    ];
    return { labels, trendSeries };
  }, [series, range, locale, t]);

  return (
    <div className="flex-1 min-h-0 overflow-y-auto pr-0.5 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-base font-semibold text-[var(--text-1)]">
            {t("gemini.overview.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.overview.subtitle")}</p>
        </div>
        <div className="flex items-center gap-2">
          <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
            {RANGES.map((r) => (
              <button
                key={r}
                type="button"
                onClick={() => setRange(r)}
                className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                  range === r
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t(`gemini.overview.range${r}`)}
              </button>
            ))}
          </div>
          <button
            type="button"
            onClick={() => void load(range)}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("gemini.common.refresh")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div role="alert" className="panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
          {error}
        </div>
      )}

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <MetricCard
          label={t("gemini.overview.metricRequests")}
          value={stats ? formatNumber(stats.total_requests, locale) : "—"}
          sub={
            stats
              ? `${formatNumber(stats.success, locale)} OK · ${formatNumber(stats.failures, locale)} ERR`
              : undefined
          }
          icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("gemini.overview.metricSuccess")}
          value={successPct !== null ? formatPercent(successPct, false) : "—"}
          tone={
            successPct === null
              ? "default"
              : successPct >= 95
                ? "ok"
                : successPct >= 75
                  ? "warn"
                  : "bad"
          }
          icon={<ShieldCheck className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("gemini.overview.metricAvgLatency")}
          value={stats ? formatDurationMs(stats.avg_ms) : "—"}
        />
        <MetricCard
          label={t("gemini.overview.metricTokens")}
          value={
            stats
              ? `${formatNumber(stats.prompt_tokens, locale)} / ${formatNumber(stats.output_tokens, locale)}`
              : "—"
          }
        />
      </div>

      <section className="panel-surface p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-[13px] font-medium text-[var(--text-1)]">
            {t("gemini.overview.chartTitle")}
          </h2>
          {series && series.bucket_sec > 0 && (
            <span className="text-[11px] font-mono text-[var(--text-3)] tabular-nums">
              bucket {Math.round(series.bucket_sec / 60)}m
            </span>
          )}
        </div>
        <TrendChart
          labels={chartData.labels}
          series={chartData.trendSeries}
          height={188}
          emptyText={t("gemini.common.noData")}
        />
      </section>

      <section className="panel-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-[13px] font-medium text-[var(--text-1)]">
              {t("gemini.overview.probeTitle")}
            </h2>
            <p className="text-xs text-[var(--text-2)]">{t("gemini.overview.probeSubtitle")}</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={probePrompt}
              onChange={(e) => setProbePrompt(e.target.value)}
              placeholder={t("gemini.overview.probePlaceholder")}
              className="h-8 w-64 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
            <button
              type="button"
              onClick={() => void handleProbe()}
              disabled={probing}
              className="btn-primary inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] px-3 text-xs font-medium disabled:opacity-50"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{probing ? t("gemini.overview.probeRunning") : t("gemini.overview.probeRun")}</span>
            </button>
          </div>
        </div>

        {probeError && (
          <div className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
            {probeError}
          </div>
        )}

        {probeResult && (
          <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 space-y-2">
            <div className="flex flex-wrap items-center gap-3 text-xs">
              <Badge tone={probeResult.ok ? "ok" : "bad"}>
                {t("gemini.overview.probeStatus")}: {probeResult.status}
              </Badge>
              <span className="font-mono text-[var(--text-2)] tabular-nums">
                {t("gemini.overview.probeCode")} {probeResult.http_code}
              </span>
              <span className="font-mono text-[var(--text-2)] tabular-nums">
                {t("gemini.overview.probeLatency")}: {formatDurationMs(probeResult.total_ms)}
              </span>
              <span className="font-mono text-[var(--text-2)]">
                {t("gemini.overview.probeProxy")}:{" "}
                {probeResult.use_direct
                  ? t("gemini.common.direct")
                  : probeResult.proxy_name || `#${probeResult.proxy_id}`}
              </span>
              {probeResult.impersonate && (
                <span className="font-mono text-[var(--text-3)]">{probeResult.impersonate}</span>
              )}
            </div>
            {(probeResult.response_text || probeResult.diagnostic || probeResult.upstream_snip) && (
              <pre className="m-0 max-h-40 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--bg)] p-2.5 font-mono text-[11px] text-[var(--text-1)] whitespace-pre-wrap break-words">
                {probeResult.response_text || probeResult.diagnostic || probeResult.upstream_snip}
              </pre>
            )}
          </div>
        )}
      </section>

      <div className="grid gap-4 lg:grid-cols-2">
        <section className="panel-surface overflow-hidden">
          <div className="border-b border-[var(--border-1)] px-4 py-2.5 text-[13px] font-semibold text-[var(--text-1)]">
            {t("gemini.overview.byModelTitle")}
          </div>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                <tr>
                  <th className="px-3.5 py-2 font-medium">{t("gemini.overview.colModel")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colRequests")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colSuccess")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colAvgMs")}</th>
                  <th className="px-3.5 py-2 font-medium text-right">{t("gemini.overview.colTokens")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {(stats?.by_model ?? []).length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-4 py-6 text-center text-[var(--text-3)]">
                      {t("gemini.common.noData")}
                    </td>
                  </tr>
                ) : (
                  (stats?.by_model ?? []).map((row) => (
                    <tr key={row.model} className="hover:bg-[var(--surface-2)]/60">
                      <td className="px-3.5 py-2 font-mono text-[var(--text-1)]">{row.model}</td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {formatNumber(row.requests, locale)}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--ok)]">
                        {formatNumber(row.success, locale)}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {Math.round(row.avg_ms)}
                      </td>
                      <td className="px-3.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(row.prompt_tokens + row.output_tokens, locale)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>

        <section className="panel-surface overflow-hidden">
          <div className="border-b border-[var(--border-1)] px-4 py-2.5 text-[13px] font-semibold text-[var(--text-1)]">
            {t("gemini.overview.byProxyTitle")}
          </div>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                <tr>
                  <th className="px-3.5 py-2 font-medium">{t("gemini.overview.colProxy")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colRequests")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colSuccess")}</th>
                  <th className="px-3.5 py-2 font-medium text-right">{t("gemini.overview.colAvgMs")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {(stats?.by_proxy ?? []).length === 0 ? (
                  <tr>
                    <td colSpan={4} className="px-4 py-6 text-center text-[var(--text-3)]">
                      {t("gemini.common.noData")}
                    </td>
                  </tr>
                ) : (
                  (stats?.by_proxy ?? []).map((row) => (
                    <tr key={row.proxy} className="hover:bg-[var(--surface-2)]/60">
                      <td className="px-3.5 py-2 font-mono text-[var(--text-1)]">
                        {row.proxy || t("gemini.common.direct")}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {formatNumber(row.requests, locale)}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--ok)]">
                        {formatNumber(row.success, locale)}
                      </td>
                      <td className="px-3.5 py-2 text-right font-mono tabular-nums">
                        {Math.round(row.avg_ms)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>
      </div>

      {(stats?.error_breakdown ?? []).length > 0 && (
        <section className="panel-surface overflow-hidden">
          <div className="flex items-center gap-2 border-b border-[var(--border-1)] px-4 py-2.5 text-[13px] font-semibold text-[var(--text-1)]">
            <AlertTriangle className="h-3.5 w-3.5 text-[var(--warn)]" strokeWidth={1.75} />
            <span>{t("gemini.overview.errorsTitle")}</span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                <tr>
                  <th className="px-3.5 py-2 font-medium">{t("gemini.overview.colErrorKind")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.overview.colCount")}</th>
                  <th className="px-3.5 py-2 font-medium">{t("gemini.overview.colSample")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {(stats?.error_breakdown ?? []).map((item) => (
                  <tr key={item.kind}>
                    <td className="px-3.5 py-2 font-mono text-[var(--bad)]">{item.kind}</td>
                    <td className="px-3 py-2 text-right font-mono tabular-nums">
                      {formatNumber(item.count, locale)}
                    </td>
                    <td className="px-3.5 py-2 font-mono text-[11px] text-[var(--text-2)] max-w-md truncate">
                      {item.sample ?? "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {stats && (
        <div className="text-[11px] text-[var(--text-3)] tabular-nums">
          {formatShortDate(Math.floor(Date.now() / 1000), locale)}
        </div>
      )}
    </div>
  );
}
