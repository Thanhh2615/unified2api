import { useEffect, useMemo, useState } from "react";
import { KeyRound } from "lucide-react";
import { claudeApi } from "../api";
import { formatClaudePlan, latencyTone, nextClaudeQuotaResetMs, type LatencyTone } from "../helpers";
import type { ClaudeAccount, ClaudeUsageOverview } from "../types";
import { formatClaudeQuotaWindow } from "../../_shared/freekit/overviewMetrics";
import { useI18n } from "../../../i18n";
import { useNowMs } from "../../../lib/useNowMs";
import {
  formatCompact,
  formatDateTime,
  formatDurationSeconds,
  formatNumber,
  formatPercent,
  formatShortDate,
  formatSurvived,
  isZeroGoTime,
} from "../../../lib/format";
import { Badge, statusTone } from "../../../components/Badge";
import { StackedBar } from "../../../components/Charts";
import { Modal } from "../../../components/Modal";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusTag, type StatusTone } from "../../../components/StatusIndicator";

function toStatusTagTone(tone: ReturnType<typeof statusTone>): StatusTone {
  return tone === "ok" || tone === "warn" || tone === "bad" ? tone : "neutral";
}

const SOURCE_COLORS = ["var(--chart-s1)", "var(--chart-s2)", "var(--chart-s3)", "var(--chart-s4)"] as const;

const LATENCY_TONE_CLASS: Record<LatencyTone, string> = {
  neutral: "text-[var(--text-3)]",
  ok: "text-[var(--ok)]",
  warn: "text-[var(--warn)]",
  bad: "text-[var(--bad)]",
};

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

function UsageDetailRow({
  account,
  windowKey,
  nowMs,
  locale,
  t,
}: {
  account: ClaudeAccount;
  windowKey: "5h" | "7d";
  nowMs: number;
  locale: string;
  t: (k: string, ...args: Array<string | number>) => string;
}) {
  const win = account.usage?.windows?.[windowKey];
  const formatted = formatClaudeQuotaWindow(win, nowMs);
  if (!win || !formatted.hasData || formatted.displayUtilization === null) {
    return <span className="text-xs text-[var(--text-3)]">—</span>;
  }
  const pending = formatted.isResetPending;
  const tone = formatted.tone === "primary" ? "ok" : formatted.tone;
  const meterTitle =
    formatted.overagePercent > 0 && formatted.rawUtilization !== null
      ? `${formatPercent(formatted.rawUtilization)} (+${formatted.overagePercent}%)`
      : undefined;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2 text-xs tabular-nums">
        <strong
          className={`font-mono ${pending ? "text-[var(--text-3)]" : "text-[var(--text-1)]"}`}
          title={meterTitle}
        >
          {formatPercent(formatted.displayUtilization)}
        </strong>
        <span className="text-[var(--text-3)]">
          {pending ? t("claude.accounts.pendingReset") : t("claude.accounts.resetsAt", formatShortDate(win.resets_at, locale))}
        </span>
      </div>
      <SegmentedMeter
        value={formatted.barRatio}
        max={1}
        segments={10}
        tone={tone}
        size="xs"
        ariaLabel={windowKey}
      />
    </div>
  );
}

export function AccountDetailModal({
  account,
  nowMs: propNowMs,
  onClose,
}: {
  account: ClaudeAccount | null;
  nowMs?: number;
  onClose: () => void;
}) {
  const { t, locale } = useI18n();
  const localNowMs = useNowMs(
    30_000,
    propNowMs === undefined && account ? (now) => nextClaudeQuotaResetMs([account], now) : null,
  );
  const nowMs = propNowMs ?? localNowMs;
  const [usage, setUsage] = useState<ClaudeUsageOverview | null>(null);
  const [usageLoading, setUsageLoading] = useState(false);
  const [usageError, setUsageError] = useState("");

  useEffect(() => {
    if (!account) {
      setUsage(null);
      setUsageError("");
      setUsageLoading(false);
      return;
    }
    let cancelled = false;
    setUsageLoading(true);
    setUsageError("");
    setUsage(null);
    void claudeApi
      .getUsage({ account: account.email, days: 0, group: "model", offset: 0, limit: 20 })
      .then((res) => {
        if (!cancelled) setUsage(res.usage);
      })
      .catch((err) => {
        if (!cancelled) {
          setUsageError(err instanceof Error ? err.message : t("status.error"));
        }
      })
      .finally(() => {
        if (!cancelled) setUsageLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [account, t]);

  const survivedLabels = {
    d: t("claude.accounts.unitDay"),
    h: t("claude.accounts.unitHour"),
    m: t("claude.accounts.unitMin"),
    s: t("claude.accounts.unitSec"),
  };

  const modelGroups = usage?.groups ?? [];
  const endpoints = usage?.endpoints ?? [];
  const totalRequests = usage?.summary.requests ?? 0;

  const endpointSegments = useMemo(
    () =>
      endpoints.map((ep, idx) => {
        const key = sourceLabelKey(ep.name);
        return {
          key: ep.name,
          label: key ? t(key) : ep.name,
          value: ep.requests,
          color: SOURCE_COLORS[idx % SOURCE_COLORS.length] ?? "var(--chart-s4)",
        };
      }),
    [endpoints, t],
  );

  return (
    <Modal
      open={account !== null}
      onClose={onClose}
      title={t("claude.accounts.detailTitle")}
      subtitle={account?.email}
      maxWidth="max-w-3xl"
      footer={
        <button
          type="button"
          onClick={onClose}
          className="btn-secondary inline-flex h-8 items-center px-3.5 text-xs font-medium"
        >
          {t("common.close")}
        </button>
      }
    >
      {account && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.email")}</div>
              <div className="font-mono text-[13px] font-medium text-[var(--text-1)] break-all">
                {account.email}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("common.status")}</div>
              <div className="flex flex-wrap items-center gap-1.5">
                <StatusTag tone={toStatusTagTone(statusTone(account.status || "unknown"))}>
                  {t(`claude.accounts.status.${account.status || "unknown"}`)}
                </StatusTag>
                {account.has_session !== undefined && (
                  <StatusTag tone={account.has_session ? "ok" : "bad"}>
                    <span className="inline-flex items-center gap-1">
                      <KeyRound className="h-3 w-3" strokeWidth={1.5} />
                      <span>
                        {account.has_session ? t("claude.accounts.sessionOk") : t("claude.accounts.sessionMissing")}
                      </span>
                    </span>
                  </StatusTag>
                )}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.detailOrgUuid")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] break-all">
                {account.org_uuid || "—"}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.plan")}</div>
              <div
                className="font-mono text-[13px] font-medium text-[var(--text-1)]"
                title={account.subscription_plan || ""}
              >
                {formatClaudePlan(account.subscription_plan, t("claude.accounts.planUnknown"))}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1.5">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.usage5h")}</div>
              <UsageDetailRow account={account} windowKey="5h" nowMs={nowMs} locale={locale} t={t} />
            </div>

            <div className="panel-subtle p-3 space-y-1.5">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.usage7d")}</div>
              <UsageDetailRow account={account} windowKey="7d" nowMs={nowMs} locale={locale} t={t} />
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.detailUsageUpdated")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] tabular-nums">
                {isZeroGoTime(account.usage_updated_at) ? "—" : formatDateTime(account.usage_updated_at, locale)}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.detailModelsUpdated")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] tabular-nums">
                {isZeroGoTime(account.models_updated_at) ? "—" : formatDateTime(account.models_updated_at, locale)}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.created")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] tabular-nums">
                {isZeroGoTime(account.created_at) ? "—" : formatDateTime(account.created_at, locale)}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.survived")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] tabular-nums">
                {isZeroGoTime(account.created_at) ? "—" : formatSurvived(account.created_at, survivedLabels)}
              </div>
            </div>

            <div className="panel-subtle p-3 space-y-1 sm:col-span-2">
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.col.updated")}</div>
              <div className="font-mono text-xs text-[var(--text-1)] tabular-nums">
                {isZeroGoTime(account.updated_at) ? "—" : formatDateTime(account.updated_at, locale)}
              </div>
            </div>
          </div>

          <div className="panel-subtle p-3 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--text-2)]">{t("claude.accounts.detailModels")}</span>
              <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">
                {t("claude.accounts.modelsCount", (account.models ?? []).length)}
              </span>
            </div>
            {(account.models ?? []).length === 0 ? (
              <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.noModels")}</div>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {(account.models ?? []).map((m) => (
                  <span
                    key={m.id}
                    className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-xs"
                  >
                    <span className="font-mono text-[var(--text-1)]">{m.id}</span>
                    {m.thinking && (
                      <Badge tone="warn" className="font-mono">
                        <span>{t("claude.accounts.detailThinkingTag")}</span>
                      </Badge>
                    )}
                    {m.context_window > 0 && (
                      <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                        {t("claude.accounts.detailContext", formatCompact(m.context_window, locale))}
                      </span>
                    )}
                  </span>
                ))}
              </div>
            )}
          </div>

          <div className="panel-subtle p-3 space-y-3">
            <div className="text-xs font-medium text-[var(--text-2)]">{t("claude.accounts.detailCumulative")}</div>
            {usageLoading ? (
              <div className="text-xs text-[var(--text-3)]">{t("common.loading")}</div>
            ) : usageError ? (
              <div className="text-xs text-[var(--bad)]">{t("claude.accounts.detailUsageFailed", usageError)}</div>
            ) : usage ? (
              <>
                <div className="grid grid-cols-2 sm:grid-cols-5 gap-2 tabular-nums">
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("claude.accounts.detailTotalCalls")}</div>
                    <div className="mt-1 font-mono text-sm font-semibold text-[var(--text-1)]">
                      {formatNumber(usage.summary.requests, locale)}
                    </div>
                  </div>
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("claude.accounts.detailInputTokens")}</div>
                    <div className="mt-1 font-mono text-sm font-semibold text-[var(--text-1)]">
                      {formatNumber(usage.summary.input_tokens, locale)}
                    </div>
                  </div>
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("claude.accounts.detailOutputTokens")}</div>
                    <div className="mt-1 font-mono text-sm font-semibold text-[var(--text-1)]">
                      {formatNumber(usage.summary.output_tokens, locale)}
                    </div>
                  </div>
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("claude.accounts.detailThinkingTokens")}</div>
                    <div className="mt-1 font-mono text-sm font-semibold text-[var(--text-1)]">
                      {formatNumber(usage.summary.thinking_tokens, locale)}
                    </div>
                  </div>
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("claude.accounts.detailCacheTokens")}</div>
                    <div className="mt-1 text-xs font-medium text-[var(--text-3)]">
                      {t("claude.accounts.detailCacheUnavailable")}
                    </div>
                  </div>
                </div>

                <div className="space-y-1.5">
                  <div className="text-xs font-medium text-[var(--text-2)]">
                    {t("claude.accounts.detailUsageByModel")}
                  </div>
                  {modelGroups.length === 0 ? (
                    <div className="text-xs text-[var(--text-3)]">{t("claude.accounts.detailNoModels")}</div>
                  ) : (
                    <div className="overflow-x-auto rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)]">
                      <table className="w-full border-collapse text-left text-xs">
                        <thead>
                          <tr className="border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                            <th className="px-2.5 py-1.5 font-medium">{t("common.model")}</th>
                            <th className="px-2.5 py-1.5 font-medium text-right">{t("common.requests")}</th>
                            <th className="px-2.5 py-1.5 font-medium text-right">%</th>
                            <th className="px-2.5 py-1.5 font-medium text-right">{t("claude.overview.col.total")}</th>
                            <th className="px-2.5 py-1.5 font-medium text-right">{t("claude.overview.col.ttft")}</th>
                            <th className="px-2.5 py-1.5 font-medium text-right">{t("claude.overview.col.avgMs")}</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-[var(--border-1)] tabular-nums">
                          {modelGroups.map((row) => {
                            const hasTtft = (row.first_token_samples ?? 0) > 0 && (row.first_token_ms ?? 0) > 0;
                            const ttftClass = LATENCY_TONE_CLASS[hasTtft ? latencyTone(row.first_token_ms, "ttft") : "neutral"];
                            const avgClass = LATENCY_TONE_CLASS[latencyTone(row.average_ms, "total")];
                            return (
                              <tr key={row.name}>
                                <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{row.name || "—"}</td>
                                <td className="px-2.5 py-1.5 font-mono text-right">{formatNumber(row.requests, locale)}</td>
                                <td className="px-2.5 py-1.5 font-mono text-right text-[var(--text-2)]">
                                  {row.requests > 0 ? formatPercent(row.successes / row.requests) : "—"}
                                </td>
                                <td className="px-2.5 py-1.5 font-mono text-right font-medium text-[var(--text-1)]">
                                  {formatNumber(row.total_tokens, locale)}
                                </td>
                                <td className={`px-2.5 py-1.5 font-mono text-right whitespace-nowrap ${ttftClass}`}>
                                  {hasTtft ? formatDurationSeconds(row.first_token_ms) : "—"}
                                </td>
                                <td className={`px-2.5 py-1.5 font-mono text-right whitespace-nowrap ${avgClass}`}>
                                  {formatDurationSeconds(row.average_ms)}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>

                {endpoints.length > 0 && (
                  <div className="space-y-1.5">
                    <div className="text-xs font-medium text-[var(--text-2)]">
                      {t("claude.accounts.detailUsageByEndpoint")}
                    </div>
                    <StackedBar segments={endpointSegments} />
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
                      {endpoints.map((ep, idx) => {
                        const key = sourceLabelKey(ep.name);
                        const color = SOURCE_COLORS[idx % SOURCE_COLORS.length] ?? "var(--chart-s4)";
                        const share = totalRequests > 0 ? formatPercent(ep.requests / totalRequests) : "—";
                        const okRate = ep.requests > 0 ? formatPercent(ep.successes / ep.requests) : "—";
                        return (
                          <div
                            key={ep.name}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 py-1.5 flex items-center justify-between gap-2 text-xs"
                          >
                            <div className="flex items-center gap-2 min-w-0">
                              <span
                                className="h-2.5 w-2.5 shrink-0 rounded-[var(--r-cell)]"
                                style={{ backgroundColor: color }}
                                aria-hidden="true"
                              />
                              <div className="min-w-0">
                                <div className="font-medium text-[var(--text-1)] truncate">
                                  {key ? t(key) : ep.name}
                                </div>
                                <div className="text-[11px] text-[var(--text-3)] tabular-nums">
                                  {okRate} · {t("claude.overview.sourceTokens", formatCompact(ep.total_tokens, locale))}
                                </div>
                              </div>
                            </div>
                            <div className="text-right shrink-0 font-mono tabular-nums">
                              <div className="font-semibold text-[var(--text-1)]">
                                {formatNumber(ep.requests, locale)}
                              </div>
                              <div className="text-[11px] text-[var(--text-3)]">{share}</div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                )}
              </>
            ) : (
              <div className="text-xs text-[var(--text-3)]">{t("common.noData")}</div>
            )}
          </div>
        </div>
      )}
    </Modal>
  );
}
