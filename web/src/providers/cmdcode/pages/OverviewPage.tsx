import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  ArrowDownUp,
  Boxes,
  Check,
  Copy,
  Database,
  Gauge,
  Pause,
  Radio,
  RefreshCw,
  Shield,
  Users,
  Zap,
} from "lucide-react";
import { cmdcodeApi } from "../api";
import {
  accountStatusTone,
  CMDCODE_OPEN_DETAIL_STORAGE_KEY,
  CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY,
  formatCmdCodeDateTimeWithYear,
  formatCmdCodePeriodRange,
  formatCmdCodePlan,
  formatUSD,
  quotaProgressTone,
  resolveCurrentCycle,
} from "../helpers";
import type { CmdCodeAccount, CmdCodeOverview } from "../types";
import { useI18n } from "../../../i18n";
import {
  copyText,
  formatCompact,
  formatNumber,
  formatTimeOnly,
  formatUptime,
  isZeroGoTime,
} from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { MetricCard } from "../../../components/MetricCard";
import { useToast } from "../../../components/Toast";

interface RouteEntry {
  method: "POST";
  path: string;
  descKey: string;
}

const GATEWAY_ROUTES: readonly RouteEntry[] = [
  { method: "POST", path: "/v1/chat/completions", descKey: "cc.overview.route.chat" },
  { method: "POST", path: "/v1/responses", descKey: "cc.overview.route.responses" },
  { method: "POST", path: "/v1/messages", descKey: "cc.overview.route.messages" },
  { method: "POST", path: "/v1/web-search", descKey: "cc.overview.route.webSearch" },
  { method: "POST", path: "/v1/web-fetch", descKey: "cc.overview.route.webFetch" },
];

export function CmdCodeOverviewPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [overview, setOverview] = useState<CmdCodeOverview | null>(null);
  const [accounts, setAccounts] = useState<CmdCodeAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [livePoll, setLivePoll] = useState(true);
  const [lastRefreshed, setLastRefreshed] = useState("");
  const [copiedPath, setCopiedPath] = useState("");
  const [cycleSource, setCycleSource] = useState<"local" | "upstream">("local");

  const load = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      if (!silent) setLoading(true);
      try {
        const [ov, accts] = await Promise.all([
          cmdcodeApi.getOverview(signal),
          cmdcodeApi.listAccounts(signal),
        ]);
        if (signal?.aborted) return;
        setOverview(ov);
        setAccounts(accts.accounts ?? []);
        setLastRefreshed(formatTimeOnly(new Date().toISOString(), locale));
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        if (!silent) {
          pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
        }
      } finally {
        if (!signal?.aborted && !silent) setLoading(false);
      }
    },
    [locale, pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  useEffect(() => {
    if (!livePoll) return undefined;
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        void load(undefined, true);
      }
    }, 5000);
    return () => window.clearInterval(timer);
  }, [livePoll, load]);

  const handleCopyPath = useCallback(
    async (path: string) => {
      const ok = await copyText(path);
      if (ok) {
        setCopiedPath(path);
        pushToast(`${t("common.copied")}: ${path}`, "ok");
        window.setTimeout(() => setCopiedPath((prev) => (prev === path ? "" : prev)), 1500);
      } else {
        pushToast(t("common.copyFailed"), "bad");
      }
    },
    [pushToast, t],
  );

  const accountColumns = useMemo<ColumnDef<CmdCodeAccount>[]>(
    () => [
      {
        key: "name",
        header: t("cc.overview.col.account"),
        render: (a) => (
          <div className="min-w-[120px]">
            <div className="font-medium text-[var(--text-1)] truncate max-w-[160px]">{a.name}</div>
            <div className="font-mono text-[11px] text-[var(--text-3)]">{a.key_masked}</div>
          </div>
        ),
      },
      {
        key: "status",
        header: t("common.status"),
        render: (a) => (
          <Badge tone={accountStatusTone(a.status)}>{t(`cc.accounts.status.${a.status}`)}</Badge>
        ),
      },
      {
        key: "plan",
        header: t("cc.overview.col.plan"),
        render: (a) => (
          <span className="font-mono text-xs text-[var(--text-2)]">
            {formatCmdCodePlan(a.quota?.plan)}
          </span>
        ),
      },
      {
        key: "monthly",
        header: t("cc.overview.col.monthly"),
        align: "right",
        render: (a) => (
          <span className="font-mono text-xs tabular-nums text-[var(--text-1)]">
            {formatUSD(a.quota?.monthly_credits, locale)}
          </span>
        ),
      },
      {
        key: "win5h",
        header: t("cc.overview.col.win5h"),
        align: "right",
        render: (a) => {
          const pct = a.quota?.five_hour_pct;
          if (pct === undefined || pct === null || !Number.isFinite(pct)) {
            return <span className="text-xs text-[var(--text-3)]">—</span>;
          }
          const tone = quotaProgressTone(pct);
          return (
            <span
              className={`font-mono text-xs tabular-nums ${
                tone === "bad"
                  ? "text-[var(--bad)]"
                  : tone === "warn"
                    ? "text-[var(--warn)]"
                    : "text-[var(--text-2)]"
              }`}
            >
              {Math.round(pct)}%
            </span>
          );
        },
      },
      {
        key: "winWeekly",
        header: t("cc.overview.col.winWeekly"),
        align: "right",
        render: (a) => {
          const pct = a.quota?.weekly_pct;
          if (pct === undefined || pct === null || !Number.isFinite(pct)) {
            return <span className="text-xs text-[var(--text-3)]">—</span>;
          }
          const tone = quotaProgressTone(pct);
          return (
            <span
              className={`font-mono text-xs tabular-nums ${
                tone === "bad"
                  ? "text-[var(--bad)]"
                  : tone === "warn"
                    ? "text-[var(--warn)]"
                    : "text-[var(--text-2)]"
              }`}
            >
              {Math.round(pct)}%
            </span>
          );
        },
      },
      {
        key: "requests",
        header: t("cc.overview.col.requests"),
        align: "right",
        render: (a) => (
          <span className="font-mono text-xs tabular-nums">{formatNumber(a.requests, locale)}</span>
        ),
      },
      {
        key: "tokens",
        header: t("cc.overview.col.tokens"),
        align: "right",
        render: (a) => (
          <span className="font-mono text-xs tabular-nums text-[var(--text-2)]">
            {formatCompact(a.prompt_tokens + a.completion_tokens, locale)}
          </span>
        ),
      },
    ],
    [locale, t],
  );

  const periodLabels = {
    from: (shortDate: string) => t("cc.accounts.cycle.periodFrom", shortDate),
    until: (shortDate: string) => t("cc.accounts.cycle.periodUntil", shortDate),
    historyFallback: t("cc.accounts.cycle.historyFallback"),
    unavailable: t("cc.accounts.cycle.periodUnavailable"),
    unsynced: t("cc.accounts.cycle.periodUnsynced"),
  };
  const openAccountDetail = (accountId: string) => {
    try {
      window.localStorage.setItem(CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY, accountId);
      window.localStorage.setItem(CMDCODE_OPEN_DETAIL_STORAGE_KEY, "1");
    } catch {
      // Ignore storage quota / private-browsing failures.
    }
    if (window.location.hash !== "#cmdcode/accounts") {
      window.location.hash = "#cmdcode/accounts";
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("cc.overview.title")}
          </h1>
          {overview && (
            <Badge tone={overview.enabled ? "ok" : "neutral"}>
              {overview.enabled ? t("common.enabled") : t("common.disabled")}
            </Badge>
          )}
          {overview?.base_url && (
            <span className="hidden md:inline font-mono text-[11px] text-[var(--text-3)] truncate max-w-[260px]">
              {overview.base_url}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {lastRefreshed && (
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              {lastRefreshed}
            </span>
          )}

          <button
            type="button"
            aria-pressed={livePoll}
            onClick={() => setLivePoll((prev) => !prev)}
            className={`inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium ${
              livePoll ? "btn-soft-emerald" : "btn-secondary"
            }`}
          >
            {livePoll ? (
              <Radio className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>{livePoll ? t("cc.overview.live5s") : t("cc.overview.paused")}</span>
          </button>

          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium disabled:opacity-60"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      {overview && !overview.enabled && (
        <div
          role="status"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--warn)] bg-[var(--warn-bg)] px-3 py-1.5 text-xs text-[var(--warn)]"
        >
          {t("cc.overview.disabledNotice")}
        </div>
      )}

      <div className="shrink-0 grid grid-cols-2 lg:grid-cols-4 gap-2.5">
        <MetricCard
          label={t("cc.overview.kpi.requests")}
          value={overview ? formatNumber(overview.usage.total_requests, locale) : "—"}
          sub={overview ? t("cc.overview.kpi.uptime", formatUptime(overview.uptime_seconds)) : undefined}
          icon={<Activity className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.promptTokens")}
          value={overview ? formatCompact(overview.usage.prompt_tokens, locale) : "—"}
          title={overview ? formatNumber(overview.usage.prompt_tokens, locale) : undefined}
          icon={<ArrowDownUp className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.completionTokens")}
          value={overview ? formatCompact(overview.usage.completion_tokens, locale) : "—"}
          title={overview ? formatNumber(overview.usage.completion_tokens, locale) : undefined}
          icon={<Zap className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.cacheTokens")}
          value={
            overview
              ? `${formatCompact(overview.usage.cache_read_tokens, locale)} / ${formatCompact(overview.usage.cache_write_tokens, locale)}`
              : "—"
          }
          sub={
            overview
              ? t(
                  "cc.overview.kpi.cacheSub",
                  formatNumber(overview.usage.cache_read_tokens, locale),
                  formatNumber(overview.usage.cache_write_tokens, locale),
                )
              : undefined
          }
          icon={<Database className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.accounts")}
          value={
            overview
              ? `${formatNumber(overview.accounts.active, locale)} / ${formatNumber(overview.accounts.total, locale)}`
              : "—"
          }
          tone={
            overview
              ? overview.accounts.active > 0
                ? "ok"
                : overview.accounts.total > 0
                  ? "warn"
                  : "default"
              : "default"
          }
          sub={
            overview
              ? t(
                  "cc.overview.kpi.accountsSub",
                  formatNumber(overview.accounts.enabled, locale),
                  formatNumber(overview.accounts.rate_limited, locale),
                  formatNumber(overview.accounts.paused, locale),
                )
              : undefined
          }
          icon={<Users className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.quotas")}
          value={
            overview
              ? `${formatNumber(overview.quotas.synced, locale)} / ${formatNumber(overview.accounts.total, locale)}`
              : "—"
          }
          tone={overview && overview.quotas.exceeded > 0 ? "warn" : "default"}
          sub={
            overview
              ? !isZeroGoTime(overview.quotas.last_checked_at)
                ? t(
                    "cc.overview.kpi.quotasSubWithTime",
                    formatNumber(overview.quotas.exceeded, locale),
                    formatNumber(overview.quotas.low_balance, locale),
                    formatTimeOnly(overview.quotas.last_checked_at, locale),
                  )
                : t(
                    "cc.overview.kpi.quotasSub",
                    formatNumber(overview.quotas.exceeded, locale),
                    formatNumber(overview.quotas.low_balance, locale),
                  )
              : undefined
          }
          icon={<Gauge className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.models")}
          value={
            overview
              ? `${formatNumber(overview.models.available, locale)} / ${formatNumber(overview.models.loaded, locale)}`
              : "—"
          }
          sub={
            overview
              ? t(
                  "cc.overview.kpi.modelsSub",
                  formatNumber(overview.models.loaded, locale),
                  overview.new_models_default === "hide"
                    ? t("cc.overview.newModelsHide")
                    : t("cc.overview.newModelsExpose"),
                )
              : undefined
          }
          icon={<Boxes className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("cc.overview.kpi.policy")}
          value={overview ? overview.zdr.toUpperCase() : "—"}
          sub={
            overview
              ? t(
                  "cc.overview.kpi.policySub",
                  overview.disable_session_identity ? t("common.yes") : t("common.no"),
                )
              : undefined
          }
          icon={<Shield className="h-4 w-4" strokeWidth={1.75} />}
        />
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[440px_1fr] gap-2.5">
        <section className="panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.overview.routesTitle")}</h2>
            <Badge tone="accent" className="font-mono">
              /cmdcode/v1/*
            </Badge>
          </div>
          <div className="flex-1 min-h-0 overflow-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5">{t("cc.overview.routesColMethod")}</th>
                  <th className="px-2.5 py-1.5">{t("cc.overview.routesColPath")}</th>
                  <th className="px-2.5 py-1.5">{t("cc.overview.routesColDesc")}</th>
                  <th className="px-2.5 py-1.5 text-right">{t("common.copy")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {GATEWAY_ROUTES.map((route) => (
                  <tr key={route.path} className="hover:bg-[var(--surface-2)] transition-colors">
                    <td className="px-2.5 py-2">
                      <Badge tone="accent" className="font-mono">
                        {route.method}
                      </Badge>
                    </td>
                    <td className="px-2.5 py-2 font-mono text-[11.5px] font-medium text-[var(--text-1)] whitespace-nowrap">
                      {route.path}
                    </td>
                    <td className="px-2.5 py-2 text-[var(--text-2)]">{t(route.descKey)}</td>
                    <td className="px-2.5 py-2 text-right">
                      <button
                        type="button"
                        onClick={() => void handleCopyPath(route.path)}
                        className="inline-flex items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        title={t("common.copy")}
                        aria-label={`${t("common.copy")} ${route.path}`}
                      >
                        {copiedPath === route.path ? (
                          <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                        ) : (
                          <Copy className="h-3 w-3" strokeWidth={1.75} />
                        )}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-1.5 text-[11px] text-[var(--text-3)]">
            {t("cc.overview.prefixNote")}
          </div>
        </section>

        <div className="flex flex-col gap-2.5 min-h-0">
          {accounts.length > 0 && (
            <section className="panel-surface flex flex-col min-h-0 max-h-[42%] overflow-hidden">
              <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("cc.overview.cycle.title")}
                </h2>
                <div className="seg-track inline-flex shrink-0 gap-0.5 p-0.5" role="group">
                  {(["local", "upstream"] as const).map((source) => {
                    const active = cycleSource === source;
                    return (
                      <button
                        key={source}
                        type="button"
                        aria-pressed={active}
                        onClick={() => setCycleSource(source)}
                        className={`seg-tab px-2 py-0.5 text-[11px] transition-colors ${
                          active ? "seg-tab-active font-semibold" : "font-medium"
                        }`}
                      >
                        {source === "local"
                          ? t("cc.overview.cycle.sourceLocal")
                          : t("cc.overview.cycle.sourceUpstream")}
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="min-h-0 flex-1 overflow-auto">
                <table className="w-full border-collapse text-left text-xs">
                  <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                    <tr className="border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                      <th className="px-2.5 py-1.5">{t("cc.overview.cycle.account")}</th>
                      <th className="px-2.5 py-1.5">{t("cc.overview.cycle.period")}</th>
                      <th className="px-2.5 py-1.5 text-right">{t("cc.accounts.usage.requests")}</th>
                      <th className="px-2.5 py-1.5 text-right">{t("cc.accounts.usage.ioTokens")}</th>
                      <th className="px-2.5 py-1.5 text-right">
                        {cycleSource === "upstream"
                          ? t("cc.accounts.cycle.credits")
                          : t("cc.accounts.usage.cacheTokens")}
                      </th>
                      <th className="px-2.5 py-1.5 text-right">{t("cc.accounts.cycle.tokens")}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-1)]">
                    {accounts.map((account) => {
                      const current = resolveCurrentCycle(account);
                      const period = formatCmdCodePeriodRange(
                        current.period_start,
                        current.period_end,
                        Boolean(account.quota),
                        "",
                        periodLabels,
                        locale,
                        (iso) => formatCmdCodeDateTimeWithYear(iso, locale),
                      );
                      const accountCell = (
                        <td className="px-2.5 py-1.5">
                          <button
                            type="button"
                            title={account.name}
                            onClick={() => openAccountDetail(account.id)}
                            className="max-w-[180px] truncate text-left font-medium text-[var(--text-1)] underline-offset-2 hover:text-[var(--accent-text)] hover:underline"
                          >
                            {account.name}
                          </button>
                        </td>
                      );
                      const periodCell = (
                        <td className="whitespace-nowrap px-2.5 py-1.5" title={period.title || undefined}>
                          <span className="text-[var(--text-3)]">{period.label}</span>
                        </td>
                      );
                      if (cycleSource === "upstream") {
                        const upstream = account.quota?.usage ?? null;
                        if (!upstream) {
                          return (
                            <tr key={account.id}>
                              {accountCell}
                              {periodCell}
                              <td className="px-2.5 py-1.5 text-right text-[var(--text-3)]">—</td>
                              <td className="px-2.5 py-1.5 text-right text-[var(--text-3)]">—</td>
                              <td className="px-2.5 py-1.5 text-right text-[var(--text-3)]">—</td>
                              <td className="px-2.5 py-1.5 text-right text-[var(--text-3)]">—</td>
                            </tr>
                          );
                        }
                        const inputTokens = Number(upstream.total_tokens_in ?? 0) || 0;
                        const outputTokens = Number(upstream.total_tokens_out ?? 0) || 0;
                        const totalTokens = inputTokens + outputTokens;
                        const requestTitle = t(
                          "cc.accounts.cycle.upstreamReqDetail",
                          formatNumber(Number(upstream.completed_count ?? 0) || 0, locale),
                          formatNumber(Number(upstream.failed_count ?? 0) || 0, locale),
                        );
                        return (
                          <tr key={account.id}>
                            {accountCell}
                            {periodCell}
                            <td
                              className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                              title={requestTitle}
                            >
                              {formatNumber(Number(upstream.total_count ?? 0) || 0, locale)}
                            </td>
                            <td
                              className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                              title={`${formatNumber(inputTokens, locale)} / ${formatNumber(outputTokens, locale)}`}
                            >
                              {formatCompact(inputTokens, locale)} / {formatCompact(outputTokens, locale)}
                            </td>
                            <td className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]">
                              {formatUSD(upstream.total_credits, locale)}
                            </td>
                            <td
                              className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                              title={formatNumber(totalTokens, locale)}
                            >
                              {formatCompact(totalTokens, locale)}
                            </td>
                          </tr>
                        );
                      }
                      const totalTokens = current.prompt_tokens + current.completion_tokens;
                      return (
                        <tr key={account.id}>
                          {accountCell}
                          {periodCell}
                          <td className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]">
                            {formatNumber(current.requests, locale)}
                          </td>
                          <td
                            className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                            title={`${formatNumber(current.prompt_tokens, locale)} / ${formatNumber(current.completion_tokens, locale)}`}
                          >
                            {formatCompact(current.prompt_tokens, locale)} / {formatCompact(current.completion_tokens, locale)}
                          </td>
                          <td
                            className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                            title={`${formatNumber(current.cache_read_tokens, locale)} / ${formatNumber(current.cache_write_tokens, locale)}`}
                          >
                            {formatCompact(current.cache_read_tokens, locale)} / {formatCompact(current.cache_write_tokens, locale)}
                          </td>
                          <td
                            className="whitespace-nowrap px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]"
                            title={formatNumber(totalTokens, locale)}
                          >
                            {formatCompact(totalTokens, locale)}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          <section className="panel-surface flex flex-1 flex-col min-h-0 overflow-hidden">
            <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.overview.accountsTitle")}</h2>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                {t("cc.accounts.countBadge", formatNumber(accounts.length, locale))}
              </span>
            </div>
            <DataTable
              rows={accounts}
              columns={accountColumns}
              rowKey={(a) => a.id}
              fillHeight
              emptyText={loading ? t("common.loading") : t("cc.accounts.emptyTitle")}
            />
          </section>
        </div>
      </div>
    </div>
  );
}
