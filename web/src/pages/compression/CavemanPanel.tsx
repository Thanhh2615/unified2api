import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Clock,
  Minimize2,
  Percent,
  RefreshCw,
  Save,
  Search,
} from "lucide-react";
import { apiRequest } from "../../lib/api";
import { formatDurationMs, formatNumber } from "../../lib/format";
import { useI18n } from "../../i18n";
import type { HubTranslationKey } from "../../i18n/vi";
import { Badge } from "../../components/Badge";
import { MetricCard } from "../../components/MetricCard";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  AnalyticsSnapshot,
  CavemanIntensity,
  CavemanRuleMeta,
  CavemanRulesView,
  CompressionConfig,
  CompressionSettingsView,
} from "../../types/compression";
import type { CompressionPanelCommonProps } from "./HubCompressionPage";
import {
  localizeCavemanRuleDescription,
  localizeLanguagePackName,
} from "./catalogI18n";
import {
  applyEngineIntensityChange,
  applyEngineToggle,
  buildOutputStylePreview,
  CAVEMAN_CATEGORIES,
  CAVEMAN_INTENSITIES,
  CAVEMAN_ROLES,
  cloneCompressionConfig,
  FALLBACK_OUTPUT_STYLES,
  findActiveComboMissingEngine,
  formatSavingsPct,
  hasCompressionSettingsUnsavedChanges,
  INTENSITY_LABEL_KEYS,
  OUTPUT_STYLE_LABEL_KEYS,
  parseNonNegativeInt,
  parsePreservePatternsText,
  SUPPORTED_LANGUAGE_PACKS,
  toggleStringListItem,
} from "./helpers";

const ROLE_LABEL_KEYS: Record<(typeof CAVEMAN_ROLES)[number], HubTranslationKey> = {
  user: "hub.compression.caveman.role.user",
  assistant: "hub.compression.caveman.role.assistant",
  system: "hub.compression.caveman.role.system",
};

const CATEGORY_LABEL_KEYS: Record<string, HubTranslationKey> = {
  context: "hub.compression.caveman.cat.context",
  dedup: "hub.compression.caveman.cat.dedup",
  filler: "hub.compression.caveman.cat.filler",
  structural: "hub.compression.caveman.cat.structural",
  ultra: "hub.compression.caveman.cat.ultra",
};

export function CavemanPanel({
  settingsView,
  combos,
  loading,
  onReloadAll,
  onSettingsUpdated,
  onNavigateTab,
}: CompressionPanelCommonProps) {
  const { t, lang, locale } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<CompressionConfig | null>(null);
  const [preserveText, setPreserveText] = useState("");
  const [rulesView, setRulesView] = useState<CavemanRulesView | null>(null);
  const [analytics, setAnalytics] = useState<AnalyticsSnapshot | null>(null);
  const [catalogOpen, setCatalogOpen] = useState(true);
  const [catalogLang, setCatalogLang] = useState<"en" | "vi">(lang === "vi" ? "vi" : "en");
  const [ruleQuery, setRuleQuery] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!settingsView?.config) return;
    const cloned = cloneCompressionConfig(settingsView.config);
    setDraft(cloned);
    setPreserveText((cloned.caveman.preserve_patterns ?? []).join("\n"));
  }, [settingsView]);

  const loadPanelData = useCallback(async () => {
    try {
      const [rulesRes, analyticsRes] = await Promise.all([
        apiRequest<CavemanRulesView>("/api/hub/compression/caveman/rules"),
        apiRequest<AnalyticsSnapshot>("/api/hub/compression/analytics?since=7d").catch(
          () => null,
        ),
      ]);
      setRulesView(rulesRes);
      if (analyticsRes) setAnalytics(analyticsRes);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : tRef.current("status.error"), "bad");
    }
  }, [pushToast]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  const hasUnsavedChanges = useMemo(
    () => hasCompressionSettingsUnsavedChanges(settingsView?.config ?? null, draft),
    [draft, settingsView?.config],
  );

  const comboMissingCaveman = useMemo(
    () => findActiveComboMissingEngine(draft, combos, "caveman"),
    [combos, draft],
  );

  const cavemanStats = useMemo(() => {
    const row = analytics?.by_engine.find((e) => e.engine === "caveman");
    return {
      requests: row?.calls ?? 0,
      tokensSaved: row?.tokens_saved ?? 0,
      avgSavingsPct: row?.avg_savings_pct ?? 0,
      avgDurationMs: row?.avg_duration_ms ?? 0,
    };
  }, [analytics]);

  const packCountMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const pack of rulesView?.language_packs ?? []) {
      map.set(pack.language.toLowerCase(), pack.rule_count);
    }
    return map;
  }, [rulesView?.language_packs]);

  const skipRuleSet = useMemo(
    () => new Set((draft?.caveman.skip_rules ?? []).map((r) => r.trim().toLowerCase())),
    [draft?.caveman.skip_rules],
  );

  const currentLangRules = useMemo<CavemanRuleMeta[]>(
    () => rulesView?.rules_by_lang?.[catalogLang] ?? [],
    [catalogLang, rulesView?.rules_by_lang],
  );

  const activeRuleCountInLang = useMemo(
    () =>
      currentLangRules.filter((r) => !skipRuleSet.has(r.name.trim().toLowerCase())).length,
    [currentLangRules, skipRuleSet],
  );

  const groupedRules = useMemo(() => {
    const q = ruleQuery.trim().toLowerCase();
    const filtered = q
      ? currentLangRules.filter(
          (r) =>
            r.name.toLowerCase().includes(q) ||
            r.description.toLowerCase().includes(q) ||
            localizeCavemanRuleDescription(r.name, r.description, lang)
              .toLowerCase()
              .includes(q) ||
            r.category.toLowerCase().includes(q),
        )
      : currentLangRules;

    const map = new Map<string, CavemanRuleMeta[]>();
    for (const rule of filtered) {
      const cat = rule.category.toLowerCase();
      const bucket = map.get(cat);
      if (bucket) bucket.push(rule);
      else map.set(cat, [rule]);
    }

    const orderedCats = [
      ...CAVEMAN_CATEGORIES.filter((c) => map.has(c)),
      ...[...map.keys()]
        .filter((c) => !(CAVEMAN_CATEGORIES as readonly string[]).includes(c))
        .sort(),
    ];
    return orderedCats.map((category) => ({
      category,
      rules: map.get(category) ?? [],
    }));
  }, [currentLangRules, ruleQuery]);

  const outputStyleLabelMap = useMemo(() => {
    const catalog = settingsView?.output_styles?.length
      ? settingsView.output_styles
      : FALLBACK_OUTPUT_STYLES;
    return new Map(catalog.map((s) => [s.id, s.label]));
  }, [settingsView?.output_styles]);

  const outputPreview = useMemo(
    () =>
      buildOutputStylePreview(
        draft?.output_styles.styles ?? [],
        catalogLang,
      ),
    [catalogLang, draft?.output_styles.styles],
  );

  const updateDraft = (updater: (prev: CompressionConfig) => CompressionConfig) => {
    setDraft((prev) => (prev ? updater(prev) : prev));
  };

  const handleToggleSkipRule = (ruleName: string, active: boolean) => {
    updateDraft((prev) => {
      const key = ruleName.trim();
      const current = prev.caveman.skip_rules ?? [];
      const nextSkip = active
        ? current.filter((item) => item.toLowerCase() !== key.toLowerCase())
        : current.some((item) => item.toLowerCase() === key.toLowerCase())
          ? current
          : [...current, key];
      return {
        ...prev,
        caveman: {
          ...prev.caveman,
          skip_rules: nextSkip,
        },
      };
    });
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!draft) return;
    setSaving(true);
    try {
      const payload: CompressionConfig = {
        ...draft,
        caveman: {
          ...draft.caveman,
          min_message_length: Math.max(0, Number(draft.caveman.min_message_length) || 0),
          preserve_patterns: parsePreservePatternsText(preserveText),
        },
      };
      const res = await apiRequest<CompressionSettingsView>(
        "/api/hub/compression/settings",
        {
          method: "PUT",
          body: JSON.stringify(payload),
        },
      );
      onSettingsUpdated(res);
      pushToast(t("hub.compression.caveman.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleRefresh = async () => {
    await Promise.all([onReloadAll(), loadPanelData()]);
  };

  if (!draft) {
    return (
      <div className="panel-surface p-6 text-center text-xs text-[var(--text-3)]">
        {loading ? t("common.loading") : t("common.noData")}
      </div>
    );
  }

  const globalDisabled = !settingsView?.config.enabled;

  return (
    <form onSubmit={handleSave} className="flex flex-col gap-2.5 pb-4">
      {globalDisabled && (
        <div className="panel-surface border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--warn-text)]">
          <div className="flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-4 w-4 shrink-0" strokeWidth={1.75} />
            <span>{t("hub.compression.globalOffWarning")}</span>
          </div>
          <button
            type="button"
            onClick={() => onNavigateTab("settings")}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium shrink-0"
          >
            <span>{t("hub.compression.openSettings")}</span>
            <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
          </button>
        </div>
      )}

      {/* 4 KPI Tiles */}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
        <MetricCard
          compact
          label={t("hub.compression.caveman.kpiRequests7d")}
          value={formatNumber(cavemanStats.requests, locale)}
          icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          tone="ok"
          label={t("hub.compression.caveman.kpiTokensSaved")}
          value={formatNumber(cavemanStats.tokensSaved, locale)}
          icon={<Minimize2 className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          label={t("hub.compression.caveman.kpiAvgSavings")}
          value={formatSavingsPct(cavemanStats.avgSavingsPct)}
          icon={<Percent className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          label={t("hub.compression.caveman.kpiAvgDuration")}
          value={formatDurationMs(cavemanStats.avgDurationMs)}
          icon={<Clock className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
      </div>

      {/* Action Bar */}
      <section className="panel-surface p-3 flex flex-wrap items-center justify-between gap-3">
        <label className="flex items-start gap-2.5 cursor-pointer min-w-0 flex-1">
          <input
            type="checkbox"
            className="u-checkbox mt-0.5 shrink-0"
            checked={draft.caveman.enabled}
            onChange={(e) => {
              const checked = e.target.checked;
              updateDraft((prev) =>
                applyEngineToggle(prev, "caveman", checked, prev.caveman.intensity),
              );
            }}
          />
          <span className="min-w-0 space-y-0.5">
            <span className="block text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.caveman.enabled")}
            </span>
            <span className="block text-xs text-[var(--text-2)]">
              {t("hub.compression.caveman.coreDesc")}
            </span>
          </span>
        </label>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          {hasUnsavedChanges && (
            <Badge tone="warn" dot={false}>
              {t("common.unsaved")}
            </Badge>
          )}
          <button
            type="button"
            disabled={loading || saving}
            onClick={() => void handleRefresh()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              strokeWidth={1.75}
            />
            <span>{t("common.refresh")}</span>
          </button>
          <button
            type="submit"
            disabled={saving}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("common.save")}</span>
          </button>
        </div>
      </section>

      {comboMissingCaveman && (
        <div className="rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2.5 py-1.5 text-xs text-[var(--accent-text)]">
          {t("hub.compression.caveman.activeComboNotice", comboMissingCaveman.name)}
        </div>
      )}

      <div className="grid grid-cols-1 xl:grid-cols-[1.15fr_1fr] gap-2.5 items-start">
        {/* Left Column: Core Settings + Language Packs + Preserve Patterns */}
        <div className="flex flex-col gap-2.5 min-w-0">
          <section className="panel-surface p-3 space-y-3">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.caveman.coreTitle")}
            </h2>

            <div className="space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("hub.compression.caveman.roles")}
              </span>
              <div className="flex flex-wrap gap-1.5">
                {CAVEMAN_ROLES.map((role) => {
                  const active = (draft.caveman.compress_roles ?? ["user"]).includes(role);
                  return (
                    <button
                      key={role}
                      type="button"
                      onClick={() =>
                        updateDraft((prev) => ({
                          ...prev,
                          caveman: {
                            ...prev.caveman,
                            compress_roles: toggleStringListItem(
                              prev.caveman.compress_roles,
                              role,
                              1,
                            ),
                          },
                        }))
                      }
                      aria-pressed={active}
                      className={`inline-flex h-7 items-center px-2.5 text-xs font-medium ${
                        active ? "btn-soft-blue" : "btn-secondary"
                      }`}
                    >
                      {t(ROLE_LABEL_KEYS[role])}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.caveman.minMessageLength")}
                </span>
                <input
                  type="number"
                  min={0}
                  step={10}
                  value={draft.caveman.min_message_length}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      caveman: {
                        ...prev.caveman,
                        min_message_length: parseNonNegativeInt(e.target.value, 0),
                      },
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.caveman.intensity")}
                </span>
                <select
                  value={draft.caveman.intensity}
                  onChange={(e) => {
                    const nextIntensity = e.target.value as CavemanIntensity;
                    updateDraft((prev) =>
                      applyEngineIntensityChange(prev, "caveman", nextIntensity),
                    );
                  }}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  {CAVEMAN_INTENSITIES.map((lvl) => (
                    <option key={lvl} value={lvl}>
                      {t(INTENSITY_LABEL_KEYS[lvl])}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            {/* Language Packs */}
            <div className="space-y-2 border-t border-[var(--border-1)] pt-2.5">
              <h3 className="text-xs font-semibold text-[var(--text-1)]">
                {t("hub.compression.caveman.languagePacksTitle")}
              </h3>
              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={draft.caveman.auto_detect_language}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      caveman: {
                        ...prev.caveman,
                        auto_detect_language: e.target.checked,
                      },
                    }))
                  }
                />
                <span>{t("hub.compression.caveman.autoDetectLang")}</span>
              </label>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 items-end">
                <label className="space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("hub.compression.caveman.defaultLang")}
                  </span>
                  <select
                    value={draft.caveman.language}
                    onChange={(e) =>
                      updateDraft((prev) => ({
                        ...prev,
                        caveman: { ...prev.caveman, language: e.target.value },
                      }))
                    }
                    className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                  >
                    <option value="en">{localizeLanguagePackName("en", "EN", lang)}</option>
                    <option value="vi">{localizeLanguagePackName("vi", "VI", lang)}</option>
                  </select>
                </label>

                <div className="flex flex-wrap gap-2">
                  {SUPPORTED_LANGUAGE_PACKS.map((code) => {
                    const enabledPacks = draft.caveman.enabled_language_packs ?? ["en", "vi"];
                    const checked = enabledPacks.includes(code);
                    const ruleCount = packCountMap.get(code) ?? (code === "en" ? 49 : 30);
                    return (
                      <label
                        key={code}
                        className="panel-subtle inline-flex items-center gap-2 px-2.5 py-1.5 text-xs cursor-pointer"
                      >
                        <input
                          type="checkbox"
                          className="u-checkbox"
                          checked={checked}
                          onChange={() =>
                            updateDraft((prev) => ({
                              ...prev,
                              caveman: {
                                ...prev.caveman,
                                enabled_language_packs: toggleStringListItem(
                                  prev.caveman.enabled_language_packs ?? ["en", "vi"],
                                  code,
                                  1,
                                ),
                              },
                            }))
                          }
                        />
                        <span className="font-medium text-[var(--text-1)]">
                          {localizeLanguagePackName(code, code.toUpperCase(), lang)}
                        </span>
                        <StatusTag tone="neutral">
                          {t("hub.compression.caveman.ruleCount", ruleCount)}
                        </StatusTag>
                      </label>
                    );
                  })}
                </div>
              </div>
            </div>

            {/* Preserve Patterns */}
            <div className="space-y-1 border-t border-[var(--border-1)] pt-2.5">
              <label className="block space-y-1">
                <span className="block text-xs font-medium text-[var(--text-2)]">
                  {t("hub.compression.caveman.preservePatterns")}
                </span>
                <textarea
                  rows={3}
                  value={preserveText}
                  onChange={(e) => {
                    const next = e.target.value;
                    setPreserveText(next);
                    updateDraft((prev) => ({
                      ...prev,
                      caveman: {
                        ...prev.caveman,
                        preserve_patterns: parsePreservePatternsText(next),
                      },
                    }));
                  }}
                  placeholder={t("hub.compression.caveman.preservePatternsPlaceholder")}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <p className="text-[11px] text-[var(--text-3)]">
                {t("hub.compression.caveman.preservePatternsHint")}
              </p>
            </div>
          </section>

          {/* Output Mode & Anti-Slop Summary Card */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="space-y-0.5">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("hub.compression.caveman.outputSummaryTitle")}
                </h2>
                <p className="text-xs text-[var(--text-2)]">
                  {t("hub.compression.caveman.outputSummaryDesc")}
                </p>
              </div>
              <button
                type="button"
                onClick={() => onNavigateTab("settings")}
                className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium shrink-0"
              >
                <span>{t("hub.compression.caveman.editOutputStyles")}</span>
                <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
              </button>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={draft.output_styles.auto_clarity}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      output_styles: {
                        ...prev.output_styles,
                        auto_clarity: e.target.checked,
                      },
                    }))
                  }
                />
                <span>{t("hub.compression.settings.autoClarity")}</span>
              </label>

              <StatusTag tone={draft.output_styles.enabled ? "ok" : "neutral"}>
                {draft.output_styles.enabled
                  ? t("hub.compression.status.active")
                  : t("hub.compression.status.off")}
              </StatusTag>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] text-[var(--text-3)]">
                {t("hub.compression.caveman.activeStyles")}:
              </span>
              {(draft.output_styles.styles ?? []).length === 0 ? (
                <span className="text-xs text-[var(--text-3)]">
                  {t("hub.compression.caveman.noActiveStyles")}
                </span>
              ) : (
                (draft.output_styles.styles ?? []).map((sel) => {
                  const styleLabelKey = OUTPUT_STYLE_LABEL_KEYS[sel.id];
                  const styleLabel = styleLabelKey
                    ? t(styleLabelKey)
                    : (outputStyleLabelMap.get(sel.id) ?? sel.id);
                  return (
                    <StatusTag key={sel.id} tone="ink">
                      <span>{styleLabel}</span>
                      <span className="opacity-75">
                        :{t(INTENSITY_LABEL_KEYS[sel.level])}
                      </span>
                    </StatusTag>
                  );
                })
              )}
            </div>

            <pre className="m-0 max-h-40 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-2)]">
              {outputPreview || t("hub.compression.settings.previewEmpty")}
            </pre>
          </section>
        </div>

        {/* Right Column: Rule Catalog Card */}
        <section className="panel-surface p-3 space-y-2.5 min-w-0">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <button
              type="button"
              onClick={() => setCatalogOpen((prev) => !prev)}
              className="inline-flex items-center gap-1.5 text-left text-sm font-semibold text-[var(--text-1)]"
              aria-expanded={catalogOpen}
            >
              {catalogOpen ? (
                <ChevronDown className="h-4 w-4 text-[var(--text-3)]" strokeWidth={1.75} />
              ) : (
                <ChevronRight className="h-4 w-4 text-[var(--text-3)]" strokeWidth={1.75} />
              )}
              <span>{t("hub.compression.caveman.ruleCatalogTitle")}</span>
            </button>

            <div className="flex items-center gap-2">
              <StatusTag tone="neutral">
                {t(
                  "hub.compression.caveman.rulesActiveSummary",
                  activeRuleCountInLang,
                  currentLangRules.length,
                )}
              </StatusTag>
              <button
                type="button"
                onClick={() => setCatalogOpen((prev) => !prev)}
                className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
              >
                {catalogOpen
                  ? t("hub.compression.caveman.hideCatalog")
                  : t("hub.compression.caveman.showCatalog")}
              </button>
            </div>
          </div>

          <p className="text-xs text-[var(--text-2)]">
            {t("hub.compression.caveman.ruleCatalogDesc")}
          </p>

          {catalogOpen && (
            <div className="space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <div className="relative flex-1 min-w-[180px]">
                  <Search
                    className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                    strokeWidth={1.75}
                  />
                  <input
                    type="text"
                    value={ruleQuery}
                    onChange={(e) => setRuleQuery(e.target.value)}
                    placeholder={t("hub.compression.caveman.searchRules")}
                    aria-label={t("hub.compression.caveman.searchRules")}
                    className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-2.5 py-1.5 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
                  />
                </div>

                <div className="seg-track inline-flex rounded-[var(--r-md)] p-0.5">
                  {(["en", "vi"] as const).map((code) => (
                    <button
                      key={code}
                      type="button"
                      onClick={() => setCatalogLang(code)}
                      className={`h-7 rounded-[var(--r-sm)] px-2.5 font-mono text-xs tabular-nums transition-colors ${
                        catalogLang === code ? "seg-tab-active font-semibold" : "seg-tab"
                      }`}
                    >
                      {code.toUpperCase()} ({packCountMap.get(code) ?? 0})
                    </button>
                  ))}
                </div>
              </div>

              {groupedRules.length === 0 ? (
                <div className="rounded-[var(--r-md)] border border-dashed border-[var(--border-2)] p-4 text-center text-xs text-[var(--text-3)]">
                  {t("hub.compression.caveman.noMatchingRules")}
                </div>
              ) : (
                <div className="max-h-[540px] overflow-y-auto space-y-2.5 pr-1">
                  {groupedRules.map((group) => {
                    const catKey = CATEGORY_LABEL_KEYS[group.category];
                    return (
                      <div key={group.category} className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-1">
                          <span className="text-xs font-semibold text-[var(--text-1)]">
                            {catKey ? t(catKey) : group.category}
                          </span>
                          <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                            {group.rules.length}
                          </span>
                        </div>
                        <div className="space-y-1">
                          {group.rules.map((rule) => {
                            const isSkipped = skipRuleSet.has(rule.name.trim().toLowerCase());
                            const isActive = !isSkipped;
                            return (
                              <label
                                key={`${rule.language}-${rule.name}`}
                                className="panel-subtle flex items-start gap-2 px-2.5 py-2 cursor-pointer"
                              >
                                <input
                                  type="checkbox"
                                  className="u-checkbox mt-0.5 shrink-0"
                                  checked={isActive}
                                  onChange={(e) =>
                                    handleToggleSkipRule(rule.name, e.target.checked)
                                  }
                                />
                                <span className="min-w-0 flex-1">
                                  <span className="flex flex-wrap items-center gap-1.5">
                                    <code className="font-mono text-[11.5px] font-medium text-[var(--text-1)]">
                                      {rule.name}
                                    </code>
                                    <StatusTag
                                      tone={
                                        rule.min_intensity === "ultra"
                                          ? "warn"
                                          : rule.min_intensity === "full"
                                            ? "ink"
                                            : "ok"
                                      }
                                    >
                                      {rule.min_intensity in INTENSITY_LABEL_KEYS
                                        ? t(
                                            INTENSITY_LABEL_KEYS[
                                              rule.min_intensity as keyof typeof INTENSITY_LABEL_KEYS
                                            ],
                                          )
                                        : rule.min_intensity}
                                    </StatusTag>
                                  </span>
                                  {rule.description && (
                                    <span className="mt-0.5 block text-[11px] leading-snug text-[var(--text-3)]">
                                      {localizeCavemanRuleDescription(
                                        rule.name,
                                        rule.description,
                                        lang,
                                      )}
                                    </span>
                                  )}
                                </span>
                              </label>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}
        </section>
      </div>
    </form>
  );
}
