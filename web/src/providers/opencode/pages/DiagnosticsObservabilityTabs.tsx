import { useEffect, useMemo, useRef } from "react";
import { Copy, Download, Pause, Play, Search, Trash2, X } from "lucide-react";
import type { OpenCodeUpstreamAttempt, OpenCodeUpstreamRequest } from "../types";
import { filterLogEvents, formatLogFields } from "../helpers";
import { opencodeLogStore, type OpenCodeLogStoreSnapshot } from "../logStore";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";
import { copyText, formatNumber, formatProxyDisplay, formatTimeOnly } from "../../../lib/format";

const LEDGER_PAGE_SIZES = [50, 100, 200, 500];

export function DiagnosticsLedgerTab({
  requests,
  attempts,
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

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5">
      {/* Left Master: Upstream Requests */}
      <div className="xl:col-span-7 panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-baseline justify-between gap-2">
          <h3 className="text-xs font-semibold text-[var(--text-1)]">
            {t("oc.diag.ledger.requestsTitle")}{" "}
            <span className="font-mono text-[11px] font-normal text-[var(--text-3)] tabular-nums">
              ({allRequests.length})
            </span>
          </h3>
          <span className="text-[11px] text-[var(--text-3)]">
            {t("oc.diag.ledger.clickToFilter")}
          </span>
        </div>

        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.time")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.requestId")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.model")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.tierChannel")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.keyId")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.proxy")}</th>
                <th className="px-2 py-1.5 text-right font-medium">
                  {t("oc.diag.ledger.col.attempts")}
                </th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.result")}</th>
                <th className="px-2 py-1.5 text-right font-medium">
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
                      onClick={() => onSelectRequest(isSelected ? null : req.request_id)}
                      className={`cursor-pointer transition-colors ${
                        isSelected ? "bg-[var(--accent-soft)]" : "hover:bg-[var(--surface-2)]"
                      }`}
                    >
                      <td className="px-2 py-1 font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                        {formatTimeOnly(req.time, locale)}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-2)] whitespace-nowrap">
                        {req.request_id}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-1)]">{req.model}</td>
                      <td className="px-2 py-1 text-[var(--text-2)] whitespace-nowrap">
                        {`${req.tier || "—"} / ${req.channel}`}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-2)]">
                        {req.key_id || "—"}
                      </td>
                      <td
                        className="px-2 py-1 font-mono text-[11px] text-[var(--text-2)] max-w-[140px] truncate"
                        title={proxyDisplay}
                      >
                        {proxyDisplay}
                      </td>
                      <td className="px-2 py-1 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {req.attempts}
                      </td>
                      <td className="px-2 py-1 whitespace-nowrap">
                        <Badge tone={req.success ? "ok" : "bad"}>{terminalLabel}</Badge>
                      </td>
                      <td className="px-2 py-1 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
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
      </div>

      {/* Right Detail: Upstream Attempts */}
      <div className="xl:col-span-5 panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-[var(--text-1)]">
            {t("oc.diag.ledger.attemptsTitle")}{" "}
            <span className="font-mono text-[11px] font-normal text-[var(--text-3)] tabular-nums">
              ({filteredAttempts.length}
              {selectedRequestId ? ` / ${allAttempts.length}` : ""})
            </span>
          </h3>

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

        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.time")}</th>
                <th className="px-2 py-1.5 text-right font-medium">#</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.requestId")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.model")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.tierChannel")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.proxy")}</th>
                <th className="px-2 py-1.5 font-medium">{t("oc.diag.ledger.col.result")}</th>
                <th className="px-2 py-1.5 text-right font-medium">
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
                      <td className="px-2 py-1 font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                        {formatTimeOnly(att.time, locale)}
                      </td>
                      <td className="px-2 py-1 text-right font-mono tabular-nums text-[var(--text-3)]">
                        {att.attempt}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-2)] whitespace-nowrap">
                        {att.request_id}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-1)]">{att.model}</td>
                      <td className="px-2 py-1 text-[var(--text-2)] whitespace-nowrap">
                        {`${att.tier} / ${att.channel}`}
                      </td>
                      <td
                        className="px-2 py-1 font-mono text-[11px] text-[var(--text-2)] max-w-[130px] truncate"
                        title={proxyDisplay}
                      >
                        {proxyDisplay}
                      </td>
                      <td className="px-2 py-1 whitespace-nowrap">
                        <Badge tone={att.success ? "ok" : "bad"}>
                          {String(att.status || att.outcome)}
                        </Badge>
                      </td>
                      <td className="px-2 py-1 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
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
      </div>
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

  const serializeLogsText = () =>
    visibleLogs
      .map(
        (ev) =>
          `${ev.time} [${ev.level.toUpperCase()}] [${ev.component || "core"}] ${ev.message}${
            ev.fields && Object.keys(ev.fields).length > 0 ? ` ${formatLogFields(ev.fields)}` : ""
          }`,
      )
      .join("\n");

  const handleCopyLogs = async () => {
    const ok = await copyText(serializeLogsText());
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
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs text-[var(--text-1)]"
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
            className="w-40 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs text-[var(--text-1)]"
          />

          <div className="relative">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
            <input
              type="text"
              value={logSearch}
              onChange={(e) => onLogSearchChange(e.target.value)}
              placeholder={t("oc.diag.logs.searchPlaceholder")}
              className="w-56 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)]"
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
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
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
            onClick={() => opencodeLogStore.clear()}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] transition-colors"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.diag.logs.clear")}</span>
          </button>

          <button
            type="button"
            disabled={visibleLogs.length === 0}
            onClick={() => void handleCopyLogs()}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.common.copy")}</span>
          </button>

          <button
            type="button"
            disabled={visibleLogs.length === 0}
            onClick={handleDownloadLogs}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.diag.logs.download")}</span>
          </button>
        </div>
      </div>

      <div
        ref={logContainerRef}
        className="panel-subtle flex-1 min-h-0 overflow-y-auto p-2 font-mono text-xs"
      >
        {visibleLogs.length === 0 ? (
          <div className="py-12 text-center font-sans text-xs text-[var(--text-3)]">
            {t("oc.diag.logs.waiting")}
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-1)]">
            {visibleLogs.map((ev) => {
              const fieldsStr = formatLogFields(ev.fields);
              return (
                <div
                  key={`${ev.sequence}-${ev.time}`}
                  className="grid grid-cols-[72px_52px_100px_minmax(180px,1fr)_minmax(160px,1.2fr)] gap-2 px-2 py-1 hover:bg-[var(--surface)] items-baseline"
                >
                  <span className="text-[var(--text-3)] tabular-nums">
                    {formatTimeOnly(ev.time, locale)}
                  </span>
                  <span className={levelToneClass(ev.level)}>{ev.level}</span>
                  <span
                    className="truncate text-[var(--accent-text)]"
                    title={ev.component || "core"}
                  >
                    {ev.component || "core"}
                  </span>
                  <span className="text-[var(--text-1)] break-words">{ev.message}</span>
                  <span className="text-[var(--text-3)] break-all">{fieldsStr}</span>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
