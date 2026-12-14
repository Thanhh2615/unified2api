import { useCallback, useEffect, useMemo, useState } from "react";
import { RefreshCw, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { formatDurationMs, formatNumber, formatShortDate } from "../../../lib/format";
import { clearGeminiLogs, isGeminiRequestOk, listGeminiLogs, listGeminiRequests } from "../api";
import type { GeminiRequestLog, GeminiSystemLog } from "../types";

const PAGE_SIZE = 25;

export function LogsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [subTab, setSubTab] = useState<"requests" | "system">("requests");

  // Request history state
  const [requests, setRequests] = useState<GeminiRequestLog[]>([]);
  const [reqTotal, setReqTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [modelFilter, setModelFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "ok" | "fail">("all");
  const [reqLoading, setReqLoading] = useState(true);
  const [reqError, setReqError] = useState<string | null>(null);

  // System logs state
  const [logs, setLogs] = useState<GeminiSystemLog[]>([]);
  const [sourceFilter, setSourceFilter] = useState("");
  const [levelFilter, setLevelFilter] = useState("");
  const [queryFilter, setQueryFilter] = useState("");
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [logLoading, setLogLoading] = useState(false);
  const [logError, setLogError] = useState<string | null>(null);
  const [clearConfirmOpen, setClearConfirmOpen] = useState(false);
  const [clearing, setClearing] = useState(false);

  const loadRequests = useCallback(async () => {
    setReqLoading(true);
    setReqError(null);
    try {
      const res = await listGeminiRequests({
        limit: PAGE_SIZE,
        offset: (page - 1) * PAGE_SIZE,
        model: modelFilter.trim() || undefined,
        status: statusFilter,
      });
      setRequests(res.items ?? []);
      setReqTotal(res.total ?? 0);
    } catch (err) {
      setReqError(err instanceof Error ? err.message : String(err));
    } finally {
      setReqLoading(false);
    }
  }, [page, modelFilter, statusFilter]);

  const loadLogs = useCallback(async () => {
    setLogLoading(true);
    setLogError(null);
    try {
      const res = await listGeminiLogs({
        tail: 200,
        source: sourceFilter || undefined,
        level: levelFilter || undefined,
        q: queryFilter.trim() || undefined,
      });
      setLogs(res.items ?? []);
    } catch (err) {
      setLogError(err instanceof Error ? err.message : String(err));
    } finally {
      setLogLoading(false);
    }
  }, [sourceFilter, levelFilter, queryFilter]);

  useEffect(() => {
    if (subTab === "requests") {
      void loadRequests();
    } else {
      void loadLogs();
    }
  }, [subTab, loadRequests, loadLogs]);

  useEffect(() => {
    if (subTab !== "system" || !autoRefresh) return;
    const timer = window.setInterval(() => {
      void loadLogs();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [subTab, autoRefresh, loadLogs]);

  const availableSources = useMemo(() => {
    const set = new Set<string>();
    for (const item of logs) {
      if (item.source) set.add(item.source);
    }
    return Array.from(set).sort();
  }, [logs]);

  const handleClearLogs = async () => {
    setClearing(true);
    try {
      await clearGeminiLogs();
      setClearConfirmOpen(false);
      pushToast(t("gemini.logs.clearedToast"), "ok");
      await loadLogs();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setClearing(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-3">
      <div className="shrink-0 flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-base font-semibold text-[var(--text-1)]">
            {t("gemini.logs.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.logs.subtitle")}</p>
        </div>
        <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
          <button
            type="button"
            onClick={() => setSubTab("requests")}
            className={`rounded-[var(--r-sm)] px-3 py-1 text-xs font-medium transition-colors ${
              subTab === "requests"
                ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {t("gemini.logs.tabRequests")}
          </button>
          <button
            type="button"
            onClick={() => setSubTab("system")}
            className={`rounded-[var(--r-sm)] px-3 py-1 text-xs font-medium transition-colors ${
              subTab === "system"
                ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {t("gemini.logs.tabSystem")}
          </button>
        </div>
      </div>

      {subTab === "requests" ? (
        <>
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <input
                type="text"
                value={modelFilter}
                onChange={(e) => {
                  setPage(1);
                  setModelFilter(e.target.value);
                }}
                placeholder={t("gemini.logs.filterModel")}
                className="h-8 w-48 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
              <select
                value={statusFilter}
                onChange={(e) => {
                  setPage(1);
                  setStatusFilter(e.target.value as "all" | "ok" | "fail");
                }}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="all">{t("gemini.logs.filterStatusAll")}</option>
                <option value="ok">{t("gemini.logs.filterStatusOk")}</option>
                <option value="fail">{t("gemini.logs.filterStatusFail")}</option>
              </select>
            </div>
            <button
              type="button"
              onClick={() => void loadRequests()}
              disabled={reqLoading}
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${reqLoading ? "animate-spin" : ""}`} strokeWidth={1.75} />
              <span>{t("gemini.common.refresh")}</span>
            </button>
          </div>

          {reqError && (
            <div role="alert" className="shrink-0 panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
              {reqError}
            </div>
          )}

          <div className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
            <div className="flex-1 min-h-0 overflow-auto">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                  <tr>
                    <th className="px-3.5 py-2 font-medium">{t("gemini.logs.colTime")}</th>
                    <th className="px-3 py-2 font-medium">{t("gemini.logs.colModel")}</th>
                    <th className="px-3 py-2 font-medium">{t("gemini.logs.colAccount")}</th>
                    <th className="px-3 py-2 font-medium">{t("gemini.logs.colStatus")}</th>
                    <th className="px-3 py-2 font-medium text-right">{t("gemini.logs.colTiming")}</th>
                    <th className="px-3 py-2 font-medium text-right">{t("gemini.logs.colTokens")}</th>
                    <th className="px-3.5 py-2 font-medium">{t("gemini.logs.colError")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {reqLoading && requests.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="px-4 py-8 text-center text-[var(--text-3)]">
                        {t("common.loading")}
                      </td>
                    </tr>
                  ) : requests.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="px-4 py-8 text-center text-[var(--text-3)]">
                        {t("gemini.logs.emptyRequests")}
                      </td>
                    </tr>
                  ) : (
                    requests.map((r) => {
                      const mismatch = Boolean(r.upstream_model && r.upstream_model !== r.model);
                      return (
                        <tr key={r.id} className="hover:bg-[var(--surface-2)]/50">
                          <td className="px-3.5 py-2 font-mono text-[11px] text-[var(--text-2)] tabular-nums whitespace-nowrap">
                            {formatShortDate(r.ts, locale)}
                          </td>
                          <td className="px-3 py-2">
                            <div className="font-mono text-[var(--text-1)]">{r.model}</div>
                            {r.upstream_model && (
                              <div className="mt-0.5 flex items-center gap-1.5 font-mono text-[10px] text-[var(--text-3)]">
                                <span>→ {r.upstream_model}</span>
                                {mismatch && (
                                  <Badge tone="warn">{t("gemini.logs.strictMismatch")}</Badge>
                                )}
                              </div>
                            )}
                          </td>
                          <td className="px-3 py-2 text-[var(--text-2)]">
                            <div>{r.account_label || `#${r.account_id}`}</div>
                            <div className="font-mono text-[10px] text-[var(--text-3)]">
                              {r.proxy_name || t("gemini.common.direct")}
                            </div>
                          </td>
                          <td className="px-3 py-2">
                            <Badge tone={isGeminiRequestOk(r.status) ? "ok" : "bad"}>
                              {String(r.status)}
                            </Badge>
                          </td>
                          <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                            {formatDurationMs(r.ttfb_ms)} / {formatDurationMs(r.total_ms)}
                          </td>
                          <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                            {formatNumber(r.prompt_tokens, locale)} /{" "}
                            {formatNumber(r.output_tokens, locale)}
                          </td>
                          <td className="px-3.5 py-2 font-mono text-[11px] text-[var(--bad)] max-w-xs truncate">
                            {r.error || "—"}
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>

          <div className="shrink-0">
            <Pagination
              page={page}
              total={reqTotal}
              pageSize={PAGE_SIZE}
              onPageChange={setPage}
              prevLabel={t("gemini.common.prev")}
              nextLabel={t("gemini.common.next")}
              labelInfo={`${formatNumber(reqTotal, locale)}`}
            />
          </div>
        </>
      ) : (
        <>
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <input
                type="text"
                value={queryFilter}
                onChange={(e) => setQueryFilter(e.target.value)}
                placeholder={t("gemini.logs.searchSystem")}
                className="h-8 w-48 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
              <select
                value={sourceFilter}
                onChange={(e) => setSourceFilter(e.target.value)}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="">{t("gemini.logs.allSources")}</option>
                {availableSources.map((s) => (
                  <option key={s} value={s}>
                    {s}
                  </option>
                ))}
              </select>
              <select
                value={levelFilter}
                onChange={(e) => setLevelFilter(e.target.value)}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="">{t("gemini.logs.allLevels")}</option>
                <option value="info">INFO</option>
                <option value="warn">WARN</option>
                <option value="error">ERROR</option>
              </select>
            </div>

            <div className="flex items-center gap-2">
              <label className="flex items-center gap-1.5 text-xs text-[var(--text-2)] cursor-pointer select-none">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={autoRefresh}
                  onChange={(e) => setAutoRefresh(e.target.checked)}
                />
                <span>{t("gemini.logs.autoRefresh")}</span>
              </label>
              <button
                type="button"
                onClick={() => void loadLogs()}
                disabled={logLoading}
                className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${logLoading ? "animate-spin" : ""}`} strokeWidth={1.75} />
              </button>
              <button
                type="button"
                onClick={() => setClearConfirmOpen(true)}
                className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--bad)] hover:bg-[var(--bad-bg)]"
              >
                <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("gemini.logs.clearLogs")}</span>
              </button>
            </div>
          </div>

          {logError && (
            <div role="alert" className="shrink-0 panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
              {logError}
            </div>
          )}

          <div className="panel-surface flex-1 min-h-0 overflow-auto p-3 font-mono text-[11px] leading-relaxed">
            {logLoading && logs.length === 0 ? (
              <div className="py-8 text-center font-sans text-xs text-[var(--text-3)]">
                {t("common.loading")}
              </div>
            ) : logs.length === 0 ? (
              <div className="py-8 text-center font-sans text-xs text-[var(--text-3)]">
                {t("gemini.logs.emptySystem")}
              </div>
            ) : (
              logs.map((entry) => (
                <div
                  key={entry.id}
                  className="flex items-start gap-2 border-b border-[var(--border-1)]/60 py-1 last:border-b-0"
                >
                  <span className="text-[var(--text-3)] shrink-0 tabular-nums">{entry.time}</span>
                  <span
                    className={`shrink-0 uppercase font-semibold ${
                      entry.level.toLowerCase() === "error"
                        ? "text-[var(--bad)]"
                        : entry.level.toLowerCase() === "warn"
                          ? "text-[var(--warn)]"
                          : "text-[var(--accent-text)]"
                    }`}
                  >
                    {entry.level}
                  </span>
                  {entry.source && (
                    <span className="shrink-0 text-[var(--text-3)]">[{entry.source}]</span>
                  )}
                  <span className="text-[var(--text-1)] break-all">{entry.message}</span>
                </div>
              ))
            )}
          </div>

          <ConfirmModal
            open={clearConfirmOpen}
            danger
            busy={clearing}
            title={t("gemini.logs.clearConfirmTitle")}
            message={t("gemini.logs.clearConfirmMsg")}
            confirmLabel={t("gemini.logs.clearLogs")}
            cancelLabel={t("gemini.common.cancel")}
            onConfirm={() => void handleClearLogs()}
            onCancel={() => setClearConfirmOpen(false)}
          />
        </>
      )}
    </div>
  );
}
