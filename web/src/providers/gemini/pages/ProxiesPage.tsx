import { useCallback, useEffect, useState } from "react";
import { Pencil, Play, Plus, RefreshCw, RotateCcw, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { formatNumber, formatProxyDisplay, formatShortDate } from "../../../lib/format";
import {
  createGeminiProxy,
  deleteGeminiProxy,
  getGeminiUsage,
  listGeminiProxies,
  resetGeminiProxy,
  runGeminiTestProbe,
  toggleGeminiProxy,
  updateGeminiProxy,
} from "../api";
import type { GeminiProxyItem, GeminiUsageItem } from "../types";

export function ProxiesPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [proxies, setProxies] = useState<GeminiProxyItem[]>([]);
  const [usage, setUsage] = useState<GeminiUsageItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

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
      const res = await runGeminiTestProbe({ proxyId: p.id });
      const label = p.name || `#${p.id}`;
      if (res.ok) {
        pushToast(t("gemini.proxies.probeOk", label, Math.round(res.total_ms)), "ok");
      } else {
        pushToast(t("gemini.proxies.probeFail", label, res.status || res.diagnostic || "error"), "bad");
      }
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
        <div className="flex items-center gap-2">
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
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
          </button>
        </div>
      </div>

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
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colStatus")}</th>
                <th className="px-3 py-2 font-medium text-right">{t("gemini.proxies.colWeight")}</th>
                <th className="px-3 py-2 font-medium text-right">{t("gemini.proxies.colFails")}</th>
                <th className="px-3 py-2 font-medium">{t("gemini.proxies.colLastError")}</th>
                <th className="px-3.5 py-2 font-medium text-right">{t("gemini.proxies.colActions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {loading && proxies.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-8 text-center text-[var(--text-3)]">
                    {t("common.loading")}
                  </td>
                </tr>
              ) : proxies.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-8 text-center text-[var(--text-3)]">
                    {t("gemini.proxies.empty")}
                  </td>
                </tr>
              ) : (
                proxies.map((p) => {
                  const isBusy = busyId === p.id;
                  return (
                    <tr key={p.id} className="hover:bg-[var(--surface-2)]/50">
                      <td className="px-3.5 py-2.5">
                        <div className="font-medium text-[var(--text-1)]">{p.name || `#${p.id}`}</div>
                        <div className="mt-0.5 font-mono text-[11px] text-[var(--text-2)]">
                          {formatProxyDisplay(p.url)}
                        </div>
                        {p.last_used > 0 && (
                          <div className="mt-0.5 text-[10px] text-[var(--text-3)] tabular-nums">
                            {formatShortDate(p.last_used, locale)}
                          </div>
                        )}
                      </td>
                      <td className="px-3 py-2.5">
                        <Badge tone={p.enabled ? (p.fail_count > 0 ? "warn" : "ok") : "neutral"}>
                          {p.enabled ? t("gemini.common.enabled") : t("gemini.common.disabled")}
                        </Badge>
                      </td>
                      <td className="px-3 py-2.5 text-right font-mono tabular-nums">{p.weight}</td>
                      <td className="px-3 py-2.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {p.fail_count}
                      </td>
                      <td className="px-3 py-2.5 font-mono text-[11px] text-[var(--bad)] max-w-xs truncate">
                        {p.last_error || "—"}
                      </td>
                      <td className="px-3.5 py-2.5">
                        <div className="flex items-center justify-end gap-1">
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleProbe(p)}
                            title={t("gemini.proxies.probe")}
                            className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                          >
                            <Play className="h-3 w-3" strokeWidth={1.75} />
                            <span>{t("gemini.proxies.probe")}</span>
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleReset(p)}
                            title={t("gemini.proxies.resetBreaker")}
                            className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                          >
                            <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
                            <span>{t("gemini.proxies.resetBreaker")}</span>
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleToggle(p)}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                          >
                            {p.enabled ? t("gemini.common.disable") : t("gemini.common.enable")}
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => openEdit(p)}
                            title={t("gemini.common.edit")}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                          >
                            <Pencil className="h-3.5 w-3.5" strokeWidth={1.75} />
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => setDeleteTarget(p)}
                            title={t("gemini.common.delete")}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1 text-[var(--bad)] hover:bg-[var(--bad-bg)] disabled:opacity-50"
                          >
                            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                          </button>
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
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
