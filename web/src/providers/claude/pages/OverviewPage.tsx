import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Copy, Info, RefreshCw } from "lucide-react";
import { claudeApi } from "../api";
import { buildZeroFilledTrend, latencyTone, type LatencyTone } from "../helpers";
import type { ClaudeUsageGroup, ClaudeUsageOverview } from "../types";
import { useI18n } from "../../../i18n";
import {
  copyText,
  formatCompact,
  formatDurationSeconds,
  formatNumber,
  formatPercent,
  formatTimeOnly,
} from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { HeatmapChart, StackedBar, TrendChart } from "../../../components/Charts";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { MetricCard } from "../../../components/MetricCard";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";

const DAY_RANGES = [1, 7, 30, 90, 0] as const;
const SOURCE_COLORS = ["#2563eb", "#059669", "#d97706", "#64748b"] as const;

const LATENCY_TONE_CLASS: Record<LatencyTone, string> = {
  neutral: "text-[var(--text-3)]",
  ok: "text-[var(--ok)]",
  warn: "text-[var(--warn)]",
  bad: "text-[var(--bad)]",
};

type GroupKind = "model" | "account";

interface GroupPaginationState {
  page: number;
  pageSize: number;
}

function sourceLabelKey(name: string): string | null {
  switch (name) {
    case "chat/completions":
    case "/v1/chat/completions":
      return "claude.overview.source.chat";
    case "responses":
    case "/v1/responses":
      return "claude.overview.source.responses";
    case "messages":
    case "/v1/messages":
      return "claude.overview.source.messages";
    case "mirror":
      return "claude.overview.source.mirror";
    default:
      return null;
  }
}

export function ClaudeOverviewPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [days, setDays] = useState<number>(30);
  const [group, setGroup] = useState<GroupKind>("model");
  const [paginationByGroup, setPaginationByGroup] = useState<Record<GroupKind, GroupPaginationState>>({
    model: { page: 1, pageSize: 10 },
    account: { page: 1, pageSize: 10 },
  });
  const [noteOpen, setNoteOpen] = useState(false);
  const [usage, setUsage] = useState<ClaudeUsageOverview | null>(null);
  const [loading, setLoading] = useState(true);
  const [lastRefreshed, setLastRefreshed] = useState<string>("");
  const requestIdRef = useRef(0);
  const notePopoverRef = useRef<HTMLDivElement | null>(null);

  const currentPaging = paginationByGroup[group];
  const { page, pageSize } = currentPaging;

  useEffect(() => {
    if (!noteOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (notePopoverRef.current && e.target instanceof Node && !notePopoverRef.current.contains(e.target)) {
        setNoteOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setNoteOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [noteOpen]);

  const load = useCallback(async () => {
    const reqId = ++requestIdRef.current;
    setLoading(true);
    try {
      const res = await claudeApi.getUsage({
        days,
        group,
        offset: (page - 1) * pageSize,
        limit: pageSize,
      });
      if (reqId !== requestIdRef.current) return;
      setUsage(res.usage);
      setLastRefreshed(formatTimeOnly(Date.now(), locale));
    } catch (err) {
      if (reqId !== requestIdRef.current) return;
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      if (reqId === requestIdRef.current) {
        setLoading(false);
      }
    }
  }, [days, group, page, pageSize, locale, pushToast, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const setCurrentPage = (nextPage: number) => {
    setPaginationByGroup((prev) => ({
      ...prev,
      [group]: { ...prev[group], page: nextPage },
    }));
  };

  const setCurrentPageSize = (nextSize: number) => {
    setPaginationByGroup((prev) => ({
      ...prev,
      [group]: { page: 1, pageSize: nextSize },
    }));
  };

  const handleRangeChange = (nextDays: number) => {
    setDays(nextDays);
    setPaginationByGroup((prev) => ({
      model: { ...prev.model, page: 1 },
      account: { ...prev.account, page: 1 },
    }));
  };

  const summary = usage?.summary;
  const totalRequests = summary?.requests ?? 0;
  const successRate =
    summary && summary.requests > 0 ? formatPercent(summary.successes / summary.requests) : "—";

  const trend = useMemo(() => {
    if (!summary || summary.requests === 0) {
      return { labels: [] as string[], series: [] };
    }
    const filled = buildZeroFilledTrend(usage?.daily ?? [], days);
    return {
      labels: filled.labels,
      series: [
        {
          name: t("claude.overview.col.input"),
          color: "#2563eb",
          values: filled.input,
          fill: true,
          axis: "left" as const,
        },
        {
          name: t("claude.overview.col.output"),
          color: "#059669",
          values: filled.output,
          fill: true,
          axis: "left" as const,
        },
        {
          name: t("claude.overview.col.thinking"),
          color: "#d97706",
          values: filled.thinking,
          axis: "left" as const,
        },
        {
          name: t("claude.overview.col.requests"),
          color: "#64748b",
          values: filled.requests,
          dashed: true,
          axis: "right" as const,
        },
      ],
    };
  }, [summary, usage, days, t]);

  const endpoints = usage?.endpoints ?? [];

  const sourceSegments = useMemo(
    () =>
      endpoints.map((ep, idx) => {
        const key = sourceLabelKey(ep.name);
        return {
          key: ep.name,
          label: key ? t(key) : ep.name,
          value: ep.requests,
          color: SOURCE_COLORS[idx % SOURCE_COLORS.length] ?? "#64748b",
        };
      }),
    [endpoints, t],
  );

  const activityMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const row of usage?.activity ?? []) {
      map.set(row.name, row.requests);
    }
    return map;
  }, [usage]);

  const handleCopy = useCallback(
    async (text: string) => {
      if (!text) return;
      const ok = await copyText(text);
      pushToast(ok ? `${t("common.copied")}: ${text}` : t("common.copyFailed"), ok ? "ok" : "bad");
    },
    [pushToast, t],
  );

  const columns: ColumnDef<ClaudeUsageGroup>[] = [
    {
      key: "name",
      header: group === "model" ? t("common.model") : t("claude.accounts.col.email"),
      render: (r) =>
        r.name ? (
          <button
            type="button"
            onClick={() => void handleCopy(r.name)}
            className="group inline-flex items-center gap-1 font-mono text-xs text-[var(--text-1)] hover:text-[var(--accent-text)] text-left"
            title={r.name}
          >
            <span className="truncate max-w-[150px] xl:max-w-[160px] 2xl:max-w-[220px]">{r.name}</span>
            <Copy className="h-3 w-3 shrink-0 opacity-0 group-hover:opacity-70 transition-opacity" />
          </button>
        ) : (
          <span className="text-xs text-[var(--text-3)]">{t("claude.overview.unassigned")}</span>
        ),
    },
    {
      key: "requests",
      header: t("common.requests"),
      align: "right",
      className: "!px-2",
      render: (r) => <span className="font-mono text-xs tabular-nums">{formatNumber(r.requests, locale)}</span>,
    },
    {
      key: "success",
      header: "%",
      align: "right",
      className: "!px-1.5",
      render: (r) => (
        <span className="font-mono text-xs tabular-nums">
          {r.requests > 0 ? formatPercent(r.successes / r.requests) : "—"}
        </span>
      ),
    },
    {
      key: "in",
      header: t("claude.overview.col.input"),
      align: "right",
      className: "!px-2",
      render: (r) => <span className="font-mono text-xs tabular-nums">{formatNumber(r.input_tokens, locale)}</span>,
    },
    {
      key: "out",
      header: t("claude.overview.col.output"),
      align: "right",
      className: "!px-2",
      render: (r) => <span className="font-mono text-xs tabular-nums">{formatNumber(r.output_tokens, locale)}</span>,
    },
    {
      key: "think",
      header: t("claude.overview.col.thinking"),
      align: "right",
      className: "!px-2",
      render: (r) => (
        <span className="font-mono text-xs tabular-nums">{formatNumber(r.thinking_tokens, locale)}</span>
      ),
    },
    {
      key: "total",
      header: t("claude.overview.col.total"),
      align: "right",
      className: "!px-2",
      render: (r) => (
        <strong className="font-mono text-xs tabular-nums text-[var(--text-1)]">
          {formatNumber(r.total_tokens, locale)}
        </strong>
      ),
    },
    {
      key: "ttft",
      header: t("claude.overview.col.ttft"),
      align: "right",
      className: "!px-2",
      render: (r) => {
        const hasSamples = (r.first_token_samples ?? 0) > 0 && (r.first_token_ms ?? 0) > 0;
        const tone = hasSamples ? latencyTone(r.first_token_ms, "ttft") : "neutral";
        return (
          <span className={`font-mono text-xs tabular-nums whitespace-nowrap ${LATENCY_TONE_CLASS[tone]}`}>
            {hasSamples ? formatDurationSeconds(r.first_token_ms) : "—"}
          </span>
        );
      },
    },
    {
      key: "avgMs",
      header: t("claude.overview.col.avgMs"),
      align: "right",
      className: "!px-2",
      render: (r) => {
        const tone = latencyTone(r.average_ms, "total");
        return (
          <span className={`font-mono text-xs tabular-nums whitespace-nowrap ${LATENCY_TONE_CLASS[tone]}`}>
            {formatDurationSeconds(r.average_ms)}
          </span>
        );
      },
    },
  ];

  const totalTokensTooltip = summary
    ? `${formatNumber(summary.total_tokens, locale)} (${t(
        "claude.overview.inputOutput",
        formatNumber(summary.input_tokens, locale),
        formatNumber(summary.output_tokens + summary.thinking_tokens, locale),
      )})`
    : undefined;

  const thinkingTokensTooltip = summary ? formatNumber(summary.thinking_tokens, locale) : undefined;

  const ttftTooltip =
    summary && (summary.first_token_samples ?? 0) > 0 && summary.first_token_ms
      ? `${Math.round(summary.first_token_ms)} ms`
      : undefined;

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex flex-wrap items-center gap-0.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
            {DAY_RANGES.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => handleRangeChange(d)}
                className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                  days === d
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t(`claude.overview.range.${d}`)}
              </button>
            ))}
          </div>

          <div ref={notePopoverRef} className="relative">
            <button
              type="button"
              aria-expanded={noteOpen}
              onClick={() => setNoteOpen((v) => !v)}
              className={`inline-flex items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 py-1 text-xs transition-colors ${
                noteOpen
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              <Info className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
              <span>{t("claude.overview.noteTitle")}</span>
            </button>
            {noteOpen && (
              <div
                role="note"
                className="panel-surface absolute left-0 z-30 mt-1.5 w-80 sm:w-96 p-3 text-xs leading-relaxed text-[var(--text-2)] shadow-[var(--shadow-md)]"
              >
                <div className="font-semibold text-[var(--text-1)] mb-1">{t("claude.overview.noteTitle")}</div>
                <p>{t("claude.overview.note")}</p>
              </div>
            )}
          </div>
        </div>

        <div className="flex items-center gap-2">
          {lastRefreshed && (
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              {t("claude.overview.updatedAt", lastRefreshed)}
            </span>
          )}
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-60"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-2.5">
        <MetricCard
          label={t("claude.overview.accounts")}
          value={usage ? formatNumber(usage.accounts, locale) : "—"}
          sub={usage ? t("claude.overview.activeSub", formatNumber(usage.active_accounts, locale)) : undefined}
        />
        <MetricCard
          label={t("claude.overview.requests")}
          value={summary ? formatNumber(summary.requests, locale) : "—"}
          sub={t("claude.overview.successRate", successRate)}
        />
        <MetricCard
          label={t("claude.overview.totalTokens")}
          value={summary ? formatCompact(summary.total_tokens, locale) : "—"}
          title={totalTokensTooltip}
          sub={
            summary
              ? t(
                  "claude.overview.inputOutput",
                  formatCompact(summary.input_tokens, locale),
                  formatCompact(summary.output_tokens + summary.thinking_tokens, locale),
                )
              : undefined
          }
        />
        <MetricCard
          label={t("claude.overview.thinkingTokens")}
          value={summary ? formatCompact(summary.thinking_tokens, locale) : "—"}
          title={thinkingTokensTooltip}
          sub={t("claude.overview.thinkingSub")}
        />
        <MetricCard
          label={t("claude.overview.avgFirstToken")}
          value={
            summary && (summary.first_token_samples ?? 0) > 0
              ? formatDurationSeconds(summary.first_token_ms)
              : "—"
          }
          title={ttftTooltip}
          sub={
            summary
              ? t("claude.overview.firstTokenSamples", formatNumber(summary.first_token_samples ?? 0, locale))
              : undefined
          }
        />
      </div>

      <div className="shrink-0 grid grid-cols-1 lg:grid-cols-12 gap-2.5">
        <div className="panel-surface p-3 lg:col-span-8 flex flex-col gap-1.5">
          <h2 className="text-xs font-semibold text-[var(--text-1)]">{t("claude.overview.trend")}</h2>
          <TrendChart
            labels={trend.labels}
            series={trend.series}
            height={145}
            emptyText={t("common.noData")}
            interactive
          />
        </div>

        <div className="panel-surface p-3 lg:col-span-4 flex flex-col gap-2">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-[var(--text-1)]">{t("claude.overview.sources")}</h2>
            {summary && summary.requests > 0 && (
              <Badge tone="ok" className="tabular-nums">
                {t("claude.overview.successRate", successRate)}
              </Badge>
            )}
          </div>

          {endpoints.length === 0 ? (
            <div className="flex-1 flex items-center justify-center py-6 text-center text-xs text-[var(--text-3)]">
              {t("common.noData")}
            </div>
          ) : (
            <div className="flex flex-col gap-1.5">
              <StackedBar segments={sourceSegments} />
              <div className="space-y-1">
                {endpoints.map((ep, idx) => {
                  const key = sourceLabelKey(ep.name);
                  const color = SOURCE_COLORS[idx % SOURCE_COLORS.length] ?? "#64748b";
                  const share = totalRequests > 0 ? formatPercent(ep.requests / totalRequests) : "—";
                  const okRate = ep.requests > 0 ? formatPercent(ep.successes / ep.requests) : "—";
                  return (
                    <div
                      key={ep.name}
                      className="panel-subtle px-2 py-1.5 flex items-center justify-between gap-2 text-xs"
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className="h-2.5 w-2.5 shrink-0 rounded-[var(--r-cell)]"
                          style={{ backgroundColor: color }}
                          aria-hidden="true"
                        />
                        <div className="min-w-0">
                          <div className="font-medium text-[var(--text-1)] truncate leading-tight">
                            {key ? t(key) : ep.name}
                          </div>
                          <div className="text-[11px] text-[var(--text-3)] tabular-nums leading-tight">
                            {okRate} · {t("claude.overview.sourceTokens", formatCompact(ep.total_tokens, locale))}
                          </div>
                        </div>
                      </div>
                      <div className="text-right shrink-0 tabular-nums leading-tight">
                        <div className="font-mono font-semibold text-[var(--text-1)]">
                          {formatNumber(ep.requests, locale)}
                        </div>
                        <div className="font-mono text-[11px] text-[var(--text-3)]">{share}</div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[412px_1fr] gap-2.5">
        <div className="panel-surface p-3 flex flex-col gap-2.5 overflow-x-auto">
          <h2 className="text-xs font-semibold text-[var(--text-1)]">{t("claude.overview.activity")}</h2>
          <HeatmapChart
            countsByDate={activityMap}
            days={180}
            totalUnit={t("claude.overview.activityUnit")}
            lessLabel={t("claude.overview.less")}
            moreLabel={t("claude.overview.more")}
            weekdayLabels={[
              t("claude.overview.weekdayMon"),
              t("claude.overview.weekdayWed"),
              t("claude.overview.weekdayFri"),
            ]}
          />
        </div>

        <div className="panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-1.5">
            <div className="flex items-center gap-1">
              {(["model", "account"] as const).map((g) => (
                <button
                  key={g}
                  type="button"
                  onClick={() => setGroup(g)}
                  className={`rounded-[var(--r-sm)] px-2.5 py-0.5 text-xs font-medium transition-colors ${
                    group === g
                      ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                      : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {g === "model" ? t("claude.overview.byModel") : t("claude.overview.byAccount")}
                </button>
              ))}
            </div>
            {usage && (
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                {formatNumber(usage.total, locale)}
              </span>
            )}
          </div>

          <DataTable
            rows={usage?.groups ?? []}
            columns={columns}
            rowKey={(r, i) => `${r.name}-${i}`}
            fillHeight
            emptyText={loading ? t("common.loading") : t("common.noData")}
          />

          <div className="shrink-0 border-t border-[var(--border-1)] px-3 py-1.5">
            <Pagination
              page={page}
              total={usage?.total ?? 0}
              pageSize={pageSize}
              onPageChange={setCurrentPage}
              pageSizeOptions={[10, 20, 50]}
              onPageSizeChange={setCurrentPageSize}
              prevLabel={t("common.prev")}
              nextLabel={t("common.next")}
              perPageLabel={t("common.perPage")}
              labelInfo={t(
                "common.pageOf",
                page,
                Math.max(1, Math.ceil((usage?.total ?? 0) / pageSize)),
                formatNumber(usage?.total ?? 0, locale),
              )}
            />
          </div>
        </div>
      </div>
    </div>
  );
}
