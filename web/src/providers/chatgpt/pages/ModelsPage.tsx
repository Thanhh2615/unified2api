import { useCallback, useEffect, useMemo, useState } from "react";
import { Play, RefreshCw, Save, Search } from "lucide-react";
import { chatgptApi } from "../api";
import type { ChatGPTModel } from "../types";
import {
  filterChatGPTModels,
  formatChatGPTPlanLabel,
  isChatGPTModelExposed,
  toggleChatGPTModelExposure,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { buildHash } from "../../../lib/routing";
import { formatNumber } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function ChatGPTModelsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [models, setModels] = useState<ChatGPTModel[]>([]);
  const [policy, setPolicy] = useState<"expose" | "hide">("expose");
  const [exclude, setExclude] = useState<string[]>([]);
  const [expose, setExpose] = useState<string[]>([]);
  const [search, setSearch] = useState("");
  const [planFilter, setPlanFilter] = useState("all");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [dirty, setDirty] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await chatgptApi.getModels();
      setModels(data.models ?? []);
      setPolicy(data.new_models_default === "hide" ? "hide" : "expose");
      setExclude(data.exclude_models ?? []);
      setExpose(data.expose_models ?? []);
      setDirty(false);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  const availablePlans = useMemo(() => {
    const set = new Set<string>();
    for (const m of models) {
      for (const p of m.plans ?? []) {
        set.add(p.toLowerCase());
      }
    }
    return Array.from(set).sort();
  }, [models]);

  const filtered = useMemo(
    () => filterChatGPTModels(models, { search, planFilter }),
    [models, search, planFilter],
  );

  const exposedCount = useMemo(
    () => models.filter((m) => isChatGPTModelExposed(m.id, policy, exclude, expose)).length,
    [models, policy, exclude, expose],
  );

  const handleToggle = (modelId: string, nextExposed: boolean) => {
    const updated = toggleChatGPTModelExposure(modelId, nextExposed, policy, exclude, expose);
    setExclude(updated.exclude_models);
    setExpose(updated.expose_models);
    setDirty(true);
  };

  const handleSelectFiltered = (nextExposed: boolean) => {
    let curEx = exclude;
    let curIn = expose;
    for (const m of filtered) {
      const updated = toggleChatGPTModelExposure(m.id, nextExposed, policy, curEx, curIn);
      curEx = updated.exclude_models;
      curIn = updated.expose_models;
    }
    setExclude(curEx);
    setExpose(curIn);
    setDirty(true);
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const res = await chatgptApi.saveModels({
        new_models_default: policy,
        exclude_models: exclude,
        expose_models: expose,
      });
      setModels(res.models ?? []);
      setPolicy(res.new_models_default === "hide" ? "hide" : "expose");
      setExclude(res.exclude_models ?? []);
      setExpose(res.expose_models ?? []);
      setDirty(false);
      pushToast(t("chatgpt.models.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleRefreshUpstream = async () => {
    setRefreshing(true);
    try {
      const res = await chatgptApi.refreshModels();
      setModels(res.models ?? []);
      pushToast(t("chatgpt.models.refreshed", res.count), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRefreshing(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("chatgpt.models.title")}
            </h1>
            <StatusTag tone="neutral" className="font-mono">
              {t("chatgpt.models.exposedCount", exposedCount, models.length)}
            </StatusTag>
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("chatgpt.models.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={refreshing || loading}
            onClick={() => void handleRefreshUpstream()}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("chatgpt.models.refreshUpstream")}</span>
          </button>
          <button
            type="button"
            disabled={filtered.length === 0}
            onClick={() => handleSelectFiltered(true)}
            className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("chatgpt.models.selectAll")}
          </button>
          <button
            type="button"
            disabled={filtered.length === 0}
            onClick={() => handleSelectFiltered(false)}
            className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("chatgpt.models.selectNone")}
          </button>
          <button
            type="button"
            disabled={saving || !dirty}
            onClick={() => void handleSave()}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("chatgpt.models.save")}</span>
          </button>
        </div>
      </header>

      <div className="panel-surface shrink-0 flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
          <div className="relative w-full sm:w-64">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("chatgpt.models.searchPlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-3 text-xs text-[var(--text-1)] focus:border-[var(--accent)] focus:outline-none"
            />
          </div>

          {availablePlans.length > 0 && (
            <div className="inline-flex flex-wrap items-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
              <button
                type="button"
                onClick={() => setPlanFilter("all")}
                className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                  planFilter === "all"
                    ? "bg-[var(--surface)] text-[var(--text-1)] shadow-[var(--shadow-sm)]"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t("chatgpt.accounts.filterAll")}
              </button>
              {availablePlans.map((plan) => (
                <button
                  key={plan}
                  type="button"
                  onClick={() => setPlanFilter(plan)}
                  className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                    planFilter === plan
                      ? "bg-[var(--surface)] text-[var(--text-1)] shadow-[var(--shadow-sm)]"
                      : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {formatChatGPTPlanLabel(plan)}
                </button>
              ))}
            </div>
          )}
        </div>

        <label className="flex items-center gap-2 text-xs text-[var(--text-2)]">
          <span>{t("chatgpt.models.policyLabel")}</span>
          <select
            value={policy}
            onChange={(e) => {
              setPolicy(e.target.value === "hide" ? "hide" : "expose");
              setDirty(true);
            }}
            className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
          >
            <option value="expose">{t("chatgpt.models.policyExpose")}</option>
            <option value="hide">{t("chatgpt.models.policyHide")}</option>
          </select>
        </label>
      </div>

      <section className="panel-surface flex-1 min-h-0 overflow-auto">
        {loading && models.length === 0 ? (
          <div className="py-12 text-center text-xs text-[var(--text-3)]">{t("common.loading")}</div>
        ) : filtered.length === 0 ? (
          <div className="py-12 text-center text-xs text-[var(--text-3)]">{t("chatgpt.models.empty")}</div>
        ) : (
          <table className="w-full text-left border-collapse text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)] border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
              <tr>
                <th className="px-3.5 py-2 w-12 text-center">{t("chatgpt.models.colExposed")}</th>
                <th className="px-3 py-2">{t("chatgpt.models.colId")}</th>
                <th className="px-3 py-2">{t("chatgpt.models.colName")}</th>
                <th className="px-3 py-2">{t("chatgpt.models.colPlans")}</th>
                <th className="px-3 py-2 text-right">{t("chatgpt.models.colContext")}</th>
                <th className="px-3.5 py-2 text-right w-20">{t("chatgpt.models.testPlayground")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {filtered.map((m) => {
                const isExposed = isChatGPTModelExposed(m.id, policy, exclude, expose);
                return (
                  <tr key={m.id} className="hover:bg-[var(--surface-2)]/60">
                    <td className="px-3.5 py-2 text-center">
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        checked={isExposed}
                        onChange={(e) => handleToggle(m.id, e.target.checked)}
                        aria-label={m.id}
                      />
                    </td>
                    <td className="px-3 py-2 font-mono font-medium text-[var(--text-1)]">{m.id}</td>
                    <td className="px-3 py-2 text-[var(--text-2)]">
                      <div>{m.name}</div>
                      {m.category && (
                        <div className="text-[11px] text-[var(--text-3)]">{m.category}</div>
                      )}
                    </td>
                    <td className="px-3 py-2">
                      <div className="flex flex-wrap gap-1">
                        {(m.plans ?? []).map((p) => (
                          <Badge key={p} tone="neutral">
                            {formatChatGPTPlanLabel(p)}
                          </Badge>
                        ))}
                      </div>
                    </td>
                    <td className="px-3 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                      {m.context_window ? formatNumber(m.context_window, locale) : "—"}
                    </td>
                    <td className="px-3.5 py-2 text-right">
                      <button
                        type="button"
                        onClick={() => {
                          window.location.hash = buildHash("hub", "playground", {
                            provider: "chatgpt",
                            model: m.id,
                          });
                        }}
                        className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--text-1)] hover:border-[var(--accent-border)] hover:text-[var(--accent-text)]"
                      >
                        <Play className="h-2.5 w-2.5" strokeWidth={1.75} />
                        <span>{t("chatgpt.models.testPlayground")}</span>
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}
