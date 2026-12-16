import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  ArrowDownToLine,
  ArrowUpFromLine,
  Copy,
  Link2,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  Shield,
  Trash2,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { Pagination } from "../../../components/Pagination";
import {
  ProxyCleanCell,
  ProxyExitCell,
  ProxyRegionCell,
  ProxySpeedCell,
} from "../../../components/ProxyIntelCells";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { useToast } from "../../../components/Toast";
import { copyText, formatNumber } from "../../../lib/format";
import { proxyIntelSearchText } from "../../../lib/proxyIntel";
import { FREE_MIRROR_PROVIDER_IDS } from "../../../lib/routing";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { hubPoolApi } from "./api";
import { BulkActionBar } from "./BulkActionBar";
import {
  buildProxySavePayload,
  formatCooldownCountdown,
  getFreeProviderMeta,
  parseProxyLines,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { ProxyAssignModal } from "./ProxyAssignModal";
import { freekitStatusTone, getProviderMark } from "./ProviderTabBar";
import type {
  FreeMirrorProviderId,
  ProxyAssignMode,
  SharedCooldownEntry,
  SharedProxyProfile,
  SharedResilienceConfig,
} from "./types";

const DEFAULT_RESILIENCE: SharedResilienceConfig = {
  base_cooldown_sec: 30,
  max_backoff_steps: 4,
  retry_after_max_sec: 120,
  auth_failure_threshold: 2,
  cb_failure_threshold: 5,
  cb_reset_sec: 60,
  recovery_probe_sec: 45,
  auto_pause_proxy: true,
  single_flight_recovery: true,
};

const DEFAULT_PAGE_SIZE = 25;
const PAGE_SIZE_OPTIONS = [20, 25, 50, 100] as const;

type ProxyFilter = "all" | "healthy" | "paused" | "error" | "ipv4" | "ipv6" | "clean" | "trash";

export function FreePoolPage() {
  const { t, lang, locale } = useFreeKitI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();

  const [proxies, setProxies] = useState<SharedProxyProfile[]>([]);
  const [resilience, setResilience] = useState<SharedResilienceConfig>(DEFAULT_RESILIENCE);
  const [cooldowns, setCooldowns] = useState<SharedCooldownEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [probing, setProbing] = useState(false);
  const [savingRes, setSavingRes] = useState(false);
  const [savingProxies, setSavingProxies] = useState(false);
  const [syncing, setSyncing] = useState<"" | "from" | "to">("");
  const [clearingKey, setClearingKey] = useState("");
  const [elapsedSec, setElapsedSec] = useState(0);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<ProxyFilter>("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState<number>(DEFAULT_PAGE_SIZE);

  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkText, setBulkText] = useState("");
  const [selectedProxyIds, setSelectedProxyIds] = useState<string[]>([]);
  const [assignModal, setAssignModal] = useState<{
    open: boolean;
    proxyIds: string[];
    initialMode?: ProxyAssignMode;
  }>({ open: false, proxyIds: [] });
  const [confirmTrashProxies, setConfirmTrashProxies] = useState<SharedProxyProfile[] | null>(null);
  const [confirmPermanentDeleteIds, setConfirmPermanentDeleteIds] = useState<string[] | null>(null);
  const [mutatingTrash, setMutatingTrash] = useState(false);
  const [copyTargets, setCopyTargets] = useState<SharedProxyProfile[] | null>(null);
  const [copyingProxies, setCopyingProxies] = useState(false);

  const selectedProxySet = useMemo(() => new Set(selectedProxyIds), [selectedProxyIds]);
  const isTrashView = statusFilter === "trash";

  const activeProxies = useMemo(() => proxies.filter((px) => !px.trashed), [proxies]);
  const trashedProxies = useMemo(() => proxies.filter((px) => px.trashed), [proxies]);

  const proxyBucket = useCallback((px: SharedProxyProfile): "healthy" | "paused" | "error" => {
    if (px.paused) return "paused";
    if (px.last_error) return "error";
    return "healthy";
  }, []);

  const counts = useMemo(() => {
    let healthy = 0;
    let paused = 0;
    let error = 0;
    let ipv4 = 0;
    let ipv6 = 0;
    let clean = 0;
    for (const px of activeProxies) {
      const bucket = proxyBucket(px);
      if (bucket === "healthy") healthy++;
      else if (bucket === "paused") paused++;
      else error++;
      const ver = (px.ip_version ?? "").toLowerCase();
      if (ver === "ipv4" || ver === "dual") ipv4++;
      if (ver === "ipv6") ipv6++;
      if ((px.clean_level ?? "").toLowerCase() === "clean" || (typeof px.clean_score === "number" && px.clean_score >= 80)) {
        clean++;
      }
    }
    return { healthy, paused, error, ipv4, ipv6, clean, trash: trashedProxies.length };
  }, [activeProxies, trashedProxies.length, proxyBucket]);

  const filteredProxies = useMemo(() => {
    const q = search.trim().toLowerCase();
    const source = isTrashView ? trashedProxies : activeProxies;
    return source.filter((px) => {
      if (!isTrashView && statusFilter !== "all") {
        if (statusFilter === "ipv4") {
          const ver = (px.ip_version ?? "").toLowerCase();
          if (ver !== "ipv4" && ver !== "dual") return false;
        } else if (statusFilter === "ipv6") {
          if ((px.ip_version ?? "").toLowerCase() !== "ipv6") return false;
        } else if (statusFilter === "clean") {
          const isClean =
            (px.clean_level ?? "").toLowerCase() === "clean" ||
            (typeof px.clean_score === "number" && px.clean_score >= 80);
          if (!isClean) return false;
        } else if (proxyBucket(px) !== statusFilter) {
          return false;
        }
      }
      if (!q) return true;
      const haystack = `${px.name} ${px.url} ${px.masked_url ?? ""} ${proxyIntelSearchText(px)}`.toLowerCase();
      return haystack.includes(q);
    });
  }, [activeProxies, trashedProxies, isTrashView, search, statusFilter, proxyBucket]);

  const safePage = Math.min(Math.max(1, page), Math.max(1, Math.ceil(filteredProxies.length / Math.max(1, pageSize))));
  const pagedProxies = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filteredProxies.slice(start, start + pageSize);
  }, [filteredProxies, safePage, pageSize]);

  const allFilteredSelected =
    filteredProxies.length > 0 && filteredProxies.every((px) => selectedProxySet.has(px.id));

  const allPageSelected =
    pagedProxies.length > 0 && pagedProxies.every((px) => selectedProxySet.has(px.id));

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          hubPoolApi.getProxies(signal),
          hubPoolApi.getResilience(signal),
          hubPoolApi.getCooldowns(signal),
        ]);
        if (signal?.aborted) return;

        const [pxRes, resRes, cdRes] = results;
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

        if (pxRes.status === "fulfilled") setProxies(pxRes.value);
        if (resRes.status === "fulfilled") setResilience(resRes.value);
        if (cdRes.status === "fulfilled") {
          setCooldowns(cdRes.value);
          setElapsedSec(0);
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      setElapsedSec((prev) => prev + 1);
      setNowMs(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, []);

  const handleProbeAll = async (ids?: string[]) => {
    setProbing(true);
    try {
      const updated = await hubPoolApi.probeProxies(ids);
      setProxies(updated);
      const probedCount = ids && ids.length > 0 ? ids.length : updated.filter((p) => !p.trashed).length;
      pushToast(t("freekit.pool.probeDone", probedCount), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setProbing(false);
    }
  };

  const toSaveInput = (p: SharedProxyProfile) => ({
    id: p.id,
    name: p.name,
    url: p.url,
    enabled: p.enabled,
    paused: p.paused,
    trashed: Boolean(p.trashed),
    ...(p.trashed_at ? { trashed_at: p.trashed_at } : {}),
  });

  const executeSetTrashed = async (ids: readonly string[], trashed: boolean) => {
    const idSet = new Set(ids);
    if (idSet.size === 0) return;
    const nowIso = new Date().toISOString();
    const next = proxies.map((p) =>
      idSet.has(p.id)
        ? {
            ...toSaveInput(p),
            enabled: trashed ? false : true,
            paused: trashed ? p.paused : false,
            trashed,
            trashed_at: trashed ? p.trashed_at || nowIso : "",
          }
        : toSaveInput(p),
    );
    setMutatingTrash(true);
    setSavingProxies(true);
    try {
      const updated = await hubPoolApi.saveProxies(next);
      setProxies(updated);
      setSelectedProxyIds((prev) => prev.filter((id) => !idSet.has(id)));
      setConfirmTrashProxies(null);
      pushToast(
        trashed
          ? t("freekit.pool.movedToTrashToast", idSet.size)
          : t("freekit.pool.restoredToast", idSet.size),
        "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setMutatingTrash(false);
      setSavingProxies(false);
    }
  };

  const executePermanentDelete = async (ids: readonly string[]) => {
    const removeSet = new Set(ids);
    if (removeSet.size === 0) return;
    const remaining = proxies.filter((p) => !removeSet.has(p.id)).map(toSaveInput);
    setMutatingTrash(true);
    setSavingProxies(true);
    try {
      const updated = await hubPoolApi.saveProxies(remaining);
      setProxies(updated);
      setSelectedProxyIds((prev) => prev.filter((id) => !removeSet.has(id)));
      setConfirmPermanentDeleteIds(null);
      pushToast(t("freekit.pool.deletedForeverToast", removeSet.size), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setMutatingTrash(false);
      setSavingProxies(false);
    }
  };

  const handleRequestTrashProxies = (targets: readonly SharedProxyProfile[]) => {
    if (targets.length === 0) return;
    if (targets.some((px) => (px.assigned_count ?? 0) > 0)) {
      setConfirmTrashProxies([...targets]);
      return;
    }
    void executeSetTrashed(
      targets.map((px) => px.id),
      true,
    );
  };

  const handleRequestTrashProxy = (px: SharedProxyProfile) => {
    handleRequestTrashProxies([px]);
  };

  const toggleSelectProxy = (proxyId: string) => {
    setSelectedProxyIds((prev) =>
      prev.includes(proxyId) ? prev.filter((id) => id !== proxyId) : [...prev, proxyId],
    );
  };

  const toggleSelectPage = () => {
    const pageIds = pagedProxies.map((px) => px.id);
    setSelectedProxyIds((prev) => {
      if (allPageSelected) {
        const remove = new Set(pageIds);
        return prev.filter((id) => !remove.has(id));
      }
      return Array.from(new Set([...prev, ...pageIds]));
    });
  };

  const toggleSelectFiltered = () => {
    const filteredIds = filteredProxies.map((px) => px.id);
    setSelectedProxyIds((prev) => {
      if (allFilteredSelected) {
        const remove = new Set(filteredIds);
        return prev.filter((id) => !remove.has(id));
      }
      return Array.from(new Set([...prev, ...filteredIds]));
    });
  };

  const executeCopyProxies = async (targets: SharedProxyProfile[], password: string) => {
    if (targets.length === 0) return;
    const usedBypass = password === "" && !requireReauthForReveal;
    setCopyingProxies(true);
    try {
      const revealed = await hubPoolApi.revealProxies(
        password,
        targets.map((p) => p.id),
      );
      const lines = revealed.map((p) => p.url.trim()).filter(Boolean);
      setCopyTargets(null);
      if (lines.length === 0) {
        pushToast(t("freekit.pool.copyEmpty"), "info");
        return;
      }
      const ok = await copyText(lines.join("\n"));
      pushToast(
        ok ? t("freekit.pool.copiedCount", lines.length) : t("common.copyFailed"),
        ok ? "ok" : "bad",
      );
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setCopyTargets(targets);
      }
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setCopyingProxies(false);
    }
  };

  const handleCopyProxies = async (targets: SharedProxyProfile[]) => {
    if (copyingProxies) return;
    if (targets.length === 0) {
      pushToast(t("freekit.pool.copyEmpty"), "info");
      return;
    }
    if (!requireReauthForReveal) {
      await executeCopyProxies(targets, "");
      return;
    }
    setCopyTargets(targets);
  };

  const formatAssignedBreakdown = (px: SharedProxyProfile): string => {
    const map = px.assigned_by_provider;
    if (!map) return "";
    return Object.entries(map)
      .filter(([, count]) => count > 0)
      .map(([pid, count]) => `${getFreeProviderMeta(pid).shortName}: ${count}`)
      .join(", ");
  };

  const handleOpenBulk = () => {
    setBulkText(activeProxies.map((p) => p.url || p.masked_url || "").filter(Boolean).join("\n"));
    setBulkOpen(true);
  };

  const handleSaveBulk = async (e: FormEvent) => {
    e.preventDefault();
    const lines = parseProxyLines(bulkText);
    setSavingProxies(true);
    try {
      const updated = await hubPoolApi.saveProxies(buildProxySavePayload(lines, proxies));
      setProxies(updated);
      setBulkOpen(false);
      pushToast(t("freekit.common.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSavingProxies(false);
    }
  };

  const handleSyncFromOpenCode = async () => {
    setSyncing("from");
    try {
      const res = await hubPoolApi.syncProxiesFromOpenCode();
      setProxies(res.proxies);
      pushToast(t("freekit.pool.syncFromDone", res.imported, res.skipped), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSyncing("");
    }
  };

  const handleSyncToOpenCode = async () => {
    setSyncing("to");
    try {
      const res = await hubPoolApi.syncProxiesToOpenCode();
      setProxies(res.proxies);
      pushToast(t("freekit.pool.syncToDone", res.synced), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSyncing("");
    }
  };

  const handleSaveResilience = async (e: FormEvent) => {
    e.preventDefault();
    setSavingRes(true);
    try {
      const saved = await hubPoolApi.saveResilience(resilience);
      setResilience(saved);
      pushToast(t("freekit.pool.resilienceSaved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSavingRes(false);
    }
  };

  const handleClearCooldown = async (entry?: SharedCooldownEntry) => {
    const key = entry?.id ?? "__all__";
    setClearingKey(key);
    try {
      await hubPoolApi.clearCooldowns(
        entry
          ? {
              provider_id: entry.provider_id,
              ...(entry.key_id ? { key_id: entry.key_id } : {}),
              ...(entry.quota_group ? { quota_group: entry.quota_group } : {}),
              ...(entry.model ? { model: entry.model } : {}),
            }
          : {},
      );
      pushToast(t("freekit.pool.cleared"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setClearingKey("");
    }
  };

  const updateResNumber = (field: keyof SharedResilienceConfig, raw: string) => {
    const n = Number(raw);
    if (!Number.isFinite(n)) return;
    setResilience((prev) => ({ ...prev, [field]: Math.max(0, Math.round(n)) }));
  };

  const selectedProxies = (isTrashView ? trashedProxies : activeProxies).filter((px) =>
    selectedProxySet.has(px.id),
  );

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden pb-0.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <h1 className="text-[20px] tracking-[-0.02em] leading-tight font-semibold text-[var(--text-1)]">
            {t("freekit.pool.title")}
          </h1>
          <span className="text-xs text-[var(--text-2)]">
            {t("freekit.pool.subtitle")}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-8 w-8 items-center justify-center disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
          </button>

          <button
            type="button"
            disabled={syncing !== ""}
            onClick={() => void handleSyncFromOpenCode()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
            title={t("freekit.pool.syncFromOpenCode")}
          >
            <ArrowDownToLine className={`h-3.5 w-3.5 ${syncing === "from" ? "animate-pulse" : ""}`} strokeWidth={1.5} />
            <span>{syncing === "from" ? t("freekit.pool.syncing") : t("freekit.pool.syncFromOpenCode")}</span>
          </button>

          <button
            type="button"
            disabled={syncing !== "" || activeProxies.length === 0}
            onClick={() => void handleSyncToOpenCode()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
            title={t("freekit.pool.syncToOpenCode")}
          >
            <ArrowUpFromLine className={`h-3.5 w-3.5 ${syncing === "to" ? "animate-pulse" : ""}`} strokeWidth={1.5} />
            <span>{syncing === "to" ? t("freekit.pool.syncing") : t("freekit.pool.syncToOpenCode")}</span>
          </button>

          <button
            type="button"
            disabled={probing || activeProxies.length === 0}
            onClick={() => void handleProbeAll()}
            className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${probing ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{probing ? t("freekit.pool.probing") : t("freekit.pool.probeAll")}</span>
          </button>

          <button
            type="button"
            onClick={handleOpenBulk}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.pool.bulkPaste")}</span>
          </button>
        </div>
      </div>

      {loadError && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span className="truncate">{loadError}</span>
          </span>
          <button
            type="button"
            onClick={() => void load()}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2 text-xs font-medium"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-3 items-stretch">
        {/* Left: Shared Proxy Pool takes full height */}
        <section className="xl:col-span-8 panel-surface flex flex-col min-h-[360px] xl:min-h-0 overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
            <div className="flex items-baseline gap-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("freekit.pool.proxiesTitle")}
              </h2>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                ({formatNumber(activeProxies.length, locale)})
              </span>
            </div>
            <span className="text-[11px] text-[var(--text-3)]">{t("freekit.pool.proxiesSub")}</span>
          </div>

          {/* Toolbar: search + filter tabs */}
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
            <div className="relative flex-1 min-w-[180px] max-w-xs">
              <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
              <input
                type="text"
                value={search}
                onChange={(e) => {
                  setSearch(e.target.value);
                  setPage(1);
                }}
                placeholder={t("freekit.pool.searchPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="flex flex-wrap items-center gap-1">
              {(
                [
                  ["all", `${t("freekit.pool.filterAll")} (${activeProxies.length})`],
                  ["healthy", `${t("freekit.pool.filterHealthy")} (${counts.healthy})`],
                  ["paused", `${t("freekit.pool.filterPaused")} (${counts.paused})`],
                  ["error", `${t("freekit.pool.filterError")} (${counts.error})`],
                  ["ipv4", `${t("freekit.pool.filterIPv4")} (${counts.ipv4})`],
                  ["ipv6", `${t("freekit.pool.filterIPv6")} (${counts.ipv6})`],
                  ["clean", `${t("freekit.pool.filterClean")} (${counts.clean})`],
                  ["trash", `${t("freekit.pool.filterTrash")} (${counts.trash})`],
                ] as const
              ).map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  onClick={() => {
                    setStatusFilter(key);
                    setSelectedProxyIds([]);
                    setPage(1);
                  }}
                  className={`rounded-[var(--r-md)] border px-2 py-1 text-[11px] font-medium transition-colors ${
                    statusFilter === key
                      ? key === "trash"
                        ? "border-[var(--warn)] bg-[var(--warn-bg)] text-[var(--warn)]"
                        : "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                      : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)]"
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          {isTrashView && (
            <div className="shrink-0 flex items-center gap-2 border-b border-[var(--border-1)] bg-[var(--warn-bg)]/60 px-3.5 py-2 text-[11px] text-[var(--text-2)]">
              <Trash2 className="h-3.5 w-3.5 shrink-0 text-[var(--warn)]" strokeWidth={1.75} />
              <span>{t("freekit.pool.trashNotice")}</span>
            </div>
          )}

          {/* Action toolbar */}
          <div className="shrink-0 flex flex-wrap items-center gap-1.5 border-b border-[var(--border-1)] px-3.5 py-2">
            <button
              type="button"
              disabled={filteredProxies.length === 0}
              onClick={toggleSelectFiltered}
              className="btn-secondary inline-flex h-7 items-center px-2 text-[11px] font-medium disabled:opacity-50"
            >
              {allFilteredSelected ? t("freekit.pool.clearSelection") : t("freekit.bulk.selectAll")}
            </button>

            <button
              type="button"
              disabled={selectedProxies.length === 0 || copyingProxies}
              onClick={() => void handleCopyProxies(selectedProxies)}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
            >
              <Copy className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("freekit.pool.copySelected", selectedProxies.length)}</span>
            </button>

            <button
              type="button"
              disabled={filteredProxies.length === 0 || copyingProxies}
              onClick={() => void handleCopyProxies(filteredProxies)}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
            >
              <Copy className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("freekit.pool.copyAll")}</span>
            </button>

            {isTrashView ? (
              <>
                <button
                  type="button"
                  disabled={selectedProxies.length === 0 || savingProxies}
                  onClick={() => void executeSetTrashed(selectedProxies.map((p) => p.id), false)}
                  className="btn-soft-blue inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                >
                  <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
                  <span>{t("freekit.pool.restoreSelected", selectedProxies.length)}</span>
                </button>
                <button
                  type="button"
                  disabled={selectedProxies.length === 0 || savingProxies}
                  onClick={() => setConfirmPermanentDeleteIds(selectedProxies.map((p) => p.id))}
                  className="btn-danger inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                >
                  <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                  <span>{t("freekit.pool.deleteForeverSelected", selectedProxies.length)}</span>
                </button>
                {trashedProxies.length > 0 && (
                  <button
                    type="button"
                    disabled={savingProxies}
                    onClick={() => setConfirmPermanentDeleteIds(trashedProxies.map((p) => p.id))}
                    className="btn-danger inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                  >
                    <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                    <span>{t("freekit.pool.emptyTrash")}</span>
                  </button>
                )}
              </>
            ) : (
              <button
                type="button"
                disabled={selectedProxies.length === 0 || savingProxies}
                onClick={() => handleRequestTrashProxies(selectedProxies)}
                className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium text-[var(--warn)] disabled:opacity-50"
              >
                <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("freekit.pool.trashSelected", selectedProxies.length)}</span>
              </button>
            )}
          </div>

          {!isTrashView && (
            <BulkActionBar
              selectedCount={selectedProxies.length}
              onClear={() => setSelectedProxyIds([])}
            >
              <button
                type="button"
                onClick={() =>
                  setAssignModal({
                    open: true,
                    proxyIds: selectedProxies.map((p) => p.id),
                    initialMode: selectedProxies.length === 1 ? "single" : "one_to_one",
                  })
                }
                className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Link2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.pool.assignSelected")}</span>
              </button>
              <button
                type="button"
                disabled={probing}
                onClick={() => void handleProbeAll(selectedProxies.map((p) => p.id))}
                className="btn-soft-blue inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
              >
                <RefreshCw className={`h-3 w-3 ${probing ? "animate-spin" : ""}`} strokeWidth={1.5} />
                <span>{t("freekit.pool.probeOne")}</span>
              </button>
            </BulkActionBar>
          )}

          <div className="flex-1 min-h-0 overflow-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10">
                <tr className="border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-3)]">
                  <th className="w-9 pl-3.5 pr-1 py-2">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      aria-label={t("freekit.pool.selectPage")}
                      disabled={pagedProxies.length === 0}
                      checked={allPageSelected}
                      onChange={toggleSelectPage}
                    />
                  </th>
                  <th className="px-2 py-2">{t("freekit.pool.colHost")}</th>
                  <th className="px-2 py-2">{t("freekit.pool.colExitIp")}</th>
                  <th className="px-2 py-2">{t("freekit.pool.colRegion")}</th>
                  <th className="px-2 py-2">{t("freekit.pool.colClean")}</th>
                  <th className="px-2 py-2 text-right">{t("freekit.pool.colSpeed")}</th>
                  {!isTrashView && (
                    <th className="px-2 py-2 text-right">{t("freekit.pool.colAssigned")}</th>
                  )}
                  <th className="px-2 py-2">{t("freekit.pool.colStatus")}</th>
                  <th className="px-3 py-2 text-right">{t("freekit.pool.colActions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {pagedProxies.length === 0 ? (
                  <tr>
                    <td colSpan={isTrashView ? 8 : 9} className="px-4 py-6 text-center text-xs text-[var(--text-3)]">
                      {loading
                        ? t("common.loading")
                        : isTrashView
                          ? t("freekit.pool.trashEmpty")
                          : activeProxies.length === 0
                            ? t("freekit.pool.proxiesEmpty")
                            : t("freekit.pool.noMatch")}
                    </td>
                  </tr>
                ) : (
                  pagedProxies.map((px) => {
                    const pxStatus = px.trashed
                      ? "disabled"
                      : px.paused
                        ? "degraded"
                        : px.last_error
                          ? "error"
                          : px.enabled
                            ? "ok"
                            : "disabled";
                    const pxType = px.type || (px.url.startsWith("socks5") ? "socks5" : "http");
                    const checked = selectedProxySet.has(px.id);
                    const assignedCount = px.assigned_count ?? 0;
                    const breakdown = formatAssignedBreakdown(px);
                    return (
                      <tr
                        key={px.id}
                        className={checked ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]"}
                      >
                        <td className="w-9 pl-3.5 pr-1 py-2">
                          <input
                            type="checkbox"
                            className="u-checkbox"
                            aria-label={px.name || px.masked_url || px.url}
                            checked={checked}
                            onChange={() => toggleSelectProxy(px.id)}
                          />
                        </td>
                        <td className="px-2 py-2 min-w-[165px] max-w-[215px]">
                          <div className="font-mono text-[11.5px] text-[var(--text-1)] truncate" title={px.masked_url ?? px.url}>
                            {px.masked_url ?? px.url}
                          </div>
                          <div className="mt-0.5 flex items-center gap-1">
                            <span className="text-[10px] text-[var(--text-3)] truncate max-w-[90px]">{px.name}</span>
                            <Badge tone={pxType === "rotating" ? "accent" : "neutral"} dot={false}>{pxType}</Badge>
                          </div>
                        </td>
                        <td className="px-2 py-2">
                          <ProxyExitCell intel={px} fallbackExitIp={px.exit_ip} lang={lang} />
                        </td>
                        <td className="px-2 py-2">
                          <ProxyRegionCell intel={px} />
                        </td>
                        <td className="px-2 py-2">
                          <ProxyCleanCell intel={px} lang={lang} />
                        </td>
                        <td className="px-2 py-2 text-right whitespace-nowrap">
                          <ProxySpeedCell latencyMs={px.latency_ms} intel={px} lang={lang} />
                        </td>
                        {!isTrashView && (
                          <td
                            className="px-2 py-2 text-right font-mono tabular-nums"
                            title={breakdown || undefined}
                          >
                            <div className="inline-flex flex-col items-end">
                              <Badge tone={assignedCount > 0 ? "accent" : "neutral"} dot={false}>
                                {formatNumber(assignedCount, locale)}
                              </Badge>
                              {breakdown && (
                                <span className="mt-0.5 text-[10px] text-[var(--text-3)] max-w-[110px] truncate">
                                  {breakdown}
                                </span>
                              )}
                            </div>
                          </td>
                        )}
                        <td className="px-2 py-2">
                          <div className="flex flex-col items-start gap-0.5" title={px.last_error || undefined}>
                            <Badge tone={px.trashed ? "warn" : freekitStatusTone(pxStatus)} dot={false}>
                              {px.trashed ? t("freekit.pool.filterTrash") : t(`status.${pxStatus}`)}
                            </Badge>
                            {px.last_error && !px.trashed && (
                              <span className="text-[10px] text-[var(--bad)] truncate max-w-[130px]">
                                {px.last_error}
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="px-3 py-2 text-right whitespace-nowrap">
                          {isTrashView ? (
                            <div className="inline-flex items-center gap-1">
                              <button
                                type="button"
                                disabled={mutatingTrash}
                                onClick={() => void executeSetTrashed([px.id], false)}
                                className="btn-soft-blue inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                              >
                                <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("freekit.pool.restoreOne")}</span>
                              </button>
                              <button
                                type="button"
                                disabled={mutatingTrash}
                                onClick={() => setConfirmPermanentDeleteIds([px.id])}
                                className="btn-danger inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
                                title={t("freekit.pool.deleteForever")}
                                aria-label={t("freekit.pool.deleteForever")}
                              >
                                <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                              </button>
                            </div>
                          ) : (
                            <div className="inline-flex items-center gap-1">
                              <button
                                type="button"
                                onClick={() =>
                                  setAssignModal({
                                    open: true,
                                    proxyIds: [px.id],
                                    initialMode: "single",
                                  })
                                }
                                className="btn-soft-blue inline-flex h-7 items-center px-2 text-xs font-medium"
                              >
                                {t("freekit.pool.assignOne")}
                              </button>
                              <button
                                type="button"
                                disabled={probing}
                                onClick={() => void handleProbeAll([px.id])}
                                className="btn-secondary inline-flex h-7 items-center px-2 text-xs font-medium disabled:opacity-50"
                              >
                                {t("freekit.pool.probeOne")}
                              </button>
                              <button
                                type="button"
                                disabled={mutatingTrash}
                                onClick={() => handleRequestTrashProxy(px)}
                                className="btn-secondary inline-flex h-7 w-7 items-center justify-center text-[var(--warn)] hover:text-[var(--bad)] disabled:opacity-50"
                                title={t("freekit.pool.moveToTrash")}
                                aria-label={t("freekit.pool.moveToTrash")}
                              >
                                <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                              </button>
                            </div>
                          )}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          <div className="shrink-0 border-t border-[var(--border-1)] px-3.5 py-2">
            <Pagination
              page={safePage}
              total={filteredProxies.length}
              pageSize={pageSize}
              onPageChange={setPage}
              pageSizeOptions={PAGE_SIZE_OPTIONS}
              onPageSizeChange={(size) => {
                setPageSize(size);
                setPage(1);
              }}
              prevLabel={t("freekit.pool.prev")}
              nextLabel={t("freekit.pool.next")}
              perPageLabel={t("freekit.pool.perPage")}
            />
          </div>

          <div className="shrink-0 flex items-start gap-2 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-3.5 py-2 text-[11px] text-[var(--text-2)]">
            <Shield className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--warn)]" strokeWidth={1.75} />
            <span>{t("freekit.pool.proxiesWarning")}</span>
          </div>
        </section>

        {/* Right column: Resilience (top) + Global Cooldowns (bottom-right) */}
        <div className="xl:col-span-4 flex flex-col gap-3 min-h-0">
          <form
            onSubmit={(e) => void handleSaveResilience(e)}
            className="panel-surface shrink-0 flex flex-col min-h-0 overflow-hidden"
          >
            <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("freekit.pool.resilienceTitle")}
              </h2>
              <button
                type="submit"
                disabled={savingRes}
                className="btn-primary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{savingRes ? t("freekit.common.saving") : t("freekit.common.save")}</span>
              </button>
            </div>

            <div className="p-3.5 flex flex-col gap-3.5">
              <div className="grid grid-cols-2 gap-2.5">
                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.baseCooldown")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    value={resilience.base_cooldown_sec}
                    onChange={(e) => updateResNumber("base_cooldown_sec", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.maxBackoff")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    max={10}
                    value={resilience.max_backoff_steps}
                    onChange={(e) => updateResNumber("max_backoff_steps", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.retryAfterCap")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    value={resilience.retry_after_max_sec}
                    onChange={(e) => updateResNumber("retry_after_max_sec", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.authThreshold")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    value={resilience.auth_failure_threshold}
                    onChange={(e) => updateResNumber("auth_failure_threshold", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.cbThreshold")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    value={resilience.cb_failure_threshold}
                    onChange={(e) => updateResNumber("cb_failure_threshold", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.cbReset")}
                  </span>
                  <input
                    type="number"
                    min={1}
                    value={resilience.cb_reset_sec}
                    onChange={(e) => updateResNumber("cb_reset_sec", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>

                <label className="block space-y-1 col-span-2">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.pool.recoveryProbe")}
                  </span>
                  <input
                    type="number"
                    min={5}
                    value={resilience.recovery_probe_sec}
                    onChange={(e) => updateResNumber("recovery_probe_sec", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>
              </div>

              <div className="space-y-2 border-t border-[var(--border-1)] pt-2.5">
                <label className="flex items-center gap-2 text-xs text-[var(--text-2)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={resilience.auto_pause_proxy !== false}
                    onChange={(e) =>
                      setResilience((prev) => ({ ...prev, auto_pause_proxy: e.target.checked }))
                    }
                  />
                  <span>{t("freekit.pool.autoPauseProxy")}</span>
                </label>

                <label className="flex items-center gap-2 text-xs text-[var(--text-2)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={resilience.single_flight_recovery !== false}
                    onChange={(e) =>
                      setResilience((prev) => ({ ...prev, single_flight_recovery: e.target.checked }))
                    }
                  />
                  <span>{t("freekit.pool.singleFlight")}</span>
                </label>
              </div>
            </div>
          </form>

          {/* Global Cooldowns panel placed bottom-right to give Proxy table full vertical space */}
          <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
            <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
              <div className="flex flex-wrap items-baseline gap-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("freekit.pool.cooldownsTitle", formatNumber(FREE_MIRROR_PROVIDER_IDS.length, locale))}
                </h2>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  ({formatNumber(cooldowns.length, locale)})
                </span>
                <span className="text-[11px] text-[var(--text-3)]">{t("freekit.pool.cooldownsSub")}</span>
              </div>
              <button
                type="button"
                disabled={cooldowns.length === 0 || clearingKey !== ""}
                onClick={() => void handleClearCooldown()}
                className="btn-danger inline-flex h-7 items-center px-2.5 text-xs font-medium disabled:opacity-50"
              >
                {t("freekit.pool.clearAll")}
              </button>
            </div>

            <div className="flex-1 min-h-0 overflow-auto">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="sticky top-0 z-10">
                  <tr className="border-b border-[var(--border-2)] bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                    <th className="px-3 py-2">{t("freekit.pool.colCdProvider")}</th>
                    <th className="px-3 py-2">{t("freekit.pool.colCdGroup")}</th>
                    <th className="px-3 py-2">{t("freekit.pool.colCdScope")}</th>
                    <th className="px-3 py-2">{t("freekit.pool.colCdRemaining")}</th>
                    <th className="px-3 py-2 text-right">{t("freekit.pool.colCdReset")}</th>
                    <th className="px-3 py-2 text-right">{t("freekit.pool.colActions")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {cooldowns.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="px-4 py-5 text-center text-xs text-[var(--text-3)]">
                        {loading ? t("common.loading") : t("freekit.pool.cooldownsEmpty")}
                      </td>
                    </tr>
                  ) : (
                    cooldowns.map((cd, idx) => {
                      const meta = getFreeProviderMeta(cd.provider_id);
                      const Mark = getProviderMark(meta.id as FreeMirrorProviderId);
                      const remainingDisplay = cd.resets_at
                        ? formatCooldownCountdown(cd.resets_at, nowMs)
                        : formatCooldownCountdown(Math.max(0, cd.remaining_sec - elapsedSec), nowMs);
                      const hasRatio = Boolean(cd.limit && cd.limit > 0 && cd.used !== undefined);
                      const pct =
                        hasRatio && cd.limit && cd.used !== undefined
                          ? Math.min(100, Math.round((cd.used / cd.limit) * 100))
                          : 100;
                      const tone = hasRatio ? (pct >= 95 ? "bad" : pct >= 70 ? "warn" : "primary") : "warn";
                      return (
                        <tr key={cd.id ?? `${cd.provider_id}-${idx}`} className="hover:bg-[var(--surface-2)]">
                          <td className="px-3 py-2">
                            <div className="flex items-center gap-2">
                              <Mark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
                              <div>
                                <div className="font-medium text-[var(--text-1)]">
                                  {cd.provider_name || meta.name}
                                </div>
                                <div className="font-mono text-[11px] text-[var(--text-3)]">
                                  {cd.provider_id}
                                </div>
                              </div>
                            </div>
                          </td>
                          <td className="px-3 py-2 font-mono text-xs text-[var(--text-1)]">
                            {cd.quota_group || cd.key_name || cd.key_id || "—"}
                            {cd.model && (
                              <div className="text-[11px] text-[var(--text-3)]">{cd.model}</div>
                            )}
                          </td>
                          <td className="px-3 py-2">
                            <Badge tone="neutral" dot={false}>{cd.scope}</Badge>
                          </td>
                          <td className="px-3 py-2 min-w-[130px]">
                            <div className="flex items-center gap-2">
                              <div className="w-14 shrink-0">
                                <SegmentedMeter value={pct} max={100} segments={8} tone={tone} size="xs" />
                              </div>
                              <span className="font-mono text-[11px] text-[var(--text-2)] tabular-nums shrink-0">
                                {cd.remaining_text ||
                                  (cd.limit !== undefined && cd.used !== undefined
                                    ? `${formatNumber(cd.used, locale)} / ${formatNumber(cd.limit, locale)}`
                                    : cd.reason || "cooldown")}
                              </span>
                            </div>
                          </td>
                          <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-1)]">
                            {remainingDisplay}
                          </td>
                          <td className="px-3 py-2 text-right whitespace-nowrap">
                            <button
                              type="button"
                              disabled={clearingKey !== ""}
                              onClick={() => void handleClearCooldown(cd)}
                              className="btn-secondary inline-flex h-7 items-center px-2 text-xs font-medium disabled:opacity-50"
                            >
                              {t("freekit.pool.clearOne")}
                            </button>
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </section>
        </div>
      </div>

      <Modal
        open={bulkOpen}
        title={t("freekit.pool.bulkTitle")}
        subtitle={t("freekit.pool.bulkSubtitle")}
        onClose={() => {
          if (!savingProxies) setBulkOpen(false);
        }}
        maxWidth="max-w-lg"
        footer={
          <>
            <button
              type="button"
              disabled={savingProxies}
              onClick={() => setBulkOpen(false)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("common.cancel")}
            </button>
            <button
              type="submit"
              form="freekit-bulk-proxy-form"
              disabled={savingProxies}
              className="btn-primary inline-flex h-8 items-center px-3 text-xs font-medium disabled:opacity-50"
            >
              {savingProxies ? t("freekit.common.saving") : t("freekit.common.save")}
            </button>
          </>
        }
      >
        <form id="freekit-bulk-proxy-form" onSubmit={(e) => void handleSaveBulk(e)}>
          <textarea
            rows={6}
            value={bulkText}
            onChange={(e) => setBulkText(e.target.value)}
            placeholder={t("freekit.pool.bulkPlaceholder")}
            aria-label={t("freekit.pool.bulkTitle")}
            spellCheck={false}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-3 py-2 font-mono text-xs leading-relaxed text-[var(--text-1)]"
          />
        </form>
      </Modal>

      <ProxyAssignModal
        open={assignModal.open}
        entryPoint="proxy-first"
        proxies={activeProxies}
        initialSelectedProxyIds={assignModal.proxyIds}
        initialMode={assignModal.initialMode}
        onClose={() => setAssignModal((prev) => ({ ...prev, open: false }))}
        onAssigned={(resp) => {
          setProxies(resp.proxies);
          setSelectedProxyIds([]);
        }}
      />

      <ConfirmModal
        open={confirmTrashProxies !== null}
        title={t("freekit.pool.trashAssignedTitle")}
        message={
          confirmTrashProxies && confirmTrashProxies.length > 0
            ? (() => {
                const totalAssigned = confirmTrashProxies.reduce(
                  (sum, px) => sum + (px.assigned_count ?? 0),
                  0,
                );
                const first = confirmTrashProxies[0];
                const label =
                  confirmTrashProxies.length === 1 && first
                    ? first.name || first.masked_url || first.url
                    : `${confirmTrashProxies.length} proxies`;
                const breakdown =
                  confirmTrashProxies.length === 1 && first
                    ? formatAssignedBreakdown(first) || "Pools Account"
                    : "Pools Account";
                return t("freekit.pool.trashAssignedConfirm", label, totalAssigned, breakdown);
              })()
            : ""
        }
        confirmLabel={t("freekit.pool.moveToTrash")}
        cancelLabel={t("common.cancel")}
        danger
        busy={mutatingTrash}
        onConfirm={() => {
          if (confirmTrashProxies && confirmTrashProxies.length > 0) {
            void executeSetTrashed(
              confirmTrashProxies.map((px) => px.id),
              true,
            );
          }
        }}
        onCancel={() => setConfirmTrashProxies(null)}
      />

      <ConfirmModal
        open={confirmPermanentDeleteIds !== null}
        title={t("freekit.pool.deleteForeverTitle")}
        message={t("freekit.pool.deleteForeverConfirm", confirmPermanentDeleteIds?.length ?? 0)}
        confirmLabel={t("freekit.pool.deleteForever")}
        cancelLabel={t("common.cancel")}
        danger
        busy={mutatingTrash}
        onConfirm={() => {
          if (confirmPermanentDeleteIds) {
            void executePermanentDelete(confirmPermanentDeleteIds);
          }
        }}
        onCancel={() => setConfirmPermanentDeleteIds(null)}
      />

      <PromptModal
        open={copyTargets !== null}
        title={t("freekit.pool.copyPromptTitle")}
        label={t("freekit.pool.copyPromptLabel", copyTargets?.length ?? 0)}
        inputType="password"
        confirmLabel={t("freekit.pool.copyPromptConfirm")}
        cancelLabel={t("common.cancel")}
        busy={copyingProxies}
        onSubmit={(pw) => {
          if (copyTargets) void executeCopyProxies(copyTargets, pw);
        }}
        onCancel={() => {
          if (!copyingProxies) setCopyTargets(null);
        }}
      />
    </div>
  );
}
