import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Activity, ArchiveRestore, ArrowDownToLine, ArrowUpFromLine, ChevronDown, Copy, Lock, RefreshCw, Search, ShieldOff, Square, Trash2 } from "lucide-react";
import { opencodeApi } from "../api";
import { hubPoolApi } from "../../_shared/freekit/api";
import type {
  OpenCodeProxyBlacklistEntry,
  OpenCodeProxyBlacklistSnapshot,
  OpenCodeProxyStatus,
  OpenCodeSecretInput,
  OpenCodeSecretView,
  ProxyRowState,
} from "../types";
import {
  classifyProxyCheckResponse,
  formatDraftProxyDisplay,
  localizeProxyReason,
  matchesProxyPoolFilter,
  normalizeProxyLookupKey,
  resolveBulkProxyCopyLines,
  resolveProxyOperationalInfo,
  runConcurrentQueue,
  summarizeProxyPoolCounts,
  type ClassifiedProxyCheck,
  type ProxyOperationalInfo,
  type ProxyPoolFilter,
} from "../helpers";
import {
  ProxyExclusionBadge,
  ProxyPoolFilterTabs,
} from "./ProxyStatusBadges";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Pagination } from "../../../components/Pagination";
import {
  ProxyCleanCell,
  ProxyExitCell,
  ProxyRegionCell,
  ProxySpeedCell,
} from "../../../components/ProxyIntelCells";
import { useToast } from "../../../components/Toast";
import { copyText, formatNumber, formatProxyDisplay } from "../../../lib/format";
import { proxyIntelSearchText, type ProxyIntel } from "../../../lib/proxyIntel";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";

const DEFAULT_PROXY_PAGE_SIZE = 25;
const PROXY_PAGE_SIZE_OPTIONS = [20, 25, 50, 100] as const;

export interface ProxyManagedRow {
  key: string;
  input: OpenCodeSecretInput;
  display: string;
  state: ProxyRowState;
  result: ClassifiedProxyCheck | null;
  savedIntel?: ProxyIntel;
}

export interface WarpFormState {
  enabled: boolean;
  proxy_fallback: boolean;
  pool_size: number;
  stack: string;
  source_ipv6: string;
}

export function ProxiesPanel({
  savedProxies,
  trashedProxies = [],
  resetNonce,
  locked,
  proxyfile,
  proxyBindingsText,
  warp,
  onProxyfileChange,
  onProxyBindingsChange,
  onWarpChange,
  onInputsChange,
  onDeleteSavedProxies,
  onMutateTrashedProxies,
  onDraftDirtyChange,
  onReloadConfig,
}: {
  savedProxies: readonly OpenCodeSecretView[];
  trashedProxies?: readonly OpenCodeSecretView[];
  resetNonce: number;
  locked: boolean;
  proxyfile: string;
  proxyBindingsText: string;
  warp: WarpFormState;
  onProxyfileChange: (next: string) => void;
  onProxyBindingsChange: (next: string) => void;
  onWarpChange: (next: WarpFormState) => void;
  onInputsChange: (inputs: OpenCodeSecretInput[]) => void;
  onDeleteSavedProxies?: (ids: string[]) => Promise<boolean>;
  onMutateTrashedProxies?: (action: "trash" | "restore" | "delete_forever", ids: string[]) => Promise<boolean>;
  onDraftDirtyChange?: (dirty: boolean) => void;
  onReloadConfig?: () => Promise<void> | void;
}) {
  const { t, lang, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();

  const [savedRows, setSavedRows] = useState<ProxyManagedRow[]>(() =>
    savedProxies.map((item) => ({
      key: `id:${item.id}`,
      input: { id: item.id },
      display: formatProxyDisplay(item.display),
      state: "unchecked",
      result: null,
      savedIntel: item.intel,
    })),
  );
  const [draftText, setDraftText] = useState("");
  const [draftRows, setDraftRows] = useState<ProxyManagedRow[]>([]);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(() => new Set());
  const [viewMode, setViewMode] = useState<"active" | "trash">("active");
  const [selectedTrashIds, setSelectedTrashIds] = useState<Set<string>>(() => new Set());
  const [pendingDeleteForeverIds, setPendingDeleteForeverIds] = useState<string[] | null>(null);
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<ProxyPoolFilter>("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState<number>(DEFAULT_PROXY_PAGE_SIZE);

  const [blacklistSnapshot, setBlacklistSnapshot] = useState<OpenCodeProxyBlacklistSnapshot | null>(null);
  const [runtimeProxies, setRuntimeProxies] = useState<OpenCodeProxyStatus[]>([]);
  const [statusNowMs, setStatusNowMs] = useState(() => Date.now());
  const [refreshingPool, setRefreshingPool] = useState(false);
  const [clearingBlacklist, setClearingBlacklist] = useState(false);
  const [confirmClearBlacklist, setConfirmClearBlacklist] = useState(false);

  const [checkRun, setCheckRun] = useState<{ completed: number; total: number } | null>(null);
  const [pendingCheckTargets, setPendingCheckTargets] = useState<ProxyManagedRow[] | null>(null);
  const [pendingRemoveTargets, setPendingRemoveTargets] = useState<ProxyManagedRow[] | null>(null);
  const [deletingProxies, setDeletingProxies] = useState(false);
  const [copyMenuOpen, setCopyMenuOpen] = useState(false);
  const [pendingCopyTargets, setPendingCopyTargets] = useState<ProxyManagedRow[] | null>(null);
  const [revealingCopy, setRevealingCopy] = useState(false);
  const [syncingPool, setSyncingPool] = useState<"" | "from" | "to">("");

  const abortRef = useRef<AbortController | null>(null);
  const inFlightKeysRef = useRef<Set<string>>(new Set());
  const poolLoadSeqRef = useRef(0);
  const selectPageRef = useRef<HTMLInputElement | null>(null);
  const copyPopoverRef = useRef<HTMLDivElement | null>(null);
  const lastResetNonceRef = useRef(resetNonce);

  useEffect(() => {
    if (!copyMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (copyPopoverRef.current && e.target instanceof Node && !copyPopoverRef.current.contains(e.target)) {
        setCopyMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setCopyMenuOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [copyMenuOpen]);

  const stopChecks = useCallback(() => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    const inFlight = new Set(inFlightKeysRef.current);
    inFlightKeysRef.current.clear();
    if (inFlight.size > 0) {
      setSavedRows((prev) =>
        prev.map((row) =>
          inFlight.has(row.key) ? { ...row, state: "unchecked", result: null } : row,
        ),
      );
      setDraftRows((prev) =>
        prev.map((row) =>
          inFlight.has(row.key) ? { ...row, state: "unchecked", result: null } : row,
        ),
      );
    }
    setCheckRun(null);
  }, []);

  // Sync savedProxies from server config without clearing unsaved drafts or check results on surviving rows
  useEffect(() => {
    const validSavedKeys = new Set(savedProxies.map((item) => `id:${item.id}`));
    setSavedRows((prev) => {
      const prevMap = new Map(prev.map((r) => [r.key, r]));
      return savedProxies.map((item) => {
        const key = `id:${item.id}`;
        const existing = prevMap.get(key);
        const display = formatProxyDisplay(item.display);
        return existing
          ? { ...existing, display, savedIntel: item.intel ?? existing.savedIntel }
          : { key, input: { id: item.id }, display, state: "unchecked", result: null, savedIntel: item.intel };
      });
    });
    setSelectedKeys((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const k of prev) {
        if (!k.startsWith("id:") || validSavedKeys.has(k)) {
          next.add(k);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [savedProxies]);

  // Reset drafts, selection, and check state only on explicit config reload/save cycles
  useEffect(() => {
    if (lastResetNonceRef.current === resetNonce) return;
    lastResetNonceRef.current = resetNonce;
    stopChecks();
    setSelectedKeys(new Set());
    setDraftText("");
    setDraftRows([]);
  }, [resetNonce, stopChecks]);

  useEffect(() => {
    onDraftDirtyChange?.(draftText.trim().length > 0);
  }, [draftText, onDraftDirtyChange]);

  useEffect(() => {
    if (locked) stopChecks();
  }, [locked, stopChecks]);

  const loadRuntimePoolStatus = useCallback(async (signal?: AbortSignal) => {
    const seq = ++poolLoadSeqRef.current;
    setRefreshingPool(true);
    try {
      const [blRes, monRes] = await Promise.allSettled([
        opencodeApi.getProxyBlacklist(signal),
        opencodeApi.getMonitor(signal),
      ]);
      if (signal?.aborted || seq !== poolLoadSeqRef.current) return;
      if (blRes.status === "fulfilled") {
        setBlacklistSnapshot(blRes.value);
      }
      if (monRes.status === "fulfilled") {
        setRuntimeProxies(monRes.value.resources?.proxies ?? []);
      }
      setStatusNowMs(Date.now());
    } finally {
      if (!signal?.aborted && seq === poolLoadSeqRef.current) setRefreshingPool(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadRuntimePoolStatus(controller.signal);
    return () => controller.abort();
  }, [loadRuntimePoolStatus, resetNonce]);

  useEffect(() => {
    const id = window.setInterval(() => {
      if (!document.hidden) setStatusNowMs(Date.now());
    }, 30_000);
    return () => window.clearInterval(id);
  }, []);

  useEffect(() => () => stopChecks(), [stopChecks]);

  // Sync multiline draft textarea -> draftRows
  const handleDraftChange = (text: string) => {
    setDraftText(text);
    const values = [
      ...new Set(
        text
          .split(/\r?\n/)
          .map((v) => v.trim())
          .filter(Boolean),
      ),
    ];
    setDraftRows((prev) => {
      const prevMap = new Map(prev.map((r) => [r.input.value ?? "", r]));
      return values.map((value) => {
        const existing = prevMap.get(value);
        const display = formatDraftProxyDisplay(value, t("oc.proxy.invalid"));
        return existing
          ? { ...existing, display }
          : {
              key: `val:${value}`,
              input: { value },
              display,
              state: "unchecked",
              result: null,
            };
      });
    });
  };

  const allRows = useMemo(
    () => savedRows.concat(draftRows),
    [savedRows, draftRows],
  );

  useEffect(() => {
    onInputsChange(allRows.map((row) => ({ ...row.input })));
  }, [allRows, onInputsChange]);

  const { blacklistById, blacklistByProxy } = useMemo(() => {
    const byId = new Map<string, OpenCodeProxyBlacklistEntry>();
    const byProxy = new Map<string, OpenCodeProxyBlacklistEntry>();
    for (const entry of blacklistSnapshot?.entries ?? []) {
      if (entry.id) byId.set(entry.id, entry);
      if (entry.proxy) {
        const display = formatProxyDisplay(entry.proxy);
        byProxy.set(display, entry);
        byProxy.set(normalizeProxyLookupKey(display), entry);
      }
    }
    return { blacklistById: byId, blacklistByProxy: byProxy };
  }, [blacklistSnapshot]);

  const { runtimeById, runtimeByAddress } = useMemo(() => {
    const byId = new Map<string, OpenCodeProxyStatus>();
    const byAddress = new Map<string, OpenCodeProxyStatus>();
    for (const item of runtimeProxies) {
      if (item.id) byId.set(item.id, item);
      if (item.address) {
        const display = formatProxyDisplay(item.address);
        byAddress.set(display, item);
        byAddress.set(normalizeProxyLookupKey(display), item);
      }
    }
    return { runtimeById: byId, runtimeByAddress: byAddress };
  }, [runtimeProxies]);

  const enrichedRows = useMemo(
    () =>
      allRows.map((row): ProxyManagedRow & { info: ProxyOperationalInfo; intel?: ProxyIntel; runtimeLatencyMs?: number } => {
        const id = row.input.id ?? "";
        const lookupKey = normalizeProxyLookupKey(row.display);
        const blacklistEntry =
          (id ? blacklistById.get(id) : undefined) ??
          blacklistByProxy.get(row.display) ??
          blacklistByProxy.get(lookupKey) ??
          null;
        const runtimeStatus =
          (id ? runtimeById.get(id) : undefined) ??
          runtimeByAddress.get(row.display) ??
          runtimeByAddress.get(lookupKey) ??
          null;
        const intel = row.result?.intel ?? runtimeStatus?.intel ?? row.savedIntel;
        return {
          ...row,
          intel,
          runtimeLatencyMs: runtimeStatus?.ewma_latency_ms,
          info: resolveProxyOperationalInfo({
            checkState: row.state,
            runtimeStatus,
            blacklistEntry,
            nowMs: statusNowMs,
          }),
        };
      }),
    [allRows, blacklistById, blacklistByProxy, runtimeByAddress, runtimeById, statusNowMs],
  );

  const poolCounts = useMemo(
    () => summarizeProxyPoolCounts(enrichedRows.map((row) => row.info)),
    [enrichedRows],
  );

  const filteredRows = useMemo(() => {
    const q = search.trim().toLowerCase();
    return enrichedRows.filter((row) => {
      if (!matchesProxyPoolFilter(row.info, statusFilter)) return false;
      if (q) {
        const haystack = `${row.display} ${proxyIntelSearchText(row.intel)}`.toLowerCase();
        if (!haystack.includes(q)) return false;
      }
      return true;
    });
  }, [enrichedRows, search, statusFilter]);

  const filteredTrashRows = useMemo(() => {
    const q = search.trim().toLowerCase();
    return trashedProxies
      .map((item) => ({
        ...item,
        formattedDisplay: formatProxyDisplay(item.display),
      }))
      .filter((item) => {
        if (!q) return true;
        const haystack = `${item.formattedDisplay} ${proxyIntelSearchText(item.intel)}`.toLowerCase();
        return haystack.includes(q);
      });
  }, [search, trashedProxies]);

  const activeTrashSelectedIds = useMemo(() => {
    const valid = new Set(trashedProxies.map((item) => item.id));
    return new Set([...selectedTrashIds].filter((id) => valid.has(id)));
  }, [selectedTrashIds, trashedProxies]);

  const totalPages = Math.max(1, Math.ceil(filteredRows.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageRows = useMemo(
    () => filteredRows.slice((safePage - 1) * pageSize, safePage * pageSize),
    [filteredRows, pageSize, safePage],
  );

  const availableRows = useMemo(
    () => enrichedRows.filter((r) => r.state === "available" && r.info.exclusionKind === null),
    [enrichedRows],
  );

  const counts = useMemo(() => {
    let checked = 0;
    for (const row of enrichedRows) {
      if (row.state !== "unchecked" && row.state !== "checking") checked++;
    }
    return { checked, available: availableRows.length, unavailable: poolCounts.dead };
  }, [availableRows.length, enrichedRows, poolCounts.dead]);

  const clearableRowCount = useMemo(
    () => enrichedRows.filter((row) => row.info.canClearBlacklist).length,
    [enrichedRows],
  );

  const activeBlacklistTotal = Math.max(
    clearableRowCount,
    (blacklistSnapshot?.blacklisted_429 ?? 0) + (blacklistSnapshot?.short_cooldown_429 ?? 0),
  );

  const activeSelectedKeys = useMemo(() => {
    const valid = new Set(allRows.map((r) => r.key));
    return new Set([...selectedKeys].filter((k) => valid.has(k)));
  }, [allRows, selectedKeys]);

  const copyTargets = useMemo(
    () =>
      activeSelectedKeys.size > 0
        ? allRows.filter((r) => activeSelectedKeys.has(r.key))
        : filteredRows,
    [activeSelectedKeys, allRows, filteredRows],
  );

  const copyPreview = useMemo(
    () => resolveBulkProxyCopyLines(copyTargets, savedProxies),
    [copyTargets, savedProxies],
  );

  const availablePreview = useMemo(
    () => resolveBulkProxyCopyLines(availableRows, savedProxies),
    [availableRows, savedProxies],
  );

  const pageCheckedCount = useMemo(
    () => pageRows.filter((r) => activeSelectedKeys.has(r.key)).length,
    [pageRows, activeSelectedKeys],
  );

  useEffect(() => {
    if (!selectPageRef.current) return;
    selectPageRef.current.indeterminate =
      pageCheckedCount > 0 && pageCheckedCount < pageRows.length;
  }, [pageCheckedCount, pageRows.length]);

  const busy = locked || checkRun !== null;

  const updateRowState = useCallback(
    (key: string, state: ProxyRowState, result: ClassifiedProxyCheck | null) => {
      if (key.startsWith("id:")) {
        setSavedRows((prev) =>
          prev.map((row) => (row.key === key ? { ...row, state, result } : row)),
        );
      } else {
        setDraftRows((prev) =>
          prev.map((row) => (row.key === key ? { ...row, state, result } : row)),
        );
      }
    },
    [],
  );

  const executeCheck = useCallback(
    async (targets: ProxyManagedRow[]) => {
      if (targets.length === 0 || locked) return;
      stopChecks();
      const controller = new AbortController();
      abortRef.current = controller;
      setCheckRun({ completed: 0, total: targets.length });

      let completed = 0;
      await runConcurrentQueue(
        targets,
        4,
        async (row) => {
          inFlightKeysRef.current.add(row.key);
          updateRowState(row.key, "checking", null);
          try {
            const resp = await opencodeApi.checkProxy(row.input, controller.signal);
            if (controller.signal.aborted) return;
            const classified = classifyProxyCheckResponse(resp);
            updateRowState(row.key, classified.state, classified);
          } catch {
            if (controller.signal.aborted) return;
            updateRowState(row.key, "inconclusive", {
              state: "inconclusive",
              reason: "management_error",
              latency_ms: null,
              status: null,
            });
          } finally {
            inFlightKeysRef.current.delete(row.key);
            if (!controller.signal.aborted) {
              completed++;
              setCheckRun({ completed, total: targets.length });
            }
          }
        },
        controller.signal,
      );

      if (abortRef.current === controller) {
        abortRef.current = null;
        setCheckRun(null);
      }
      if (!controller.signal.aborted) {
        void loadRuntimePoolStatus();
      }
    },
    [loadRuntimePoolStatus, locked, stopChecks, updateRowState],
  );

  const executeClearBlacklist = async (target?: { id?: string; proxy?: string }) => {
    if (clearingBlacklist) return;
    setClearingBlacklist(true);
    try {
      const res = await opencodeApi.clearProxyBlacklist(target);
      const seq = ++poolLoadSeqRef.current;
      setBlacklistSnapshot(res.snapshot);
      setStatusNowMs(Date.now());
      setConfirmClearBlacklist(false);
      pushToast(
        res.cleared > 0
          ? t("oc.proxy.clearedBlacklist", formatNumber(res.cleared, locale))
          : t("oc.proxy.clearBlacklistNone"),
        res.cleared > 0 ? "ok" : "info",
      );
      void opencodeApi
        .getMonitor()
        .then((mon) => {
          if (seq === poolLoadSeqRef.current) {
            setRuntimeProxies(mon.resources?.proxies ?? []);
            setStatusNowMs(Date.now());
          }
        })
        .catch(() => undefined);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setClearingBlacklist(false);
    }
  };

  const executeRemove = async (targets: ProxyManagedRow[]) => {
    const savedIds: string[] = [];
    const draftKeys = new Set<string>();
    const targetKeys = new Set<string>();

    for (const row of targets) {
      targetKeys.add(row.key);
      if (row.input.id) {
        savedIds.push(row.input.id);
      } else {
        draftKeys.add(row.key);
      }
    }

    if (savedIds.length > 0) {
      setDeletingProxies(true);
      let ok = false;
      try {
        if (onMutateTrashedProxies) {
          ok = await onMutateTrashedProxies("trash", savedIds);
        } else if (onDeleteSavedProxies) {
          ok = await onDeleteSavedProxies(savedIds);
        }
      } finally {
        setDeletingProxies(false);
        setPendingRemoveTargets(null);
      }
      if (!ok) return;
    } else {
      setPendingRemoveTargets(null);
    }

    if (draftKeys.size > 0) {
      const nextDrafts = draftRows.filter((r) => !draftKeys.has(r.key));
      setDraftRows(nextDrafts);
      setDraftText(nextDrafts.map((r) => r.input.value ?? "").join("\n"));
      if (savedIds.length === 0) {
        pushToast(t("oc.proxy.draftRemoved", draftKeys.size), "info");
      }
    }

    setSelectedKeys((prev) => {
      const next = new Set(prev);
      for (const k of targetKeys) next.delete(k);
      return next;
    });
  };

  const executeRestoreTrashed = async (ids: string[]) => {
    if (!onMutateTrashedProxies || ids.length === 0) return;
    setDeletingProxies(true);
    try {
      const ok = await onMutateTrashedProxies("restore", ids);
      if (ok) {
        setSelectedTrashIds((prev) => {
          const next = new Set(prev);
          for (const id of ids) next.delete(id);
          return next;
        });
      }
    } finally {
      setDeletingProxies(false);
    }
  };

  const executeDeleteForeverTrashed = async (ids: string[]) => {
    if (!onMutateTrashedProxies || ids.length === 0) {
      setPendingDeleteForeverIds(null);
      return;
    }
    setDeletingProxies(true);
    try {
      const ok = await onMutateTrashedProxies("delete_forever", ids);
      if (ok) {
        setSelectedTrashIds((prev) => {
          const next = new Set(prev);
          for (const id of ids) next.delete(id);
          return next;
        });
      }
    } finally {
      setDeletingProxies(false);
      setPendingDeleteForeverIds(null);
    }
  };

  const executeRevealCopy = async (targets: ProxyManagedRow[], password: string) => {
    if (targets.length === 0) {
      setPendingCopyTargets(null);
      return;
    }
    const usedBypass = password === "" && !requireReauthForReveal;
    setRevealingCopy(true);
    try {
      const secrets = await opencodeApi.revealSecrets(password);
      const { lines } = resolveBulkProxyCopyLines(targets, savedProxies, secrets.proxies);
      setPendingCopyTargets(null);
      if (lines.length === 0) {
        pushToast(t("oc.proxy.copyEmpty"), "info");
        return;
      }
      const ok = await copyText(lines.join("\n"));
      pushToast(
        ok ? t("oc.proxy.copiedCount", lines.length) : t("common.copyFailed"),
        ok ? "ok" : "bad",
      );
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setPendingCopyTargets(targets);
      }
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRevealingCopy(false);
    }
  };

  const executeCopyProxies = async (targets: ProxyManagedRow[], displayedOnly = false) => {
    setCopyMenuOpen(false);
    if (revealingCopy) return;
    if (targets.length === 0) {
      pushToast(t("oc.proxy.copyEmpty"), "info");
      return;
    }
    const resolved = resolveBulkProxyCopyLines(targets, savedProxies);
    if (resolved.lines.length === 0) {
      pushToast(t("oc.proxy.copyEmpty"), "info");
      return;
    }
    if (!displayedOnly && resolved.needsReveal) {
      if (!requireReauthForReveal) {
        await executeRevealCopy(targets, "");
        return;
      }
      setPendingCopyTargets(targets);
      return;
    }
    const ok = await copyText(resolved.lines.join("\n"));
    pushToast(
      ok ? t("oc.proxy.copiedCount", resolved.lines.length) : t("common.copyFailed"),
      ok ? "ok" : "bad",
    );
  };

  const handleRevealCopySubmit = async (password: string) => {
    await executeRevealCopy(pendingCopyTargets ?? [], password);
  };

  const handleSyncPool = async (direction: "from" | "to") => {
    setSyncingPool(direction);
    try {
      if (direction === "from") {
        // Pull shared pool proxies into OpenCode config.
        const res = await hubPoolApi.syncProxiesToOpenCode();
        pushToast(t("oc.proxy.syncFromDone", res.synced, res.skipped), "ok");
      } else {
        // Push OpenCode proxies into the shared pool.
        const res = await hubPoolApi.syncProxiesFromOpenCode();
        pushToast(t("oc.proxy.syncToDone", res.imported), "ok");
      }
      await onReloadConfig?.();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSyncingPool("");
    }
  };

  const stateTone = (state: ProxyRowState): BadgeTone => {
    if (state === "available") return "ok";
    if (state === "unavailable") return "bad";
    if (state === "unchecked") return "neutral";
    return "warn";
  };

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5 overflow-y-auto xl:overflow-hidden">
      {/* Left: Inline Proxies Card (Full-Viewport Height) */}
      <div className="xl:col-span-8 panel-surface flex flex-col min-h-[360px] xl:min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.proxy.title")}</h3>
            <p className="text-[11px] text-[var(--text-2)] tabular-nums">
              {t(
                "oc.proxy.summary",
                allRows.length,
                filteredRows.length,
                activeSelectedKeys.size,
                counts.checked,
                counts.unavailable,
              )}
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 w-full sm:w-auto">
            <button
              type="button"
              disabled={refreshingPool || locked}
              onClick={() => void loadRuntimePoolStatus()}
              title={t("oc.common.refresh")}
              aria-label={t("oc.common.refresh")}
              className="btn-secondary inline-flex items-center justify-center p-1.5 disabled:opacity-50"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${refreshingPool ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
            </button>
            <div className="relative flex-1 sm:w-52">
              <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
              <input
                type="text"
                value={search}
                disabled={locked}
                onChange={(e) => {
                  setSearch(e.target.value);
                  setPage(1);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") e.preventDefault();
                }}
                placeholder={t("oc.proxy.search")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>
        </div>

        <div className="shrink-0 flex flex-wrap items-center justify-between gap-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            {viewMode === "active" ? (
              <ProxyPoolFilterTabs
                value={statusFilter}
                counts={poolCounts}
                disabled={locked}
                onChange={(next) => {
                  setStatusFilter(next);
                  setPage(1);
                }}
              />
            ) : (
              <button
                type="button"
                disabled={locked}
                onClick={() => setViewMode("active")}
                className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium tabular-nums disabled:opacity-50"
              >
                <span>
                  {t("oc.proxy.tab.active")} ({formatNumber(allRows.length, locale)})
                </span>
              </button>
            )}

            {onMutateTrashedProxies && (
              <button
                type="button"
                disabled={locked}
                aria-pressed={viewMode === "trash"}
                onClick={() => setViewMode((m) => (m === "trash" ? "active" : "trash"))}
                className={`inline-flex items-center gap-1 rounded-[var(--r-md)] border px-2.5 py-1 text-[11px] font-medium tabular-nums transition-colors disabled:opacity-50 ${
                  viewMode === "trash"
                    ? "border-[var(--warn)] bg-[var(--warn-bg)] text-[var(--warn)]"
                    : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                <span>
                  {t("oc.proxy.tab.trash")} ({formatNumber(trashedProxies.length, locale)})
                </span>
              </button>
            )}
          </div>
        </div>

        {viewMode === "trash" ? (
          <>
            <div className="panel-subtle shrink-0 border border-[var(--border-1)] px-3 py-2 text-[11px] text-[var(--text-2)]">
              {t("oc.proxy.trashNotice")}
            </div>

            <div className="shrink-0 flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                disabled={locked || deletingProxies || activeTrashSelectedIds.size === 0}
                onClick={() => void executeRestoreTrashed([...activeTrashSelectedIds])}
                className="btn-soft-blue inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium disabled:opacity-50"
              >
                <ArchiveRestore className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("oc.proxy.restoreSelected")}</span>
              </button>

              <button
                type="button"
                disabled={locked || deletingProxies || activeTrashSelectedIds.size === 0}
                onClick={() => setPendingDeleteForeverIds([...activeTrashSelectedIds])}
                className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium disabled:opacity-50"
              >
                <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("oc.proxy.deleteForever")}</span>
              </button>

              {trashedProxies.length > 0 && (
                <button
                  type="button"
                  disabled={locked || deletingProxies}
                  onClick={() => setPendingDeleteForeverIds(trashedProxies.map((item) => item.id))}
                  className="btn-secondary ml-auto inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium text-[var(--bad)] disabled:opacity-50"
                >
                  <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                  <span>
                    {t("oc.proxy.emptyTrash")} ({formatNumber(trashedProxies.length, locale)})
                  </span>
                </button>
              )}
            </div>

            <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                  <tr className="border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                    <th className="w-8 px-2 py-1.5">
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        disabled={locked || filteredTrashRows.length === 0}
                        checked={
                          filteredTrashRows.length > 0 &&
                          filteredTrashRows.every((item) => activeTrashSelectedIds.has(item.id))
                        }
                        onChange={(e) => {
                          const checked = e.target.checked;
                          setSelectedTrashIds((prev) => {
                            const next = new Set(prev);
                            for (const item of filteredTrashRows) {
                              if (checked) next.add(item.id);
                              else next.delete(item.id);
                            }
                            return next;
                          });
                        }}
                        aria-label={t("oc.proxy.selectFiltered")}
                      />
                    </th>
                    <th className="px-2 py-1.5">{t("oc.proxy.col.address")}</th>
                    <th className="px-2 py-1.5">{t("oc.proxy.col.exitIp")}</th>
                    <th className="px-2 py-1.5">{t("oc.proxy.col.region")}</th>
                    <th className="px-2 py-1.5">{t("oc.proxy.col.clean")}</th>
                    <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.latency")}</th>
                    <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.actions")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {filteredTrashRows.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="px-2.5 py-6 text-center text-xs text-[var(--text-3)]">
                        {trashedProxies.length > 0 ? t("oc.proxy.noMatch") : t("oc.proxy.trashEmpty")}
                      </td>
                    </tr>
                  ) : (
                    filteredTrashRows.map((item) => (
                      <tr key={item.id} className="hover:bg-[var(--surface-2)]">
                        <td className="px-2 py-1.5">
                          <input
                            type="checkbox"
                            className="u-checkbox"
                            disabled={locked || deletingProxies}
                            checked={activeTrashSelectedIds.has(item.id)}
                            onChange={(e) => {
                              const checked = e.target.checked;
                              setSelectedTrashIds((prev) => {
                                const next = new Set(prev);
                                if (checked) next.add(item.id);
                                else next.delete(item.id);
                                return next;
                              });
                            }}
                            aria-label={item.formattedDisplay}
                          />
                        </td>
                        <td className="px-2 py-1.5 font-mono text-[11px] text-[var(--text-1)] break-all">
                          {item.formattedDisplay}
                        </td>
                        <td className="px-2 py-1.5">
                          <ProxyExitCell intel={item.intel} lang={lang} />
                        </td>
                        <td className="px-2 py-1.5">
                          <ProxyRegionCell intel={item.intel} />
                        </td>
                        <td className="px-2 py-1.5">
                          <ProxyCleanCell intel={item.intel} lang={lang} />
                        </td>
                        <td className="px-2 py-1.5 text-right">
                          <ProxySpeedCell intel={item.intel} lang={lang} />
                        </td>
                        <td className="px-2 py-1.5 text-right whitespace-nowrap">
                          <div className="inline-flex items-center gap-1">
                            <button
                              type="button"
                              disabled={locked || deletingProxies}
                              onClick={() => void executeRestoreTrashed([item.id])}
                              className="btn-soft-blue inline-flex items-center gap-1 px-1.5 py-0.5 text-[11px] disabled:opacity-50"
                            >
                              <ArchiveRestore className="h-3 w-3" strokeWidth={1.75} />
                              <span>{t("oc.proxy.restore")}</span>
                            </button>
                            <button
                              type="button"
                              disabled={locked || deletingProxies}
                              onClick={() => setPendingDeleteForeverIds([item.id])}
                              className="btn-danger px-1.5 py-0.5 text-[11px] disabled:opacity-50"
                            >
                              {t("oc.proxy.deleteForever")}
                            </button>
                          </div>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </>
        ) : (
          <>
        {/* Action Toolbar */}
        <div className="shrink-0 flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={busy || filteredRows.length === 0}
            onClick={() => setPendingCheckTargets(filteredRows)}
            className="btn-primary inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium disabled:opacity-50"
          >
            <Activity className="h-3 w-3" />
            <span>{t("oc.proxy.checkFiltered")}</span>
          </button>

          <button
            type="button"
            disabled={busy || activeSelectedKeys.size === 0}
            onClick={() =>
              setPendingCheckTargets(allRows.filter((r) => activeSelectedKeys.has(r.key)))
            }
            className="btn-soft-blue inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium disabled:opacity-50"
          >
            <Activity className="h-3 w-3" />
            <span>{t("oc.proxy.checkSelected")}</span>
          </button>

          {checkRun && (
            <button
              type="button"
              onClick={stopChecks}
              className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px] font-medium"
            >
              <Square className="h-3 w-3" />
              <span>{t("oc.proxy.stop")}</span>
            </button>
          )}

          <button
            type="button"
            disabled={busy || filteredRows.length === 0}
            onClick={() =>
              setSelectedKeys((prev) => {
                const next = new Set(prev);
                for (const r of filteredRows) next.add(r.key);
                return next;
              })
            }
            className="btn-secondary px-2 py-1 text-[11px] disabled:opacity-50"
          >
            {t("oc.proxy.selectFiltered")}
          </button>

          <button
            type="button"
            disabled={busy || counts.unavailable === 0}
            onClick={() =>
              setSelectedKeys(
                new Set(enrichedRows.filter((r) => r.info.checkDead).map((r) => r.key)),
              )
            }
            className="btn-secondary px-2 py-1 text-[11px] disabled:opacity-50"
          >
            {t("oc.proxy.selectUnavailable")}
          </button>

          <button
            type="button"
            disabled={busy || activeSelectedKeys.size === 0}
            onClick={() => setSelectedKeys(new Set())}
            className="btn-secondary px-2 py-1 text-[11px] disabled:opacity-50"
          >
            {t("oc.proxy.clearSelection")}
          </button>

          <div ref={copyPopoverRef} className="relative">
            <button
              type="button"
              disabled={locked || copyTargets.length === 0}
              aria-expanded={copyMenuOpen}
              onClick={() => setCopyMenuOpen((v) => !v)}
              className={`inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium tabular-nums disabled:opacity-50 ${
                copyMenuOpen ? "btn-soft-blue" : "btn-secondary"
              }`}
            >
              <Copy className="h-3 w-3 shrink-0" />
              <span>{t("oc.proxy.copyBulk", copyTargets.length)}</span>
              <ChevronDown className="h-3 w-3 shrink-0 opacity-70" />
            </button>

            {copyMenuOpen && (
              <div className="panel-surface absolute left-0 z-30 mt-1 w-72 p-1.5 shadow-[var(--shadow-md)] space-y-1">
                <div className="px-2 py-1 border-b border-[var(--border-1)]">
                  <div className="text-[11px] font-semibold text-[var(--text-1)]">
                    {t("oc.proxy.copyMenuTitle")}
                  </div>
                  <div className="text-[10px] text-[var(--text-3)] tabular-nums">
                    {activeSelectedKeys.size > 0
                      ? t("oc.proxy.copyScopeSelected", copyTargets.length)
                      : t("oc.proxy.copyScopeFiltered", copyTargets.length)}
                  </div>
                </div>

                <button
                  type="button"
                  onClick={() => void executeCopyProxies(copyTargets, false)}
                  className="flex w-full items-center justify-between gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  <span className="inline-flex items-center gap-1.5 min-w-0">
                    {copyPreview.needsReveal && requireReauthForReveal ? (
                      <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" />
                    ) : (
                      <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" />
                    )}
                    <span className="truncate">
                      {copyPreview.needsReveal && requireReauthForReveal
                        ? t("oc.proxy.copyListNeedsPw", copyTargets.length)
                        : t("oc.proxy.copyList", copyTargets.length)}
                    </span>
                  </span>
                </button>

                {counts.available > 0 && (
                  <button
                    type="button"
                    onClick={() => void executeCopyProxies(availableRows, false)}
                    className="flex w-full items-center justify-between gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <span className="inline-flex items-center gap-1.5 min-w-0">
                      {availablePreview.needsReveal && requireReauthForReveal ? (
                        <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--ok)]" />
                      ) : (
                        <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--ok)]" />
                      )}
                      <span className="truncate">
                        {t("oc.proxy.copyAvailable", counts.available)}
                      </span>
                    </span>
                  </button>
                )}

                {copyPreview.needsReveal && (
                  <button
                    type="button"
                    onClick={() => void executeCopyProxies(copyTargets, true)}
                    className="flex w-full items-center justify-between gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                  >
                    <span className="inline-flex items-center gap-1.5 min-w-0">
                      <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" />
                      <span className="truncate">{t("oc.proxy.copyDisplayed")}</span>
                    </span>
                  </button>
                )}
              </div>
            )}
          </div>

          <button
            type="button"
            disabled={busy || activeSelectedKeys.size === 0}
            onClick={() =>
              setPendingRemoveTargets(allRows.filter((r) => activeSelectedKeys.has(r.key)))
            }
            className="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px] disabled:opacity-50"
          >
            <Trash2 className="h-3 w-3" strokeWidth={1.75} />
            <span>{onMutateTrashedProxies ? t("oc.proxy.trashSelected") : t("oc.proxy.deleteSelected")}</span>
          </button>

          {activeBlacklistTotal > 0 && (
            <button
              type="button"
              disabled={busy || clearingBlacklist}
              onClick={() => setConfirmClearBlacklist(true)}
              className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium tabular-nums text-[var(--warn-text)] disabled:opacity-50"
            >
              <ShieldOff className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("oc.proxy.clearBlacklistAll", formatNumber(activeBlacklistTotal, locale))}</span>
            </button>
          )}

          <button
            type="button"
            disabled={locked || syncingPool !== ""}
            onClick={() => void handleSyncPool("from")}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
            title={t("oc.proxy.syncFromPool")}
          >
            <ArrowDownToLine className={`h-3 w-3 ${syncingPool === "from" ? "animate-pulse" : ""}`} strokeWidth={1.75} />
            <span>{syncingPool === "from" ? t("oc.proxy.syncing") : t("oc.proxy.syncFromPool")}</span>
          </button>

          <button
            type="button"
            disabled={locked || syncingPool !== ""}
            onClick={() => void handleSyncPool("to")}
            className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
            title={t("oc.proxy.syncToPool")}
          >
            <ArrowUpFromLine className={`h-3 w-3 ${syncingPool === "to" ? "animate-pulse" : ""}`} strokeWidth={1.75} />
            <span>{syncingPool === "to" ? t("oc.proxy.syncing") : t("oc.proxy.syncToPool")}</span>
          </button>
        </div>

        {/* Live Concurrent Progress */}
        {checkRun && (
          <div className="panel-subtle shrink-0 flex flex-col gap-1 p-2">
            <div className="flex items-center justify-between text-[11px] text-[var(--text-2)] tabular-nums">
              <span>{t("oc.proxy.progress", checkRun.completed, checkRun.total)}</span>
              <span>{Math.round((checkRun.completed / Math.max(1, checkRun.total)) * 100)}%</span>
            </div>
            <progress
              className="usage-meter"
              max={Math.max(1, checkRun.total)}
              value={checkRun.completed}
              aria-label={t("oc.proxy.progress", checkRun.completed, checkRun.total)}
            />
          </div>
        )}

        {/* Proxy Table (Fluid Full-Viewport Height) */}
        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
          <table
            className="w-full border-collapse text-left text-xs"
            aria-busy={checkRun !== null}
          >
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                <th className="w-8 px-2 py-1.5">
                  <input
                    ref={selectPageRef}
                    type="checkbox"
                    className="u-checkbox"
                    disabled={busy || pageRows.length === 0}
                    checked={pageRows.length > 0 && pageCheckedCount === pageRows.length}
                    onChange={(e) => {
                      const checked = e.target.checked;
                      setSelectedKeys((prev) => {
                        const next = new Set(prev);
                        for (const r of pageRows) {
                          if (checked) next.add(r.key);
                          else next.delete(r.key);
                        }
                        return next;
                      });
                    }}
                    aria-label={t("oc.proxy.selectFiltered")}
                  />
                </th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.address")}</th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.exitIp")}</th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.region")}</th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.clean")}</th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.status")}</th>
                <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.latency")}</th>
                <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {pageRows.length === 0 ? (
                <tr>
                  <td colSpan={8} className="px-2.5 py-4 text-center text-xs text-[var(--text-3)]">
                    {allRows.length > 0 ? t("oc.proxy.noMatch") : t("oc.proxy.empty")}
                  </td>
                </tr>
              ) : (
                pageRows.map((row) => (
                  <tr key={row.key} className="hover:bg-[var(--surface-2)]">
                    <td className="px-2 py-1">
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        disabled={busy}
                        checked={activeSelectedKeys.has(row.key)}
                        onChange={(e) => {
                          const checked = e.target.checked;
                          setSelectedKeys((prev) => {
                            const next = new Set(prev);
                            if (checked) next.add(row.key);
                            else next.delete(row.key);
                            return next;
                          });
                        }}
                        aria-label={row.display}
                      />
                    </td>
                    <td className="px-2 py-1 font-mono text-[11px] text-[var(--text-1)] break-all max-w-[200px]">
                      {row.display}
                    </td>
                    <td className="px-2 py-1">
                      <ProxyExitCell intel={row.intel} lang={lang} />
                    </td>
                    <td className="px-2 py-1">
                      <ProxyRegionCell intel={row.intel} />
                    </td>
                    <td className="px-2 py-1">
                      <ProxyCleanCell intel={row.intel} lang={lang} />
                    </td>
                    <td className="px-2 py-1">
                      <div className="flex flex-col gap-0.5">
                        <div className="flex flex-wrap items-start gap-1">
                          <Badge tone={stateTone(row.state)} dot={false}>
                            {t(`oc.proxy.state.${row.state}`)}
                          </Badge>
                          {row.result?.status && (
                            <Badge tone={row.result.status < 400 ? "ok" : "warn"} dot={false}>
                              HTTP {row.result.status}
                            </Badge>
                          )}
                          {row.info.runtimeDead &&
                            row.state !== "unavailable" &&
                            row.state !== "inconclusive" &&
                            row.state !== "rejected" && (
                              <Badge tone="bad" dot={false}>{t("oc.proxy.badge.runtimeDead")}</Badge>
                            )}
                          <ProxyExclusionBadge info={row.info} locale={locale} showDetail />
                        </div>
                        {row.result && (
                          <span className="text-[10px] text-[var(--text-3)]">
                            {localizeProxyReason(row.result.reason, t)}
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-2 py-1 text-right">
                      <ProxySpeedCell
                        latencyMs={row.result?.latency_ms ?? row.runtimeLatencyMs}
                        intel={row.intel}
                        lang={lang}
                      />
                    </td>
                    <td className="px-2 py-1 text-right whitespace-nowrap">
                      <div className="inline-flex items-center gap-1">
                        {row.info.canClearBlacklist && (
                          <button
                            type="button"
                            disabled={busy || clearingBlacklist}
                            onClick={() =>
                              void executeClearBlacklist(
                                row.input.id ? { id: row.input.id } : { proxy: row.display },
                              )
                            }
                            className="btn-secondary px-1.5 py-0.5 text-[11px] text-[var(--warn-text)] disabled:opacity-50"
                          >
                            {t("oc.proxy.unblacklist")}
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setPendingCheckTargets([row])}
                          className="btn-secondary px-1.5 py-0.5 text-[11px] disabled:opacity-50"
                        >
                          {t("oc.proxy.check")}
                        </button>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setPendingRemoveTargets([row])}
                          title={
                            row.input.id && onMutateTrashedProxies
                              ? t("oc.proxy.moveToTrash")
                              : t("oc.common.remove")
                          }
                          className={
                            row.input.id && onMutateTrashedProxies
                              ? "btn-secondary px-1.5 py-0.5 text-[11px] text-[var(--warn)] hover:text-[var(--bad)] disabled:opacity-50"
                              : "btn-danger px-1.5 py-0.5 text-[11px] disabled:opacity-50"
                          }
                        >
                          {row.input.id && onMutateTrashedProxies
                            ? t("oc.proxy.moveToTrash")
                            : t("oc.common.remove")}
                        </button>
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        <div className="shrink-0">
          <Pagination
            page={safePage}
            total={filteredRows.length}
            pageSize={pageSize}
            onPageChange={setPage}
            pageSizeOptions={PROXY_PAGE_SIZE_OPTIONS}
            onPageSizeChange={(size) => {
              setPageSize(size);
              setPage(1);
            }}
            prevLabel={t("oc.common.prev")}
            nextLabel={t("oc.common.next")}
            perPageLabel={t("oc.common.perPage")}
          />
        </div>
          </>
        )}
      </div>

      {/* Right: Add Proxies + Proxyfile & Bindings + WARP */}
      <div className="xl:col-span-4 flex flex-col gap-2.5 min-h-0 lg:overflow-y-auto pr-0.5">
        <div className="panel-surface shrink-0 flex flex-col gap-1.5 p-2.5">
          <label className="text-xs font-semibold text-[var(--text-1)]">
            {t("oc.proxy.addLabel")}
          </label>
          <textarea
            rows={3}
            value={draftText}
            disabled={busy}
            onChange={(e) => handleDraftChange(e.target.value)}
            placeholder="http://user:pass@127.0.0.1:8080&#10;socks5://127.0.0.1:1080&#10;direct"
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-60"
          />
          <p className="text-[11px] leading-snug text-[var(--text-3)]">
            {t("oc.proxy.syntaxHint")}
          </p>
        </div>

        <div className="panel-surface shrink-0 flex flex-col gap-2 p-2.5">
          <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.proxy.file")}</h3>
          <input
            type="text"
            aria-label={t("oc.proxy.file")}
            value={proxyfile}
            disabled={locked}
            onChange={(e) => onProxyfileChange(e.target.value)}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
          <div className="flex flex-col gap-1">
            <label className="text-[11px] font-medium text-[var(--text-2)]">
              {t("oc.proxy.bindings")}
            </label>
            <textarea
              rows={3}
              value={proxyBindingsText}
              disabled={locked}
              onChange={(e) => onProxyBindingsChange(e.target.value)}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>

        <div className="panel-surface shrink-0 flex flex-col gap-2 p-2.5">
          <div className="flex flex-col gap-0.5">
            <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.warp.title")}</h3>
            <p className="text-[11px] leading-snug text-[var(--text-3)]">{t("oc.warp.hint")}</p>
          </div>
          <div className="flex flex-wrap gap-x-3 gap-y-1">
            <label className="flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                disabled={locked}
                checked={warp.enabled}
                onChange={(e) => onWarpChange({ ...warp, enabled: e.target.checked })}
              />
              <span>{t("oc.warp.enabled")}</span>
            </label>
            <label className="flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                disabled={locked}
                checked={warp.proxy_fallback}
                onChange={(e) => onWarpChange({ ...warp, proxy_fallback: e.target.checked })}
              />
              <span>{t("oc.warp.proxyFallback")}</span>
            </label>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.warp.poolSize")}
              </label>
              <input
                type="number"
                min={1}
                max={32}
                disabled={locked}
                value={warp.pool_size}
                onChange={(e) => onWarpChange({ ...warp, pool_size: Number(e.target.value) })}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.warp.stack")}
              </label>
              <select
                disabled={locked}
                value={warp.stack}
                onChange={(e) => onWarpChange({ ...warp, stack: e.target.value })}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="ipv6">ipv6</option>
                <option value="ipv4">ipv4</option>
                <option value="dual">dual</option>
              </select>
            </div>
          </div>
          <div className="flex flex-col gap-0.5">
            <label className="text-[11px] font-medium text-[var(--text-2)]">
              {t("oc.warp.sourceV6")}
            </label>
            <input
              type="text"
              disabled={locked}
              value={warp.source_ipv6}
              onChange={(e) => onWarpChange({ ...warp, source_ipv6: e.target.value })}
              placeholder="2001:db8::/64"
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>
      </div>

      {/* Confirm Check Modal */}
      <ConfirmModal
        open={pendingCheckTargets !== null}
        title={t("oc.proxy.checkTitle")}
        message={t("oc.proxy.checkConfirm", pendingCheckTargets?.length ?? 0)}
        confirmLabel={t("oc.proxy.startCheck")}
        cancelLabel={t("oc.common.cancel")}
        onCancel={() => setPendingCheckTargets(null)}
        onConfirm={() => {
          const targets = pendingCheckTargets ?? [];
          setPendingCheckTargets(null);
          void executeCheck(targets);
        }}
      />

      {/* Confirm Trash / Remove Modal */}
      <ConfirmModal
        open={pendingRemoveTargets !== null}
        title={
          onMutateTrashedProxies && pendingRemoveTargets?.some((r) => Boolean(r.input.id))
            ? t("oc.proxy.trashTitle")
            : t("oc.proxy.removeTitle")
        }
        message={
          onMutateTrashedProxies && pendingRemoveTargets?.some((r) => Boolean(r.input.id))
            ? t("oc.proxy.trashConfirm", pendingRemoveTargets?.length ?? 0)
            : t("oc.proxy.removeConfirm", pendingRemoveTargets?.length ?? 0)
        }
        confirmLabel={
          onMutateTrashedProxies && pendingRemoveTargets?.some((r) => Boolean(r.input.id))
            ? t("oc.proxy.moveToTrash")
            : t("oc.common.remove")
        }
        cancelLabel={t("oc.common.cancel")}
        danger={!onMutateTrashedProxies || !pendingRemoveTargets?.some((r) => Boolean(r.input.id))}
        busy={deletingProxies}
        onCancel={() => setPendingRemoveTargets(null)}
        onConfirm={() => {
          const targets = pendingRemoveTargets ?? [];
          void executeRemove(targets);
        }}
      />

      {/* Confirm Permanent Delete From Trash */}
      <ConfirmModal
        open={pendingDeleteForeverIds !== null}
        title={t("oc.proxy.deleteForeverTitle")}
        message={t("oc.proxy.deleteForeverConfirm", pendingDeleteForeverIds?.length ?? 0)}
        confirmLabel={t("oc.proxy.deleteForever")}
        cancelLabel={t("oc.common.cancel")}
        danger
        busy={deletingProxies}
        onCancel={() => setPendingDeleteForeverIds(null)}
        onConfirm={() => {
          const ids = pendingDeleteForeverIds ?? [];
          void executeDeleteForeverTrashed(ids);
        }}
      />

      {/* Password Verification for Masked Proxy Export */}
      <PromptModal
        open={pendingCopyTargets !== null}
        title={t("oc.proxy.copyPasswordTitle")}
        label={t("oc.proxy.copyPasswordPrompt", pendingCopyTargets?.length ?? 0)}
        inputType="password"
        confirmLabel={t("oc.proxy.copyPasswordConfirm")}
        cancelLabel={t("oc.common.cancel")}
        busy={revealingCopy}
        onCancel={() => setPendingCopyTargets(null)}
        onSubmit={(pw) => void handleRevealCopySubmit(pw)}
      />

      {/* Confirm Clear 429 Proxy Blacklist */}
      <ConfirmModal
        open={confirmClearBlacklist}
        title={t("oc.proxy.clearBlacklistTitle")}
        message={t("oc.proxy.clearBlacklistConfirm", formatNumber(activeBlacklistTotal, locale))}
        confirmLabel={t("oc.proxy.clearBlacklistAll", formatNumber(activeBlacklistTotal, locale))}
        cancelLabel={t("oc.common.cancel")}
        danger
        busy={clearingBlacklist}
        onCancel={() => setConfirmClearBlacklist(false)}
        onConfirm={() => void executeClearBlacklist()}
      />
    </div>
  );
}
