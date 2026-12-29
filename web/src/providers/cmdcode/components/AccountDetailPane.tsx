import { useMemo, useState } from "react";
import {
  ArrowLeft,
  ChevronRight,
  KeyRound,
  Pencil,
  Power,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Trash2,
  Wifi,
  X,
} from "lucide-react";
import type {
  CmdCodeAccount,
  CmdCodeBoostedModel,
  CmdCodeModelItem,
  CmdCodeTestResult,
} from "../types";
import {
  accountHasMoat,
  accountStatusTone,
  enrichAndFilterAccountModels,
  formatCmdCodeDateTimeWithYear,
  formatCmdCodePlan,
  formatCmdCodePlanStatusTone,
  formatCreditValue,
  formatQuotaResetDisplay,
  formatResetCountdown,
  formatUSD,
  summarizeQuotaWindow,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { copyText, formatCompact, formatDateTime, formatNumber, isZeroGoTime } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { AccountUsageSection, type CycleSource } from "./AccountUsageSection";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { useToast } from "../../../components/Toast";

export interface AccountTestBannerState {
  result: CmdCodeTestResult;
  at: string;
}

const EMPTY_MODEL_CATALOG: ReadonlyMap<string, CmdCodeModelItem> = new Map();

export function AccountDetailPane({
  account,
  modelCatalogById = EMPTY_MODEL_CATALOG,
  testBanner,
  testing,
  refreshingQuota,
  toggling,
  onBackMobile,
  onRefreshQuota,
  onTest,
  onDismissTest,
  onToggleEnabled,
  onEdit,
  onAdjustPauseFloor,
  onRevealKey,
  onDelete,
}: {
  account: CmdCodeAccount;
  modelCatalogById?: ReadonlyMap<string, CmdCodeModelItem>;
  testBanner?: AccountTestBannerState;
  testing: boolean;
  refreshingQuota: boolean;
  toggling: boolean;
  onBackMobile: () => void;
  onRefreshQuota: () => void;
  onTest: () => void;
  onDismissTest: () => void;
  onToggleEnabled: () => void;
  onEdit: () => void;
  onAdjustPauseFloor: () => void;
  onRevealKey: () => void;
  onDelete: () => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [boostedOpenById, setBoostedOpenById] = useState<Record<string, boolean>>({});
  const [modelsOpenById, setModelsOpenById] = useState<Record<string, boolean>>({});
  const [modelSearchById, setModelSearchById] = useState<Record<string, string>>({});
  const [cycleSourceById, setCycleSourceById] = useState<Record<string, CycleSource>>({});
  const [historyOpenById, setHistoryOpenById] = useState<Record<string, boolean>>({});
  const boostedOpen = boostedOpenById[account.id] ?? false;
  const modelsOpen = modelsOpenById[account.id] ?? true;
  const modelSearch = modelSearchById[account.id] ?? "";
  const cycleSource = cycleSourceById[account.id] ?? "local";
  const historyOpen = historyOpenById[account.id] ?? false;

  const filteredModels = useMemo(
    () => enrichAndFilterAccountModels(account.available_models, modelCatalogById, modelSearch),
    [account.available_models, modelCatalogById, modelSearch],
  );

  const resetLabels = useMemo(
    () => ({
      d: t("cc.accounts.unit.d"),
      h: t("cc.accounts.unit.h"),
      m: t("cc.accounts.unit.m"),
      resetIn: (countdown: string) => t("cc.accounts.window.resetIn", countdown),
      ready: t("cc.accounts.window.readyReset"),
      unknown: t("cc.accounts.window.unknownReset"),
    }),
    [t],
  );

  const quotaView = useMemo(
    () => summarizeQuotaWindow(account.quota, resetLabels),
    [account.quota, resetLabels],
  );

  const fiveHourResetLabel = useMemo(
    () => formatQuotaResetDisplay(account.quota?.five_hour_resets_at, resetLabels),
    [account.quota?.five_hour_resets_at, resetLabels],
  );
  const dailyResetLabel = useMemo(
    () => formatQuotaResetDisplay(account.quota?.daily_resets_at, resetLabels),
    [account.quota?.daily_resets_at, resetLabels],
  );
  const weeklyResetLabel = useMemo(
    () => formatQuotaResetDisplay(account.quota?.weekly_resets_at, resetLabels),
    [account.quota?.weekly_resets_at, resetLabels],
  );
  const rateLimitCountdown = useMemo(() => {
    if (account.status !== "rate_limited" || !account.rate_limited_until) return "";
    if (isZeroGoTime(account.rate_limited_until)) return "";
    return formatResetCountdown(account.rate_limited_until, resetLabels);
  }, [account.rate_limited_until, account.status, resetLabels]);

  const exceededWindowLabel = useMemo(() => {
    const raw = quotaView?.exceeded ?? "";
    if (!raw) return "";
    const normalized = raw.toLowerCase();
    if (normalized === "five_hour" || normalized === "daily" || normalized === "weekly" || normalized === "monthly") {
      return t(`cc.accounts.exceededWindow.${normalized}`);
    }
    return raw;
  }, [quotaView?.exceeded, t]);

  const errorLines = useMemo(() => {
    const out: string[] = [];
    if (account.last_error) {
      out.push(
        t(
          "cc.accounts.lastError",
          formatDateTime(account.last_error_at, locale),
          account.last_error,
        ),
      );
    }
    if (account.quota?.last_error) {
      out.push(t("cc.accounts.quotaError", account.quota.last_error));
    }
    if (account.quota?.failures && account.quota.failures.length > 0) {
      out.push(t("cc.accounts.quotaError", account.quota.failures.join(", ")));
    }
    return out;
  }, [account.last_error, account.last_error_at, account.quota, locale, t]);

  const boostedModels = account.boosted?.models ?? [];
  const has5hUsd = boostedModels.some((m) => m.five_hour_usd !== undefined && m.five_hour_usd !== null);
  const hasWeeklyUsd = boostedModels.some((m) => m.weekly_usd !== undefined && m.weekly_usd !== null);

  const boostedColumns = useMemo<ColumnDef<CmdCodeBoostedModel>[]>(() => {
    const cols: ColumnDef<CmdCodeBoostedModel>[] = [
      {
        key: "model",
        header: t("cc.accounts.boosted.model"),
        render: (m) => (
          <div>
            <div className="font-medium text-[var(--text-1)]">{m.name || m.id}</div>
            {m.name && m.name !== m.id && (
              <div className="font-mono text-[10px] text-[var(--text-3)]">{m.id}</div>
            )}
          </div>
        ),
      },
      {
        key: "cap",
        header: t("cc.accounts.boosted.cap"),
        align: "right",
        render: (m) => <span className="font-mono">{formatUSD(m.allowance_usd, locale)}</span>,
      },
      {
        key: "factor",
        header: t("cc.accounts.boosted.factor"),
        align: "right",
        render: (m) => <span className="font-mono">{Number(m.factor || 0).toFixed(2)}×</span>,
      },
      {
        key: "remaining",
        header: t("cc.accounts.boosted.remaining"),
        align: "right",
        render: (m) => (
          <strong className="font-mono text-[var(--text-1)]">
            {formatUSD(m.remaining_usd, locale)}
          </strong>
        ),
      },
    ];
    if (has5hUsd) {
      cols.push({
        key: "fiveHour",
        header: t("cc.accounts.boosted.fiveHour"),
        align: "right",
        render: (m) => (
          <span className="font-mono text-[var(--text-2)]">{formatUSD(m.five_hour_usd, locale)}</span>
        ),
      });
    }
    if (hasWeeklyUsd) {
      cols.push({
        key: "weekly",
        header: t("cc.accounts.boosted.weekly"),
        align: "right",
        render: (m) => (
          <span className="font-mono text-[var(--text-2)]">{formatUSD(m.weekly_usd, locale)}</span>
        ),
      });
    }
    return cols;
  }, [has5hUsd, hasWeeklyUsd, locale, t]);

  const handleCopyModel = async (id: string) => {
    const ok = await copyText(id);
    pushToast(ok ? `${t("common.copied")}: ${id}` : t("common.copyFailed"), ok ? "ok" : "bad");
  };

  const planLabel = formatCmdCodePlan(account.quota?.plan, "");
  const pauseFloorText =
    account.pause_below_credits > 0
      ? t("cc.accounts.credit.autoPauseRule", formatCreditValue(account.pause_below_credits, locale))
      : t("cc.accounts.credit.autoPauseOff");

  return (
    <div className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-start justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2.5">
        <div className="min-w-0 space-y-1">
          <div className="flex items-center gap-2 lg:hidden">
            <button
              type="button"
              onClick={onBackMobile}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2 py-0.5 text-xs font-medium text-[var(--text-1)]"
            >
              <ArrowLeft className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("cc.accounts.backToList")}</span>
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)] truncate">{account.name}</h2>
            <Badge tone={accountStatusTone(account.status)}>
              {t(`cc.accounts.status.${account.status}`)}
            </Badge>
            {account.status === "rate_limited" && account.rate_limited_until && (
              <Badge tone="warn">
                {rateLimitCountdown &&
                rateLimitCountdown !== resetLabels.ready &&
                rateLimitCountdown !== resetLabels.unknown
                  ? `${t("cc.accounts.rateLimitedUntil", formatDateTime(account.rate_limited_until, locale))} (${t("cc.accounts.rateLimitedCountdown", rateLimitCountdown)})`
                  : t("cc.accounts.rateLimitedUntil", formatDateTime(account.rate_limited_until, locale))}
              </Badge>
            )}
            {planLabel && <Badge tone="accent">{planLabel}</Badge>}
            {accountHasMoat(account) && (
              <Badge tone="accent">{t("cc.accounts.moatBadge")}</Badge>
            )}
            {account.quota?.plan_status && (() => {
              const rawStatus = account.quota.plan_status;
              const normStatus = rawStatus.trim().toLowerCase();
              const known =
                normStatus === "active" ||
                normStatus === "trialing" ||
                normStatus === "past_due" ||
                normStatus === "canceled" ||
                normStatus === "paused" ||
                normStatus === "unpaid";
              const label = known ? t(`cc.accounts.planStatusValue.${normStatus}`) : rawStatus;
              return (
                <Badge tone={formatCmdCodePlanStatusTone(rawStatus)}>
                  {t("cc.accounts.planStatus", label)}
                </Badge>
              );
            })()}
            {account.quota?.cancel_at_period_end && (
              <Badge tone="warn">{t("cc.accounts.cancelAtPeriodEnd")}</Badge>
            )}
            {account.zdr !== "inherit" && (
              <Badge tone={account.zdr === "on" ? "ok" : "neutral"}>
                {t(`cc.accounts.zdr.${account.zdr}`)}
              </Badge>
            )}
            {(account.moat_credits === "on" || account.moat_credits === "off") && (
              <Badge tone={account.moat_credits === "on" ? "ok" : "neutral"}>
                {t(`cc.accounts.moat.${account.moat_credits}`)}
              </Badge>
            )}
            {account.auth_failures > 0 && (
              <Badge tone="bad">
                {t("cc.accounts.authFailures", formatNumber(account.auth_failures, locale))}
              </Badge>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px] text-[var(--text-3)]">
            <span>{account.key_masked}</span>
            <span>ID: {account.id}</span>
            {account.quota?.org_name && <span>{account.quota.org_name}</span>}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={refreshingQuota}
            onClick={onRefreshQuota}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshingQuota ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("cc.accounts.action.refreshQuota")}</span>
          </button>

          <button
            type="button"
            disabled={testing}
            onClick={onTest}
            className="btn-soft-blue inline-flex items-center gap-1 px-2 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Wifi className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{testing ? t("cc.accounts.action.testing") : t("cc.accounts.action.test")}</span>
          </button>

          <button
            type="button"
            disabled={toggling}
            onClick={onToggleEnabled}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Power className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{account.enabled ? t("common.disable") : t("common.enable")}</span>
          </button>

          <button
            type="button"
            onClick={onEdit}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-xs font-medium"
          >
            <Pencil className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("common.edit")}</span>
          </button>

          <button
            type="button"
            onClick={onRevealKey}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-xs font-medium"
          >
            <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("cc.accounts.action.reveal")}</span>
          </button>

          <button
            type="button"
            onClick={onDelete}
            className="btn-danger p-1.5"
            title={t("cc.accounts.action.delete")}
            aria-label={t("cc.accounts.action.delete")}
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
          </button>
        </div>
      </div>

      <div className="flex-1 min-h-0 overflow-y-auto p-3.5 space-y-3.5">
        {testBanner && (
          <div
            role="status"
            className={`flex items-start justify-between gap-2 rounded-[var(--r-md)] border px-3 py-2 text-xs ${
              testBanner.result.ok
                ? (testBanner.result.models ?? 0) === 0
                  ? "border-[var(--warn)] bg-[var(--warn-bg)] text-[var(--warn)]"
                  : "border-[var(--ok)]/40 bg-[var(--ok-bg)] text-[var(--ok)]"
                : "border-[var(--bad)]/40 bg-[var(--bad-bg)] text-[var(--bad)]"
            }`}
          >
            <span className="break-words">
              {testBanner.result.ok
                ? (testBanner.result.models ?? 0) === 0
                  ? t(
                      "cc.accounts.testEmpty",
                      testBanner.result.status ?? 200,
                      testBanner.result.latency_ms,
                    )
                  : t(
                      "cc.accounts.testOk",
                      testBanner.result.status ?? 200,
                      testBanner.result.models ?? 0,
                      testBanner.result.latency_ms,
                    )
                : t(
                    "cc.accounts.testFail",
                    testBanner.result.error || `HTTP ${testBanner.result.status ?? 0}`,
                  )}{" "}
              <span className="opacity-75 tabular-nums">
                ({formatDateTime(testBanner.at, locale)})
              </span>
            </span>
            <button
              type="button"
              onClick={onDismissTest}
              className="shrink-0 opacity-75 hover:opacity-100"
              aria-label={t("common.close")}
            >
              <X className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          </div>
        )}

        {errorLines.length > 0 && (
          <div className="rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)] space-y-0.5">
            {errorLines.map((line, i) => (
              <div key={i} className="break-words">
                {line}
              </div>
            ))}
          </div>
        )}

        <section className="space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-xs font-semibold text-[var(--text-1)]">{t("cc.accounts.quotaSection")}</h3>
            {account.quota && (
              <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                {quotaView?.lowBalance && (
                  <Badge tone="warn">{t("cc.accounts.lowBalanceBadge")}</Badge>
                )}
                {exceededWindowLabel && (
                  <Badge tone="bad">
                    {t("cc.accounts.exceededBadge", exceededWindowLabel)}
                  </Badge>
                )}
                {account.quota.billing_period_end && (
                  <span className="text-[var(--text-3)] tabular-nums">
                    {t(
                      "cc.accounts.billingPeriod",
                      formatDateTime(account.quota.billing_period_end, locale),
                    )}
                  </span>
                )}
                {account.quota.last_checked && (
                  <span className="text-[var(--text-3)] tabular-nums">
                    · {t("cc.accounts.lastChecked", formatDateTime(account.quota.last_checked, locale))}
                  </span>
                )}
              </div>
            )}
          </div>

          <div className="grid grid-cols-2 md:grid-cols-4 gap-2">
            <div className="panel-subtle p-2.5 space-y-0.5">
              <div className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.credit.monthly")}</div>
              <div
                className={`font-mono text-sm font-semibold tabular-nums ${
                  quotaView?.lowBalance ? "text-[var(--warn)]" : "text-[var(--text-1)]"
                }`}
              >
                {formatUSD(account.quota?.monthly_credits, locale)}
              </div>
            </div>

            <div className="panel-subtle p-2.5 space-y-0.5">
              <div className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.credit.purchased")}</div>
              <div className="font-mono text-sm font-semibold tabular-nums text-[var(--text-1)]">
                {formatUSD(account.quota?.purchased_credits, locale)}
              </div>
            </div>

            <div className="panel-subtle p-2.5 space-y-0.5">
              <div className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.credit.free")}</div>
              <div className="font-mono text-sm font-semibold tabular-nums text-[var(--text-1)]">
                {formatUSD(account.quota?.free_credits, locale)}
              </div>
            </div>

            <div className="panel-subtle p-2.5 space-y-0.5">
              <div className="flex items-center justify-between gap-1 text-[11px] text-[var(--text-3)]">
                <span className="truncate">{t("cc.accounts.credit.autoPause")}</span>
                <button
                  type="button"
                  onClick={onAdjustPauseFloor}
                  className="inline-flex items-center gap-0.5 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--accent-text)] hover:border-[var(--accent-border)] shrink-0"
                >
                  <SlidersHorizontal className="h-2.5 w-2.5" strokeWidth={1.75} />
                  <span>{t("cc.accounts.credit.adjust")}</span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-1.5 font-mono text-sm font-semibold tabular-nums text-[var(--text-1)]">
                <span>{pauseFloorText}</span>
                {account.paused && <Badge tone="warn">{t("cc.accounts.credit.triggered")}</Badge>}
              </div>
            </div>
          </div>

          {!account.quota ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-dashed border-[var(--border-2)] px-3 py-2.5 text-xs">
              <div className="space-y-0.5">
                <div className="text-[var(--text-2)]">{t("cc.accounts.quotaNotSynced")}</div>
                <div className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.quotaPendingHint")}</div>
              </div>
              <button
                type="button"
                disabled={refreshingQuota}
                onClick={onRefreshQuota}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              >
                <RefreshCw className={`h-3 w-3 ${refreshingQuota ? "animate-spin" : ""}`} strokeWidth={1.75} />
                <span>{t("cc.accounts.quotaFetchNow")}</span>
              </button>
            </div>
          ) : (
            <div className="space-y-2.5">
              {quotaView?.fiveHour && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between text-xs tabular-nums">
                    <span className="text-[var(--text-2)]">{t("cc.accounts.window.5h")}</span>
                    <span className="font-mono text-[var(--text-1)]">
                      {Math.round(quotaView.fiveHour.pct)}%
                      {quotaView.fiveHour.used != null &&
                        quotaView.fiveHour.cap != null &&
                        quotaView.fiveHour.cap > 0 && (
                          <span className="text-[var(--text-2)]">
                            {" "}
                            ({formatUSD(quotaView.fiveHour.used, locale)} /{" "}
                            {formatUSD(quotaView.fiveHour.cap, locale)})
                          </span>
                        )}{" "}
                      · <span className="text-[var(--text-3)]">{fiveHourResetLabel}</span>
                    </span>
                  </div>
                  <progress
                    className="usage-meter"
                    data-tone={quotaView.fiveHour.tone}
                    max={100}
                    value={Math.min(100, Math.max(0, quotaView.fiveHour.pct))}
                  />
                </div>
              )}

              {quotaView?.daily && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between text-xs tabular-nums">
                    <span className="text-[var(--text-2)]">{t("cc.accounts.window.daily")}</span>
                    <span className="font-mono text-[var(--text-1)]">
                      {Math.round(quotaView.daily.pct)}%
                      {quotaView.daily.used != null &&
                        quotaView.daily.cap != null &&
                        quotaView.daily.cap > 0 && (
                          <span className="text-[var(--text-2)]">
                            {" "}
                            ({formatUSD(quotaView.daily.used, locale)} /{" "}
                            {formatUSD(quotaView.daily.cap, locale)})
                          </span>
                        )}{" "}
                      · <span className="text-[var(--text-3)]">{dailyResetLabel}</span>
                    </span>
                  </div>
                  <progress
                    className="usage-meter"
                    data-tone={quotaView.daily.tone}
                    max={100}
                    value={Math.min(100, Math.max(0, quotaView.daily.pct))}
                  />
                </div>
              )}

              {quotaView?.weekly && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between text-xs tabular-nums">
                    <span className="text-[var(--text-2)]">{t("cc.accounts.window.weekly")}</span>
                    <span className="font-mono text-[var(--text-1)]">
                      {Math.round(quotaView.weekly.pct)}%
                      {quotaView.weekly.used != null &&
                        quotaView.weekly.cap != null &&
                        quotaView.weekly.cap > 0 && (
                          <span className="text-[var(--text-2)]">
                            {" "}
                            ({formatUSD(quotaView.weekly.used, locale)} /{" "}
                            {formatUSD(quotaView.weekly.cap, locale)})
                          </span>
                        )}{" "}
                      · <span className="text-[var(--text-3)]">{weeklyResetLabel}</span>
                    </span>
                  </div>
                  <progress
                    className="usage-meter"
                    data-tone={quotaView.weekly.tone}
                    max={100}
                    value={Math.min(100, Math.max(0, quotaView.weekly.pct))}
                  />
                </div>
              )}

              {quotaView?.monthly && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between text-xs tabular-nums">
                    <span className="text-[var(--text-2)]">{t("cc.accounts.window.monthly")}</span>
                    <span className="font-mono text-[var(--text-1)]">
                      {Math.round(quotaView.monthly.pct)}% ({formatUSD(quotaView.monthly.used, locale)} /{" "}
                      {formatUSD(quotaView.monthly.cap, locale)})
                    </span>
                  </div>
                  <progress
                    className="usage-meter"
                    data-tone={quotaView.monthly.tone}
                    max={100}
                    value={Math.min(100, Math.max(0, quotaView.monthly.pct))}
                  />
                </div>
              )}

              {account.quota.moat && (
                <div className="panel-subtle flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-[11px]">
                  <span className="font-semibold text-[var(--text-1)]">
                    {t("cc.accounts.moatSummary.title")}
                  </span>
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[var(--text-2)] tabular-nums">
                    {account.quota.moat.interval && (
                      <span>{t("cc.accounts.moatSummary.interval", account.quota.moat.interval)}</span>
                    )}
                    {account.quota.moat.current_period_end &&
                      !isZeroGoTime(account.quota.moat.current_period_end) && (
                        <span>
                          {t(
                            "cc.accounts.moatSummary.periodEnd",
                            formatCmdCodeDateTimeWithYear(account.quota.moat.current_period_end, locale),
                          )}
                        </span>
                      )}
                    {account.quota.moat.savings_total_usd !== undefined && (
                      <span className="font-mono">
                        {t(
                          "cc.accounts.moatSummary.savings",
                          formatUSD(account.quota.moat.savings_total_usd, locale),
                        )}
                      </span>
                    )}
                    {Array.isArray(account.quota.moat.discounts) &&
                      account.quota.moat.discounts.length > 0 && (
                        <span>
                          {t(
                            "cc.accounts.moatSummary.discounts",
                            formatNumber(account.quota.moat.discounts.length, locale),
                          )}
                        </span>
                      )}
                    {account.quota.moat.cancel_at_period_end && (
                      <Badge tone="warn">{t("cc.accounts.cancelAtPeriodEnd")}</Badge>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </section>

        {account.boosted && boostedModels.length > 0 && (
          <section className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] overflow-hidden">
            <button
              type="button"
              aria-expanded={boostedOpen}
              onClick={() =>
                setBoostedOpenById((prev) => ({
                  ...prev,
                  [account.id]: !(prev[account.id] ?? false),
                }))
              }
              className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-xs font-semibold text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors"
            >
              <span className="inline-flex items-center gap-1.5">
                <ChevronRight
                  className={`h-3.5 w-3.5 text-[var(--text-3)] transition-transform ${
                    boostedOpen ? "rotate-90" : ""
                  }`}
                  strokeWidth={1.75}
                />
                <span>{t("cc.accounts.boosted.title")}</span>
              </span>
              <span className="font-mono text-[11px] font-normal text-[var(--text-2)] tabular-nums">
                {t(
                  "cc.accounts.boosted.summary",
                  formatNumber(boostedModels.length, locale),
                  formatCreditValue(account.boosted.standard_usd, locale),
                )}
              </span>
            </button>
            {boostedOpen && (
              <div className="border-t border-[var(--border-1)] bg-[var(--surface)] p-2.5 space-y-2">
                <DataTable
                  rows={boostedModels}
                  columns={boostedColumns}
                  rowKey={(m) => m.id}
                  maxHeightClass="max-h-64"
                />
                {account.boosted.standard_models > 0 && (
                  <p className="text-[11px] text-[var(--text-3)]">
                    {t(
                      "cc.accounts.boosted.standardNote",
                      formatNumber(account.boosted.standard_models, locale),
                      formatCreditValue(account.boosted.standard_usd, locale),
                    )}
                  </p>
                )}
              </div>
            )}
          </section>
        )}

        <section className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] overflow-hidden">
          <button
            type="button"
            aria-expanded={modelsOpen}
            onClick={() =>
              setModelsOpenById((prev) => ({
                ...prev,
                [account.id]: !(prev[account.id] ?? true),
              }))
            }
            className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-xs font-semibold text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors"
          >
            <span className="inline-flex items-center gap-1.5">
              <ChevronRight
                className={`h-3.5 w-3.5 text-[var(--text-3)] transition-transform ${
                  modelsOpen ? "rotate-90" : ""
                }`}
                strokeWidth={1.75}
              />
              <span>
                {t(
                  "cc.accounts.availModels.title",
                  formatNumber(account.available_model_count ?? account.available_models.length, locale),
                )}
              </span>
            </span>
            {modelSearch.trim() !== "" && account.available_models.length > 0 && (
              <span className="font-mono text-[11px] font-normal text-[var(--text-3)] tabular-nums">
                {formatNumber(filteredModels.length, locale)} /{" "}
                {formatNumber(account.available_models.length, locale)}
              </span>
            )}
          </button>
          {modelsOpen && (
            <div className="border-t border-[var(--border-1)] bg-[var(--surface)] p-2.5 space-y-2">
              {account.available_models.length === 0 ? (
                <p className="text-xs text-[var(--text-3)]">{t("cc.accounts.availModels.empty")}</p>
              ) : (
                <>
                  <div className="relative">
                    <Search
                      className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                      strokeWidth={1.75}
                    />
                    <input
                      type="text"
                      value={modelSearch}
                      onChange={(e) =>
                        setModelSearchById((prev) => ({ ...prev, [account.id]: e.target.value }))
                      }
                      placeholder={t("cc.accounts.availModels.searchPlaceholder")}
                      aria-label={t("cc.accounts.availModels.searchPlaceholder")}
                      className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] pl-8 pr-7 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
                    />
                    {modelSearch && (
                      <button
                        type="button"
                        onClick={() =>
                          setModelSearchById((prev) => ({ ...prev, [account.id]: "" }))
                        }
                        aria-label={t("cc.accounts.clearSearch")}
                        className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                      >
                        <X className="h-3 w-3" strokeWidth={1.75} />
                      </button>
                    )}
                  </div>

                  {filteredModels.length === 0 ? (
                    <p className="py-2 text-center text-xs text-[var(--text-3)]">
                      {t("cc.accounts.availModels.noMatch")}
                    </p>
                  ) : (
                    <div className="max-h-60 overflow-y-auto divide-y divide-[var(--border-1)] rounded-[var(--r-sm)] border border-[var(--border-1)]">
                      {filteredModels.map((entry) => (
                        <button
                          key={entry.id}
                          type="button"
                          onClick={() => void handleCopyModel(entry.id)}
                          title={t("cc.models.copyId")}
                          className="flex w-full flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-left hover:bg-[var(--surface-2)] transition-colors"
                        >
                          <div className="min-w-0 flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                            <span className="font-mono text-xs font-medium text-[var(--text-1)] truncate">
                              {entry.id}
                            </span>
                            {entry.name && entry.name !== entry.id && (
                              <span className="text-[11px] text-[var(--text-3)] truncate">
                                {entry.name}
                              </span>
                            )}
                          </div>
                          <div className="flex shrink-0 flex-wrap items-center gap-1">
                            {entry.category && (
                              <span className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--text-2)]">
                                {entry.category}
                              </span>
                            )}
                            {entry.contextWindow !== undefined && (
                              <span className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--text-2)] tabular-nums">
                                {t(
                                  "cc.accounts.availModels.contextShort",
                                  formatCompact(entry.contextWindow, locale),
                                )}
                              </span>
                            )}
                            {entry.vision && (
                              <Badge tone="neutral" className="!text-[10px]">
                                {t("cc.models.badge.vision")}
                              </Badge>
                            )}
                            {entry.thinking && (
                              <Badge tone="accent" className="!text-[10px]">
                                {t("cc.models.badge.thinking")}
                              </Badge>
                            )}
                          </div>
                        </button>
                      ))}
                    </div>
                  )}
                </>
              )}
            </div>
          )}
        </section>

        <AccountUsageSection
          account={account}
          refreshingQuota={refreshingQuota}
          onRefreshQuota={onRefreshQuota}
          cycleSource={cycleSource}
          onCycleSourceChange={(next) =>
            setCycleSourceById((prev) => ({ ...prev, [account.id]: next }))
          }
          historyOpen={historyOpen}
          onHistoryOpenChange={(next) =>
            setHistoryOpenById((prev) => ({ ...prev, [account.id]: next }))
          }
        />
      </div>
    </div>
  );
}
