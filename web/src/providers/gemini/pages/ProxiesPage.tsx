import { useCallback, useEffect, useMemo, useState } from "react";
import { Activity, ArchiveRestore, Pencil, Play, Plus, RefreshCw, RotateCcw, Search, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import {
  ProxyCleanCell,
  ProxyExitCell,
  ProxyRegionCell,
  ProxySpeedCell,
} from "../../../components/ProxyIntelCells";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { formatNumber, formatProxyDisplay, formatShortDate } from "../../../lib/format";
import { proxyIntelSearchText } from "../../../lib/proxyIntel";
import {
  createGeminiProxy,
  deleteGeminiProxy,
  getGeminiUsage,
  listGeminiProxies,
  probeGeminiProxies,
  resetGeminiProxy,
  restoreGeminiProxy,
  toggleGeminiProxy,
  trashGeminiProxy,
  updateGeminiProxy,
} from "../api";
import type { GeminiProxyItem, GeminiUsageItem } from "../types";

export function ProxiesPage() {
  const { t, lang, locale } = useI18n();
  const { pushToast } = useToast();

  const [proxies, setProxies] = useState<GeminiProxyItem[]>([]);
  const [usage, setUsage] = useState<GeminiUsageItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [probingAll, setProbingAll] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [viewMode, setViewMode] = useState<"active" | "trash">("active");
  const [search, setSearch] = useState("");

  const [formOpen, setFormOpen] = useState(false);
  const [editTarget, setEditTarget] = useState<GeminiProxyItem | null>(null);
  const [formName, setFormName] = useState("");
  const [formUrl, setFormUrl] = useState("");
  const [formWeight, setFormWeight] = useState("1");
  const [saving, setSaving] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<GeminiProxyItem | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [pRes, uRes] = await Promise.all([
        listGeminiProxies(),
        getGeminiUsage().catch(() => ({ items: [] })),
      ]);
      setProxies(pRes.items ?? []);
      setUsage(uRes.items ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const activeProxies = useMemo(() => proxies.filter((p) => !p.trashed), [proxies]);
  const trashedProxies = useMemo(() => proxies.filter((p) => Boolean(p.trashed)), [proxies]);

  const visibleProxies = useMemo(() => {
    const base = viewMode === "trash" ? trashedProxies : activeProxies;
    const q = search.trim().toLowerCase();
    if (!q) return base;
    return base.filter((p) => {
      const haystack = `${p.name} ${formatProxyDisplay(p.url)} ${p.last_error ?? ""} ${proxyIntelSearchText(p.intel)}`.toLowerCase();
      return haystack.includes(q);
    });
  }, [activeProxies, search, trashedProxies, viewMode]);

  const openAdd = () => {
    setEditTarget(null);
    setFormName("");
    setFormUrl("");
    setFormWeight("1");
    setFormError(null);
    setFormOpen(true);
  };

  const openEdit = (p: GeminiProxyItem) => {
    setEditTarget(p);
    setFormName(p.name);
    setFormUrl("");
    setFormWeight(String(p.weight || 1));
    setFormError(null);
    setFormOpen(true);
  };

  const handleSaveForm = async () => {
    setFormError(null);
    const name = formName.trim();
    const url = formUrl.trim();
    const parsedWeight = Number(formWeight);
    const weight = Number.isFinite(parsedWeight) && parsedWeight >= 1 ? Math.round(parsedWeight) : 1;
    if (!editTarget && !url) {
      setFormError(t("gemini.proxies.urlPlaceholder"));
      return;
    }
    setSaving(true);
    try {
      if (editTarget) {
        await updateGeminiProxy(editTarget.id, {
          name: name || editTarget.name,
          ...(url ? { url } : {}),
          weight,
        });
      } else {
        await createGeminiProxy({ name: name || url, url, weight });
      }
      setFormOpen(false);
      await load();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleToggle = async (p: GeminiProxyItem) => {
    setBusyId(p.id);
    try {
      await toggleGeminiProxy(p.id);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleReset = async (p: GeminiProxyItem) => {
    setBusyId(p.id);
    try {
      await resetGeminiProxy(p.id);
      pushToast(t("gemini.proxies.resetDone", p.name || `#${p.id}`), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleProbe = async (p: GeminiProxyItem) => {
    setBusyId(p.id);
    try {
      const res = await probeGeminiProxies([p.id]);
      const items = res.items ?? [];
      setProxies(items);
      const updated = items.find((item) => item.id === p.id);
      const label = p.name || `#${p.id}`;
      if (updated?.intel?.exit_ip) {
        pushToast(t("gemini.proxies.probeOk", label, Math.round(updated.intel.latency_ms ?? 0)), "ok");
      } else {
        pushToast(
          t("gemini.proxies.probeFail", label, updated?.intel?.error || updated?.last_error || "error"),
          "bad",
        );
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleProbeAll = async () => {
    if (probingAll || activeProxies.length === 0) return;
    setProbingAll(true);
    try {
      const res = await probeGeminiProxies();
      setProxies(res.items ?? []);
      pushToast(t("gemini.proxies.probeAllDone", activeProxies.length), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setProbingAll(false);
    }
  };

  const handleTrash = async (p: GeminiProxyItem) => {
    setBusyId(p.id);
    try {
      await trashGeminiProxy(p.id);
      pushToast(t("gemini.proxies.trashedToast", p.name || `#${p.id}`), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleRestore = async (p: GeminiProxyItem) => {
    setBusyId(p.id);
    try {
      await restoreGeminiProxy(p.id);
      pushToast(t("gemini.proxies.restoredToast", p.name || `#${p.id}`), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await deleteGeminiProxy(deleteTarget.id);
      setDeleteTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 overflow-y-auto pr-0.5 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-base font-semibold text-[var(--text-1)]">
            {t("gemini.proxies.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.proxies.subtitle")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            disabled={probingAll || loading || activeProxies.length === 0}
            onClick={() => void handleProbeAll()}
            className="btn-soft-blue inline-flex items-center gap-1.5 rounded-[var(--r-md)] px-3 py-1.5 text-xs font-medium disabled:opacity-50"
          >
            <Activity className={`h-3.5 w-3.5 ${probingAll ? "animate-pulse" : ""}`} strokeWidth={1.75} />
            <span>{probingAll ? t("gemini.proxies.probing") : t("gemini.proxies.probeAll")}</span>
          </button>
          <button
            type="button"
            onClick={openAdd}
            className="btn-primary inline-flex items-center gap-1.5 rounded-[var(--r-md)] px-3 py-1.5 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("gemini.proxies.addBtn")}</span>
          </button>
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
          </button>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
          <button
            type="button"
            onClick={() => setViewMode("active")}
            className={`seg-tab px-2.5 py-1 text-xs tabular-nums transition-colors ${
              viewMode === "active" ? "seg-tab-active font-semibold" : "font-medium"
            }`}
          >
            {t("gemini.proxies.tabActive")} ({formatNumber(activeProxies.length, locale)})
          </button>
          <button
            type="button"
            onClick={() => setViewMode("trash")}
            className={`seg-tab inline-flex items-center gap-1 px-2.5 py-1 text-xs tabular-nums transition-colors ${
              viewMode === "trash" ? "seg-tab-active font-semibold" : "font-medium"
            }`}
          >
            <Trash2 className="h-3 w-3" strokeWidth={1.75} />
            <span>
              {t("gemini.proxies.tabTrash")} ({formatNumber(trashedProxies.length, locale)})
            </span>
          </button>
        </div>

        <div className="relative w-full sm:w-72">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("gemini.proxies.searchPlaceholder")}
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-3 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
          />
        </div>
      </div>

      {viewMode === "trash" && (
        <div className="panel-subtle border border-[var(--border-1)] px-3.5 py-2 text-xs text-[var(--text-2)]">
          {t("gemini.proxies.trashNotice")}
        </div>
      )}

      {error && (
        <div role="alert" className="panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
          {error}
        </div>
      )}

      <div className="panel-surface overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
              <tr>
                <th className="px-3.5 py-2 font-medium">{t("gemini.proxies.colName")}</th>
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colExitIp")}</th>
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colRegion")}</th>
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colClean")}</th>
                <th className="px-3 py-2 font-medium text-right">{t("gemini.proxies.colSpeed")}</th>
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colStatus")}</th>
                <th className="px-3.5 py-2 font-medium text-right">{t("gemini.proxies.colActions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {loading && proxies.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-[var(--text-3)]">
                    {t("common.loading")}
                  </td>
                </tr>
              ) : visibleProxies.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-[var(--text-3)]">
                    {viewMode === "trash" ? t("gemini.proxies.trashEmpty") : t("gemini.proxies.empty")}
                  </td>
                </tr>
              ) : (
                visibleProxies.map((p) => {
                  const isBusy = busyId === p.id || probingAll;
                  const errMsg = p.last_error || p.intel?.error || "";
                  return (
                    <tr key={p.id} className="hover:bg-[var(--surface-2)]/50">
                      <td className="px-3.5 py-2.5 max-w-[230px]">
                        <div className="font-medium text-[var(--text-1)] truncate">{p.name || `#${p.id}`}</div>
                        <div className="mt-0.5 font-mono text-[11px] text-[var(--text-2)] truncate">
                          {formatProxyDisplay(p.url)}
                        </div>
                        {p.last_used > 0 && (
                          <div className="mt-0.5 text-[10px] text-[var(--text-3)] tabular-nums">
                            {formatShortDate(p.last_used, locale)}
                          </div>
                        )}
                      </td>
                      <td className="px-3 py-2.5">
                        <ProxyExitCell intel={p.intel} lang={lang} />
                      </td>
                      <td className="px-3 py-2.5">
                        <ProxyRegionCell intel={p.intel} />
                      </td>
                      <td className="px-3 py-2.5">
                        <ProxyCleanCell intel={p.intel} lang={lang} />
                      </td>
                      <td className="px-3 py-2.5 text-right">
                        <ProxySpeedCell intel={p.intel} lang={lang} />
                      </td>
                      <td className="px-3 py-2.5 max-w-[200px]">
                        <div className="flex flex-wrap items-center gap-1">
                          {viewMode === "trash" ? (
                            <Badge tone="warn" dot={false}>{t("gemini.proxies.tabTrash")}</Badge>
                          ) : (
                            <Badge tone={p.enabled ? (p.fail_count > 0 ? "warn" : "ok") : "neutral"} dot={false}>
                              {p.enabled ? t("gemini.common.enabled") : t("gemini.common.disabled")}
                            </Badge>
                          )}
                          <span className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                            w:{p.weight}
                          </span>
                          {p.fail_count > 0 && (
                            <span className="font-mono text-[10.5px] text-[var(--warn)] tabular-nums">
                              fail:{p.fail_count}
                            </span>
                          )}
                        </div>
                        {errMsg && (
                          <div
                            className="mt-0.5 font-mono text-[10.5px] text-[var(--bad)] truncate"
                            title={errMsg}
                          >
                            {errMsg}
                          </div>
                        )}
                      </td>
                      <td className="px-3.5 py-2.5 whitespace-nowrap">
                        <div className="flex items-center justify-end gap-1">
                          {viewMode === "trash" ? (
                            <>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handleRestore(p)}
                                className="btn-soft-blue inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
                              >
                                <ArchiveRestore className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("gemini.proxies.restore")}</span>
                              </button>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => setDeleteTarget(p)}
                                title={t("gemini.proxies.deleteForever")}
                                className="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
                              >
                                <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("gemini.proxies.deleteForever")}</span>
                              </button>
                            </>
                          ) : (
                            <>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handleProbe(p)}
                                title={t("gemini.proxies.probe")}
                                className="btn-soft-blue inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
                              >
                                <Play className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("gemini.proxies.probe")}</span>
                              </button>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handleReset(p)}
                                title={t("gemini.proxies.resetBreaker")}
                                className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
                              >
                                <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("gemini.proxies.resetBreaker")}</span>
                              </button>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handleToggle(p)}
                                className="btn-secondary px-2 py-1 text-[11px] font-medium disabled:opacity-50"
                              >
                                {p.enabled ? t("gemini.common.disable") : t("gemini.common.enable")}
                              </button>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => openEdit(p)}
                                title={t("gemini.common.edit")}
                                className="btn-secondary p-1 disabled:opacity-50"
                              >
                                <Pencil className="h-3.5 w-3.5" strokeWidth={1.75} />
                              </button>
                              <button
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handleTrash(p)}
                                title={t("gemini.proxies.moveToTrash")}
                                aria-label={t("gemini.proxies.moveToTrash")}
                                className="btn-secondary p-1 text-[var(--warn)] hover:text-[var(--bad)] disabled:opacity-50"
                              >
                                <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                              </button>
                            </>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      <section className="panel-surface overflow-hidden">
        <div className="border-b border-[var(--border-1)] px-4 py-2.5 text-[13px] font-semibold text-[var(--text-1)]">
          {t("gemini.proxies.usageTitle")}
        </div>
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
              <tr>
                <th className="px-3.5 py-2 font-medium">{t("gemini.overview.colProxy")}</th>
                <th className="px-3 py-2 font-medium text-right">{t("gemini.proxies.usageColInflight")}</th>
                <th className="px-3 py-2 font-medium text-right">{t("gemini.proxies.usageColRpm")}</th>
                <th className="px-3.5 py-2 font-medium text-right">{t("gemini.proxies.usageColRph")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {usage.length === 0 ? (
                <tr>
                  <td colSpan={4} className="px-4 py-6 text-center text-[var(--text-3)]">
                    {t("gemini.common.noData")}
                  </td>
                </tr>
              ) : (
                usage.map((u) => (
                  <tr key={`${u.proxy_id}-${u.name}`}>
                    <td className="px-3.5 py-2 font-mono text-[var(--text-1)]">
                      {u.name || (u.proxy_id === 0 ? t("gemini.common.direct") : `#${u.proxy_id}`)}
                    </td>
                    <td className="px-3 py-2 text-right font-mono tabular-nums">
                      {formatNumber(u.inflight, locale)}
                      {u.limit_concurrent > 0 ? ` / ${formatNumber(u.limit_concurrent, locale)}` : ""}
                    </td>
                    <td className="px-3 py-2 text-right font-mono tabular-nums">
                      {formatNumber(u.rpm, locale)}
                      {u.limit_rpm > 0 ? ` / ${formatNumber(u.limit_rpm, locale)}` : ""}
                    </td>
                    <td className="px-3.5 py-2 text-right font-mono tabular-nums">
                      {formatNumber(u.rph, locale)}
                      {u.limit_rph > 0 ? ` / ${formatNumber(u.limit_rph, locale)}` : ""}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <Modal
        open={formOpen}
        title={editTarget ? t("gemini.common.edit") : t("gemini.proxies.addTitle")}
        onClose={() => {
          if (!saving) setFormOpen(false);
        }}
        maxWidth="max-w-md"
        footer={
          <>
            <button
              type="button"
              disabled={saving}
              onClick={() => setFormOpen(false)}
              className="btn-secondary px-3 py-1.5 text-xs font-medium"
            >
              {t("gemini.common.cancel")}
            </button>
            <button
              type="button"
              disabled={saving}
              onClick={() => void handleSaveForm()}
              className="btn-primary rounded-[var(--r-md)] px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              {t("gemini.common.save")}
            </button>
          </>
        }
      >
        <div className="space-y-3 text-xs">
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.proxies.nameField")}</span>
            <input
              type="text"
              value={formName}
              onChange={(e) => setFormName(e.target.value)}
              placeholder={t("gemini.proxies.namePlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.proxies.urlField")}</span>
            <input
              type="text"
              value={formUrl}
              onChange={(e) => setFormUrl(e.target.value)}
              placeholder={
                editTarget ? formatProxyDisplay(editTarget.url) : t("gemini.proxies.urlPlaceholder")
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
            {editTarget && (
              <span className="block text-[11px] text-[var(--text-3)]">
                {t("gemini.proxies.urlEditHint")}
              </span>
            )}
          </label>
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.proxies.weightField")}</span>
            <input
              type="number"
              min={1}
              value={formWeight}
              onChange={(e) => setFormWeight(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
          {formError && (
            <div className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
              {formError}
            </div>
          )}
        </div>
      </Modal>

      <ConfirmModal
        open={deleteTarget !== null}
        danger
        busy={deleting}
        title={t("gemini.proxies.deleteConfirmTitle")}
        message={t("gemini.proxies.deleteConfirmMsg", deleteTarget?.name || deleteTarget?.url || "")}
        confirmLabel={t("gemini.common.delete")}
        cancelLabel={t("gemini.common.cancel")}
        onConfirm={() => void handleDelete()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
