import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Pause, Play, RefreshCw, Search, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";
import { formatDurationMs, formatNumber, formatTimeOnly } from "../../../lib/format";
import { isFreeMirrorProviderId } from "../../../lib/routing";
import { claudeApi } from "../../claude/api";
import { listGeminiLogs } from "../../gemini/api";
import { codebuddyApi } from "../../codebuddy/api";
import { chatgptApi } from "../../chatgpt/api";
import { createFreeKitApi, FreeKitLogStore } from "./api";
import { mapDiagnosticLogs, replaceDiagnosticSnapshot } from "./diagnosticLogs";
import {
  FREE_PROVIDER_IDS,
  getFreeProviderMeta,
  useActiveFreeProvider,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { getProviderMark, ProviderTabBar, type ProviderTabSelection } from "./ProviderTabBar";
import type { FreeKitLogEntry, FreeMirrorProviderId } from "./types";

export function UnifiedLogsPage({
  initialProvider,
}: {
  initialProvider?: string;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [, setActiveProvider] = useActiveFreeProvider(initialProvider);
  const [tabSelection, setTabSelection] = useState<ProviderTabSelection>(() =>
    initialProvider && isFreeMirrorProviderId(initialProvider)
      ? (initialProvider as FreeMirrorProviderId)
      : "all",
  );
  const [paused, setPaused] = useState(false);
  const [search, setSearch] = useState("");
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [logs, setLogs] = useState<FreeKitLogEntry[]>([]);
  const [selectedIdx, setSelectedIdx] = useState(0);
  const storesRef = useRef<FreeKitLogStore[]>([]);

  const mergeIncoming = useCallback((incoming: readonly FreeKitLogEntry[], refreshedProviders: readonly string[] = []) => {
    setLogs((previous) => {
      const prev = replaceDiagnosticSnapshot(previous, [], refreshedProviders);
      const map = new Map<string, FreeKitLogEntry>();
      for (const item of incoming) {
        const k = `${item.provider_id}:${item.id ?? item.seq ?? `${item.time}:${item.model}`}`;
        map.set(k, item);
      }
      for (const item of prev) {
        const k = `${item.provider_id}:${item.id ?? item.seq ?? `${item.time}:${item.model}`}`;
        if (!map.has(k)) map.set(k, item);
      }
      return Array.from(map.values())
        .sort((a, b) => Date.parse(b.time || "") - Date.parse(a.time || ""))
        .slice(0, 400);
    });
  }, []);

  const loadSnapshot = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      if (!silent) setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          claudeApi.listLogs(40, 0),
          listGeminiLogs({ tail: 60 }),
          codebuddyApi.getLogs(signal),
          chatgptApi.getLogs(),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).listLogs(signal)),
        ]);
        if (signal?.aborted) return;

        const [claudeRes, geminiRes, codebuddyRes, chatgptRes, ...freeResults] = results;
        const anyFulfilled = results.some((r) => r.status === "fulfilled");
        if (!anyFulfilled) {
          const firstRejected = results.find(
            (r): r is PromiseRejectedResult => r.status === "rejected",
          );
          const msg =
            firstRejected?.reason instanceof Error
              ? firstRejected.reason.message
              : t("status.error");
          setLoadError(msg);
          return;
        }

        const batch: FreeKitLogEntry[] = [];
        if (claudeRes.status === "fulfilled") {
          for (const row of claudeRes.value.logs ?? []) {
            batch.push({
              id: `cl-${row.id}`,
              time: row.created_at,
              provider_id: "claude",
              protocol: row.endpoint,
              model: row.model,
              status: row.status_code || (row.success ? 200 : 500),
              latency_ms: row.duration_ms,
              hops: 1,
              key_name: row.account,
              error: row.error || undefined,
              detail:
                row.error ||
                `Account ${row.account || "pool"} · ${row.endpoint} (${formatNumber(row.input_tokens, locale)} in / ${formatNumber(row.output_tokens, locale)} out)`,
            });
          }
        }
        // Gemini emits structured system logs rather than per-request rows; map each
        // entry into the shared stream so the provider filter and search still apply.
        if (geminiRes.status === "fulfilled") {
          for (const row of geminiRes.value.items ?? []) {
            batch.push({
              id: `gm-${row.id}`,
              time: row.time || new Date(row.ts * 1000).toISOString(),
              provider_id: "gemini",
              protocol: row.source || "gemini",
              model: "",
              status: row.level === "error" ? 500 : 200,
              latency_ms: 0,
              hops: 1,
              key_name: row.source,
              error: row.level === "error" ? row.message : undefined,
              detail: row.message,
            });
          }
        }
        if (codebuddyRes.status === "fulfilled") {
          batch.push(...mapDiagnosticLogs("codebuddy", codebuddyRes.value.logs ?? []));
        }
        if (chatgptRes.status === "fulfilled") {
          batch.push(...mapDiagnosticLogs("chatgpt", chatgptRes.value.logs ?? []));
        }
        FREE_PROVIDER_IDS.forEach((_pid, idx) => {
          const r = freeResults[idx];
          if (r && r.status === "fulfilled") {
            batch.push(...r.value);
          }
        });
        const refreshedProviders = [
          ...(codebuddyRes.status === "fulfilled" ? ["codebuddy"] : []),
          ...(chatgptRes.status === "fulfilled" ? ["chatgpt"] : []),
        ];
        mergeIncoming(batch, refreshedProviders);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [locale, mergeIncoming, pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void loadSnapshot(controller.signal);
    return () => controller.abort();
  }, [loadSnapshot]);

  useEffect(() => {
    const stores = FREE_PROVIDER_IDS.map((pid) => new FreeKitLogStore(pid, 200));
    storesRef.current = stores;
    const unsubs = stores.map((store) =>
      store.subscribe(() => {
        const snap = store.snapshot();
        if (snap.length > 0) {
          mergeIncoming(snap);
        }
      }),
    );
    for (const s of stores) {
      s.setPaused(paused);
      s.connect();
    }
    return () => {
      for (const unsub of unsubs) unsub();
      for (const s of stores) s.disconnect();
      storesRef.current = [];
    };
  }, [mergeIncoming]);

  useEffect(() => {
    if (paused) return;
    const id = window.setInterval(() => {
      if (!document.hidden) void loadSnapshot(undefined, true);
    }, 4000);
    return () => window.clearInterval(id);
  }, [loadSnapshot, paused]);

  useEffect(() => {
    for (const s of storesRef.current) {
      s.setPaused(paused);
    }
  }, [paused]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return logs.filter((entry) => {
      if (tabSelection !== "all" && entry.provider_id !== tabSelection) return false;
      if (errorsOnly && (entry.level ? !["warn", "warning", "error"].includes(entry.level) : entry.status >= 200 && entry.status < 400 && !entry.error)) return false;
      if (!q) return true;
      return (
        (entry.model || "").toLowerCase().includes(q) ||
        (entry.key_name || "").toLowerCase().includes(q) ||
        (entry.protocol || "").toLowerCase().includes(q) ||
        (entry.error || "").toLowerCase().includes(q) ||
        (entry.detail || "").toLowerCase().includes(q) ||
        String(entry.status).includes(q)
      );
    });
  }, [errorsOnly, logs, search, tabSelection]);

  const selectedEntry = filtered[selectedIdx] ?? filtered[0] ?? null;

  const handleTabChange = (next: ProviderTabSelection) => {
    setTabSelection(next);
    setSelectedIdx(0);
    if (next !== "all") setActiveProvider(next);
  };

  const handleClear = () => {
    for (const s of storesRef.current) s.clear();
    setLogs([]);
    setSelectedIdx(0);
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <ProviderTabBar
        value={tabSelection}
        onChange={handleTabChange}
        includeAll
        trailing={
          <>
            <button
              type="button"
              onClick={() => setPaused((p) => !p)}
              aria-pressed={paused}
              className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 text-xs font-medium transition-colors ${
                paused
                  ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              }`}
            >
              {paused ? (
                <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
              ) : (
                <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>{paused ? t("freekit.logs.resume") : t("freekit.logs.pause")}</span>
            </button>

            <button
              type="button"
              disabled={loading}
              onClick={() => void loadSnapshot()}
              aria-label={t("common.refresh")}
              title={t("common.refresh")}
              className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            </button>

            <button
              type="button"
              disabled={logs.length === 0}
              onClick={handleClear}
              title={t("freekit.logs.clear")}
              aria-label={t("freekit.logs.clear")}
              className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] px-2 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span className="hidden sm:inline">{t("freekit.logs.clear")}</span>
            </button>
          </>
        }
      />

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="truncate">{loadError}</span>
          </span>
          <button
            type="button"
            onClick={() => void loadSnapshot()}
            className="inline-flex h-7 shrink-0 items-center rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      <div
        className={`flex-1 min-h-0 overflow-y-auto xl:overflow-hidden ${
          selectedEntry
            ? "grid grid-cols-1 xl:grid-cols-[minmax(0,1.45fr)_minmax(320px,0.95fr)] gap-3"
            : "flex flex-col"
        }`}
      >
        <section className="panel-surface flex-1 flex min-h-[300px] flex-col overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
            <div className="flex items-baseline gap-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("freekit.logs.streamTitle")}
              </h2>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                ({formatNumber(filtered.length, locale)})
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                aria-pressed={errorsOnly}
                onClick={() => {
                  setErrorsOnly((v) => !v);
                  setSelectedIdx(0);
                }}
                className={`h-7 rounded-[var(--r-md)] border px-2 text-xs font-medium transition-colors ${
                  errorsOnly
                    ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                    : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                }`}
              >
                4xx / 5xx
              </button>

              <div className="relative w-44 sm:w-52">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                  strokeWidth={1.75}
                />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setSelectedIdx(0);
                  }}
                  placeholder={t("common.search")}
                  aria-label={t("common.search")}
                  className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] pl-8 pr-2 text-xs text-[var(--text-1)]"
                />
              </div>
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-auto divide-y divide-[var(--border-1)]">
            {filtered.length === 0 ? (
              <div className="p-8 text-center text-xs text-[var(--text-3)]">
                {loading ? t("common.loading") : t("freekit.logs.detailEmpty")}
              </div>
            ) : (
              filtered.map((entry, idx) => {
                const hops = entry.hops ?? 1;
                const badgeTone = entry.level
                  ? entry.level === "error" ? "bad" : ["warn", "warning"].includes(entry.level) ? "warn" : "neutral"
                  : entry.status < 200 || entry.status >= 400
                    ? "bad"
                    : hops > 1
                      ? "warn"
                      : "ok";
                const meta = getFreeProviderMeta(entry.provider_id);
                const Mark = getProviderMark(meta.id as FreeMirrorProviderId);
                const selected = selectedEntry === entry;
                return (
                  <button
                    key={`${entry.provider_id}-${entry.id ?? idx}`}
                    type="button"
                    onClick={() => setSelectedIdx(idx)}
                    className={`w-full min-w-[460px] grid grid-cols-[64px_minmax(96px,auto)_minmax(88px,auto)_minmax(0,1fr)_68px] items-center gap-3 px-3.5 py-2 text-left text-xs transition-colors ${
                      selected ? "bg-[var(--accent-soft)]" : "hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums whitespace-nowrap">
                      {formatTimeOnly(entry.time, locale)}
                    </span>
                    <span className="whitespace-nowrap">
                      <Badge tone={badgeTone} className="tabular-nums">
                        {entry.level?.toUpperCase() || entry.status}
                        {hops > 1 ? ` · ${t("freekit.logs.hops", hops)}` : ""}
                      </Badge>
                    </span>
                    <span className="inline-flex items-center gap-1.5 text-[var(--text-2)] truncate">
                      <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                      <span className="truncate">{meta.shortName}</span>
                    </span>
                    <span className="font-mono text-xs text-[var(--text-1)] truncate">
                      {entry.model || "—"}
                    </span>
                    <span className="text-right font-mono text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
                      {formatDurationMs(entry.latency_ms)}
                    </span>
                  </button>
                );
              })
            )}
          </div>
        </section>

        {selectedEntry && (
          <section className="panel-surface min-h-[240px] xl:min-h-0 flex flex-col overflow-hidden">
            <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("freekit.logs.detailTitle")}
              </h2>
              <Badge tone="neutral">
                {t("freekit.logs.providerBadge", getFreeProviderMeta(selectedEntry.provider_id).shortName)}
              </Badge>
            </div>

            <div className="flex-1 min-h-0 p-3.5 space-y-3 overflow-y-auto">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-mono text-xs font-medium text-[var(--text-1)] break-all">
                  {selectedEntry.model || "—"}
                </div>
                {selectedEntry.protocol && (
                  <Badge tone="neutral">{selectedEntry.protocol}</Badge>
                )}
              </div>

              {(selectedEntry.key_name || selectedEntry.quota_group) && (
                <div className="font-mono text-[11px] text-[var(--text-3)]">
                  {[selectedEntry.key_name, selectedEntry.quota_group].filter(Boolean).join(" · ")}
                </div>
              )}

              <pre className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 font-mono text-xs leading-relaxed text-[var(--text-2)] whitespace-pre-wrap break-words">
                {selectedEntry.trace && selectedEntry.trace.length > 0
                  ? selectedEntry.trace.join("\n")
                  : selectedEntry.detail || selectedEntry.error || `HTTP ${selectedEntry.status}`}
              </pre>
            </div>
          </section>
        )}
      </div>
    </div>
  );
}
