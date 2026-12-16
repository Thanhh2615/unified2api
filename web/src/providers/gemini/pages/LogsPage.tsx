import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { Check, ChevronDown, ChevronRight, Copy, RefreshCw, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Pagination } from "../../../components/Pagination";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import {
  copyText,
  formatDateTime,
  formatDurationMs,
  formatNumber,
  formatShortDate,
} from "../../../lib/format";
import {
  formatLogTime,
  normalizeLogLevel,
  truncateLogLine,
} from "../../_shared/freekit/diagnosticLogs";
import { getLogsText } from "../../_shared/freekit/logsText";
import { clearGeminiLogs, isGeminiRequestOk, listGeminiLogs, listGeminiRequests } from "../api";
import type { GeminiRequestLog, GeminiSystemLog } from "../types";

const PAGE_SIZE = 25;

export function LogsPage() {
  const { t, lang, locale } = useI18n();
  const copy = useMemo(() => getLogsText(lang), [lang]);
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
  const [expandedReqIds, setExpandedReqIds] = useState<Set<number>>(() => new Set());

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
  const [expandedSysIds, setExpandedSysIds] = useState<Set<number>>(() => new Set());

  const [copiedKey, setCopiedKey] = useState<string | null>(null);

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
      setExpandedSysIds(new Set());
      pushToast(t("gemini.logs.clearedToast"), "ok");
      await loadLogs();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setClearing(false);
    }
  };

  const toggleReq = (id: number) => {
    setExpandedReqIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleSys = (id: number) => {
    setExpandedSysIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const handleCopyBlock = async (key: string, text: string) => {
    const ok = await copyText(text);
    if (ok) {
      setCopiedKey(key);
      window.setTimeout(() => {
        setCopiedKey((curr) => (curr === key ? null : curr));
      }, 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("gemini.logs.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.logs.subtitle")}</p>
        </div>
        <div className="seg-track inline-flex h-8 items-center rounded-[var(--r-md)] p-0.5">
          <button
            type="button"
            onClick={() => setSubTab("requests")}
            className={`inline-flex h-6.5 items-center rounded-[var(--r-sm)] px-3 text-xs transition-colors ${
              subTab === "requests" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            {t("gemini.logs.tabRequests")}
          </button>
          <button
            type="button"
            onClick={() => setSubTab("system")}
            className={`inline-flex h-6.5 items-center rounded-[var(--r-sm)] px-3 text-xs transition-colors ${
              subTab === "system" ? "seg-tab-active font-semibold" : "seg-tab"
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
                className="h-8 w-48 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
              <select
                value={statusFilter}
                onChange={(e) => {
                  setPage(1);
                  setStatusFilter(e.target.value as "all" | "ok" | "fail");
                }}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${reqLoading ? "animate-spin" : ""}`} strokeWidth={1.5} />
              <span>{t("gemini.common.refresh")}</span>
            </button>
          </div>

          {reqError && (
            <div role="alert" className="shrink-0 panel-surface border-[var(--bad-border)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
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
                    <th className="px-3 py-2 font-medium">{t("gemini.logs.colError")}</th>
                    <th className="w-8 px-2.5 py-2 font-medium text-right" aria-label={copy.expandRow} />
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {reqLoading && requests.length === 0 ? (
                    <tr>
                      <td colSpan={8} className="px-4 py-8 text-center text-[var(--text-3)]">
                        {t("common.loading")}
                      </td>
                    </tr>
                  ) : requests.length === 0 ? (
                    <tr>
                      <td colSpan={8} className="px-4 py-8 text-center text-[var(--text-3)]">
                        {t("gemini.logs.emptyRequests")}
                      </td>
                    </tr>
                  ) : (
                    requests.map((r) => {
                      const mismatch = Boolean(r.upstream_model && r.upstream_model !== r.model);
                      const isExpanded = expandedReqIds.has(r.id);
                      const reqCopyKey = `req-${r.id}`;
                      const detailPayload =
                        r.error ||
                        JSON.stringify(
                          {
                            id: r.id,
                            endpoint: r.endpoint,
                            stream: r.stream,
                            model: r.model,
                            ...(r.upstream_model ? { upstream_model: r.upstream_model } : {}),
                            account: r.account_label || `#${r.account_id}`,
                            proxy: r.proxy_name || "direct",
                            status: r.status,
                            ttfb_ms: r.ttfb_ms,
                            total_ms: r.total_ms,
                            prompt_tokens: r.prompt_tokens,
                            output_tokens: r.output_tokens,
                            prompt_chars: r.prompt_chars,
                            response_chars: r.response_chars,
                          },
                          null,
                          2,
                        );
                      return (
                        <Fragment key={r.id}>
                          <tr
                            onClick={() => toggleReq(r.id)}
                            aria-expanded={isExpanded}
                            className={`cursor-pointer transition-colors ${
                              isExpanded ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]/60"
                            }`}
                          >
                            <td className="px-3.5 py-2 font-mono text-[11px] text-[var(--text-2)] tabular-nums whitespace-nowrap">
                              {formatShortDate(r.ts, locale)}
                            </td>
                            <td className="px-3 py-2 max-w-[220px]">
                              <div className="font-mono text-[var(--text-1)] truncate">{r.model}</div>
                              {r.upstream_model && (
                                <div className="mt-0.5 flex items-center gap-1.5 font-mono text-[10px] text-[var(--text-3)] truncate">
                                  <span className="truncate">→ {r.upstream_model}</span>
                                  {mismatch && (
                                    <Badge tone="warn">{t("gemini.logs.strictMismatch")}</Badge>
                                  )}
                                </div>
                              )}
                            </td>
                            <td className="px-3 py-2 max-w-[170px] text-[var(--text-2)]">
                              <div className="truncate">{r.account_label || `#${r.account_id}`}</div>
                              <div className="font-mono text-[10px] text-[var(--text-3)] truncate">
                                {r.proxy_name || t("gemini.common.direct")}
                              </div>
                            </td>
                            <td className="px-3 py-2 whitespace-nowrap">
                              <Badge tone={isGeminiRequestOk(r.status) ? "ok" : "bad"}>
                                {String(r.status)}
                              </Badge>
                            </td>
                            <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                              {formatDurationMs(r.ttfb_ms)} / {formatDurationMs(r.total_ms)}
                            </td>
                            <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                              {formatNumber(r.prompt_tokens, locale)} /{" "}
                              {formatNumber(r.output_tokens, locale)}
                            </td>
                            <td className="px-3 py-2 font-mono text-[11px] text-[var(--bad)] max-w-[220px] truncate">
                              {r.error ? truncateLogLine(r.error, 120) : "—"}
                            </td>
                            <td className="px-2.5 py-2 text-right text-[var(--text-3)]">
                              {isExpanded ? (
                                <ChevronDown className="inline h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                              ) : (
                                <ChevronRight className="inline h-3.5 w-3.5" strokeWidth={1.5} />
                              )}
                            </td>
                          </tr>

                          {isExpanded && (
                            <tr className="bg-[var(--surface-2)]/65">
                              <td colSpan={8} className="px-3.5 py-3 space-y-2.5">
                                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-2)]">
                                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                                    <span>
                                      <span className="text-[var(--text-3)]">{copy.metaTime}: </span>
                                      <span className="font-mono text-[var(--text-1)] tabular-nums">
                                        {formatDateTime(r.ts, locale)}
                                      </span>
                                    </span>
                                    <span>
                                      <span className="text-[var(--text-3)]">{copy.metaProtocol}: </span>
                                      <span className="font-mono text-[var(--text-1)]">{r.endpoint || "—"}</span>
                                    </span>
                                    <span>
                                      <span className="text-[var(--text-3)]">{copy.metaMode}: </span>
                                      <span className="font-mono text-[var(--text-1)]">
                                        {r.stream ? copy.modeStream : copy.modeSync}
                                      </span>
                                    </span>
                                    {r.upstream_model && (
                                      <span>
                                        <span className="text-[var(--text-3)]">{copy.metaUpstream}: </span>
                                        <span className="font-mono text-[var(--text-1)]">{r.upstream_model}</span>
                                      </span>
                                    )}
                                    <span>
                                      <span className="text-[var(--text-3)]">{copy.metaChars}: </span>
                                      <span className="font-mono text-[var(--text-1)] tabular-nums">
                                        {formatNumber(r.prompt_chars, locale)} / {formatNumber(r.response_chars, locale)}
                                      </span>
                                    </span>
                                  </div>

                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void handleCopyBlock(reqCopyKey, detailPayload);
                                    }}
                                    className="btn-secondary inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium"
                                  >
                                    {copiedKey === reqCopyKey ? (
                                      <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} />
                                    ) : (
                                      <Copy className="h-3 w-3" strokeWidth={1.5} />
                                    )}
                                    <span>{copiedKey === reqCopyKey ? copy.copiedPayload : copy.copyPayload}</span>
                                  </button>
                                </div>

                                <pre
                                  className={`m-0 max-h-48 overflow-auto rounded-[var(--r-md)] border p-2.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-words ${
                                    r.error
                                      ? "border-[var(--bad-border)] bg-[var(--bad-bg)] text-[var(--bad)]"
                                      : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-1)]"
                                  }`}
                                >
                                  {detailPayload}
                                </pre>
                              </td>
                            </tr>
                          )}
                        </Fragment>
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
                className="h-8 w-48 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <select
                value={sourceFilter}
                onChange={(e) => setSourceFilter(e.target.value)}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${logLoading ? "animate-spin" : ""}`} strokeWidth={1.5} />
              </button>
              <button
                type="button"
                onClick={() => setClearConfirmOpen(true)}
                className="btn-danger inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("gemini.logs.clearLogs")}</span>
              </button>
            </div>
          </div>

          {logError && (
            <div role="alert" className="shrink-0 panel-surface border-[var(--bad-border)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
              {logError}
            </div>
          )}

          <div className="panel-surface flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border-1)] font-mono text-[11px]">
            {logLoading && logs.length === 0 ? (
              <div className="py-8 text-center font-sans text-xs text-[var(--text-3)]">
                {t("common.loading")}
              </div>
            ) : logs.length === 0 ? (
              <div className="py-8 text-center font-sans text-xs text-[var(--text-3)]">
                {t("gemini.logs.emptySystem")}
              </div>
            ) : (
              logs.map((entry) => {
                const lvl = normalizeLogLevel(entry.level);
                const lvlTone =
                  lvl === "error" ? "bad" : lvl === "warn" || lvl === "warning" ? "warn" : "neutral";
                const isExpanded = expandedSysIds.has(entry.id);
                const sysCopyKey = `sys-${entry.id}`;
                const fullText =
                  entry.raw && entry.raw !== entry.message
                    ? `${entry.message}\n\n${entry.raw}`
                    : entry.message;

                return (
                  <div key={entry.id} className={isExpanded ? "bg-[var(--surface-2)]/40" : ""}>
                    <button
                      type="button"
                      aria-expanded={isExpanded}
                      onClick={() => toggleSys(entry.id)}
                      className={`w-full flex items-center gap-2 px-3 py-1.5 text-left transition-colors ${
                        isExpanded ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]"
                      }`}
                    >
                      <span className="w-16 shrink-0 text-[var(--text-3)] tabular-nums whitespace-nowrap">
                        {formatLogTime(entry.ts ?? entry.time, locale)}
                      </span>
                      <StatusTag tone={lvlTone} className="shrink-0">
                        {(lvl || "info").toUpperCase()}
                      </StatusTag>
                      {entry.source && (
                        <span className="max-w-[110px] shrink-0 truncate text-[var(--text-3)]">
                          [{entry.source}]
                        </span>
                      )}
                      <span className="min-w-0 flex-1 truncate text-[var(--text-1)]">
                        {truncateLogLine(entry.message, 180)}
                      </span>
                      {isExpanded ? (
                        <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
                      ) : (
                        <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                      )}
                    </button>

                    {isExpanded && (
                      <div className="border-t border-[var(--border-1)] bg-[var(--surface-2)]/65 px-3 py-2.5 space-y-2 font-sans">
                        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-2)]">
                          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono tabular-nums">
                            <span>
                              {copy.metaTime}:{" "}
                              {entry.ts ? formatDateTime(entry.ts, locale) : entry.time}
                            </span>
                            {entry.source && (
                              <span>
                                {copy.systemSource}: {entry.source}
                              </span>
                            )}
                          </div>
                          <button
                            type="button"
                            onClick={() => void handleCopyBlock(sysCopyKey, fullText)}
                            className="btn-secondary inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium"
                          >
                            {copiedKey === sysCopyKey ? (
                              <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} />
                            ) : (
                              <Copy className="h-3 w-3" strokeWidth={1.5} />
                            )}
                            <span>{copiedKey === sysCopyKey ? copy.copiedPayload : copy.copyPayload}</span>
                          </button>
                        </div>
                        <pre className="m-0 max-h-56 overflow-auto rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)] whitespace-pre-wrap break-words">
                          {fullText}
                        </pre>
                      </div>
                    )}
                  </div>
                );
              })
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
