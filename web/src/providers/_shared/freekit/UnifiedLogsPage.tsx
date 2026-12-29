import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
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
import { CommandCodeMark, OpenCodeMark } from "../../../components/BrandMark";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { copyText, formatDateTime, formatDurationMs, formatNumber } from "../../../lib/format";
import { isFreeMirrorProviderId } from "../../../lib/routing";
import { chatgptApi } from "../../chatgpt/api";
import { claudeApi } from "../../claude/api";
import { cmdcodeApi } from "../../cmdcode/api";
import { codebuddyApi } from "../../codebuddy/api";
import { listGeminiLogs, listGeminiRequests } from "../../gemini/api";
import { opencodeApi } from "../../opencode/api";
import { OpenCodeLogStore } from "../../opencode/logStore";
import { createFreeKitApi, FreeKitLogStore } from "./api";
import {
  filterChangedFreeKitEntries,
  filterEntriesAfterClear,
  filterUnseenOpenCodeEvents,
  formatLogSummary,
  formatLogTime,
  getLogEntryBadgeTone,
  getLogEntryKey,
  type LogClearWatermark,
  mapClaudeLogs,
  mapCmdCodeLogs,
  mapDiagnosticLogs,
  mapGeminiRequestLogs,
  mapGeminiSystemLogs,
  mapOpenCodeLogs,
  markOpenCodeEventsSeen,
  matchesLogStatusFilter,
  MAX_LOG_SEEN_KEYS,
  nextOpenCodePollCursor,
  normalizeLogLevel,
  replaceDiagnosticSnapshot,
  resolveOpenCodeCursorOnRestart,
} from "./diagnosticLogs";
import {
  FREE_MIRROR_PROVIDERS,
  FREE_PROVIDER_IDS,
  getFreeProviderMeta,
  useActiveFreeProvider,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { getLogsText } from "./logsText";
import { getProviderMark } from "./ProviderTabBar";
import type {
  FreeKitLogEntry,
  FreeMirrorProviderId,
  MarkComponent,
  UnifiedLogFilterProvider,
  UnifiedLogProviderId,
  UnifiedLogStatusFilter,
} from "./types";

const LOG_CAP = 500;
const LOG_FLUSH_INTERVAL_MS = 150;

function isUnifiedLogProviderId(id: string): id is UnifiedLogProviderId {
  return id === "cmdcode" || id === "opencode" || isFreeMirrorProviderId(id);
}

interface LogProviderTabMeta {
  readonly id: UnifiedLogProviderId;
  readonly name: string;
  readonly shortName: string;
  readonly Mark: MarkComponent;
}

function buildExpandedBody(entry: FreeKitLogEntry): string {
  const sections: string[] = [];
  if (entry.trace && entry.trace.length > 0) {
    sections.push(entry.trace.join("\n"));
  }
  if (entry.payload) {
    sections.push(entry.payload);
  }
  if (sections.length === 0) {
    sections.push(entry.detail || entry.error || (entry.status > 0 ? `HTTP ${entry.status}` : "—"));
  }
  return sections.join("\n\n");
}

function resolveSortTime(entry: FreeKitLogEntry): number {
  const parsed = Date.parse(entry.time || "");
  return Number.isFinite(parsed) ? parsed : 0;
}

export function UnifiedLogsPage({
  initialProvider,
}: {
  initialProvider?: string;
}) {
  const { t, lang, locale } = useFreeKitI18n();
  const copy = useMemo(() => getLogsText(lang), [lang]);
  const { pushToast } = useToast();

  const [, setActiveProvider] = useActiveFreeProvider(initialProvider);
  const [tabSelection, setTabSelection] = useState<UnifiedLogFilterProvider>(() =>
    initialProvider && isUnifiedLogProviderId(initialProvider) ? initialProvider : "all",
  );
  const [paused, setPaused] = useState(false);
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<UnifiedLogStatusFilter>("all");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [logs, setLogs] = useState<FreeKitLogEntry[]>([]);
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(() => new Set());
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const freeStoresRef = useRef<FreeKitLogStore[]>([]);
  const ocStoreRef = useRef<OpenCodeLogStore | null>(null);
  const ocSeenKeysRef = useRef<Set<string>>(new Set());
  const ocPollCursorRef = useRef(0);
  const cmdcodePollCursorRef = useRef(0);
  const clearEpochRef = useRef(0);
  const clearWatermarkRef = useRef<LogClearWatermark | null>(null);
  const snapshotAbortRef = useRef<AbortController | null>(null);
  const logsRef = useRef<FreeKitLogEntry[]>(logs);
  logsRef.current = logs;
  const pendingEntriesRef = useRef<FreeKitLogEntry[]>([]);
  const flushTimerRef = useRef<number | null>(null);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;

  const providerTabs = useMemo<readonly LogProviderTabMeta[]>(
    () => [
      ...FREE_MIRROR_PROVIDERS.map((meta) => ({
        id: meta.id,
        name: meta.name,
        shortName: meta.shortName,
        Mark: getProviderMark(meta.id),
      })),
      {
        id: "cmdcode",
        name: copy.cmdcodeName,
        shortName: copy.cmdcodeShort,
        Mark: CommandCodeMark,
      },
      {
        id: "opencode",
        name: copy.opencodeName,
        shortName: copy.opencodeShort,
        Mark: OpenCodeMark,
      },
    ],
    [copy],
  );

  const resolveProviderMeta = useCallback(
    (providerId: string): LogProviderTabMeta => {
      const found = providerTabs.find((item) => item.id === providerId);
      if (found) return found;
      const fallback = getFreeProviderMeta(providerId);
      return {
        id: fallback.id,
        name: fallback.name,
        shortName: fallback.shortName,
        Mark: getProviderMark(fallback.id),
      };
    },
    [providerTabs],
  );

  const mergeIncoming = useCallback(
    (
      incoming: readonly FreeKitLogEntry[],
      refreshedProviders: readonly string[] = [],
      replacedIdPrefixes: readonly string[] = [],
    ) => {
      setLogs((previous) => {
        let base = replaceDiagnosticSnapshot(previous, [], refreshedProviders);
        if (replacedIdPrefixes.length > 0) {
          base = base.filter((entry) => {
            const idStr = String(entry.id ?? "");
            return !replacedIdPrefixes.some((prefix) => idStr.startsWith(prefix));
          });
        }
        const map = new Map<string, FreeKitLogEntry>();
        for (const item of incoming) {
          map.set(getLogEntryKey(item), item);
        }
        for (const item of base) {
          const key = getLogEntryKey(item);
          if (!map.has(key)) {
            map.set(key, item);
          }
        }
        return Array.from(map.values())
          .sort((a, b) => {
            const diff = resolveSortTime(b) - resolveSortTime(a);
            if (diff !== 0) return diff;
            return (b.seq ?? b.sequence ?? 0) - (a.seq ?? a.sequence ?? 0);
          })
          .slice(0, LOG_CAP);
      });
    },
    [],
  );

  const flushPendingEntries = useCallback(() => {
    flushTimerRef.current = null;
    const batch = pendingEntriesRef.current.splice(0);
    if (batch.length > 0) mergeIncoming(batch);
  }, [mergeIncoming]);

  const enqueueEntries = useCallback(
    (incoming: readonly FreeKitLogEntry[]) => {
      const clearedKeys = clearWatermarkRef.current?.clearedKeys;
      const filteredIncoming =
        clearedKeys && clearedKeys.size > 0
          ? incoming.filter((entry) => !clearedKeys.has(getLogEntryKey(entry)))
          : incoming;
      if (filteredIncoming.length === 0) return;
      const pending = pendingEntriesRef.current;
      pending.push(...filteredIncoming);
      const overflow = pending.length - LOG_CAP * 2;
      if (overflow > 0) pending.splice(0, overflow);
      if (flushTimerRef.current === null) {
        flushTimerRef.current = window.setTimeout(flushPendingEntries, LOG_FLUSH_INTERVAL_MS);
      }
    },
    [flushPendingEntries],
  );

  const loadSnapshot = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      const requestEpoch = clearEpochRef.current;
      const controller = signal ? null : new AbortController();
      if (controller) {
        snapshotAbortRef.current?.abort();
        snapshotAbortRef.current = controller;
      }
      const effectiveSignal = signal ?? controller?.signal;

      if (!silent) setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          claudeApi.listLogs(120, 0),
          listGeminiLogs({ tail: 100 }),
          listGeminiRequests({ limit: 80, offset: 0 }),
          codebuddyApi.getLogs(effectiveSignal),
          chatgptApi.getLogs(),
          cmdcodeApi.getLogs(cmdcodePollCursorRef.current, effectiveSignal),
          opencodeApi.getLogs(200, ocPollCursorRef.current, effectiveSignal),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).listLogs(effectiveSignal)),
        ]);
        if (effectiveSignal?.aborted || requestEpoch !== clearEpochRef.current) return;

        const [
          claudeRes,
          geminiLogsRes,
          geminiReqRes,
          codebuddyRes,
          chatgptRes,
          cmdcodeRes,
          opencodeRes,
          ...freeResults
        ] = results;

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
        const refreshedProviders: string[] = [];
        const replacedIdPrefixes: string[] = [];

        if (claudeRes.status === "fulfilled") {
          refreshedProviders.push("claude");
          batch.push(...mapClaudeLogs(claudeRes.value.logs ?? [], locale));
        }

        if (geminiLogsRes.status === "fulfilled" && geminiReqRes.status === "fulfilled") {
          refreshedProviders.push("gemini");
          batch.push(...mapGeminiSystemLogs(geminiLogsRes.value.items ?? []));
          batch.push(...mapGeminiRequestLogs(geminiReqRes.value.items ?? [], locale));
        } else {
          if (geminiLogsRes.status === "fulfilled") {
            replacedIdPrefixes.push("gm-sys-");
            batch.push(...mapGeminiSystemLogs(geminiLogsRes.value.items ?? []));
          }
          if (geminiReqRes.status === "fulfilled") {
            replacedIdPrefixes.push("gm-req-");
            batch.push(...mapGeminiRequestLogs(geminiReqRes.value.items ?? [], locale));
          }
        }

        if (codebuddyRes.status === "fulfilled") {
          refreshedProviders.push("codebuddy");
          batch.push(...mapDiagnosticLogs("codebuddy", codebuddyRes.value.logs ?? []));
        }
        if (chatgptRes.status === "fulfilled") {
          refreshedProviders.push("chatgpt");
          batch.push(...mapDiagnosticLogs("chatgpt", chatgptRes.value.logs ?? []));
        }
        if (cmdcodeRes.status === "fulfilled") {
          const entries = cmdcodeRes.value.entries ?? [];
          if (typeof cmdcodeRes.value.last_seq === "number" && cmdcodeRes.value.last_seq > cmdcodePollCursorRef.current) {
            cmdcodePollCursorRef.current = cmdcodeRes.value.last_seq;
          }
          for (const item of entries) {
            if (typeof item.seq === "number" && item.seq > cmdcodePollCursorRef.current) {
              cmdcodePollCursorRef.current = item.seq;
            }
          }
          if (entries.length > 0) {
            batch.push(...mapCmdCodeLogs(entries));
          }
        }
        if (opencodeRes.status === "fulfilled") {
          const events = opencodeRes.value.events ?? [];
          if (ocSeenKeysRef.current.size > MAX_LOG_SEEN_KEYS) ocSeenKeysRef.current.clear();
          const fresh = filterUnseenOpenCodeEvents(events, ocSeenKeysRef.current);
          if (fresh.length > 0) {
            batch.push(...mapOpenCodeLogs(fresh));
            markOpenCodeEventsSeen(fresh, ocSeenKeysRef.current);
          }
          ocPollCursorRef.current = nextOpenCodePollCursor(ocPollCursorRef.current, events);
        }

        FREE_PROVIDER_IDS.forEach((_pid, idx) => {
          const r = freeResults[idx];
          if (r && r.status === "fulfilled") {
            batch.push(...r.value);
          }
        });

        const visibleBatch = filterEntriesAfterClear(batch, clearWatermarkRef.current);
        mergeIncoming(visibleBatch, refreshedProviders, replacedIdPrefixes);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        if (requestEpoch !== clearEpochRef.current) return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (controller && snapshotAbortRef.current === controller) {
          snapshotAbortRef.current = null;
        }
        if (!effectiveSignal?.aborted && requestEpoch === clearEpochRef.current) {
          setLoading(false);
        }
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
    freeStoresRef.current = stores;
    const unsubs = stores.map((store) => {
      const seen = new Map<string, string>();
      return store.subscribe(() => {
        const fresh = filterChangedFreeKitEntries(store.snapshot(), seen);
        if (fresh.length > 0) enqueueEntries(fresh);
      });
    });
    for (const s of stores) {
      s.setPaused(pausedRef.current);
      s.connect();
    }

    const ocStore = new OpenCodeLogStore({ maxEvents: 200 });
    ocStoreRef.current = ocStore;
    const ocUnsub = ocStore.subscribe(() => {
      const snap = ocStore.getSnapshot();
      if (snap.events.length === 0) return;
      if (ocSeenKeysRef.current.size > MAX_LOG_SEEN_KEYS) ocSeenKeysRef.current.clear();
      const fresh = filterUnseenOpenCodeEvents(snap.events, ocSeenKeysRef.current);
      if (fresh.length === 0) return;
      const mapped = mapOpenCodeLogs(fresh);
      markOpenCodeEventsSeen(fresh, ocSeenKeysRef.current);
      ocPollCursorRef.current = resolveOpenCodeCursorOnRestart(ocPollCursorRef.current, fresh);
      enqueueEntries(mapped);
    });
    ocStore.setPaused(pausedRef.current);
    ocStore.ensureConnected();

    return () => {
      for (const unsub of unsubs) unsub();
      for (const s of stores) s.disconnect();
      freeStoresRef.current = [];
      ocUnsub();
      ocStore.disconnect();
      ocStoreRef.current = null;
      if (flushTimerRef.current !== null) {
        window.clearTimeout(flushTimerRef.current);
        flushTimerRef.current = null;
      }
      snapshotAbortRef.current?.abort();
      snapshotAbortRef.current = null;
      pendingEntriesRef.current = [];
    };
  }, [enqueueEntries]);

  useEffect(() => {
    if (paused) return;
    const id = window.setInterval(() => {
      if (!document.hidden) void loadSnapshot(undefined, true);
    }, 4000);
    return () => window.clearInterval(id);
  }, [loadSnapshot, paused]);

  useEffect(() => {
    for (const s of freeStoresRef.current) {
      s.setPaused(paused);
    }
    ocStoreRef.current?.setPaused(paused);
  }, [paused]);

  const countsByProvider = useMemo(() => {
    const counts: Record<string, number> = { all: logs.length };
    for (const entry of logs) {
      counts[entry.provider_id] = (counts[entry.provider_id] ?? 0) + 1;
    }
    return counts;
  }, [logs]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return logs.filter((entry) => {
      if (tabSelection !== "all" && entry.provider_id !== tabSelection) return false;
      if (!matchesLogStatusFilter(entry, statusFilter)) return false;
      if (!q) return true;
      return (
        (entry.model || "").toLowerCase().includes(q) ||
        (entry.key_name || "").toLowerCase().includes(q) ||
        (entry.quota_group || "").toLowerCase().includes(q) ||
        (entry.protocol || "").toLowerCase().includes(q) ||
        (entry.error || "").toLowerCase().includes(q) ||
        (entry.detail || "").toLowerCase().includes(q) ||
        (entry.payload || "").toLowerCase().includes(q) ||
        normalizeLogLevel(entry.level).includes(q) ||
        String(entry.status).includes(q)
      );
    });
  }, [logs, search, statusFilter, tabSelection]);

  const handleTabChange = (next: UnifiedLogFilterProvider) => {
    setTabSelection(next);
    if (next !== "all" && isFreeMirrorProviderId(next)) {
      setActiveProvider(next as FreeMirrorProviderId);
    }
  };

  const handleClear = () => {
    clearEpochRef.current += 1;
    snapshotAbortRef.current?.abort();
    snapshotAbortRef.current = null;

    const existingCleared = clearWatermarkRef.current?.clearedKeys;
    const clearedKeys = new Set<string>(
      existingCleared && existingCleared.size <= MAX_LOG_SEEN_KEYS ? existingCleared : [],
    );
    let clearedAtMs = Math.max(Date.now(), clearWatermarkRef.current?.clearedAtMs ?? 0);
    for (const entry of [...logsRef.current, ...pendingEntriesRef.current]) {
      clearedKeys.add(getLogEntryKey(entry));
      const entryMs = resolveSortTime(entry);
      if (entryMs > clearedAtMs) clearedAtMs = entryMs;
    }
    clearWatermarkRef.current = { clearedAtMs, clearedKeys };

    for (const s of freeStoresRef.current) s.clear();
    ocStoreRef.current?.clear();
    if (flushTimerRef.current !== null) {
      window.clearTimeout(flushTimerRef.current);
      flushTimerRef.current = null;
    }
    pendingEntriesRef.current = [];
    setLoading(false);
    setLogs([]);
    setExpandedKeys(new Set());
  };

  const toggleRow = (rowKey: string) => {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(rowKey)) next.delete(rowKey);
      else next.add(rowKey);
      return next;
    });
  };

  const handleCopyPayload = async (rowKey: string, text: string) => {
    const ok = await copyText(text);
    if (ok) {
      setCopiedKey(rowKey);
      window.setTimeout(() => {
        setCopiedKey((curr) => (curr === rowKey ? null : curr));
      }, 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-lg)] border border-[var(--border-2)] bg-[var(--surface)] p-1.5">
        <div
          role="tablist"
          aria-label={t("common.provider")}
          className="seg-track flex min-w-0 flex-1 items-center gap-1 overflow-x-auto rounded-[var(--r-md)] p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={tabSelection === "all"}
            onClick={() => handleTabChange("all")}
            className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] px-2.5 text-xs whitespace-nowrap transition-colors ${
              tabSelection === "all" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <span>{t("freekit.common.allProviders")}</span>
            <span
              className={`font-mono text-[11px] tabular-nums ${
                tabSelection === "all" ? "text-[var(--text-2)]" : "text-[var(--text-3)]"
              }`}
            >
              {formatNumber(countsByProvider.all ?? 0, locale)}
            </span>
          </button>

          {providerTabs.map((meta) => {
            const Mark = meta.Mark;
            const active = tabSelection === meta.id;
            const count = countsByProvider[meta.id] ?? 0;
            return (
              <button
                key={meta.id}
                type="button"
                role="tab"
                aria-selected={active}
                title={meta.name}
                onClick={() => handleTabChange(meta.id)}
                className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] px-2.5 text-xs whitespace-nowrap transition-colors ${
                  active ? "seg-tab-active font-semibold" : "seg-tab"
                }`}
              >
                <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
                <span>{meta.shortName}</span>
                {count > 0 && (
                  <span
                    className={`font-mono text-[11px] tabular-nums ${
                      active ? "text-[var(--text-2)]" : "text-[var(--text-3)]"
                    }`}
                  >
                    {formatNumber(count, locale)}
                  </span>
                )}
              </button>
            );
          })}
        </div>

        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setPaused((p) => !p)}
            aria-pressed={paused}
            className={`inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium ${
              paused ? "btn-soft-blue" : "btn-secondary"
            }`}
          >
            {paused ? (
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
            ) : (
              <Pause className="h-3.5 w-3.5" strokeWidth={1.5} />
            )}
            <span>{paused ? t("freekit.logs.resume") : t("freekit.logs.pause")}</span>
          </button>

          <button
            type="button"
            disabled={loading}
            onClick={() => void loadSnapshot()}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
          </button>

          <button
            type="button"
            disabled={logs.length === 0}
            onClick={handleClear}
            title={t("freekit.logs.clear")}
            aria-label={t("freekit.logs.clear")}
            className="btn-danger inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span className="hidden sm:inline">{t("freekit.logs.clear")}</span>
          </button>
        </div>
      </div>

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span className="truncate">{loadError}</span>
          </span>
          <button
            type="button"
            onClick={() => void loadSnapshot()}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2 text-xs font-medium"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
          <div className="flex flex-wrap items-baseline gap-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("freekit.logs.streamTitle")}
            </h2>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              ({formatNumber(filtered.length, locale)})
            </span>
            <span className="hidden lg:inline text-[11px] text-[var(--text-3)]">
              · {copy.clickToExpand}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <div className="seg-track inline-flex h-7 items-center rounded-[var(--r-md)] p-0.5">
              {(
                [
                  { id: "all", label: copy.filterAll },
                  { id: "2xx", label: copy.filterOk },
                  { id: "errors", label: copy.filterErrors },
                ] as const
              ).map((opt) => (
                <button
                  key={opt.id}
                  type="button"
                  aria-pressed={statusFilter === opt.id}
                  onClick={() => setStatusFilter(opt.id)}
                  className={`inline-flex h-6 items-center rounded-[var(--r-sm)] px-2 text-[11px] transition-colors ${
                    statusFilter === opt.id ? "seg-tab-active font-semibold" : "seg-tab"
                  }`}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            <div className="relative w-44 sm:w-56">
              <Search
                className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                strokeWidth={1.5}
              />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t("common.search")}
                aria-label={t("common.search")}
                className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-7 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
              {search && (
                <button
                  type="button"
                  onClick={() => setSearch("")}
                  aria-label={t("common.clear")}
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                >
                  <X className="h-3 w-3" strokeWidth={1.5} />
                </button>
              )}
            </div>
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border-1)]">
          {filtered.length === 0 ? (
            <div className="p-8 text-center text-xs text-[var(--text-3)]">
              {loading ? t("common.loading") : t("freekit.logs.detailEmpty")}
            </div>
          ) : (
            filtered.map((entry, idx) => {
              const rowKey = getLogEntryKey(entry, idx);
              const isExpanded = expandedKeys.has(rowKey);
              const hops = entry.hops ?? 1;
              const badgeTone = getLogEntryBadgeTone(entry);
              const normalizedLevel = normalizeLogLevel(entry.level);
              const statusText = normalizedLevel
                ? normalizedLevel.toUpperCase()
                : entry.status > 0
                  ? String(entry.status)
                  : "—";
              const meta = resolveProviderMeta(entry.provider_id);
              const Mark = meta.Mark;
              const modelOrComponent = entry.model || entry.protocol || entry.key_name || "—";
              const summaryText = formatLogSummary(entry, 180);
              const expandedBody = isExpanded ? buildExpandedBody(entry) : "";

              return (
                <div key={rowKey} className={isExpanded ? "bg-[var(--surface-2)]/40" : ""}>
                  <button
                    type="button"
                    aria-expanded={isExpanded}
                    onClick={() => toggleRow(rowKey)}
                    className={`w-full flex items-center gap-2.5 px-3.5 py-2 text-left text-xs transition-colors ${
                      isExpanded ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span
                      title={formatDateTime(entry.time, locale)}
                      className="w-16 shrink-0 font-mono text-[11px] text-[var(--text-3)] tabular-nums whitespace-nowrap"
                    >
                      {formatLogTime(entry.time, locale)}
                    </span>

                    <span className="w-[104px] shrink-0 inline-flex items-center gap-1.5 text-[var(--text-2)] truncate">
                      <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
                      <span className="truncate">{meta.shortName}</span>
                    </span>

                    <span className="shrink-0">
                      <StatusTag tone={badgeTone}>
                        {statusText}
                        {hops > 1 ? ` · ${t("freekit.logs.hops", hops)}` : ""}
                      </StatusTag>
                    </span>

                    <span
                      title={modelOrComponent}
                      className="max-w-[170px] shrink-0 font-mono text-[11px] text-[var(--text-1)] truncate"
                    >
                      {modelOrComponent}
                    </span>

                    <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-[var(--text-2)]">
                      {summaryText}
                    </span>

                    <span className="w-14 shrink-0 text-right font-mono text-[11px] text-[var(--text-3)] tabular-nums whitespace-nowrap">
                      {formatDurationMs(entry.latency_ms)}
                    </span>

                    {isExpanded ? (
                      <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                    )}
                  </button>

                  {isExpanded && (
                    <div className="border-t border-[var(--border-1)] bg-[var(--surface-2)]/65 px-3.5 py-3 space-y-2.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-[var(--text-2)]">
                          <span>
                            <span className="text-[var(--text-3)]">{copy.metaTime}: </span>
                            <span className="font-mono text-[var(--text-1)] tabular-nums">
                              {formatDateTime(entry.time, locale)}
                            </span>
                          </span>
                          <span>
                            <span className="text-[var(--text-3)]">{copy.metaProvider}: </span>
                            <span className="font-medium text-[var(--text-1)]">{meta.name}</span>
                          </span>
                          {entry.protocol && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaProtocol}: </span>
                              <span className="font-mono text-[var(--text-1)]">{entry.protocol}</span>
                            </span>
                          )}
                          {entry.model && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaModel}: </span>
                              <span className="font-mono text-[var(--text-1)]">{entry.model}</span>
                            </span>
                          )}
                          {entry.key_name && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaAccount}: </span>
                              <span className="font-mono text-[var(--text-1)]">{entry.key_name}</span>
                            </span>
                          )}
                          {entry.quota_group && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaProxy}: </span>
                              <span className="font-mono text-[var(--text-1)]">{entry.quota_group}</span>
                            </span>
                          )}
                          {entry.status > 0 && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaStatus}: </span>
                              <span className="font-mono text-[var(--text-1)] tabular-nums">
                                HTTP {entry.status}
                              </span>
                            </span>
                          )}
                          {entry.latency_ms > 0 && (
                            <span>
                              <span className="text-[var(--text-3)]">{copy.metaLatency}: </span>
                              <span className="font-mono text-[var(--text-1)] tabular-nums">
                                {formatDurationMs(entry.latency_ms)}
                              </span>
                            </span>
                          )}
                        </div>
                      </div>

                      {entry.error && (
                        <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
                          <div className="font-semibold mb-0.5">{copy.errorLabel}</div>
                          <div className="font-mono whitespace-pre-wrap break-words">{entry.error}</div>
                        </div>
                      )}

                      <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] overflow-hidden">
                        <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-1.5">
                          <span className="text-[11px] font-medium text-[var(--text-2)]">
                            {entry.trace && entry.trace.length > 0 ? copy.traceLabel : copy.payloadLabel}
                          </span>
                          <button
                            type="button"
                            onClick={() => void handleCopyPayload(rowKey, expandedBody)}
                            className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                          >
                            {copiedKey === rowKey ? (
                              <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} />
                            ) : (
                              <Copy className="h-3 w-3" strokeWidth={1.5} />
                            )}
                            <span>{copiedKey === rowKey ? copy.copiedPayload : copy.copyPayload}</span>
                          </button>
                        </div>
                        <pre className="m-0 max-h-60 overflow-auto p-3 font-mono text-xs leading-relaxed text-[var(--text-1)] whitespace-pre-wrap break-words">
                          {expandedBody}
                        </pre>
                      </div>
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </section>
    </div>
  );
}
