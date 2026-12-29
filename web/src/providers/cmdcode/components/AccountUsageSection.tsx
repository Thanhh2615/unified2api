import { ChevronRight, RefreshCw } from "lucide-react";
import type { CmdCodeAccount, CmdCodeBillingCycleSnapshot } from "../types";
import {
  computeAllTimeTokens,
  formatCmdCodeDateTimeWithYear,
  formatCmdCodePeriodRange,
  formatUSD,
  hasUpstreamUsageError,
  resolveCurrentCycle,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { formatCompact, formatDateTime, formatNumber, isZeroGoTime } from "../../../lib/format";
import { Badge } from "../../../components/Badge";

export type CycleSource = "local" | "upstream";

function toCount(value: number | undefined | null): number {
  const parsed = Number(value ?? 0);
  return Number.isFinite(parsed) ? parsed : 0;
}

function UsageStatCell({ label, value, title }: { label: string; value: string; title?: string }) {
  return (
    <div className="panel-subtle p-2.5">
      <div className="text-[11px] text-[var(--text-3)]">{label}</div>
      <div
        title={title}
        className="mt-0.5 truncate font-mono text-sm font-semibold tabular-nums text-[var(--text-1)]"
      >
        {value}
      </div>
    </div>
  );
}

function CycleSourceToggle({
  value,
  onChange,
}: {
  value: CycleSource;
  onChange: (next: CycleSource) => void;
}) {
  const { t } = useI18n();
  const options: readonly CycleSource[] = ["local", "upstream"];
  return (
    <div className="seg-track inline-flex shrink-0 gap-0.5 p-0.5" role="group">
      {options.map((opt) => {
        const active = value === opt;
        return (
          <button
            key={opt}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(opt)}
            className={`seg-tab px-2 py-0.5 text-[11px] transition-colors ${
              active ? "seg-tab-active font-semibold" : "font-medium"
            }`}
          >
            {opt === "local"
              ? t("cc.accounts.cycle.sourceLocal")
              : t("cc.accounts.cycle.sourceUpstream")}
          </button>
        );
      })}
    </div>
  );
}

function CycleHistoryRow({
  cycle,
  includeUpstream,
  periodLabel,
  periodTitle,
}: {
  cycle: CmdCodeBillingCycleSnapshot;
  includeUpstream: boolean;
  periodLabel: string;
  periodTitle: string;
}) {
  const { t, locale } = useI18n();
  const requests = toCount(cycle.requests);
  const promptTokens = toCount(cycle.prompt_tokens);
  const completionTokens = toCount(cycle.completion_tokens);
  const cacheReadTokens = toCount(cycle.cache_read_tokens);
  const cacheWriteTokens = toCount(cycle.cache_write_tokens);
  const totalTokens = promptTokens + completionTokens;
  const upstreamIn = toCount(cycle.upstream?.total_tokens_in);
  const upstreamOut = toCount(cycle.upstream?.total_tokens_out);
  const upstreamTotal = upstreamIn + upstreamOut;
  const upstreamTitle = t(
    "cc.accounts.cycle.upstreamCreditsTip",
    formatUSD(cycle.upstream?.total_credits, locale),
  );
  return (
    <tr className="border-b border-[var(--border-1)] last:border-b-0">
      <td className="whitespace-nowrap px-2.5 py-1.5 text-[var(--text-2)]" title={periodTitle}>
        {periodLabel}
      </td>
      <td className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]">
        {formatNumber(requests, locale)}
      </td>
      <td
        className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
        title={`${formatNumber(promptTokens, locale)} / ${formatNumber(completionTokens, locale)}`}
      >
        {formatCompact(promptTokens, locale)} / {formatCompact(completionTokens, locale)}
      </td>
      <td
        className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
        title={`${formatNumber(cacheReadTokens, locale)} / ${formatNumber(cacheWriteTokens, locale)}`}
      >
        {formatCompact(cacheReadTokens, locale)} / {formatCompact(cacheWriteTokens, locale)}
      </td>
      <td
        className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
        title={formatNumber(totalTokens, locale)}
      >
        {formatCompact(totalTokens, locale)}
      </td>
      {includeUpstream && (
        <td
          className={`whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums ${
            cycle.upstream ? "text-[var(--text-1)]" : "text-[var(--text-3)]"
          }`}
          title={cycle.upstream ? upstreamTitle : undefined}
        >
          {cycle.upstream ? formatCompact(upstreamTotal, locale) : "—"}
        </td>
      )}
    </tr>
  );
}

export function AccountUsageSection({
  account,
  refreshingQuota,
  onRefreshQuota,
  cycleSource,
  onCycleSourceChange,
  historyOpen,
  onHistoryOpenChange,
}: {
  account: CmdCodeAccount;
  refreshingQuota: boolean;
  onRefreshQuota: () => void;
  cycleSource: CycleSource;
  onCycleSourceChange: (next: CycleSource) => void;
  historyOpen: boolean;
  onHistoryOpenChange: (next: boolean) => void;
}) {
  const { t, locale } = useI18n();

  const periodLabels = {
    from: (shortDate: string) => t("cc.accounts.cycle.periodFrom", shortDate),
    until: (shortDate: string) => t("cc.accounts.cycle.periodUntil", shortDate),
    historyFallback: t("cc.accounts.cycle.historyFallback"),
    unavailable: t("cc.accounts.cycle.periodUnavailable"),
    unsynced: t("cc.accounts.cycle.periodUnsynced"),
  };
  const formatTitle = (iso: string) => formatCmdCodeDateTimeWithYear(iso, locale);
  const current = resolveCurrentCycle(account);
  const periodRange = formatCmdCodePeriodRange(
    current.period_start,
    current.period_end,
    Boolean(account.quota),
    "",
    periodLabels,
    locale,
    formatTitle,
  );
  const upstreamUsage = account.quota?.usage ?? null;
  const history = Array.isArray(account.billing_cycles?.history)
    ? account.billing_cycles?.history ?? []
    : [];
  const hasUpstreamHistory = history.some((entry) => Boolean(entry?.upstream));
  const currentTokens = current.prompt_tokens + current.completion_tokens;
  const allTimeTokens = computeAllTimeTokens(account);
  const quota = account.quota;

  const upstreamIn = toCount(upstreamUsage?.total_tokens_in);
  const upstreamOut = toCount(upstreamUsage?.total_tokens_out);
  const upstreamTotal = upstreamIn + upstreamOut;
  const upstreamReqTitle = t(
    "cc.accounts.cycle.upstreamReqDetail",
    formatNumber(toCount(upstreamUsage?.completed_count), locale),
    formatNumber(toCount(upstreamUsage?.failed_count), locale),
  );
  const upstreamError = hasUpstreamUsageError(quota);
  const emptyMessage = !quota
    ? t("cc.accounts.cycle.upstreamUnsynced")
    : upstreamError
      ? t("cc.accounts.cycle.upstreamFailed")
      : t("cc.accounts.cycle.upstreamEmpty");
  const emptyActionLabel = !quota
    ? t("cc.accounts.quotaFetchNow")
    : upstreamError
      ? t("cc.common.retry")
      : t("cc.accounts.cycle.refreshOne");

  return (
    <section className="space-y-2">
      <h3 className="text-xs font-semibold text-[var(--text-1)]">{t("cc.accounts.usage.title")}</h3>

      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="text-xs font-semibold text-[var(--text-1)]">
              {t("cc.accounts.cycle.current")}
            </span>
            <span title={periodRange.title || undefined}>
              <Badge tone="neutral">{periodRange.label}</Badge>
            </span>
          </div>
          <CycleSourceToggle value={cycleSource} onChange={onCycleSourceChange} />
        </div>

        {cycleSource === "upstream" ? (
          upstreamUsage ? (
            <>
              <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
                <UsageStatCell
                  label={t("cc.accounts.usage.requests")}
                  value={formatNumber(toCount(upstreamUsage.total_count), locale)}
                  title={upstreamReqTitle}
                />
                <UsageStatCell
                  label={t("cc.accounts.usage.ioTokens")}
                  value={`${formatCompact(upstreamIn, locale)} / ${formatCompact(upstreamOut, locale)}`}
                  title={`${formatNumber(upstreamIn, locale)} / ${formatNumber(upstreamOut, locale)}`}
                />
                <UsageStatCell
                  label={t("cc.accounts.cycle.credits")}
                  value={formatUSD(upstreamUsage.total_credits, locale)}
                />
                <UsageStatCell
                  label={t("cc.accounts.cycle.tokens")}
                  value={formatCompact(upstreamTotal, locale)}
                  title={formatNumber(upstreamTotal, locale)}
                />
              </div>
              {quota?.last_checked && !isZeroGoTime(quota.last_checked) && (
                <div className="text-[11px] text-[var(--text-3)]">
                  {t(
                    "cc.accounts.cycle.upstreamNote",
                    formatCmdCodeDateTimeWithYear(quota.last_checked, locale),
                  )}
                </div>
              )}
            </>
          ) : (
            <div
              className={`flex flex-wrap items-center justify-between gap-3 rounded-[var(--r-md)] border border-dashed px-3 py-2.5 text-xs ${
                upstreamError
                  ? "border-[var(--warn)] bg-[var(--warn-bg)] text-[var(--warn)]"
                  : "border-[var(--border-2)] text-[var(--text-2)]"
              }`}
            >
              <span>{emptyMessage}</span>
              <button
                type="button"
                disabled={refreshingQuota}
                onClick={onRefreshQuota}
                className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1 text-[11px] font-medium disabled:opacity-50"
              >
                {refreshingQuota && <RefreshCw className="h-3 w-3 animate-spin" />}
                {emptyActionLabel}
              </button>
            </div>
          )
        ) : (
          <>
            <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
              <UsageStatCell
                label={t("cc.accounts.usage.requests")}
                value={formatNumber(current.requests, locale)}
              />
              <UsageStatCell
                label={t("cc.accounts.usage.ioTokens")}
                value={`${formatCompact(current.prompt_tokens, locale)} / ${formatCompact(current.completion_tokens, locale)}`}
                title={`${formatNumber(current.prompt_tokens, locale)} / ${formatNumber(current.completion_tokens, locale)}`}
              />
              <UsageStatCell
                label={t("cc.accounts.usage.cacheTokens")}
                value={`${formatCompact(current.cache_read_tokens, locale)} / ${formatCompact(current.cache_write_tokens, locale)}`}
                title={`${formatNumber(current.cache_read_tokens, locale)} / ${formatNumber(current.cache_write_tokens, locale)}`}
              />
              <UsageStatCell
                label={t("cc.accounts.cycle.tokens")}
                value={formatCompact(currentTokens, locale)}
                title={formatNumber(currentTokens, locale)}
              />
            </div>
            {current.requests > 0 && current.first_recorded_at && !isZeroGoTime(current.first_recorded_at) && (
              <div className="text-[11px] text-[var(--text-3)]">
                {t(
                  "cc.accounts.cycle.localNote",
                  formatCmdCodeDateTimeWithYear(current.first_recorded_at, locale),
                )}
              </div>
            )}
          </>
        )}

        {history.length > 0 && (
          <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)]">
            <button
              type="button"
              aria-expanded={historyOpen}
              onClick={() => onHistoryOpenChange(!historyOpen)}
              className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left"
            >
              <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--text-1)]">
                <ChevronRight
                  className={`h-3.5 w-3.5 transition-transform ${historyOpen ? "rotate-90" : ""}`}
                />
                {t("cc.accounts.cycle.historyTitle")}
              </span>
              <span className="font-mono text-[11px] tabular-nums text-[var(--text-3)]">
                {t("cc.accounts.cycle.historySummary", formatNumber(history.length, locale))}
              </span>
            </button>
            {historyOpen && (
              <div className="overflow-x-auto border-t border-[var(--border-1)]">
                <table className="w-full text-xs">
                  <thead>
                    <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                      <th className="px-2.5 py-1.5 text-left font-medium">
                        {t("cc.accounts.cycle.colPeriod")}
                      </th>
                      <th className="px-2.5 py-1.5 text-right font-medium">
                        {t("cc.accounts.usage.requests")}
                      </th>
                      <th className="px-2.5 py-1.5 text-right font-medium">
                        {t("cc.accounts.usage.ioTokens")}
                      </th>
                      <th className="px-2.5 py-1.5 text-right font-medium">
                        {t("cc.accounts.usage.cacheTokens")}
                      </th>
                      <th className="px-2.5 py-1.5 text-right font-medium">
                        {t("cc.accounts.cycle.tokens")}
                      </th>
                      {hasUpstreamHistory && (
                        <th className="px-2.5 py-1.5 text-right font-medium">
                          {t("cc.accounts.cycle.colUpstream")}
                        </th>
                      )}
                    </tr>
                  </thead>
                  <tbody>
                    {history.map((entry, index) => {
                      const entryPeriod = formatCmdCodePeriodRange(
                        entry.period_start,
                        entry.period_end,
                        false,
                        entry.first_recorded_at || entry.last_recorded_at,
                        periodLabels,
                        locale,
                        formatTitle,
                      );
                      return (
                        <CycleHistoryRow
                          key={`${entry.period_start ?? entry.first_recorded_at ?? "cycle"}-${index}`}
                          cycle={entry}
                          includeUpstream={hasUpstreamHistory}
                          periodLabel={entryPeriod.label}
                          periodTitle={entryPeriod.title}
                        />
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        )}

        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-semibold text-[var(--text-1)]">
              {t("cc.accounts.cycle.allTime")}
            </span>
            <div className="flex items-center gap-1.5 text-[11px] text-[var(--text-3)] tabular-nums">
              <span className={account.errors > 0 ? "font-semibold text-[var(--bad)]" : ""}>
                {t("cc.accounts.cycle.errors", formatNumber(account.errors, locale))}
              </span>
              <span>·</span>
              <span title={formatDateTime(account.last_used_at, locale)}>
                {t(
                  "cc.accounts.cycle.lastUsed",
                  formatDateTime(account.last_used_at, locale),
                )}
              </span>
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
            <UsageStatCell
              label={t("cc.accounts.usage.requests")}
              value={formatNumber(account.requests, locale)}
            />
            <UsageStatCell
              label={t("cc.accounts.usage.ioTokens")}
              value={`${formatCompact(account.prompt_tokens, locale)} / ${formatCompact(account.completion_tokens, locale)}`}
              title={`${formatNumber(account.prompt_tokens, locale)} / ${formatNumber(account.completion_tokens, locale)}`}
            />
            <UsageStatCell
              label={t("cc.accounts.usage.cacheTokens")}
              value={`${formatCompact(account.cache_read_tokens, locale)} / ${formatCompact(account.cache_write_tokens, locale)}`}
              title={`${formatNumber(account.cache_read_tokens, locale)} / ${formatNumber(account.cache_write_tokens, locale)}`}
            />
            <UsageStatCell
              label={t("cc.accounts.cycle.tokens")}
              value={formatCompact(allTimeTokens, locale)}
              title={formatNumber(allTimeTokens, locale)}
            />
          </div>
        </div>
      </div>
    </section>
  );
}
