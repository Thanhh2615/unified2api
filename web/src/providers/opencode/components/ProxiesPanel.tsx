import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Activity, ChevronDown, Copy, Lock, Search, Square, Trash2 } from "lucide-react";
import { opencodeApi } from "../api";
import type { OpenCodeSecretInput, OpenCodeSecretView, ProxyRowState } from "../types";
import {
  classifyProxyCheckResponse,
  formatDraftProxyDisplay,
  localizeProxyReason,
  resolveBulkProxyCopyLines,
  runConcurrentQueue,
  type ClassifiedProxyCheck,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Pagination } from "../../../components/Pagination";
import { useToast } from "../../../components/Toast";
import { copyText, formatProxyDisplay } from "../../../lib/format";

const PAGE_SIZE = 50;

export interface ProxyManagedRow {
  key: string;
  input: OpenCodeSecretInput;
  display: string;
  state: ProxyRowState;
  result: ClassifiedProxyCheck | null;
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
  locked,
  proxyfile,
  proxyBindingsText,
  warp,
  onProxyfileChange,
  onProxyBindingsChange,
  onWarpChange,
  onInputsChange,
}: {
  savedProxies: readonly OpenCodeSecretView[];
  locked: boolean;
  proxyfile: string;
  proxyBindingsText: string;
  warp: WarpFormState;
  onProxyfileChange: (next: string) => void;
  onProxyBindingsChange: (next: string) => void;
  onWarpChange: (next: WarpFormState) => void;
  onInputsChange: (inputs: OpenCodeSecretInput[]) => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [savedRows, setSavedRows] = useState<ProxyManagedRow[]>([]);
  const [draftText, setDraftText] = useState("");
  const [draftRows, setDraftRows] = useState<ProxyManagedRow[]>([]);
  const [removedIds, setRemovedIds] = useState<Set<string>>(() => new Set());
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(() => new Set());
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);

  const [checkRun, setCheckRun] = useState<{ completed: number; total: number } | null>(null);
  const [pendingCheckTargets, setPendingCheckTargets] = useState<ProxyManagedRow[] | null>(null);
  const [pendingRemoveTargets, setPendingRemoveTargets] = useState<ProxyManagedRow[] | null>(null);
  const [copyMenuOpen, setCopyMenuOpen] = useState(false);
  const [pendingCopyTargets, setPendingCopyTargets] = useState<ProxyManagedRow[] | null>(null);
  const [revealingCopy, setRevealingCopy] = useState(false);

  const abortRef = useRef<AbortController | null>(null);
  const inFlightKeysRef = useRef<Set<string>>(new Set());
  const selectPageRef = useRef<HTMLInputElement | null>(null);
  const copyPopoverRef = useRef<HTMLDivElement | null>(null);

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

  // Sync savedProxies from server config
  useEffect(() => {
    stopChecks();
    setRemovedIds(new Set());
    setSelectedKeys(new Set());
    setDraftText("");
    setDraftRows([]);
    setSavedRows((prev) => {
      const prevMap = new Map(prev.map((r) => [r.key, r]));
      return savedProxies.map((item) => {
        const key = `id:${item.id}`;
        const existing = prevMap.get(key);
        const display = formatProxyDisplay(item.display);
        return existing
          ? { ...existing, display }
          : { key, input: { id: item.id }, display, state: "unchecked", result: null };
      });
    });
  }, [savedProxies, stopChecks]);

  useEffect(() => {
    if (locked) stopChecks();
  }, [locked, stopChecks]);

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
    () =>
      savedRows
        .filter((r) => !r.input.id || !removedIds.has(r.input.id))
        .concat(draftRows),
    [savedRows, removedIds, draftRows],
  );

  useEffect(() => {
    onInputsChange(allRows.map((row) => ({ ...row.input })));
  }, [allRows, onInputsChange]);

  const filteredRows = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return allRows;
    return allRows.filter((row) => row.display.toLowerCase().includes(q));
  }, [allRows, search]);

  const totalPages = Math.max(1, Math.ceil(filteredRows.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const pageRows = useMemo(
    () => filteredRows.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE),
    [filteredRows, safePage],
  );

  const counts = useMemo(() => {
    let checked = 0;
    let available = 0;
    let unavailable = 0;
    for (const row of allRows) {
      if (row.state !== "unchecked" && row.state !== "checking") checked++;
      if (row.state === "available") available++;
      if (row.state === "unavailable") unavailable++;
    }
    return { checked, available, unavailable };
  }, [allRows]);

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

  const availableRows = useMemo(
    () => allRows.filter((r) => r.state === "available"),
    [allRows],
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
    },
    [locked, stopChecks, updateRowState],
  );

  const executeRemove = (targets: ProxyManagedRow[]) => {
    const targetKeys = new Set(targets.map((r) => r.key));
    setRemovedIds((prev) => {
      const next = new Set(prev);
      for (const r of targets) {
        if (r.input.id) next.add(r.input.id);
      }
      return next;
    });
    const nextDrafts = draftRows.filter((r) => !targetKeys.has(r.key));
    setDraftRows(nextDrafts);
    setDraftText(nextDrafts.map((r) => r.input.value ?? "").join("\n"));
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      for (const k of targetKeys) next.delete(k);
      return next;
    });
  };

  const executeCopyProxies = async (targets: ProxyManagedRow[], displayedOnly = false) => {
    setCopyMenuOpen(false);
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
    const targets = pendingCopyTargets ?? [];
    if (targets.length === 0) {
      setPendingCopyTargets(null);
      return;
    }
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
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRevealingCopy(false);
    }
  };

  const stateTone = (state: ProxyRowState): BadgeTone => {
    if (state === "available") return "ok";
    if (state === "unavailable") return "bad";
    if (state === "unchecked") return "neutral";
    return "warn";
  };

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5">
      {/* Left: Inline Proxies Card (Full-Viewport Height) */}
      <div className="xl:col-span-8 panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
            <h3 className="text-xs font-semibold text-[var(--text-1)]">{t("oc.proxy.title")}</h3>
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

          <div className="relative w-full sm:w-52">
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
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)]"
            />
          </div>
        </div>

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
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <Activity className="h-3 w-3" />
            <span>{t("oc.proxy.checkSelected")}</span>
          </button>

          {checkRun && (
            <button
              type="button"
              onClick={stopChecks}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] px-2.5 py-1 text-[11px] font-medium text-[var(--bad)]"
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
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("oc.proxy.selectFiltered")}
          </button>

          <button
            type="button"
            disabled={busy || counts.unavailable === 0}
            onClick={() =>
              setSelectedKeys(
                new Set(allRows.filter((r) => r.state === "unavailable").map((r) => r.key)),
              )
            }
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("oc.proxy.selectUnavailable")}
          </button>

          <button
            type="button"
            disabled={busy || activeSelectedKeys.size === 0}
            onClick={() => setSelectedKeys(new Set())}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("oc.proxy.clearSelection")}
          </button>

          <div ref={copyPopoverRef} className="relative">
            <button
              type="button"
              disabled={locked || copyTargets.length === 0}
              aria-expanded={copyMenuOpen}
              onClick={() => setCopyMenuOpen((v) => !v)}
              className={`inline-flex items-center gap-1 rounded-[var(--r-md)] border px-2 py-1 text-[11px] font-medium tabular-nums disabled:opacity-50 transition-colors ${
                copyMenuOpen
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-1)] hover:bg-[var(--surface-2)]"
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
                    {copyPreview.needsReveal ? (
                      <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" />
                    ) : (
                      <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" />
                    )}
                    <span className="truncate">
                      {copyPreview.needsReveal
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
                      {availablePreview.needsReveal ? (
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
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--bad)] hover:bg-[var(--bad-bg)] disabled:opacity-50"
          >
            <Trash2 className="h-3 w-3" />
            <span>{t("oc.proxy.deleteSelected")}</span>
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
                <th className="px-2 py-1.5">{t("oc.proxy.col.status")}</th>
                <th className="px-2 py-1.5">{t("oc.proxy.col.response")}</th>
                <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.latency")}</th>
                <th className="px-2 py-1.5 text-right">{t("oc.proxy.col.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {pageRows.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-2.5 py-4 text-center text-xs text-[var(--text-3)]">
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
                    <td className="px-2 py-1 font-mono text-[11px] text-[var(--text-1)] break-all">
                      {row.display}
                    </td>
                    <td className="px-2 py-1">
                      <div className="flex flex-col gap-0.5">
                        <div>
                          <Badge tone={stateTone(row.state)}>
                            {t(`oc.proxy.state.${row.state}`)}
                          </Badge>
                        </div>
                        {row.result && (
                          <span className="text-[10px] text-[var(--text-3)]">
                            {localizeProxyReason(row.result.reason, t)}
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-2 py-1 font-mono text-[11px] text-[var(--text-2)] tabular-nums">
                      {row.result?.status ? `HTTP ${row.result.status}` : "—"}
                    </td>
                    <td className="px-2 py-1 text-right font-mono text-[11px] text-[var(--text-2)] tabular-nums">
                      {row.result?.latency_ms != null ? `${row.result.latency_ms} ms` : "—"}
                    </td>
                    <td className="px-2 py-1 text-right whitespace-nowrap">
                      <div className="inline-flex items-center gap-1">
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setPendingCheckTargets([row])}
                          className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                        >
                          {t("oc.proxy.check")}
                        </button>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setPendingRemoveTargets([row])}
                          className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--bad)] hover:bg-[var(--bad-bg)] disabled:opacity-50"
                        >
                          {t("oc.common.remove")}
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
            pageSize={PAGE_SIZE}
            onPageChange={setPage}
            prevLabel={t("oc.common.prev")}
            nextLabel={t("oc.common.next")}
          />
        </div>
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
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2 font-mono text-[11px] text-[var(--text-1)] disabled:opacity-60"
          />
          <p className="text-[11px] leading-snug text-[var(--text-3)]">
            {t("oc.proxy.syntaxHint")}
          </p>
        </div>

        <div className="panel-surface shrink-0 flex flex-col gap-2 p-2.5">
          <h3 className="text-xs font-semibold text-[var(--text-1)]">{t("oc.proxy.file")}</h3>
          <input
            type="text"
            aria-label={t("oc.proxy.file")}
            value={proxyfile}
            disabled={locked}
            onChange={(e) => onProxyfileChange(e.target.value)}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)]"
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
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2 font-mono text-[11px] text-[var(--text-1)]"
            />
          </div>
        </div>

        <div className="panel-surface shrink-0 flex flex-col gap-2 p-2.5">
          <div className="flex flex-col gap-0.5">
            <h3 className="text-xs font-semibold text-[var(--text-1)]">{t("oc.warp.title")}</h3>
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
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums"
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
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)]"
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
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)]"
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

      {/* Confirm Remove Modal */}
      <ConfirmModal
        open={pendingRemoveTargets !== null}
        title={t("oc.proxy.removeTitle")}
        message={t("oc.proxy.removeConfirm", pendingRemoveTargets?.length ?? 0)}
        confirmLabel={t("oc.common.remove")}
        cancelLabel={t("oc.common.cancel")}
        danger
        onCancel={() => setPendingRemoveTargets(null)}
        onConfirm={() => {
          const targets = pendingRemoveTargets ?? [];
          setPendingRemoveTargets(null);
          executeRemove(targets);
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
    </div>
  );
}
