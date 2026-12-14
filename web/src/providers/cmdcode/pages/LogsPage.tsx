import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Copy, Pause, Play, RefreshCw, Search, Trash2, X } from "lucide-react";
import { cmdcodeApi } from "../api";
import { mergeLogEntries } from "../helpers";
import type { CmdCodeLogEntry } from "../types";
import { useI18n } from "../../../i18n";
import { copyText, formatNumber, formatTimeOnly } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

export function CmdCodeLogsPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [entries, setEntries] = useState<CmdCodeLogEntry[]>([]);
  const [search, setSearch] = useState("");
  const [paused, setPaused] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const lastSeqRef = useRef(0);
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
    if (!q) return entries;
    return entries.filter(
      (entry) =>
        entry.line.toLowerCase().includes(q) || entry.time.toLowerCase().includes(q),
    );
  }, [entries, search]);

  useEffect(() => {
    if (autoScroll && containerRef.current) {
      containerRef.current.scrollTop = containerRef.current.scrollHeight;
    }
  }, [autoScroll, visibleEntries]);

  const handleCopyVisible = async () => {
    if (visibleEntries.length === 0) return;
    const text = visibleEntries
      .map((entry) => `${formatTimeOnly(entry.time, locale)} ${entry.line}`)
      .join("\n");
    const ok = await copyText(text);
    pushToast(ok ? t("common.copied") : t("common.copyFailed"), ok ? "ok" : "bad");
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
              strokeWidth={1.75}
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("cc.logs.searchPlaceholder")}
              aria-label={t("cc.logs.searchPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                aria-label={t("cc.logs.clearSearch")}
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            )}
          </div>

          <label className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 py-1 text-xs text-[var(--text-2)] cursor-pointer">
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
            className={`inline-flex items-center gap-1 rounded-[var(--r-md)] border px-2.5 py-1 text-xs font-medium transition-colors ${
              paused
                ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            }`}
          >
            {paused ? (
              <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>{paused ? t("cc.logs.resume") : t("cc.logs.pause")}</span>
          </button>

          <button
            type="button"
            onClick={() => void pollOnce(undefined, true)}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            title={t("common.refresh")}
          >
            <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>

          <button
            type="button"
            disabled={visibleEntries.length === 0}
            onClick={() => void handleCopyVisible()}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-45"
          >
            <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("cc.logs.copyVisible")}</span>
          </button>

          <button
            type="button"
            disabled={entries.length === 0}
            onClick={() => setEntries([])}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-45"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("cc.logs.clear")}</span>
          </button>
        </div>
      </div>

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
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
            ? "flex-1 min-h-0 overflow-y-auto p-3 font-mono text-xs leading-relaxed"
            : "panel-surface flex-1 min-h-0 overflow-y-auto p-3 font-mono text-xs leading-relaxed"
        }
      >
        {loading && entries.length === 0 ? (
          <div className="h-full flex items-center justify-center font-sans text-xs text-[var(--text-3)]">
            {t("common.loading")}
          </div>
        ) : visibleEntries.length === 0 ? (
          <div className="h-full flex items-center justify-center font-sans text-xs text-[var(--text-3)]">
            {t("cc.logs.empty")}
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-1)]">
            {visibleEntries.map((entry) => (
              <div
                key={entry.seq}
                className="flex items-baseline gap-3 px-1.5 py-1 hover:bg-[var(--surface-2)]"
              >
                <span className="shrink-0 text-[11px] text-[var(--text-3)] tabular-nums">
                  {formatTimeOnly(entry.time, locale)}
                </span>
                <span className="text-[var(--text-1)] break-all">{entry.line}</span>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
