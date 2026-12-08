import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Code2,
  Copy,
  Download,
  Eye,
  Radio,
  RefreshCw,
  Scissors,
  Search,
  Trash2,
} from "lucide-react";
import { claudeApi } from "../api";
import { LogDetailDisabledNotice, LogMessageViewer } from "../components/LogMessageViewer";
import {
  filterClaudeLogs,
  formatClaudeLogsCSV,
  formatClaudeLogsJSON,
  latencyTone,
  type LatencyTone,
  type LogStatusFilter,
  type LogStreamFilter,
} from "../helpers";
import type { ClaudeAPILog } from "../types";
import { useI18n } from "../../../i18n";
import {
  copyText,
  formatDateTime,
  formatDurationSeconds,
  formatNumber,
} from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { CodeBlock } from "../../../components/CodeBlock";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { Drawer } from "../../../components/Drawer";
import { MarkdownView } from "../../../components/MarkdownView";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";

const LATENCY_TONE_CLASS: Record<LatencyTone, string> = {
  neutral: "text-[var(--text-3)]",
  ok: "text-[var(--ok)]",
  warn: "text-[var(--warn)]",
  bad: "text-[var(--bad)]",
};

const STATUS_OPTIONS: readonly { value: LogStatusFilter; labelKey: string }[] = [
  { value: "all", labelKey: "claude.logs.filterAll" },
  { value: "ok", labelKey: "claude.logs.filterOk" },
  { value: "fail", labelKey: "claude.logs.filterFail" },
];

function triggerFileDownload(filename: string, content: string, mimeType: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ClaudeLogsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [logs, setLogs] = useState<ClaudeAPILog[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<LogStatusFilter>("all");
  const [streamFilter, setStreamFilter] = useState<LogStreamFilter>("all");
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [detailLog, setDetailLog] = useState<ClaudeAPILog | null>(null);
  const [responseRaw, setResponseRaw] = useState(false);
  const [loading, setLoading] = useState(true);

  const [keepInput, setKeepInput] = useState("200");
  const [trimConfirmKeep, setTrimConfirmKeep] = useState<number | null>(null);
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const [mutating, setMutating] = useState(false);

  const selectAllRef = useRef<HTMLInputElement | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await claudeApi.listLogs(pageSize, (page - 1) * pageSize);
      setLogs(res.logs ?? []);
      setTotal(res.total ?? 0);
      setSelectedIds(new Set());
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setLoading(false);
    }
  }, [page, pageSize, pushToast, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const filteredLogs = useMemo(
    () =>
      filterClaudeLogs(logs, {
        query: search,
        status: statusFilter,
        stream: streamFilter,
      }),
    [logs, search, statusFilter, streamFilter],
  );

  const hasActiveFilter = search.trim() !== "" || statusFilter !== "all" || streamFilter !== "all";
  const allSelected =
    filteredLogs.length > 0 && filteredLogs.every((l) => selectedIds.has(l.id));
  const someSelected = filteredLogs.some((l) => selectedIds.has(l.id));

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someSelected && !allSelected;
    }
  }, [someSelected, allSelected]);

  const handleCopy = useCallback(
    async (value: string) => {
      if (!value) return;
      const ok = await copyText(value);
      pushToast(ok ? `${t("common.copied")}: ${value}` : t("common.copyFailed"), ok ? "ok" : "bad");
    },
    [pushToast, t],
  );

  const handleExport = (format: "json" | "csv") => {
    if (filteredLogs.length === 0) return;
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    if (format === "json") {
      triggerFileDownload(
        `claude-logs-${stamp}.json`,
        formatClaudeLogsJSON(filteredLogs),
        "application/json;charset=utf-8",
      );
      pushToast(t("claude.logs.exportedToast", filteredLogs.length, "JSON"), "ok");
      return;
    }
    triggerFileDownload(
      `claude-logs-${stamp}.csv`,
      formatClaudeLogsCSV(filteredLogs),
      "text/csv;charset=utf-8",
    );
    pushToast(t("claude.logs.exportedToast", filteredLogs.length, "CSV"), "ok");
  };

  const openDetail = async (id: number) => {
    setResponseRaw(false);
    try {
      const res = await claudeApi.getLog(id);
      setDetailLog(res.log);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  };

  const confirmDeleteSelected = async () => {
    if (selectedIds.size === 0) return;
    setMutating(true);
    try {
      const res = await claudeApi.deleteLogs({ ids: Array.from(selectedIds) });
      setDeleteConfirmOpen(false);
      pushToast(t("claude.logs.deleteDone", res.removed), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setMutating(false);
    }
  };

  const requestTrim = () => {
    const trimmed = keepInput.trim();
    const keep = Number(trimmed);
    if (trimmed === "" || !Number.isInteger(keep) || keep < 0) {
      pushToast(t("claude.logs.trimInvalid"), "bad");
      return;
    }
    setTrimConfirmKeep(keep);
  };

  const confirmTrim = async () => {
    if (trimConfirmKeep === null) return;
    setMutating(true);
    try {
      const res = await claudeApi.deleteLogs({ keep: trimConfirmKeep });
      setTrimConfirmKeep(null);
      pushToast(t("claude.logs.trimDone", res.removed), "ok");
      setPage(1);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setMutating(false);
    }
  };

  const toggleSelectAll = (checked: boolean) => {
    if (checked) {
      setSelectedIds(new Set(filteredLogs.map((l) => l.id)));
    } else {
      setSelectedIds(new Set());
    }
  };

  const columns: ColumnDef<ClaudeAPILog>[] = [
    {
      key: "select",
      header: (
        <input
          ref={selectAllRef}
          type="checkbox"
          className="u-checkbox"
          checked={allSelected}
          aria-label={t("claude.logs.selectAll")}
          onChange={(e) => toggleSelectAll(e.target.checked)}
        />
      ),
      render: (row) => (
        <input
          type="checkbox"
          className="u-checkbox"
          checked={selectedIds.has(row.id)}
          aria-label={`#${row.id}`}
          onClick={(e) => e.stopPropagation()}
          onChange={(e) => {
            setSelectedIds((prev) => {
              const next = new Set(prev);
              if (e.target.checked) next.add(row.id);
              else next.delete(row.id);
              return next;
            });
          }}
        />
      ),
    },
    {
      key: "time",
      header: t("claude.logs.col.time"),
      render: (r) => (
        <span className="font-mono text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
          {formatDateTime(r.created_at, locale)}
        </span>
      ),
    },
    {
      key: "account",
      header: t("claude.logs.col.account"),
      render: (r) =>
        r.account ? (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              void handleCopy(r.account);
            }}
            className="group inline-flex items-center gap-1 font-mono text-xs text-[var(--text-2)] hover:text-[var(--accent-text)] max-w-[180px]"
            title={r.account}
          >
            <span className="truncate">{r.account}</span>
            <Copy className="h-3 w-3 shrink-0 opacity-0 group-hover:opacity-70" />
          </button>
        ) : (
          <span className="text-xs text-[var(--text-3)]">—</span>
        ),
    },
    {
      key: "model",
      header: t("common.model"),
      render: (r) =>
        r.model ? (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              void handleCopy(r.model);
            }}
            className="group inline-flex items-center gap-1 font-mono text-xs text-[var(--text-1)] hover:text-[var(--accent-text)] max-w-[200px]"
            title={r.model}
          >
            <span className="truncate">{r.model}</span>
            <Copy className="h-3 w-3 shrink-0 opacity-0 group-hover:opacity-70" />
          </button>
        ) : (
          <span className="text-xs text-[var(--text-3)]">—</span>
        ),
    },
    {
      key: "endpoint",
      header: t("claude.logs.col.endpoint"),
      render: (r) => (
        <div className="flex items-center gap-1.5 whitespace-nowrap">
          <span className="font-mono text-xs text-[var(--text-2)]">{r.endpoint}</span>
          <Badge tone={r.stream ? "accent" : "neutral"}>
            {r.stream ? t("claude.logs.stream") : t("claude.logs.nonStream")}
          </Badge>
        </div>
      ),
    },
    {
      key: "status",
      header: t("common.status"),
      render: (r) => (
        <Badge tone={r.success ? "ok" : "bad"} className="tabular-nums">
          {r.success ? t("claude.logs.statusOk") : t("claude.logs.statusFail")}
          {r.status_code ? ` · ${r.status_code}` : ""}
        </Badge>
      ),
    },
    {
      key: "tokens",
      header: t("claude.logs.col.tokens"),
      align: "right",
      render: (r) => (
        <span className="font-mono text-xs tabular-nums whitespace-nowrap text-[var(--text-1)]">
          {formatNumber(r.input_tokens, locale)} / {formatNumber(r.output_tokens, locale)} /{" "}
          {formatNumber(r.thinking_tokens ?? 0, locale)}
        </span>
      ),
    },
    {
      key: "latency",
      header: t("claude.logs.col.ttft"),
      align: "right",
      render: (r) => {
        const ttftClass = LATENCY_TONE_CLASS[latencyTone(r.first_token_ms, "ttft")];
        const totalClass = LATENCY_TONE_CLASS[latencyTone(r.duration_ms, "total")];
        return (
          <div className="inline-flex items-center gap-2 font-mono text-xs tabular-nums whitespace-nowrap">
            <span className={ttftClass} title={t("claude.logs.ttftShort")}>
              {formatDurationSeconds(r.first_token_ms)}
            </span>
            <span className="text-[var(--text-3)]">/</span>
            <span className={totalClass} title={t("claude.logs.totalShort")}>
              {formatDurationSeconds(r.duration_ms)}
            </span>
          </div>
        );
      },
    },
    {
      key: "tps",
      header: t("claude.logs.col.tps"),
      align: "right",
      render: (r) => (
        <span className="font-mono text-xs tabular-nums text-[var(--text-2)]">
          {r.tps > 0 ? r.tps.toFixed(1) : "—"}
        </span>
      ),
    },
    {
      key: "details",
      header: t("claude.logs.col.details"),
      align: "right",
      render: (r) => (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            void openDetail(r.id);
          }}
          className={`inline-flex items-center gap-1 rounded-[var(--r-sm)] border px-2 py-1 text-xs max-w-[180px] ${
            r.error
              ? "border-[var(--bad)] bg-[var(--bad-bg)] text-[var(--bad)]"
              : "border-[var(--border-1)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          }`}
          title={r.error || t("claude.logs.viewDetail")}
        >
          <span className="truncate">{r.error || t("claude.logs.viewDetail")}</span>
        </button>
      ),
    },
  ];

  const totalPages = Math.max(1, Math.ceil(total / pageSize));

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <h1 className="text-sm font-semibold text-[var(--text-1)] whitespace-nowrap">
            {t("claude.logs.title")}
          </h1>
          <Badge tone="neutral" className="tabular-nums">
            {t("claude.logs.totalCount", formatNumber(total, locale))}
          </Badge>
          {hasActiveFilter && (
            <Badge tone="accent" className="tabular-nums">
              {t(
                "claude.logs.filteredCount",
                formatNumber(filteredLogs.length, locale),
                formatNumber(logs.length, locale),
              )}
            </Badge>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className="relative">
            <Search
              className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
              strokeWidth={1.75}
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("claude.logs.searchPlaceholder")}
              className="w-44 xl:w-56 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)]"
            />
          </div>

          <div className="inline-flex items-center gap-0.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
            {STATUS_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                onClick={() => setStatusFilter(opt.value)}
                className={`rounded-[var(--r-sm)] px-2 py-0.5 text-xs font-medium transition-colors ${
                  statusFilter === opt.value
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t(opt.labelKey)}
              </button>
            ))}
          </div>

          <button
            type="button"
            aria-pressed={streamFilter === "stream"}
            onClick={() => setStreamFilter((prev) => (prev === "stream" ? "all" : "stream"))}
            className={`inline-flex items-center gap-1 rounded-[var(--r-md)] border px-2 py-1 text-xs font-medium transition-colors ${
              streamFilter === "stream"
                ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            <Radio className="h-3 w-3" strokeWidth={1.75} />
            <span>{t("claude.logs.filterStream")}</span>
          </button>

          <button
            type="button"
            disabled={filteredLogs.length === 0}
            onClick={() => handleExport("json")}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("claude.logs.exportJson")}</span>
          </button>

          <button
            type="button"
            disabled={filteredLogs.length === 0}
            onClick={() => handleExport("csv")}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("claude.logs.exportCsv")}</span>
          </button>

          {selectedIds.size > 0 && (
            <button
              type="button"
              onClick={() => setDeleteConfirmOpen(true)}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] px-2.5 py-1 text-xs font-medium text-[var(--bad)]"
            >
              <Trash2 className="h-3.5 w-3.5" />
              <span>{t("claude.logs.deleteSelected", selectedIds.size)}</span>
            </button>
          )}

          <div className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5">
            <label htmlFor="claude-logs-keep" className="text-xs text-[var(--text-2)]">
              {t("claude.logs.keepLabel")}
            </label>
            <input
              id="claude-logs-keep"
              type="number"
              min={0}
              value={keepInput}
              onChange={(e) => setKeepInput(e.target.value)}
              className="w-16 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--bg)] px-1.5 py-0.5 font-mono text-xs text-[var(--text-1)] tabular-nums"
            />
            <button
              type="button"
              onClick={requestTrim}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] bg-[var(--surface-2)] px-2 py-0.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--border-1)]"
            >
              <Scissors className="h-3 w-3" />
              <span>{t("claude.logs.trimAction")}</span>
            </button>
          </div>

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

      <div className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <DataTable
          rows={filteredLogs}
          columns={columns}
          rowKey={(r) => r.id}
          fillHeight
          rowClassName={(r) => (!r.success ? "bg-[var(--bad-bg)]/45" : "")}
          emptyText={loading ? t("common.loading") : t("common.noData")}
          onRowClick={(row) => void openDetail(row.id)}
        />
        <div className="shrink-0 border-t border-[var(--border-1)] px-3 py-1.5">
          <Pagination
            page={page}
            total={total}
            pageSize={pageSize}
            onPageChange={setPage}
            pageSizeOptions={[10, 20, 50, 100]}
            onPageSizeChange={(next) => {
              setPageSize(next);
              setPage(1);
            }}
            prevLabel={t("common.prev")}
            nextLabel={t("common.next")}
            perPageLabel={t("common.perPage")}
            labelInfo={t("common.pageOf", page, totalPages, formatNumber(total, locale))}
          />
        </div>
      </div>

      <ConfirmModal
        open={deleteConfirmOpen}
        title={t("claude.logs.deleteTitle")}
        message={t("claude.logs.deleteConfirm", selectedIds.size)}
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={mutating}
        onConfirm={() => void confirmDeleteSelected()}
        onCancel={() => setDeleteConfirmOpen(false)}
      />

      <ConfirmModal
        open={trimConfirmKeep !== null}
        title={t("claude.logs.trimTitle")}
        message={trimConfirmKeep !== null ? t("claude.logs.trimConfirm", trimConfirmKeep) : ""}
        confirmLabel={t("claude.logs.trimAction")}
        cancelLabel={t("common.cancel")}
        danger
        busy={mutating}
        onConfirm={() => void confirmTrim()}
        onCancel={() => setTrimConfirmKeep(null)}
      />

      <Drawer
        open={detailLog !== null}
        onClose={() => setDetailLog(null)}
        maxWidth="max-w-5xl"
        title={detailLog ? t("claude.logs.detailTitle", detailLog.id) : ""}
        subtitle={detailLog ? `${detailLog.model || "—"} · ${detailLog.account || "—"}` : undefined}
      >
        {detailLog && (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaRequest")}</div>
                <div className="font-mono text-xs font-semibold text-[var(--text-1)] truncate">
                  {detailLog.endpoint}
                </div>
                <div className="font-mono text-[11px] text-[var(--text-2)] truncate">
                  {detailLog.model || "—"}
                </div>
              </div>

              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaAccount")}</div>
                <div className="font-mono text-xs font-semibold text-[var(--text-1)] break-all">
                  {detailLog.account || "—"}
                </div>
              </div>

              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaResult")}</div>
                <div className="text-xs font-semibold text-[var(--text-1)] tabular-nums">
                  {detailLog.success ? t("claude.logs.statusOk") : t("claude.logs.statusFail")} · HTTP{" "}
                  {detailLog.status_code || "—"}
                </div>
                <div className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  {formatDateTime(detailLog.created_at, locale)}
                </div>
              </div>

              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaPerf")}</div>
                <div className="font-mono text-xs font-semibold text-[var(--text-1)] tabular-nums">
                  {t("claude.logs.ttftShort")} {formatDurationSeconds(detailLog.first_token_ms)}
                </div>
                <div className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  {Number(detailLog.tps || 0).toFixed(1)} TPS · {formatDurationSeconds(detailLog.duration_ms)}
                </div>
              </div>

              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaThinking")}</div>
                <div className="font-mono text-xs font-semibold text-[var(--text-1)] tabular-nums">
                  {detailLog.thinking_tokens == null
                    ? t("claude.logs.metaNotRecorded")
                    : `${formatNumber(detailLog.thinking_tokens, locale)} tok`}
                </div>
              </div>

              <div className="panel-subtle p-3 space-y-1">
                <div className="text-[11px] text-[var(--text-3)]">{t("claude.logs.metaSource")}</div>
                <div className="text-xs font-medium text-[var(--text-1)]">
                  {t("claude.logs.metaSourceVal")}
                </div>
                <div className="text-[11px] text-[var(--text-3)]">
                  {t("claude.accounts.detailCacheUnavailable")}
                </div>
              </div>
            </div>

            {detailLog.error && (
              <div className="rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] p-3 space-y-1">
                <div className="text-xs font-semibold text-[var(--bad)]">
                  {t("claude.logs.errorBoxTitle")}
                </div>
                <div className="font-mono text-xs text-[var(--bad)] break-words">{detailLog.error}</div>
              </div>
            )}

            <section className="space-y-2.5">
              <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("claude.logs.requestBody")}</h3>
                <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">
                  {formatNumber(detailLog.input_tokens, locale)} tok
                </span>
              </div>
              <LogMessageViewer request={detailLog.request} />
            </section>

            <section className="space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                <div className="flex items-center gap-2">
                  <h3 className="text-sm font-semibold text-[var(--text-1)]">
                    {t("claude.logs.responseBody")}
                  </h3>
                  <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">
                    {formatNumber(detailLog.output_tokens, locale)} tok
                  </span>
                </div>
                {detailLog.response && (
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => setResponseRaw((v) => !v)}
                      className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                    >
                      {responseRaw ? <Eye className="h-3.5 w-3.5" /> : <Code2 className="h-3.5 w-3.5" />}
                      <span>
                        {responseRaw ? t("claude.logs.formattedView") : t("claude.logs.rawText")}
                      </span>
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleCopy(detailLog.response ?? "")}
                      className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                    >
                      <Copy className="h-3.5 w-3.5" />
                      <span>{t("common.copy")}</span>
                    </button>
                  </div>
                )}
              </div>

              {!detailLog.response ? (
                <LogDetailDisabledNotice />
              ) : responseRaw ? (
                <CodeBlock code={detailLog.response} />
              ) : (
                <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-3.5">
                  <MarkdownView content={detailLog.response} className="text-[13px] text-[var(--text-1)]" />
                </div>
              )}
            </section>
          </div>
        )}
      </Drawer>
    </div>
  );
}
