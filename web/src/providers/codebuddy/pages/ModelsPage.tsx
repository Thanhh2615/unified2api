import { useCallback, useEffect, useMemo, useState } from "react";
import { AlertTriangle, Play, RefreshCw, Save, Search } from "lucide-react";
import { codebuddyApi } from "../api";
import type { CodeBuddyModelItem } from "../types";
import {
  filterCodeBuddyModels,
  formatCodeBuddyRegionLabel,
  type CodeBuddyModelCapFilter,
  type CodeBuddyRegionFilter,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { buildHash } from "../../../lib/routing";
import { formatNumber } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function CodeBuddyModelsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [models, setModels] = useState<CodeBuddyModelItem[]>([]);
  const [exposed, setExposed] = useState<Set<string>>(new Set());
  const [search, setSearch] = useState("");
  const [capFilter, setCapFilter] = useState<CodeBuddyModelCapFilter>("all");
  const [regionFilter, setRegionFilter] = useState<CodeBuddyRegionFilter>("all");
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [saving, setSaving] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [catalogError, setCatalogError] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await codebuddyApi.listModels();
      setModels(res.models);
      setExposed(new Set(res.models.filter((m) => m.exposed).map((m) => m.id)));
      setCatalogError((res.catalog_error ?? "").trim());
      setDirty(false);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setCatalogError(msg);
      pushToast(msg, "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  const filtered = useMemo(
    () => filterCodeBuddyModels(models, { search, capFilter, regionFilter }),
    [models, search, capFilter, regionFilter],
  );

  const handleToggle = (id: string) => {
    setExposed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setDirty(true);
  };

  const handleSelectFiltered = (expose: boolean) => {
    setExposed((prev) => {
      const next = new Set(prev);
      for (const m of filtered) {
        if (expose) next.add(m.id);
        else next.delete(m.id);
      }
      return next;
    });
    setDirty(true);
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      const res = await codebuddyApi.refreshModelsCatalog();
      setModels(res.models);
      setExposed(new Set(res.models.filter((m) => m.exposed).map((m) => m.id)));
      const errMsg = (res.catalog_error ?? "").trim();
      setCatalogError(errMsg);
      setDirty(false);
      if (errMsg) {
        pushToast(errMsg, "bad");
      } else {
        pushToast(t("codebuddy.models.refresh"), "ok");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setCatalogError(msg);
      pushToast(msg, "bad");
    } finally {
      setRefreshing(false);
    }
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      await codebuddyApi.saveExposedModels(Array.from(exposed));
      setDirty(false);
      pushToast(t("codebuddy.models.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("codebuddy.models.title")}
            </h1>
            <StatusTag tone="neutral" className="font-mono">
              {t("codebuddy.models.exposedCount", exposed.size, models.length)}
            </StatusTag>
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("codebuddy.models.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={refreshing || loading}
            onClick={() => void handleRefresh()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("codebuddy.models.refresh")}</span>
          </button>
          <button
            type="button"
            disabled={filtered.length === 0}
            onClick={() => handleSelectFiltered(true)}
            className="btn-secondary inline-flex h-8 items-center px-2.5 text-xs font-medium disabled:opacity-50"
          >
            {t("codebuddy.models.selectAll")}
          </button>
          <button
            type="button"
            disabled={filtered.length === 0}
            onClick={() => handleSelectFiltered(false)}
            className="btn-secondary inline-flex h-8 items-center px-2.5 text-xs font-medium disabled:opacity-50"
          >
            {t("codebuddy.models.selectNone")}
          </button>
          <button
            type="button"
            disabled={saving || !dirty}
            onClick={() => void handleSave()}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("codebuddy.models.save")}</span>
          </button>
        </div>
      </header>

      {catalogError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="truncate" title={catalogError}>{catalogError}</span>
          </span>
          <button
            type="button"
            disabled={refreshing}
            onClick={() => void handleRefresh()}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2.5 text-xs font-medium disabled:opacity-50"
          >
            {t("codebuddy.models.refresh")}
          </button>
        </div>
      )}

      <div className="panel-surface shrink-0 flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
          <div className="relative w-full sm:w-64">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("codebuddy.models.searchPlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-3 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
          </div>

          <div className="seg-track inline-flex flex-wrap items-center gap-0.5 p-0.5">
            {(
              [
                { id: "all", label: t("codebuddy.models.capAll") },
                { id: "free", label: t("codebuddy.models.capFree") },
                { id: "reasoning", label: t("codebuddy.models.capReasoning") },
                { id: "vision", label: t("codebuddy.models.capVision") },
                { id: "tools", label: t("codebuddy.models.capTools") },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => setCapFilter(item.id)}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  capFilter === item.id
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {item.label}
              </button>
            ))}
          </div>

          <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
            {(["all", "intl", "cn"] as const).map((reg) => (
              <button
                key={reg}
                type="button"
                onClick={() => setRegionFilter(reg)}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  regionFilter === reg
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {reg === "all" ? t("codebuddy.accounts.filterAll") : reg.toUpperCase()}
              </button>
            ))}
          </div>
        </div>
      </div>

      <section className="panel-surface flex-1 min-h-0 overflow-auto">
        {loading && models.length === 0 ? (
          <div className="py-12 text-center text-xs text-[var(--text-3)]">{t("common.loading")}</div>
        ) : filtered.length === 0 ? (
          <div className="py-12 text-center text-xs text-[var(--text-3)]">{t("common.noData")}</div>
        ) : (
          <table className="w-full text-left border-collapse text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)] border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
              <tr>
                <th className="px-3.5 py-2 w-12 text-center">{t("codebuddy.models.colExposed")}</th>
                <th className="px-3 py-2">{t("codebuddy.models.colModel")}</th>
                <th className="px-3 py-2">{t("codebuddy.models.colRegion")}</th>
                <th className="px-3 py-2">{t("codebuddy.models.colCapabilities")}</th>
                <th className="px-3 py-2 text-right">{t("codebuddy.models.colContext")}</th>
                <th className="px-3.5 py-2 text-right w-20">{t("codebuddy.models.testPlayground")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {filtered.map((m) => (
                <tr key={m.id} className="hover:bg-[var(--surface-2)]/60">
                  <td className="px-3.5 py-2 text-center">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      checked={exposed.has(m.id)}
                      onChange={() => handleToggle(m.id)}
                      aria-label={m.id}
                    />
                  </td>
                  <td className="px-3 py-2">
                    <div className="font-mono font-medium text-[var(--text-1)]">{m.id}</div>
                    {(m.vendor || m.name !== m.id) && (
                      <div className="text-[11px] text-[var(--text-3)]">
                        {m.name !== m.id ? m.name : ""}
                        {m.name !== m.id && m.vendor ? " · " : ""}
                        {m.vendor ?? ""}
                      </div>
                    )}
                  </td>
                  <td className="px-3 py-2 whitespace-nowrap">
                    <Badge tone="neutral">{formatCodeBuddyRegionLabel(m.region)}</Badge>
                  </td>
                  <td className="px-3 py-2">
                    <div className="flex flex-wrap gap-1">
                      {m.is_free && <Badge tone="ok">{t("codebuddy.models.capFree")}</Badge>}
                      {m.supports_reasoning && <Badge tone="accent">{t("codebuddy.models.capReasoning")}</Badge>}
                      {m.supports_images && <Badge tone="neutral">{t("codebuddy.models.capVision")}</Badge>}
                      {m.supports_tools && <Badge tone="neutral">{t("codebuddy.models.capTools")}</Badge>}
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
                          provider: "codebuddy",
                          model: m.id,
                        });
                      }}
                      className="btn-soft-blue inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium"
                    >
                      <Play className="h-2.5 w-2.5" strokeWidth={1.75} />
                      <span>{t("codebuddy.models.testPlayground")}</span>
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}
