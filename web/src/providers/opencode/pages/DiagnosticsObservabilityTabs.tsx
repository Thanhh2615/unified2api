import { useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  Pause,
  Play,
  Search,
  Trash2,
  X,
} from "lucide-react";
import type { OpenCodeLogEvent, OpenCodeUpstreamAttempt, OpenCodeUpstreamRequest } from "../types";
import {
  filterLogEvents,
  formatLogEventDetailText,
  formatLogFieldEntries,
  formatLogFieldsPreview,
  serializeLogEventLine,
} from "../helpers";
import { opencodeLogStore, type OpenCodeLogStoreSnapshot } from "../logStore";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";
import {
  copyText,
  formatDateTime,
  formatNumber,
  formatProxyDisplay,
  formatTimeOnly,
} from "../../../lib/format";

const LEDGER_PAGE_SIZES = [50, 100, 200, 500];

export type LedgerSubTab = "requests" | "attempts";

export function DiagnosticsLedgerTab({
  requests,
  attempts,
  activeTab,
  onTabChange,
  reqPage,
  reqPageSize,
  attPage,
  attPageSize,
  selectedRequestId,
  onReqPageChange,
  onReqPageSizeChange,
  onAttPageChange,
  onAttPageSizeChange,
  onSelectRequest,
}: {
  requests: readonly OpenCodeUpstreamRequest[];
  attempts: readonly OpenCodeUpstreamAttempt[];
  activeTab?: LedgerSubTab;
  onTabChange?: (next: LedgerSubTab) => void;
  reqPage: number;
  reqPageSize: number;
  attPage: number;
  attPageSize: number;
  selectedRequestId: string | null;
  onReqPageChange: (page: number) => void;
  onReqPageSizeChange: (size: number) => void;
  onAttPageChange: (page: number) => void;
  onAttPageSizeChange: (size: number) => void;
  onSelectRequest: (requestId: string | null) => void;
}) {
  const { t, locale } = useI18n();
  const [internalTab, setInternalTab] = useState<LedgerSubTab>("requests");
  const ledgerTab = activeTab ?? internalTab;
  const setLedgerTab = (next: LedgerSubTab) => {
    setInternalTab(next);
    onTabChange?.(next);
  };

  const allRequests = useMemo(() => [...requests].reverse(), [requests]);
  const reqTotalPages = Math.max(1, Math.ceil(allRequests.length / reqPageSize));
  const safeReqPage = Math.min(reqPage, reqTotalPages);
  const pagedRequests = useMemo(
    () => allRequests.slice((safeReqPage - 1) * reqPageSize, safeReqPage * reqPageSize),
    [allRequests, safeReqPage, reqPageSize],
  );

  const allAttempts = useMemo(() => [...attempts].reverse(), [attempts]);
  const filteredAttempts = useMemo(() => {
    if (!selectedRequestId) return allAttempts;
    return allAttempts.filter((att) => att.request_id === selectedRequestId);
  }, [allAttempts, selectedRequestId]);
  const attTotalPages = Math.max(1, Math.ceil(filteredAttempts.length / attPageSize));
  const safeAttPage = Math.min(attPage, attTotalPages);
  const pagedAttempts = useMemo(
    () => filteredAttempts.slice((safeAttPage - 1) * attPageSize, safeAttPage * attPageSize),
    [filteredAttempts, safeAttPage, attPageSize],
  );

  const handleSelectRequestRow = (requestId: string) => {
    onSelectRequest(requestId);
    setLedgerTab("attempts");
  };

  return (
    <div className="panel-surface flex-1 min-h-0 flex flex-col gap-2 p-3">
      {/* Switchable Request / Attempts Tabs + Active Filter Badge */}
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div
          role="tablist"
          className="inline-flex flex-wrap rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={ledgerTab === "requests"}
            onClick={() => setLedgerTab("requests")}
            className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
              ledgerTab === "requests"
                ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            <span>{t("oc.diag.ledger.tab.requests")}</span>
            <span className="ml-1.5 font-mono text-[11px] opacity-80 tabular-nums">
              ({formatNumber(allRequests.length, locale)})
            </span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={ledgerTab === "attempts"}
            onClick={() => setLedgerTab("attempts")}
            className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
              ledgerTab === "attempts"
                ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            <span>{t("oc.diag.ledger.tab.attempts")}</span>
            <span className="ml-1.5 font-mono text-[11px] opacity-80 tabular-nums">
              (
              {selectedRequestId
                ? `${formatNumber(filteredAttempts.length, locale)} / ${formatNumber(allAttempts.length, locale)}`
                : formatNumber(allAttempts.length, locale)}
              )
            </span>
          </button>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {ledgerTab === "requests" && (
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.ledger.clickToFilter")}
            </span>
          )}
          {selectedRequestId && (
            <div className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2 py-0.5 text-[11px] text-[var(--accent-text)]">
              <span className="font-mono">
                {t("oc.diag.ledger.filterByReq", selectedRequestId)}
              </span>
              <button
                type="button"
                onClick={() => onSelectRequest(null)}
                title={t("oc.common.clearFilter")}
                aria-label={t("oc.common.clearFilter")}
                className="rounded p-0.5 hover:bg-[var(--surface)]"
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            </div>
          )}
        </div>
      </div>

      {ledgerTab === "requests" ? (
        <>
          <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.time")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.requestId")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.model")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.tierChannel")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.keyId")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.proxy")}</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.diag.ledger.col.attempts")}
                  </th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.result")}</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.diag.ledger.col.duration")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {pagedRequests.length === 0 ? (
                  <tr>
                    <td colSpan={9} className="px-2.5 py-8 text-center text-[var(--text-3)]">
                      {t("oc.diag.ledger.noRequests")}
                    </td>
                  </tr>
                ) : (
                  pagedRequests.map((req, idx) => {
                    const isSelected = selectedRequestId === req.request_id;
                    const terminalLabel =
                      req.outcome === "stream_error"
                        ? `HTTP ${req.status} · ${t("oc.diag.ledger.streamError")}`
                        : req.outcome === "client_canceled"
                          ? `HTTP ${req.status} · ${t("oc.diag.ledger.clientCanceled")}`
                          : String(req.status || req.outcome);
                    const proxyDisplay = req.proxy_node ? formatProxyDisplay(req.proxy_node) : "—";
                    return (
                      <tr
                        key={`${req.request_id}-${idx}`}
                        tabIndex={0}
                        aria-selected={isSelected}
                        onClick={() => handleSelectRequestRow(req.request_id)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            handleSelectRequestRow(req.request_id);
                          }
                        }}
                        className={`cursor-pointer transition-colors ${
                          isSelected ? "bg-[var(--accent-soft)]" : "hover:bg-[var(--surface-2)]"
                        }`}
                      >
                        <td className="px-2.5 py-1.5 font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {formatTimeOnly(req.time, locale)}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-2)] whitespace-nowrap">
                          {req.request_id}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{req.model}</td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)] whitespace-nowrap">
                          {`${req.tier || "—"} / ${req.channel}`}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-2)]">
                          {req.key_id || "—"}
                        </td>
                        <td
                          className="px-2.5 py-1.5 font-mono text-[11px] text-[var(--text-2)] max-w-[220px] truncate"
                          title={proxyDisplay}
                        >
                          {proxyDisplay}
                        </td>
                        <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                          {req.attempts}
                        </td>
                        <td className="px-2.5 py-1.5 whitespace-nowrap">
                          <Badge tone={req.success ? "ok" : "bad"}>{terminalLabel}</Badge>
                        </td>
                        <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {formatNumber(req.duration_ms)} ms
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          <div className="shrink-0">
            <Pagination
              page={safeReqPage}
              total={allRequests.length}
              pageSize={reqPageSize}
              onPageChange={onReqPageChange}
              pageSizeOptions={LEDGER_PAGE_SIZES}
              onPageSizeChange={onReqPageSizeChange}
              prevLabel={t("oc.common.prev")}
              nextLabel={t("oc.common.next")}
              perPageLabel={t("oc.common.perPage")}
            />
          </div>
        </>
      ) : (
        <>
          <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.time")}</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">#</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.requestId")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.model")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.tierChannel")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.proxy")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.ledger.col.result")}</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.diag.ledger.col.duration")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {pagedAttempts.length === 0 ? (
                  <tr>
                    <td colSpan={8} className="px-2.5 py-8 text-center text-[var(--text-3)]">
                      {t("oc.diag.ledger.noAttempts")}
                    </td>
                  </tr>
                ) : (
                  pagedAttempts.map((att, idx) => {
                    const proxyDisplay = att.proxy_node ? formatProxyDisplay(att.proxy_node) : "—";
                    return (
                      <tr
                        key={`${att.request_id}-${att.attempt}-${idx}`}
                        className="hover:bg-[var(--surface-2)] transition-colors"
                      >
                        <td className="px-2.5 py-1.5 font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {formatTimeOnly(att.time, locale)}
                        </td>
                        <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-3)]">
                          {att.attempt}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-2)] whitespace-nowrap">
                          {att.request_id}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{att.model}</td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)] whitespace-nowrap">
                          {`${att.tier} / ${att.channel}`}
                        </td>
                        <td
                          className="px-2.5 py-1.5 font-mono text-[11px] text-[var(--text-2)] max-w-[220px] truncate"
                          title={proxyDisplay}
                        >
                          {proxyDisplay}
                        </td>
                        <td className="px-2.5 py-1.5 whitespace-nowrap">
                          <Badge tone={att.success ? "ok" : "bad"}>
                            {String(att.status || att.outcome)}
                          </Badge>
                        </td>
                        <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {formatNumber(att.duration_ms)} ms
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          <div className="shrink-0">
            <Pagination
              page={safeAttPage}
              total={filteredAttempts.length}
              pageSize={attPageSize}
              onPageChange={onAttPageChange}
              pageSizeOptions={LEDGER_PAGE_SIZES}
              onPageSizeChange={onAttPageSizeChange}
              prevLabel={t("oc.common.prev")}
              nextLabel={t("oc.common.next")}
              perPageLabel={t("oc.common.perPage")}
            />
          </div>
        </>
      )}
    </div>
  );
}

function levelToneClass(level: string): string {
  const l = level.toLowerCase();
  if (l === "error") return "text-[var(--bad)] font-semibold";
  if (l === "warn" || l === "warning") return "text-[var(--warn)] font-semibold";
  if (l === "info") return "text-[var(--ok)] font-medium";
  return "text-[var(--text-3)]";
}

export function DiagnosticsLogsTab({
  logSnap,
  logLevel,
  logComponent,
  logSearch,
  onLogLevelChange,
  onLogComponentChange,
  onLogSearchChange,
}: {
  logSnap: OpenCodeLogStoreSnapshot;
  logLevel: string;
  logComponent: string;
  logSearch: string;
  onLogLevelChange: (next: string) => void;
  onLogComponentChange: (next: string) => void;
  onLogSearchChange: (next: string) => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const logContainerRef = useRef<HTMLDivElement | null>(null);
  const [expandedSeqs, setExpandedSeqs] = useState<Set<number>>(() => new Set());

  const visibleLogs = useMemo(
    () =>
      filterLogEvents(
        logSnap.events,
        { level: logLevel, component: logComponent, query: logSearch },
        500,
      ),
    [logSnap.events, logLevel, logComponent, logSearch],
  );

  useEffect(() => {
    if (!logSnap.paused && logContainerRef.current) {
      logContainerRef.current.scrollTop = logContainerRef.current.scrollHeight;
    }
  }, [logSnap.paused, visibleLogs]);

  const toggleExpand = (seq: number) => {
    setExpandedSeqs((prev) => {
      const next = new Set(prev);
      if (next.has(seq)) next.delete(seq);
      else next.add(seq);
      return next;
    });
  };

  const serializeLogsText = () =>
    visibleLogs.map((ev) => serializeLogEventLine(ev)).join("\n");

  const handleCopyLogs = async () => {
    const ok = await copyText(serializeLogsText());
    if (ok) pushToast(t("oc.common.copied"), "ok");
  };

  const handleCopyEvent = async (ev: OpenCodeLogEvent) => {
    const ok = await copyText(formatLogEventDetailText(ev));
    if (ok) pushToast(t("oc.common.copied"), "ok");
  };

  const handleCopyValue = async (value: string) => {
    const ok = await copyText(value);
    if (ok) pushToast(t("oc.common.copied"), "ok");
  };

  const handleDownloadLogs = () => {
    const blob = new Blob([serializeLogsText()], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `opencode-logs-${new Date().toISOString().replace(/[:.]/g, "-")}.log`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="panel-surface flex-1 min-h-0 flex flex-col gap-2 p-3">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <select
            value={logLevel}
            onChange={(e) => onLogLevelChange(e.target.value)}
            aria-label={t("oc.diag.logs.levelAll")}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          >
            <option value="">{t("oc.diag.logs.levelAll")}</option>
            <option value="debug">debug</option>
            <option value="info">info</option>
            <option value="warn">warn</option>
            <option value="error">error</option>
          </select>

          <input
            type="text"
            value={logComponent}
            onChange={(e) => onLogComponentChange(e.target.value)}
            placeholder={t("oc.diag.logs.componentPlaceholder")}
            className="w-40 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />

          <div className="relative">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
            <input
              type="text"
              value={logSearch}
              onChange={(e) => onLogSearchChange(e.target.value)}
              placeholder={t("oc.diag.logs.searchPlaceholder")}
              className="w-56 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-xs text-[var(--text-3)] tabular-nums">
            {t("oc.diag.logs.count", visibleLogs.length, logSnap.events.length)}
          </span>

          <button
            type="button"
            onClick={() => opencodeLogStore.setPaused(!logSnap.paused)}
            className={`inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium ${
              logSnap.paused ? "btn-soft-blue" : "btn-secondary"
            }`}
          >
            {logSnap.paused ? (
              <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>
              {logSnap.paused ? t("oc.diag.logs.resume") : t("oc.diag.logs.pause")}
              {logSnap.paused && logSnap.bufferedCount > 0 ? ` (+${logSnap.bufferedCount})` : ""}
            </span>
          </button>

          <button
            type="button"
            onClick={() => {
              opencodeLogStore.clear();
              setExpandedSeqs(new Set());
            }}
            className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.diag.logs.clear")}</span>
          </button>

          <button
            type="button"
            disabled={visibleLogs.length === 0}
            onClick={() => void handleCopyLogs()}
            className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.common.copy")}</span>
          </button>

          <button
            type="button"
            disabled={visibleLogs.length === 0}
            onClick={handleDownloadLogs}
            className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.diag.logs.download")}</span>
          </button>
        </div>
      </div>

      <div
        ref={logContainerRef}
        className="panel-subtle flex-1 min-h-0 overflow-y-auto p-1.5 font-mono text-xs"
      >
        {visibleLogs.length === 0 ? (
          <div className="py-12 text-center font-sans text-xs text-[var(--text-3)]">
            {t("oc.diag.logs.waiting")}
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-1)]">
            {visibleLogs.map((ev, idx) => {
              const isExpanded = expandedSeqs.has(ev.sequence);
              const fieldCount = ev.fields ? Object.keys(ev.fields).length : 0;
              const fieldsPreview = fieldCount > 0 ? formatLogFieldsPreview(ev.fields, 120) : "";
              const fieldEntries = isExpanded ? formatLogFieldEntries(ev.fields) : [];
              const scalarEntries = fieldEntries.filter((entry) => !entry.multiline);
              const multilineEntries = fieldEntries.filter((entry) => entry.multiline);

              return (
                <div
                  key={`${ev.sequence}-${ev.time}-${idx}`}
                  className={isExpanded ? "bg-[var(--surface)]" : ""}
                >
                  <button
                    type="button"
                    aria-expanded={isExpanded}
                    onClick={() => toggleExpand(ev.sequence)}
                    className="w-full text-left grid grid-cols-[16px_68px_48px_96px_minmax(0,1.4fr)_minmax(0,1fr)_auto] items-center gap-2 px-2 py-1.5 hover:bg-[var(--surface)] transition-colors cursor-pointer"
                  >
                    {isExpanded ? (
                      <ChevronDown
                        className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]"
                        strokeWidth={1.75}
                      />
                    ) : (
                      <ChevronRight
                        className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]"
                        strokeWidth={1.75}
                      />
                    )}
                    <span className="text-[var(--text-3)] tabular-nums whitespace-nowrap">
                      {formatTimeOnly(ev.time, locale)}
                    </span>
                    <span className={`${levelToneClass(ev.level)} whitespace-nowrap`}>
                      {ev.level}
                    </span>
                    <span
                      className="min-w-0 truncate text-[var(--accent-text)]"
                      title={ev.component || "core"}
                    >
                      {ev.component || "core"}
                    </span>
                    <span className="min-w-0 truncate text-[var(--text-1)]" title={ev.message}>
                      {ev.message}
                    </span>
                    <span
                      className="min-w-0 truncate text-[var(--text-3)]"
                      title={fieldsPreview || undefined}
                    >
                      {fieldsPreview}
                    </span>
                    <span className="shrink-0 flex justify-end">
                      {fieldCount > 0 ? (
                        <span className="inline-flex items-center rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10px] font-medium text-[var(--text-2)] tabular-nums whitespace-nowrap">
                          {t("oc.diag.logs.fieldCount", fieldCount)}
                        </span>
                      ) : null}
                    </span>
                  </button>

                  {isExpanded && (
                    <div className="border-t border-[var(--border-1)] bg-[var(--surface-2)]/60 px-3 py-2.5 flex flex-col gap-2 font-sans">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-3)] tabular-nums">
                          <span className="font-mono text-[var(--text-2)]">#{ev.sequence}</span>
                          <span>{formatDateTime(ev.time, locale)}</span>
                          <span className={`font-mono ${levelToneClass(ev.level)}`}>
                            {ev.level}
                          </span>
                          <span className="font-mono text-[var(--accent-text)]">
                            {ev.component || "core"}
                          </span>
                          {ev.event && <Badge tone="neutral">{ev.event}</Badge>}
                        </div>

                        <button
                          type="button"
                          onClick={() => void handleCopyEvent(ev)}
                          className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
                        >
                          <Copy className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("oc.diag.logs.copyEvent")}</span>
                        </button>
                      </div>

                      <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 py-2 font-mono text-xs text-[var(--text-1)] whitespace-pre-wrap break-words">
                        {ev.message}
                      </div>

                      {fieldEntries.length > 0 && (
                        <div className="flex flex-col gap-1.5">
                          {scalarEntries.length > 0 && (
                            <div className="flex flex-wrap gap-1.5">
                              {scalarEntries.map((entry) => (
                                <div
                                  key={entry.key}
                                  className="inline-flex max-w-full items-baseline gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-0.5 text-[11px]"
                                >
                                  <span className="font-mono text-[var(--text-3)]">{entry.key}=</span>
                                  <span className="font-mono text-[var(--text-1)] break-all">
                                    {entry.value}
                                  </span>
                                </div>
                              ))}
                            </div>
                          )}

                          {multilineEntries.map((entry) => (
                            <div
                              key={entry.key}
                              className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] overflow-hidden"
                            >
                              <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1 text-[11px] text-[var(--text-2)]">
                                <span className="font-mono font-medium">{entry.key}</span>
                                <button
                                  type="button"
                                  onClick={() => void handleCopyValue(entry.value)}
                                  className="inline-flex items-center gap-1 rounded-[var(--r-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--bg-subtle)] transition-colors"
                                >
                                  <Copy className="h-3 w-3" strokeWidth={1.75} />
                                  <span>{t("oc.common.copy")}</span>
                                </button>
                              </div>
                              <pre className="m-0 max-h-72 overflow-auto p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)] whitespace-pre-wrap break-words">
                                <code>{entry.value}</code>
                              </pre>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
