import { useCallback, useEffect, useState } from "react";
import { Check, Copy, ExternalLink, Pause, Play, RefreshCw } from "lucide-react";
import { codebuddyApi } from "../api";
import type { CodeBuddyAccount, CodeBuddyOverview } from "../types";
import {
  CODEBUDDY_ENDPOINTS,
  formatCodeBuddyRegionLabel,
  resolveCodeBuddyStatusTone,
  summarizeCodeBuddyQuota,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { buildHash } from "../../../lib/routing";
import { copyText, formatCompact, formatNumber, formatUptime } from "../../../lib/format";
import { MetricCard } from "../../../components/MetricCard";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

export function CodeBuddyOverviewPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [overview, setOverview] = useState<CodeBuddyOverview | null>(null);
  const [accounts, setAccounts] = useState<CodeBuddyAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [live, setLive] = useState(true);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const [ov, accts] = await Promise.all([
        codebuddyApi.getOverview(),
        codebuddyApi.listAccounts(),
      ]);
      setOverview(ov);
      setAccounts(accts.accounts ?? []);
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

  const totalAccounts = overview?.accounts.total ?? accounts.length;
  const activeAccounts =
    overview?.accounts.active ?? accounts.filter((a) => a.enabled && a.status === "active").length;
  const coolingAccounts =
    overview?.accounts.rate_limited ?? accounts.filter((a) => a.status === "cooldown").length;
  const intlCount = overview?.accounts.intl_count ?? accounts.filter((a) => a.region === "intl").length;
  const cnCount = overview?.accounts.cn_count ?? accounts.filter((a) => a.region === "cn").length;
  const totalTokens = (overview?.usage.prompt_tokens ?? 0) + (overview?.usage.completion_tokens ?? 0);

  const features: ReadonlyArray<{ id: string; label: string; enabled: boolean }> = [
    {
      id: "checkin",
      label: t("codebuddy.overview.featAutoCheckin", overview?.auto_checkin_hour ?? 8),
      enabled: Boolean(overview?.auto_checkin),
    },
    {
      id: "tools",
      label: t("codebuddy.config.serverTools"),
      enabled: Boolean(overview?.server_tools_enabled),
    },
    {
      id: "sanitize",
      label: t("codebuddy.overview.featSanitize"),
      enabled: Boolean(overview?.sanitize_agent_prompt),
    },
    {
      id: "thinking",
      label: t("codebuddy.overview.featThinking"),
      enabled: Boolean(overview?.thinking_ladder_enabled),
    },
    {
      id: "cache",
      label: t("codebuddy.overview.featCache"),
      enabled: Boolean(overview?.prompt_cache_enabled),
    },
  ];

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("codebuddy.overview.title")}
            </h1>
            <StatusTag tone={overview?.enabled ? "ok" : "neutral"}>
              {overview?.enabled ? t("common.enabled") : t("common.disabled")}
            </StatusTag>
            {overview?.version && (
              <StatusTag tone="neutral" className="font-mono">
                v{overview.version}
              </StatusTag>
            )}
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("codebuddy.overview.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setLive((prev) => !prev)}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            <StatusBar tone={live ? "ok" : "neutral"} size="xs" />
            {live ? <Pause className="h-3 w-3" strokeWidth={1.75} /> : <Play className="h-3 w-3" strokeWidth={1.75} />}
            <span>{live ? t("codebuddy.overview.live") : t("codebuddy.overview.paused")}</span>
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
              window.location.hash = buildHash("hub", "playground", { provider: "codebuddy" });
            }}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
          >
            <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.overview.openPlayground")}</span>
          </button>
        </div>
      </header>

      <div className="grid grid-cols-2 xl:grid-cols-4 gap-2.5 shrink-0">
        <MetricCard
          compact
          tint="slate"
          label={t("codebuddy.overview.metricAccounts")}
          value={`${formatNumber(activeAccounts, locale)}/${formatNumber(totalAccounts, locale)}`}
          sub={`${t("codebuddy.accounts.status.cooldown")}: ${formatNumber(coolingAccounts, locale)}`}
          tone={activeAccounts > 0 ? "ok" : totalAccounts > 0 ? "warn" : "default"}
          meter={{
            value: activeAccounts,
            max: Math.max(1, totalAccounts),
            segments: 10,
            tone: activeAccounts > 0 ? "ok" : "secondary",
            ariaLabel: t("codebuddy.overview.poolHealth"),
          }}
        />
        <MetricCard
          compact
          label={t("codebuddy.overview.metricRequests")}
          value={formatCompact(overview?.usage.total_requests ?? 0, locale)}
          sub={`${t("codebuddy.overview.metricTokens")}: ${formatCompact(totalTokens, locale)}`}
        />
        <MetricCard
          compact
          label={t("codebuddy.overview.metricModels")}
          value={`${formatNumber(overview?.models.available ?? 0, locale)}/${formatNumber(overview?.models.loaded ?? 0, locale)}`}
          sub={`${t("codebuddy.overview.metricUptime")}: ${overview ? formatUptime(overview.uptime_seconds) : "—"}`}
        />
        <MetricCard
          compact
          tint="sage"
          label={t("codebuddy.overview.metricRegion")}
          value={formatCodeBuddyRegionLabel(overview?.default_region)}
          sub={`INTL ${formatNumber(intlCount, locale)} · CN ${formatNumber(cnCount, locale)}`}
          meter={{
            value: intlCount,
            max: Math.max(1, intlCount + cnCount),
            segments: 8,
            tone: "primary",
            ariaLabel: t("codebuddy.overview.metricRegion"),
          }}
        />
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5 overflow-hidden">
        <section className="xl:col-span-7 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2.5">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">
              {t("codebuddy.overview.routesTitle")}
            </h2>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              /v1/*
            </span>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-3 space-y-3">
            <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)]">
              {CODEBUDDY_ENDPOINTS.map((ep) => {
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
              <div className="text-xs font-semibold text-[var(--text-1)]">
                {t("codebuddy.overview.featuresTitle")}
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                {features.map((feat) => (
                  <div
                    key={feat.id}
                    className="panel-subtle px-3 py-2 flex items-center justify-between gap-2 text-xs"
                  >
                    <span className="flex items-center gap-2 min-w-0 text-[var(--text-1)] truncate">
                      <StatusBar tone={feat.enabled ? "ok" : "neutral"} size="xs" />
                      <span className="truncate">{feat.label}</span>
                    </span>
                    <StatusTag tone={feat.enabled ? "ok" : "neutral"}>
                      {feat.enabled ? t("common.enabled") : t("common.disabled")}
                    </StatusTag>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </section>

        <section className="xl:col-span-5 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2.5">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">
              {t("codebuddy.overview.accountsTitle")}
            </h2>
            <button
              type="button"
              onClick={() => {
                window.location.hash = buildHash("codebuddy", "accounts");
              }}
              className="text-xs font-medium text-[var(--accent-text)] hover:underline"
            >
              {t("codebuddy.overview.manageAccounts")}
            </button>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border-1)]">
            {accounts.length === 0 ? (
              <div className="flex h-full min-h-[180px] flex-col items-center justify-center p-6 text-center">
                <p className="text-xs text-[var(--text-3)]">{t("codebuddy.overview.emptyAccounts")}</p>
                <button
                  type="button"
                  onClick={() => {
                    window.location.hash = buildHash("codebuddy", "accounts");
                  }}
                  className="btn-primary mt-3 px-3 py-1.5 text-xs font-medium"
                >
                  {t("codebuddy.accounts.addButton")}
                </button>
              </div>
            ) : (
              accounts.map((acc) => {
                const quota = summarizeCodeBuddyQuota(acc.quota);
                const statusTone = resolveCodeBuddyStatusTone(acc.status, acc.enabled);
                return (
                  <button
                    key={acc.id}
                    type="button"
                    onClick={() => {
                      window.location.hash = buildHash("codebuddy", "accounts");
                    }}
                    className="w-full px-3.5 py-2.5 text-left hover:bg-[var(--surface-2)]/70 transition-colors flex items-center justify-between gap-3"
                  >
                    <div className="flex items-center gap-2.5 min-w-0">
                      <StatusBar tone={statusTone} size="md" />
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="truncate text-xs font-medium text-[var(--text-1)]">
                            {acc.name || acc.email || acc.id}
                          </span>
                          <Badge tone="neutral">{formatCodeBuddyRegionLabel(acc.region)}</Badge>
                        </div>
                        <div className="mt-1 flex items-center gap-2 text-[11px] text-[var(--text-3)] tabular-nums">
                          <span>{t(`codebuddy.accounts.status.${acc.status}`)}</span>
                          {acc.checkin?.state && <span>· {acc.checkin.state}</span>}
                        </div>
                      </div>
                    </div>

                    <div className="w-28 shrink-0 space-y-1 text-right">
                      {quota.hasData ? (
                        <>
                          <SegmentedMeter
                            value={quota.pct}
                            max={100}
                            segments={8}
                            tone={quota.meterTone}
                            size="xs"
                          />
                          <div className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                            {quota.total > 0
                              ? `${formatNumber(quota.remaining, locale)}/${formatNumber(quota.total, locale)}`
                              : `${quota.pct}%`}
                          </div>
                        </>
                      ) : (
                        <div className="font-mono text-xs text-[var(--text-2)] tabular-nums">
                          {formatNumber(acc.total_requests, locale)} req
                        </div>
                      )}
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </section>
      </div>
    </div>
  );
}
