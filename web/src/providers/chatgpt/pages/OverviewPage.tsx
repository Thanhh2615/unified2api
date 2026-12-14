import { useCallback, useEffect, useState } from "react";
import { Check, Copy, ExternalLink, Pause, Play, RefreshCw } from "lucide-react";
import { chatgptApi } from "../api";
import type { ChatGPTOverview } from "../types";
import { CHATGPT_ENDPOINTS, formatChatGPTPlanLabel } from "../helpers";
import { useI18n } from "../../../i18n";
import { buildHash } from "../../../lib/routing";
import { copyText, formatCompact, formatDateTime, formatNumber } from "../../../lib/format";
import { MetricCard } from "../../../components/MetricCard";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

export function ChatGPTOverviewPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [overview, setOverview] = useState<ChatGPTOverview | null>(null);
  const [loading, setLoading] = useState(true);
  const [live, setLive] = useState(true);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const data = await chatgptApi.getOverview();
      setOverview(data);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!live) return;
    const id = window.setInterval(() => {
      void load();
    }, 10000);
    return () => window.clearInterval(id);
  }, [live, load]);

  const handleCopyRoute = async (id: string, path: string) => {
    const origin = typeof window !== "undefined" ? window.location.origin : "";
    const ok = await copyText(`${origin}${path}`);
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopiedId(id);
    window.setTimeout(() => setCopiedId((cur) => (cur === id ? null : cur)), 1500);
  };

  const stats = overview?.stats;
  const total = stats?.total ?? 0;
  const active = stats?.active ?? 0;
  const rateLimited = stats?.rate_limited ?? 0;
  const errorCount = stats?.error_count ?? 0;
  const totalTokens = (overview?.prompt_tokens ?? 0) + (overview?.completion_tokens ?? 0);
  const planEntries = Object.entries(stats?.by_plan ?? {}).filter(([, count]) => count > 0);
  const planSum = planEntries.reduce((sum, [, count]) => sum + count, 0);

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("chatgpt.overview.title")}
            </h1>
            <StatusTag tone={overview?.enabled ? "ok" : "neutral"}>
              {overview?.enabled ? t("chatgpt.overview.enabled") : t("chatgpt.overview.disabled")}
            </StatusTag>
            {overview?.version && (
              <StatusTag tone="neutral" className="font-mono">
                v{overview.version}
              </StatusTag>
            )}
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("chatgpt.overview.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setLive((prev) => !prev)}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            <StatusBar tone={live ? "ok" : "neutral"} size="xs" />
            {live ? <Pause className="h-3 w-3" strokeWidth={1.75} /> : <Play className="h-3 w-3" strokeWidth={1.75} />}
            <span>{live ? t("chatgpt.overview.live") : t("chatgpt.overview.paused")}</span>
          </button>
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
          <button
            type="button"
            onClick={() => {
              window.location.hash = buildHash("hub", "playground", { provider: "chatgpt" });
            }}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
          >
            <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("chatgpt.overview.openPlayground")}</span>
          </button>
        </div>
      </header>

      <div className="grid grid-cols-2 xl:grid-cols-4 gap-2.5 shrink-0">
        <MetricCard
          compact
          tint="slate"
          label={t("chatgpt.overview.activeAccounts")}
          value={`${formatNumber(active, locale)}/${formatNumber(total, locale)}`}
          sub={`${formatNumber(rateLimited, locale)} ${t("chatgpt.accounts.filterCooling")} · ${formatNumber(errorCount, locale)} err`}
          tone={active > 0 ? "ok" : total > 0 ? "warn" : "default"}
          meter={{
            value: active,
            max: Math.max(1, total),
            segments: 10,
            tone: active > 0 ? "ok" : "secondary",
            ariaLabel: t("chatgpt.overview.poolReadiness"),
          }}
        />
        <MetricCard
          compact
          label={t("chatgpt.overview.totalRequests")}
          value={formatCompact(overview?.requests_total ?? 0, locale)}
          sub={`${t("chatgpt.overview.totalTokens")}: ${formatCompact(totalTokens, locale)}`}
        />
        <MetricCard
          compact
          label={t("chatgpt.overview.exposedModels")}
          value={formatNumber(overview?.models_count ?? 0, locale)}
          sub={`${t("chatgpt.overview.sourcesCount")}: ${formatNumber(overview?.sources_count ?? 0, locale)}`}
        />
        <MetricCard
          compact
          tint="sage"
          label={t("chatgpt.overview.clearanceMode")}
          value={
            overview?.clearance_mode === "flaresolverr"
              ? "FlareSolverr"
              : overview?.clearance_mode === "manual"
                ? "Manual"
                : "None"
          }
          sub={`${t("chatgpt.overview.proxyStatus")}: ${
            overview?.proxy_configured
              ? t("chatgpt.overview.configured")
              : t("chatgpt.overview.notConfigured")
          }`}
        />
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5 overflow-hidden">
        <section className="xl:col-span-7 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2.5">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">
              {t("chatgpt.overview.routesTitle")}
            </h2>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">/v1/*</span>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-3 space-y-3">
            <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)]">
              {CHATGPT_ENDPOINTS.map((ep) => {
                const isCopied = copiedId === ep.id;
                return (
                  <div
                    key={ep.id}
                    className="flex items-center justify-between gap-3 px-3 py-2 text-xs"
                  >
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="w-10 shrink-0 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 text-center font-mono text-[10.5px] font-medium text-[var(--accent-text)]">
                        {ep.method}
                      </span>
                      <span className="text-[var(--text-2)] truncate">{t(ep.labelKey)}</span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <code className="font-mono text-[11.5px] text-[var(--text-1)]">{ep.path}</code>
                      <button
                        type="button"
                        onClick={() => void handleCopyRoute(ep.id, ep.path)}
                        aria-label={t("common.copy")}
                        className="rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                      >
                        {isCopied ? (
                          <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
                        ) : (
                          <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
                        )}
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <h3 className="text-xs font-semibold text-[var(--text-1)]">
                  {t("chatgpt.overview.planBreakdown")}
                </h3>
                <button
                  type="button"
                  onClick={() => {
                    window.location.hash = buildHash("chatgpt", "accounts");
                  }}
                  className="text-xs font-medium text-[var(--accent-text)] hover:underline"
                >
                  {t("chatgpt.overview.manageAccounts")}
                </button>
              </div>

              {planEntries.length === 0 ? (
                <div className="panel-subtle p-4 text-center text-xs text-[var(--text-3)]">
                  {t("chatgpt.overview.emptyPlans")}
                </div>
              ) : (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                  {planEntries.map(([plan, count]) => (
                    <div key={plan} className="panel-subtle p-2.5 space-y-1.5 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <Badge tone="accent">{formatChatGPTPlanLabel(plan)}</Badge>
                        <span className="font-mono font-semibold text-[var(--text-1)] tabular-nums">
                          {formatNumber(count, locale)}
                        </span>
                      </div>
                      <SegmentedMeter
                        value={count}
                        max={Math.max(1, planSum)}
                        segments={8}
                        tone="primary"
                        size="xs"
                      />
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </section>

        <section className="xl:col-span-5 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 border-b border-[var(--border-1)] px-3.5 py-2.5">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">
              {t("chatgpt.overview.runtimeMeta")}
            </h2>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-3.5 space-y-2.5 text-xs">
            <div className="panel-subtle p-3 space-y-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[var(--text-2)]">{t("chatgpt.overview.proxyStatus")}</span>
                <StatusTag tone={overview?.proxy_configured ? "ok" : "neutral"}>
                  {overview?.proxy_configured
                    ? t("chatgpt.overview.configured")
                    : t("chatgpt.overview.notConfigured")}
                </StatusTag>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-[var(--text-2)]">{t("chatgpt.overview.autoRefresh")}</span>
                <StatusTag tone={overview?.auto_refresh ? "ok" : "neutral"}>
                  {overview?.auto_refresh ? t("chatgpt.overview.enabled") : t("chatgpt.overview.disabled")}
                </StatusTag>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-[var(--text-2)]">{t("chatgpt.overview.clearanceMode")}</span>
                <StatusTag tone={overview?.clearance_mode && overview.clearance_mode !== "none" ? "ok" : "neutral"}>
                  {overview?.clearance_mode ?? "none"}
                </StatusTag>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-[var(--text-2)]">{t("chatgpt.overview.sourcesCount")}</span>
                <span className="font-mono text-[var(--text-1)] tabular-nums">
                  {formatNumber(overview?.sources_count ?? 0, locale)}
                </span>
              </div>
            </div>

            {overview?.db_path && (
              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] font-medium text-[var(--text-3)]">
                  {t("chatgpt.overview.dbPath")}
                </div>
                <div className="font-mono text-[11px] text-[var(--text-1)] break-all">
                  {overview.db_path}
                </div>
              </div>
            )}

            {overview?.catalog_updated_at && (
              <div className="panel-subtle p-3 flex items-center justify-between gap-2">
                <span className="text-[var(--text-2)]">Catalog sync</span>
                <span className="font-mono text-[11px] text-[var(--text-1)] tabular-nums">
                  {formatDateTime(overview.catalog_updated_at, locale)}
                </span>
              </div>
            )}
          </div>
        </section>
      </div>
    </div>
  );
}
