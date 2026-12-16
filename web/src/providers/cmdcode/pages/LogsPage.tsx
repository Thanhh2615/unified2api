import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Pause,
  Play,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { cmdcodeApi } from "../api";
import { mergeLogEntries } from "../helpers";
import type { CmdCodeLogEntry } from "../types";
import {
  getLogEntryBadgeTone,
  mapCmdCodeLogs,
  truncateLogLine,
} from "../../_shared/freekit/diagnosticLogs";
import { getLogsText } from "../../_shared/freekit/logsText";
import { useI18n } from "../../../i18n";
import { copyText, formatDateTime, formatNumber, formatTimeOnly } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function CmdCodeLogsPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t, lang, locale } = useI18n();
  const copy = useMemo(() => getLogsText(lang), [lang]);
  const { pushToast } = useToast();
  const [entries, setEntries] = useState<CmdCodeLogEntry[]>([]);
  const [search, setSearch] = useState("");
  const [paused, setPaused] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [expandedSeqs, setExpandedSeqs] = useState<Set<number>>(() => new Set());
  const [copiedSeq, setCopiedSeq] = useState<number | null>(null);
  const lastSeqRef = useRef(0);
  const prevCountRef = useRef(0);
  const containerRef = useRef<HTMLDivElement | null>(null);

  const pollOnce = useCallback(
    async (signal?: AbortSignal, showErrors = false) => {
      try {
        const res = await cmdcodeApi.getLogs(lastSeqRef.current, signal);
        if (signal?.aborted) return;
        setLoadError("");
        if (typeof res.last_seq === "number" && res.last_seq > lastSeqRef.current) {
          lastSeqRef.current = res.last_seq;
        }
        const incoming = res.entries ?? [];
        if (incoming.length > 0) {
          setEntries((prev) => mergeLogEntries(prev, incoming, 1200));
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        if (showErrors) {
          setLoadError(msg);
          pushToast(msg, "bad");
        }
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void pollOnce(controller.signal, true);
    return () => controller.abort();
  }, [pollOnce]);

  useEffect(() => {
    if (paused) return undefined;
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        void pollOnce(undefined, false);
      }
    }, 3000);
    return () => window.clearInterval(timer);
  }, [paused, pollOnce]);

  const visibleEntries = useMemo(() => {
    const q = search.trim().toLowerCase();
    const filtered = !q
      ? entries
      : entries.filter(
          (entry) =>
            entry.line.toLowerCase().includes(q) || entry.time.toLowerCase().includes(q),
        );
    const normalized = mapCmdCodeLogs(filtered);
    return filtered.map((entry, idx) => ({
      entry,
      meta: normalized[idx],
    }));
  }, [entries, search]);

  useEffect(() => {
    const prevCount = prevCountRef.current;
    prevCountRef.current = visibleEntries.length;
    if (
      autoScroll &&
      expandedSeqs.size === 0 &&
      visibleEntries.length > prevCount &&
      containerRef.current
    ) {
      containerRef.current.scrollTop = containerRef.current.scrollHeight;
    }
  }, [autoScroll, expandedSeqs.size, visibleEntries.length]);

  const handleCopyVisible = async () => {
    if (visibleEntries.length === 0) return;
    const text = visibleEntries
      .map(({ entry }) => `${formatTimeOnly(entry.time, locale)} ${entry.line}`)
      .join("\n");
    const ok = await copyText(text);
    pushToast(ok ? t("common.copied") : t("common.copyFailed"), ok ? "ok" : "bad");
  };

  const handleCopyRow = async (seq: number, line: string) => {
    const ok = await copyText(line);
    if (ok) {
      setCopiedSeq(seq);
      window.setTimeout(() => {
        setCopiedSeq((curr) => (curr === seq ? null : curr));
      }, 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const toggleSeq = (seq: number) => {
    setExpandedSeqs((prev) => {
      const next = new Set(prev);
      if (next.has(seq)) next.delete(seq);
      else next.add(seq);
      return next;
    });
  };

  return (
    <div
      className={
        embedded
          ? "panel-surface flex-1 min-h-0 flex flex-col overflow-hidden"
          : "flex-1 min-h-0 flex flex-col gap-2.5"
      }
    >
      <div
        className={
          embedded
            ? "shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2"
            : "shrink-0 flex flex-wrap items-center justify-between gap-2"
        }
      >
        <div className="flex flex-wrap items-center gap-2">
          {embedded ? (
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.logs.title")}</h2>
          ) : (
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("cc.logs.title")}
            </h1>
          )}
          <Badge tone="neutral" className="font-mono tabular-nums">
            {t(
              "cc.logs.countBadge",
              formatNumber(visibleEntries.length, locale),
              formatNumber(entries.length, locale),
            )}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className={embedded ? "relative w-40 sm:w-48" : "relative w-48 sm:w-64"}>
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
              strokeWidth={1.5}
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("cc.logs.searchPlaceholder")}
              aria-label={t("cc.logs.searchPlaceholder")}
              className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-7 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                aria-label={t("cc.logs.clearSearch")}
              >
                <X className="h-3 w-3" strokeWidth={1.5} />
              </button>
            )}
          </div>

          <label className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-2)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={autoScroll}
              onChange={(e) => setAutoScroll(e.target.checked)}
            />
            <span>{t("cc.logs.autoScroll")}</span>
          </label>

          <button
            type="button"
            onClick={() => setPaused((prev) => !prev)}
            className={`inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium ${
              paused ? "btn-soft-blue" : "btn-secondary"
            }`}
          >
            {paused ? (
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
            ) : (
              <Pause className="h-3.5 w-3.5" strokeWidth={1.5} />
            )}
            <span>{paused ? t("cc.logs.resume") : t("cc.logs.pause")}</span>
          </button>

          <button
            type="button"
            onClick={() => void pollOnce(undefined, true)}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium"
            title={t("common.refresh")}
          >
            <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("common.refresh")}</span>
          </button>

          <button
            type="button"
            disabled={visibleEntries.length === 0}
            onClick={() => void handleCopyVisible()}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-45"
          >
            <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("cc.logs.copyVisible")}</span>
          </button>

          <button
            type="button"
            disabled={entries.length === 0}
            onClick={() => {
              setEntries([]);
              setExpandedSeqs(new Set());
            }}
            className="btn-danger inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-45"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("cc.logs.clear")}</span>
          </button>
        </div>
      </div>

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="break-words">{loadError}</span>
          <button
            type="button"
            onClick={() => void pollOnce(undefined, true)}
            className="underline font-medium hover:opacity-80 shrink-0"
          >
            {t("cc.common.retry")}
          </button>
        </div>
      )}

      <div
        ref={containerRef}
        className={
          embedded
            ? "flex-1 min-h-0 overflow-y-auto font-mono text-xs"
            : "panel-surface flex-1 min-h-0 overflow-y-auto font-mono text-xs"
        }
      >
        {loading && entries.length === 0 ? (
          <div className="h-full flex items-center justify-center p-6 font-sans text-xs text-[var(--text-3)]">
            {t("common.loading")}
          </div>
        ) : visibleEntries.length === 0 ? (
          <div className="h-full flex items-center justify-center p-6 font-sans text-xs text-[var(--text-3)]">
            {t("cc.logs.empty")}
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-1)]">
            {visibleEntries.map(({ entry, meta }) => {
              const isExpanded = expandedSeqs.has(entry.seq);
              const tone = meta ? getLogEntryBadgeTone(meta) : "neutral";
              const levelLabel = (meta?.level || "info").toUpperCase();
              const summary = truncateLogLine(meta?.detail || entry.line, 180);

              return (
                <div key={entry.seq} className={isExpanded ? "bg-[var(--surface-2)]/40" : ""}>
                  <button
                    type="button"
                    aria-expanded={isExpanded}
                    onClick={() => toggleSeq(entry.seq)}
                    className={`w-full flex items-center gap-2.5 px-3 py-1.5 text-left transition-colors ${
                      isExpanded ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span
                      title={formatDateTime(entry.time, locale)}
                      className="w-16 shrink-0 text-[11px] text-[var(--text-3)] tabular-nums whitespace-nowrap"
                    >
                      {formatTimeOnly(entry.time, locale)}
                    </span>
                    <StatusTag tone={tone} className="shrink-0">
                      {levelLabel}
                    </StatusTag>
                    <span className="min-w-0 flex-1 truncate text-[11px] text-[var(--text-1)]">
                      {summary}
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
                            {copy.metaSeq} #{entry.seq}
                          </span>
                          <span>
                            {copy.metaTime}: {formatDateTime(entry.time, locale)}
                          </span>
                          {meta?.model && (
                            <span>
                              {copy.metaModel}: {meta.model}
                            </span>
                          )}
                        </div>
                        <button
                          type="button"
                          onClick={() => void handleCopyRow(entry.seq, entry.line)}
                          className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                        >
                          {copiedSeq === entry.seq ? (
                            <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} />
                          ) : (
                            <Copy className="h-3 w-3" strokeWidth={1.5} />
                          )}
                          <span>{copiedSeq === entry.seq ? copy.copiedPayload : copy.copyPayload}</span>
                        </button>
                      </div>
                      <pre className="m-0 max-h-56 overflow-auto rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)] whitespace-pre-wrap break-words">
                        {entry.line}
                      </pre>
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
