import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronRight, Copy, Loader2, RefreshCw, Search, X } from "lucide-react";
import { cmdcodeApi } from "../api";
import {
  buildVendorResolver,
  filterModelsByQueryAndVendor,
  groupModelsByVendor,
  type CmdCodeModelStatusFilter,
} from "../helpers";
import type { CmdCodeModelItem } from "../types";
import { useI18n } from "../../../i18n";
import { copyText, formatNumber } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

const STATUS_OPTIONS: readonly CmdCodeModelStatusFilter[] = ["all", "exposed", "hidden"];

export function CmdCodeModelsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [models, setModels] = useState<CmdCodeModelItem[]>([]);
  const [planIntersectionActive, setPlanIntersectionActive] = useState(false);
  const [planIntersectionCount, setPlanIntersectionCount] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [refreshing, setRefreshing] = useState(false);

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<CmdCodeModelStatusFilter>("all");
  const [vendorFilter, setVendorFilter] = useState("all");
  const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(() => new Set());
  const [copiedId, setCopiedId] = useState("");

  const [saveState, setSaveState] = useState<"idle" | "saving" | "saved" | "error">("idle");
  const [saveError, setSaveError] = useState("");
  const saveTimerRef = useRef<number | null>(null);
  const fadeTimerRef = useRef<number | null>(null);
  const inFlightRef = useRef(false);
  const pendingRef = useRef(false);
  const latestModelsRef = useRef<CmdCodeModelItem[]>([]);

  useEffect(() => {
    latestModelsRef.current = models;
  }, [models]);

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) window.clearTimeout(saveTimerRef.current);
      if (fadeTimerRef.current !== null) window.clearTimeout(fadeTimerRef.current);
    };
  }, []);

  const applyResponse = useCallback((res: {
    models: CmdCodeModelItem[];
    plan_intersection_active: boolean;
    plan_intersection_count: number;
    catalog_error?: string;
    refresh_error?: string;
  }) => {
    const nextModels = res.models ?? [];
    latestModelsRef.current = nextModels;
    setModels(nextModels);
    setPlanIntersectionActive(Boolean(res.plan_intersection_active));
    setPlanIntersectionCount(res.plan_intersection_count ?? 0);
    const errMsg = (res.refresh_error || res.catalog_error || "").trim();
    if (errMsg) {
      setLoadError(errMsg);
    }
  }, []);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError("");
      try {
        const res = await cmdcodeApi.listModels(signal);
        if (signal?.aborted) return;
        const catalogErr = (res.catalog_error || "").trim();
        setLoadError(catalogErr);
        applyResponse(res);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [applyResponse, pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const flushSave = useCallback(async () => {
    if (inFlightRef.current) {
      pendingRef.current = true;
      return;
    }
    inFlightRef.current = true;
    setSaveState("saving");
    setSaveError("");
    try {
      const exposedIds = latestModelsRef.current.filter((m) => m.exposed).map((m) => m.id);
      await cmdcodeApi.saveExposedModels(exposedIds);
      setSaveState("saved");
      if (fadeTimerRef.current !== null) window.clearTimeout(fadeTimerRef.current);
      fadeTimerRef.current = window.setTimeout(() => {
        setSaveState((prev) => (prev === "saved" ? "idle" : prev));
      }, 2400);
    } catch (err) {
      setSaveState("error");
      setSaveError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      inFlightRef.current = false;
      if (pendingRef.current) {
        pendingRef.current = false;
        void flushSave();
      }
    }
  }, [t]);

  const scheduleSave = useCallback(
    (immediate = false) => {
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
        saveTimerRef.current = null;
      }
      if (fadeTimerRef.current !== null) {
        window.clearTimeout(fadeTimerRef.current);
        fadeTimerRef.current = null;
      }
      if (immediate) {
        void flushSave();
        return;
      }
      setSaveState("saving");
      saveTimerRef.current = window.setTimeout(() => {
        saveTimerRef.current = null;
        void flushSave();
      }, 350);
    },
    [flushSave],
  );

  const handleRefreshCatalog = async () => {
    setRefreshing(true);
    setLoadError("");
    try {
      const res = await cmdcodeApi.refreshModelsCatalog();
      if (Array.isArray(res?.models)) {
        applyResponse(res);
      } else {
        await load();
      }
      const errMsg = (res?.refresh_error || res?.catalog_error || "").trim();
      if (errMsg) {
        setLoadError(errMsg);
        pushToast(errMsg, "bad");
      } else {
        pushToast(t("cc.models.refreshedToast"), "ok");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : t("status.error");
      setLoadError(msg);
      pushToast(msg, "bad");
    } finally {
      setRefreshing(false);
    }
  };

  const resolveVendor = useMemo(() => buildVendorResolver(models, 5), [models]);

  const vendorChips = useMemo(() => {
    const stats = new Map<string, { total: number; exposed: number }>();
    for (const m of models) {
      const key = resolveVendor(m.id);
      const cur = stats.get(key) ?? { total: 0, exposed: 0 };
      cur.total += 1;
      if (m.exposed) cur.exposed += 1;
      stats.set(key, cur);
    }
    return Array.from(stats.entries())
      .sort(([a], [b]) => {
        if (a === "__other__") return 1;
        if (b === "__other__") return -1;
        return a.localeCompare(b);
      })
      .map(([key, st]) => ({
        key,
        label: key === "__other__" ? t("cc.models.otherVendor") : key,
        total: st.total,
        exposed: st.exposed,
      }));
  }, [models, resolveVendor, t]);

  useEffect(() => {
    if (vendorFilter !== "all" && !vendorChips.some((c) => c.key === vendorFilter)) {
      setVendorFilter("all");
    }
  }, [vendorChips, vendorFilter]);

  const filteredModels = useMemo(
    () =>
      filterModelsByQueryAndVendor(models, {
        query: search,
        status: statusFilter,
        vendor: vendorFilter,
        fullCatalog: models,
      }),
    [models, search, statusFilter, vendorFilter],
  );

  const grouped = useMemo(
    () => groupModelsByVendor(filteredModels, t("cc.models.otherVendor"), 5, models),
    [filteredModels, models, t],
  );

  const exposedCount = useMemo(() => models.filter((m) => m.exposed).length, [models]);
  const hiddenCount = models.length - exposedCount;
  const nonHiddenTotal = useMemo(() => models.filter((m) => !m.hidden).length, [models]);
  const isFiltered = Boolean(search.trim() || statusFilter !== "all" || vendorFilter !== "all");

  const updateExposureForIds = (targetIds: Set<string>, nextExposed: boolean, immediate: boolean) => {
    const nextModels = latestModelsRef.current.map((m) =>
      targetIds.has(m.id) ? { ...m, exposed: nextExposed } : m,
    );
    latestModelsRef.current = nextModels;
    setModels(nextModels);
    scheduleSave(immediate);
  };

  const handleCopyId = async (id: string) => {
    const ok = await copyText(id);
    if (ok) {
      setCopiedId(id);
      pushToast(`${t("common.copied")}: ${id}`, "ok");
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? "" : prev)), 1400);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const toggleGroupCollapse = (key: string) => {
    if (search.trim()) return;
    setCollapsedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("cc.models.title")}
          </h1>
          <Badge tone="neutral" className="font-mono tabular-nums">
            {t(
              "cc.models.ratioBadge",
              formatNumber(exposedCount, locale),
              formatNumber(models.length, locale),
            )}
          </Badge>

          {saveState === "saving" && (
            <span className="inline-flex items-center gap-1 text-xs text-[var(--text-2)]">
              <Loader2 className="h-3.5 w-3.5 animate-spin text-[var(--accent-text)]" />
              <span>{t("cc.models.saving")}</span>
            </span>
          )}
          {saveState === "saved" && (
            <span className="inline-flex items-center gap-1 text-xs text-[var(--ok)]">
              <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("cc.models.saved")}</span>
            </span>
          )}
          {saveState === "error" && (
            <span className="inline-flex items-center gap-1.5 text-xs text-[var(--bad)]">
              <span>{t("cc.models.saveFailed", saveError)}</span>
              <button
                type="button"
                onClick={() => void flushSave()}
                className="underline font-medium hover:opacity-80"
              >
                {t("cc.models.retrySave")}
              </button>
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={refreshing || loading}
            onClick={() => void handleRefreshCatalog()}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("cc.models.refreshCatalog")}</span>
          </button>
        </div>
      </div>

      {models.length > 0 && (
        <div className="shrink-0 panel-surface p-2.5 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
              <div className="relative w-full sm:w-64">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                  strokeWidth={1.75}
                />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={t("cc.models.searchPlaceholder")}
                  aria-label={t("cc.models.searchPlaceholder")}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
                />
                {search && (
                  <button
                    type="button"
                    onClick={() => setSearch("")}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                    aria-label={t("cc.models.clearSearch")}
                  >
                    <X className="h-3 w-3" strokeWidth={1.75} />
                  </button>
                )}
              </div>

              <div className="inline-flex items-center gap-0.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
                {STATUS_OPTIONS.map((st) => {
                  const cnt = st === "all" ? models.length : st === "exposed" ? exposedCount : hiddenCount;
                  return (
                    <button
                      key={st}
                      type="button"
                      onClick={() => setStatusFilter(st)}
                      className={`rounded-[var(--r-sm)] px-2 py-0.5 text-xs font-medium tabular-nums transition-colors ${
                        statusFilter === st
                          ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-xs"
                          : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                      }`}
                    >
                      {t(`cc.models.filter.${st}`)} ({formatNumber(cnt, locale)})
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="flex items-center gap-1.5">
              <button
                type="button"
                disabled={filteredModels.length === 0 || filteredModels.every((m) => m.exposed)}
                onClick={() =>
                  updateExposureForIds(new Set(filteredModels.map((m) => m.id)), true, true)
                }
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-45"
              >
                {isFiltered
                  ? t("cc.models.exposeFiltered", formatNumber(filteredModels.length, locale))
                  : t("cc.models.exposeAll")}
              </button>
              <button
                type="button"
                disabled={filteredModels.length === 0 || filteredModels.every((m) => !m.exposed)}
                onClick={() =>
                  updateExposureForIds(new Set(filteredModels.map((m) => m.id)), false, true)
                }
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-45"
              >
                {isFiltered
                  ? t("cc.models.hideFiltered", formatNumber(filteredModels.length, locale))
                  : t("cc.models.hideAll")}
              </button>
            </div>
          </div>

          {vendorChips.length > 1 && (
            <div className="flex flex-wrap items-center gap-1 pt-0.5">
              <button
                type="button"
                onClick={() => setVendorFilter("all")}
                className={`rounded-[var(--r-sm)] border px-2 py-0.5 text-[11px] font-medium tabular-nums transition-colors ${
                  vendorFilter === "all"
                    ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t("cc.models.allVendors")} ({formatNumber(models.length, locale)})
              </button>
              {vendorChips.map((chip) => (
                <button
                  key={chip.key}
                  type="button"
                  onClick={() => setVendorFilter(chip.key)}
                  className={`rounded-[var(--r-sm)] border px-2 py-0.5 text-[11px] font-medium tabular-nums transition-colors ${
                    vendorFilter === chip.key
                      ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                      : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {chip.label}{" "}
                  <span className="font-mono text-[10px] opacity-75">
                    {chip.exposed}/{chip.total}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      {planIntersectionActive && models.length > 0 && (
        <div
          role="status"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-1.5 text-xs text-[var(--text-1)]"
        >
          {planIntersectionCount < nonHiddenTotal
            ? t(
                "cc.models.intersectionFiltered",
                formatNumber(planIntersectionCount, locale),
                formatNumber(nonHiddenTotal, locale),
              )
            : t("cc.models.intersectionAll", formatNumber(planIntersectionCount, locale))}
        </div>
      )}

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="break-words">{loadError}</span>
          <button
            type="button"
            onClick={() => void load()}
            className="underline font-medium hover:opacity-80 shrink-0"
          >
            {t("cc.common.retry")}
          </button>
        </div>
      )}

      <div className="panel-surface flex-1 min-h-0 overflow-y-auto p-2.5 space-y-2.5">
        {loading && models.length === 0 ? (
          <div className="h-full flex items-center justify-center text-xs text-[var(--text-3)]">
            {t("common.loading")}
          </div>
        ) : models.length === 0 ? (
          <div className="h-full flex flex-col items-center justify-center gap-2 text-center p-6">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.models.emptyTitle")}</h2>
            <p className="text-xs text-[var(--text-2)] max-w-md">{t("cc.models.emptyDesc")}</p>
            <div className="flex flex-wrap items-center justify-center gap-2">
              <button
                type="button"
                disabled={refreshing}
                onClick={() => void handleRefreshCatalog()}
                className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`} strokeWidth={1.75} />
                <span>{t("cc.models.refreshCatalog")}</span>
              </button>
              <a
                href="#cmdcode/accounts"
                className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              >
                <span>{t("cc.models.addAccountCta")}</span>
              </a>
            </div>
          </div>
        ) : grouped.length === 0 ? (
          <div className="h-full flex flex-col items-center justify-center gap-2 text-center p-6">
            <p className="text-xs text-[var(--text-2)]">{t("cc.models.noMatch")}</p>
            <button
              type="button"
              onClick={() => {
                setSearch("");
                setStatusFilter("all");
                setVendorFilter("all");
              }}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("cc.accounts.clearFilter")}
            </button>
          </div>
        ) : (
          grouped.map((group) => {
            const isCollapsed = !search.trim() && collapsedGroups.has(group.key);
            const expCount = group.models.filter((m) => m.exposed).length;
            const groupIds = new Set(group.models.map((m) => m.id));
            return (
              <div
                key={group.key}
                className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] overflow-hidden"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 bg-[var(--surface)] border-b border-[var(--border-1)]">
                  <button
                    type="button"
                    aria-expanded={!isCollapsed}
                    onClick={() => toggleGroupCollapse(group.key)}
                    className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--text-1)] hover:text-[var(--accent-text)]"
                  >
                    <ChevronRight
                      className={`h-3.5 w-3.5 text-[var(--text-3)] transition-transform ${
                        !isCollapsed ? "rotate-90" : ""
                      }`}
                      strokeWidth={1.75}
                    />
                    <span>{group.label}</span>
                    <span className="font-mono text-[11px] font-normal text-[var(--text-3)] tabular-nums">
                      ({expCount} / {group.models.length})
                    </span>
                  </button>

                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      disabled={expCount === group.models.length}
                      onClick={() => updateExposureForIds(groupIds, true, true)}
                      className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)] disabled:opacity-45"
                    >
                      {t("cc.models.exposeGroup")}
                    </button>
                    <button
                      type="button"
                      disabled={expCount === 0}
                      onClick={() => updateExposureForIds(groupIds, false, true)}
                      className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)] disabled:opacity-45"
                    >
                      {t("cc.models.hideGroup")}
                    </button>
                  </div>
                </div>

                {!isCollapsed && (
                  <div className="p-2 grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-1.5">
                    {group.models.map((m) => {
                      const outside = planIntersectionActive && m.in_plan_intersection === false;
                      return (
                        <div
                          key={m.id}
                          role="checkbox"
                          tabIndex={0}
                          aria-checked={m.exposed}
                          onClick={() => updateExposureForIds(new Set([m.id]), !m.exposed, false)}
                          onKeyDown={(e) => {
                            if (e.key === " " || e.key === "Enter") {
                              e.preventDefault();
                              updateExposureForIds(new Set([m.id]), !m.exposed, false);
                            }
                          }}
                          className={`group flex flex-col justify-center gap-1 rounded-[var(--r-sm)] border px-2.5 py-2 cursor-pointer transition-colors ${
                            m.exposed
                              ? "border-[var(--accent-border)] bg-[var(--surface)]"
                              : "border-[var(--border-1)] bg-[var(--surface)]/65 opacity-75 hover:opacity-100"
                          } ${outside ? "border-dashed opacity-55" : ""}`}
                        >
                          <div className="flex items-center justify-between gap-2 min-w-0">
                            <div className="flex items-center gap-2 min-w-0">
                              <input
                                type="checkbox"
                                tabIndex={-1}
                                className="u-checkbox shrink-0 pointer-events-none"
                                checked={m.exposed}
                                readOnly
                              />
                              <span
                                className="font-mono text-xs font-medium text-[var(--text-1)] truncate"
                                title={m.id}
                              >
                                {m.id}
                              </span>
                            </div>

                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                void handleCopyId(m.id);
                              }}
                              title={t("cc.models.copyId")}
                              aria-label={`${t("cc.models.copyId")}: ${m.id}`}
                              className="shrink-0 rounded-[var(--r-sm)] p-1 text-[var(--text-3)] opacity-60 hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] hover:opacity-100"
                            >
                              {copiedId === m.id ? (
                                <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                              ) : (
                                <Copy className="h-3 w-3" strokeWidth={1.75} />
                              )}
                            </button>
                          </div>

                          {(m.minimum_plan ||
                            m.vision ||
                            m.thinking ||
                            m.zdr === true ||
                            m.hidden ||
                            outside) && (
                            <div className="flex flex-wrap items-center gap-1 pl-6">
                              {m.minimum_plan && (
                                <Badge tone="accent" className="!px-1.5 !py-0 !text-[10px]">
                                  {m.minimum_plan === "Extra usage"
                                    ? t("cc.models.badge.extra")
                                    : m.minimum_plan}
                                </Badge>
                              )}
                              {m.vision && (
                                <Badge tone="neutral" className="!px-1.5 !py-0 !text-[10px]">
                                  {t("cc.models.badge.vision")}
                                </Badge>
                              )}
                              {m.thinking && (
                                <Badge tone="neutral" className="!px-1.5 !py-0 !text-[10px]">
                                  {t("cc.models.badge.thinking")}
                                </Badge>
                              )}
                              {m.zdr === true && (
                                <Badge tone="ok" className="!px-1.5 !py-0 !text-[10px]">
                                  {t("cc.models.badge.zdr")}
                                </Badge>
                              )}
                              {m.hidden && (
                                <Badge tone="neutral" className="!px-1.5 !py-0 !text-[10px]">
                                  {t("cc.models.badge.hidden")}
                                </Badge>
                              )}
                              {outside && (
                                <Badge tone="warn" className="!px-1.5 !py-0 !text-[10px]">
                                  {t("cc.models.badge.outsideIntersection")}
                                </Badge>
                              )}
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
