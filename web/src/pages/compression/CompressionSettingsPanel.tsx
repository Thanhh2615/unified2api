import { useEffect, useMemo, useState, type FormEvent } from "react";
import { ArrowRight, ArrowUpRight, RefreshCw, Save } from "lucide-react";
import { apiRequest } from "../../lib/api";
import { useI18n } from "../../i18n";
import { Badge } from "../../components/Badge";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  CompressionConfig,
  CompressionEngineId,
  CompressionMode,
  CompressionSettingsView,
  ContextBudgetMode,
  ContextBudgetPolicy,
  OutputStyleLevel,
  PreserveSystemPromptMode,
} from "../../types/compression";
import type { CompressionPanelCommonProps } from "./HubCompressionPage";
import {
  applyEngineIntensityChange,
  applyEngineToggle,
  buildOutputStylePreview,
  BUILTIN_COMBO_NAME_KEYS,
  CACHE_IMPACT_LABEL_KEYS,
  cacheImpactTone,
  CAVEMAN_INTENSITIES,
  cloneCompressionConfig,
  coerceEngineIntensity,
  COMPRESSION_MODE_LABEL_KEYS,
  ENGINE_DESC_KEYS,
  ENGINE_LABEL_KEYS,
  engineHasIntensity,
  FALLBACK_ENGINES,
  FALLBACK_OUTPUT_STYLES,
  formatExclusionsText,
  hasCompressionSettingsUnsavedChanges,
  INTENSITY_LABEL_KEYS,
  OUTPUT_STYLE_DESC_KEYS,
  OUTPUT_STYLE_LABEL_KEYS,
  OUTPUT_STYLE_LEVELS,
  parseClampedFloat,
  parseExclusionsText,
  parseNonNegativeInt,
  resolveEffectivePipelinePreview,
  RTK_INTENSITIES,
} from "./helpers";

const AUTO_TRIGGER_MODES: readonly CompressionMode[] = [
  "off",
  "lite",
  "standard",
  "rtk",
  "aggressive",
  "stacked",
] as const;

export function CompressionSettingsPanel({
  settingsView,
  combos,
  loading,
  onReloadAll,
  onSettingsUpdated,
  onNavigateTab,
}: CompressionPanelCommonProps) {
  const { t, lang } = useI18n();
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<CompressionConfig | null>(null);
  const [exclusionsText, setExclusionsText] = useState("");
  const [previewLang, setPreviewLang] = useState<"en" | "vi">(lang === "vi" ? "vi" : "en");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!settingsView?.config) return;
    const cloned = cloneCompressionConfig(settingsView.config);
    setDraft(cloned);
    setExclusionsText(formatExclusionsText(cloned.exclusions));
  }, [settingsView]);

  const engines = useMemo(
    () => (settingsView?.engines?.length ? settingsView.engines : FALLBACK_ENGINES),
    [settingsView?.engines],
  );
  const outputStyleCatalog = useMemo(
    () =>
      settingsView?.output_styles?.length
        ? settingsView.output_styles
        : FALLBACK_OUTPUT_STYLES,
    [settingsView?.output_styles],
  );

  const engineLabelMap = useMemo(
    () =>
      new Map(
        engines.map((e) => [
          e.id,
          ENGINE_LABEL_KEYS[e.id] ? t(ENGINE_LABEL_KEYS[e.id]) : e.label,
        ]),
      ),
    [engines, t],
  );
  const comboDisplayName = (combo: { id: string; name: string; is_builtin?: boolean }) => {
    const k = combo.is_builtin ? BUILTIN_COMBO_NAME_KEYS[combo.id] : undefined;
    return k ? t(k) : combo.name;
  };

  const hasUnsavedChanges = useMemo(
    () => hasCompressionSettingsUnsavedChanges(settingsView?.config ?? null, draft),
    [draft, settingsView?.config],
  );

  const effectivePipeline = useMemo(() => {
    if (!draft) return settingsView?.effective_pipeline ?? [];
    return resolveEffectivePipelinePreview(draft, combos, settingsView?.effective_pipeline);
  }, [combos, draft, settingsView?.effective_pipeline]);

  const activeCombo = useMemo(() => {
    const id = (draft?.active_combo_id ?? "").trim();
    if (!id) return null;
    return combos.find((c) => c.id === id) ?? null;
  }, [combos, draft?.active_combo_id]);

  const outputStyleSelectionMap = useMemo(() => {
    const map = new Map<string, OutputStyleLevel>();
    for (const sel of draft?.output_styles.styles ?? []) {
      map.set(sel.id, sel.level);
    }
    return map;
  }, [draft?.output_styles.styles]);

  const promptPreview = useMemo(
    () => buildOutputStylePreview(draft?.output_styles.styles ?? [], previewLang),
    [draft?.output_styles.styles, previewLang],
  );

  const exclusionsCount = useMemo(
    () => parseExclusionsText(exclusionsText).length,
    [exclusionsText],
  );

  const updateDraft = (updater: (prev: CompressionConfig) => CompressionConfig) => {
    setDraft((prev) => (prev ? updater(prev) : prev));
  };

  const handleToggleEngine = (engineId: CompressionEngineId, enabled: boolean) => {
    updateDraft((prev) => applyEngineToggle(prev, engineId, enabled));
  };

  const handleChangeEngineIntensity = (engineId: CompressionEngineId, rawLevel: string) => {
    updateDraft((prev) => applyEngineIntensityChange(prev, engineId, rawLevel));
  };

  const handleToggleOutputStyle = (styleId: string, checked: boolean) => {
    updateDraft((prev) => {
      const current = prev.output_styles.styles ?? [];
      const nextStyles = checked
        ? current.some((s) => s.id === styleId)
          ? current
          : [...current, { id: styleId, level: "full" as OutputStyleLevel }]
        : current.filter((s) => s.id !== styleId);
      return {
        ...prev,
        output_styles: {
          ...prev.output_styles,
          styles: nextStyles,
        },
      };
    });
  };

  const handleOutputStyleLevel = (styleId: string, level: OutputStyleLevel) => {
    updateDraft((prev) => {
      const current = prev.output_styles.styles ?? [];
      const exists = current.some((s) => s.id === styleId);
      const nextStyles = exists
        ? current.map((s) => (s.id === styleId ? { ...s, level } : s))
        : [...current, { id: styleId, level }];
      return {
        ...prev,
        output_styles: {
          ...prev.output_styles,
          styles: nextStyles,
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
        exclusions: parseExclusionsText(exclusionsText),
        cache_minutes: Math.min(60, Math.max(1, Number(draft.cache_minutes) || 5)),
        auto_trigger_tokens: Math.max(0, Number(draft.auto_trigger_tokens) || 0),
        context_budget: {
          ...draft.context_budget,
          output_reserve: Math.max(0, Number(draft.context_budget.output_reserve) || 0),
          safety_margin: Math.max(0, Number(draft.context_budget.safety_margin) || 0),
          percentage: Math.min(1, Math.max(0, Number(draft.context_budget.percentage) || 0.75)),
          absolute_budget: Math.max(0, Number(draft.context_budget.absolute_budget) || 0),
        },
        guardrails: {
          ...draft.guardrails,
          fidelity_gate: {
            ...draft.guardrails.fidelity_gate,
            min_preserved_ratio: Math.min(
              1,
              Math.max(0, Number(draft.guardrails.fidelity_gate.min_preserved_ratio) || 0.95),
            ),
            min_json_key_ratio: Math.min(
              1,
              Math.max(0, Number(draft.guardrails.fidelity_gate.min_json_key_ratio) || 0.9),
            ),
          },
          circuit_breaker: {
            ...draft.guardrails.circuit_breaker,
            failure_threshold: Math.max(
              1,
              Number(draft.guardrails.circuit_breaker.failure_threshold) || 3,
            ),
            cooldown_sec: Math.max(1, Number(draft.guardrails.circuit_breaker.cooldown_sec) || 30),
          },
        },
      };
      const res = await apiRequest<CompressionSettingsView>("/api/hub/compression/settings", {
        method: "PUT",
        body: JSON.stringify(payload),
      });
      onSettingsUpdated(res);
      pushToast(t("hub.compression.settings.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleReload = async () => {
    const ok = await onReloadAll();
    if (ok) {
      pushToast(t("hub.compression.settings.reloaded"), "ok");
    }
  };

  if (!draft) {
    return (
      <div className="panel-surface p-6 text-center text-xs text-[var(--text-3)]">
        {loading ? t("common.loading") : t("common.noData")}
      </div>
    );
  }

  return (
    <form onSubmit={handleSave} className="flex flex-col gap-2.5 pb-4">
      {/* Master Switch & Action Bar */}
      <section className="panel-surface p-3 flex flex-wrap items-center justify-between gap-3">
        <label className="flex items-start gap-2.5 cursor-pointer min-w-0 flex-1">
          <input
            type="checkbox"
            className="u-checkbox mt-0.5 shrink-0"
            checked={draft.enabled}
            onChange={(e) =>
              updateDraft((prev) => ({ ...prev, enabled: e.target.checked }))
            }
          />
          <span className="min-w-0 space-y-0.5">
            <span className="block text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.settings.masterEnabled")}
            </span>
            <span className="block text-xs text-[var(--text-2)]">
              {t("hub.compression.settings.masterHint")}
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
            onClick={() => void handleReload()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              strokeWidth={1.75}
            />
            <span>{t("common.reload")}</span>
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

      {/* Effective Pipeline Preview Strip */}
      <section className="panel-surface p-3 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.settings.pipelinePreview")}
            </h2>
            <StatusTag tone={draft.enabled ? "ok" : "neutral"}>
              {draft.enabled
                ? t("hub.compression.status.active")
                : t("hub.compression.status.off")}
            </StatusTag>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <label className="inline-flex items-center gap-1.5 text-xs text-[var(--text-2)]">
              <span>{t("hub.compression.settings.pipelineSource")}</span>
              <select
                value={draft.active_combo_id ?? ""}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    active_combo_id: e.target.value,
                  }))
                }
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="">
                  {t("hub.compression.settings.pipelineSourceCustom")}
                </option>
                {combos.map((combo) => (
                  <option key={combo.id} value={combo.id}>
                    {t("hub.compression.settings.pipelineSourceCombo", comboDisplayName(combo))}
                  </option>
                ))}
              </select>
            </label>
            <button
              type="button"
              onClick={() => onNavigateTab("combos")}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
            >
              <span>{t("hub.compression.settings.manageCombos")}</span>
              <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
            </button>
          </div>
        </div>

        <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
          {effectivePipeline.length === 0 ? (
            <span className="text-xs text-[var(--text-3)]">
              {t("hub.compression.settings.pipelineEmpty")}
            </span>
          ) : (
            <div className="flex flex-wrap items-center gap-1.5">
              {effectivePipeline.map((step, index) => (
                <div
                  key={`${step.engine}-${index}`}
                  className="inline-flex items-center gap-1.5"
                >
                  <StatusTag tone={draft.enabled ? "ink" : "neutral"}>
                    <span className="font-mono tabular-nums">{index + 1}.</span>
                    <span>{engineLabelMap.get(step.engine) ?? step.engine}</span>
                    {step.intensity && (
                      <span className="opacity-80">
                        :
                        {step.intensity in INTENSITY_LABEL_KEYS
                          ? t(
                              INTENSITY_LABEL_KEYS[
                                step.intensity as keyof typeof INTENSITY_LABEL_KEYS
                              ],
                            )
                          : step.intensity}
                      </span>
                    )}
                  </StatusTag>
                  {index < effectivePipeline.length - 1 && (
                    <ArrowRight
                      className="h-3 w-3 text-[var(--text-3)] shrink-0"
                      strokeWidth={1.75}
                    />
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </section>

      <div className="grid grid-cols-1 xl:grid-cols-[1.35fr_1fr] gap-2.5 items-start">
        {/* Left Column: Engine Matrix + Output Styles */}
        <div className="flex flex-col gap-2.5 min-w-0">
          {/* Engine Matrix */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="space-y-0.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.settings.engineMatrix")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">
                {t("hub.compression.settings.engineMatrixDesc")}
              </p>
            </div>

            {activeCombo && (
              <div className="rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2.5 py-1.5 text-xs text-[var(--accent-text)]">
                {t("hub.compression.settings.engineActiveComboNote", comboDisplayName(activeCombo))}
              </div>
            )}

            <div className="overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                  <tr className="border-b border-[var(--border-1)]">
                    <th className="px-2.5 py-2">{t("hub.compression.settings.colEngine")}</th>
                    <th className="px-2.5 py-2">{t("hub.compression.settings.colIntensity")}</th>
                    <th className="px-2.5 py-2">{t("hub.compression.settings.colFidelity")}</th>
                    <th className="px-2.5 py-2">{t("hub.compression.settings.colCacheImpact")}</th>
                    <th className="px-2.5 py-2 text-right">
                      {t("hub.compression.settings.colConfig")}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {engines.map((engine) => {
                    const toggle = draft.engines?.[engine.id];
                    const checked = Boolean(toggle?.enabled);
                    const hasLevel = engineHasIntensity(engine.id);
                    const levelOptions =
                      engine.id === "rtk"
                        ? RTK_INTENSITIES
                        : engine.id === "caveman"
                          ? CAVEMAN_INTENSITIES
                          : [];
                    const currentLevel = coerceEngineIntensity(engine.id, toggle?.level);
                    return (
                      <tr
                        key={engine.id}
                        className="hover:bg-[var(--surface-2)]/60 transition-colors"
                      >
                        <td className="px-2.5 py-2 align-top">
                          <label className="flex items-start gap-2 cursor-pointer">
                            <input
                              type="checkbox"
                              className="u-checkbox mt-0.5 shrink-0"
                              checked={checked}
                              onChange={(e) =>
                                handleToggleEngine(engine.id, e.target.checked)
                              }
                            />
                            <span className="min-w-0">
                              <span className="flex flex-wrap items-center gap-1.5">
                                <span className="font-medium text-[var(--text-1)]">
                                  {engineLabelMap.get(engine.id) ?? engine.label}
                                </span>
                                <code className="font-mono text-[10.5px] text-[var(--text-3)]">
                                  {engine.id}
                                </code>
                              </span>
                              <span className="mt-0.5 block text-[11px] leading-snug text-[var(--text-3)]">
                                {ENGINE_DESC_KEYS[engine.id]
                                  ? t(ENGINE_DESC_KEYS[engine.id])
                                  : engine.description}
                              </span>
                            </span>
                          </label>
                        </td>
                        <td className="px-2.5 py-2 align-middle whitespace-nowrap">
                          {hasLevel ? (
                            <select
                              aria-label={`${engine.label} ${t("hub.compression.settings.colIntensity")}`}
                              value={currentLevel}
                              onChange={(e) =>
                                handleChangeEngineIntensity(engine.id, e.target.value)
                              }
                              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                            >
                              {levelOptions.map((lvl) => (
                                <option key={lvl} value={lvl}>
                                  {t(INTENSITY_LABEL_KEYS[lvl])}
                                </option>
                              ))}
                            </select>
                          ) : (
                            <span className="text-[var(--text-3)]">—</span>
                          )}
                        </td>
                        <td className="px-2.5 py-2 align-middle whitespace-nowrap">
                          <StatusTag tone={engine.lossy ? "warn" : "ok"}>
                            {engine.lossy
                              ? t("hub.compression.settings.lossy")
                              : t("hub.compression.settings.lossless")}
                          </StatusTag>
                        </td>
                        <td className="px-2.5 py-2 align-middle whitespace-nowrap">
                          <StatusTag tone={cacheImpactTone(engine.cache_impact)}>
                            {t(CACHE_IMPACT_LABEL_KEYS[engine.cache_impact])}
                          </StatusTag>
                        </td>
                        <td className="px-2.5 py-2 align-middle text-right whitespace-nowrap">
                          {engine.id === "caveman" && (
                            <button
                              type="button"
                              onClick={() => onNavigateTab("caveman")}
                              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium"
                            >
                              <span>{t("hub.compression.settings.configureCaveman")}</span>
                              <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
                            </button>
                          )}
                          {engine.id === "rtk" && (
                            <button
                              type="button"
                              onClick={() => onNavigateTab("rtk")}
                              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium"
                            >
                              <span>{t("hub.compression.settings.configureRtk")}</span>
                              <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
                            </button>
                          )}
                          {engine.id !== "caveman" && engine.id !== "rtk" && (
                            <span className="text-[var(--text-3)]">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </section>

          {/* Output Styles (Caveman Output + Anti-Slop) */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="space-y-0.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.settings.outputStyles")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">
                {t("hub.compression.settings.outputStylesDesc")}
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-4">
              <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={draft.output_styles.enabled}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      output_styles: { ...prev.output_styles, enabled: e.target.checked },
                    }))
                  }
                />
                <span>{t("hub.compression.settings.outputStylesEnabled")}</span>
              </label>

              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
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
            </div>
            <p className="text-[11px] text-[var(--text-3)]">
              {t("hub.compression.settings.autoClarityHint")}
            </p>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              {outputStyleCatalog.map((style) => {
                const selectedLevel = outputStyleSelectionMap.get(style.id);
                const checked = selectedLevel !== undefined;
                const styleLabelKey = OUTPUT_STYLE_LABEL_KEYS[style.id];
                const styleDescKey = OUTPUT_STYLE_DESC_KEYS[style.id];
                const styleLabel = styleLabelKey ? t(styleLabelKey) : style.label;
                const styleDesc = styleDescKey ? t(styleDescKey) : style.description;
                return (
                  <div
                    key={style.id}
                    className="panel-subtle p-2.5 flex flex-col justify-between gap-2"
                  >
                    <label className="flex items-start gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        className="u-checkbox mt-0.5 shrink-0"
                        checked={checked}
                        onChange={(e) =>
                          handleToggleOutputStyle(style.id, e.target.checked)
                        }
                      />
                      <span className="min-w-0">
                        <span className="flex flex-wrap items-center gap-1.5">
                          <span className="text-xs font-medium text-[var(--text-1)]">
                            {styleLabel}
                          </span>
                          <code className="font-mono text-[10px] text-[var(--text-3)]">
                            {style.id}
                          </code>
                        </span>
                        <span className="mt-0.5 block text-[11px] leading-snug text-[var(--text-3)]">
                          {styleDesc}
                        </span>
                      </span>
                    </label>
                    <div className="flex items-center justify-end">
                      <select
                        aria-label={t("hub.compression.settings.styleLevelAria", styleLabel)}
                        disabled={!checked}
                        value={selectedLevel ?? "full"}
                        onChange={(e) =>
                          handleOutputStyleLevel(
                            style.id,
                            e.target.value as OutputStyleLevel,
                          )
                        }
                        className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                      >
                        {OUTPUT_STYLE_LEVELS.map((lvl) => (
                          <option key={lvl} value={lvl}>
                            {t(INTENSITY_LABEL_KEYS[lvl])}
                          </option>
                        ))}
                      </select>
                    </div>
                  </div>
                );
              })}
            </div>

            <div className="space-y-1.5 pt-1 border-t border-[var(--border-1)]">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--text-2)]">
                  {t("hub.compression.settings.previewPrompt")}
                </span>
                <div className="seg-track inline-flex rounded-[var(--r-md)] p-0.5">
                  {(["en", "vi"] as const).map((code) => (
                    <button
                      key={code}
                      type="button"
                      onClick={() => setPreviewLang(code)}
                      className={`h-6 rounded-[var(--r-sm)] px-2 font-mono text-[11px] transition-colors ${
                        previewLang === code ? "seg-tab-active font-semibold" : "seg-tab"
                      }`}
                    >
                      {code.toUpperCase()}
                    </button>
                  ))}
                </div>
              </div>
              <pre className="m-0 max-h-48 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-2)]">
                {promptPreview || t("hub.compression.settings.previewEmpty")}
              </pre>
            </div>
          </section>
        </div>

        {/* Right Column: Guardrails + Adaptive Budget + Exclusions */}
        <div className="flex flex-col gap-2.5 min-w-0">
          {/* Cache Protection & Guardrails */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="space-y-0.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.settings.guardrailsTitle")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">
                {t("hub.compression.settings.guardrailsDesc")}
              </p>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.preserveSystemMode")}
                </span>
                <select
                  value={draft.preserve_system_prompt_mode}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      preserve_system_prompt_mode: e.target
                        .value as PreserveSystemPromptMode,
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="always">
                    {t("hub.compression.settings.preserveSystem.always")}
                  </option>
                  <option value="whenNoCache">
                    {t("hub.compression.settings.preserveSystem.whenNoCache")}
                  </option>
                  <option value="never">
                    {t("hub.compression.settings.preserveSystem.never")}
                  </option>
                </select>
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.cacheMinutes")}
                </span>
                <input
                  type="number"
                  min={1}
                  max={60}
                  value={draft.cache_minutes}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      cache_minutes: Math.min(
                        60,
                        Math.max(1, parseNonNegativeInt(e.target.value, 5)),
                      ),
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>

            <div className="space-y-2 pt-1 border-t border-[var(--border-1)]">
              <label className="flex items-start gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox mt-0.5 shrink-0"
                  checked={draft.guardrails.live_zone.enabled}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      guardrails: {
                        ...prev.guardrails,
                        live_zone: { enabled: e.target.checked },
                      },
                    }))
                  }
                />
                <span className="min-w-0">
                  <span className="block text-xs font-medium text-[var(--text-1)]">
                    {t("hub.compression.settings.liveZone")}
                  </span>
                  <span className="block text-[11px] text-[var(--text-3)]">
                    {t("hub.compression.settings.liveZoneHint")}
                  </span>
                </span>
              </label>

              <label className="flex items-start gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox mt-0.5 shrink-0"
                  checked={draft.guardrails.risk_gate.enabled}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      guardrails: {
                        ...prev.guardrails,
                        risk_gate: { enabled: e.target.checked },
                      },
                    }))
                  }
                />
                <span className="min-w-0">
                  <span className="block text-xs font-medium text-[var(--text-1)]">
                    {t("hub.compression.settings.riskGate")}
                  </span>
                  <span className="block text-[11px] text-[var(--text-3)]">
                    {t("hub.compression.settings.riskGateHint")}
                  </span>
                </span>
              </label>

              <div className="panel-subtle p-2.5 space-y-2">
                <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={draft.guardrails.fidelity_gate.enabled}
                    onChange={(e) =>
                      updateDraft((prev) => ({
                        ...prev,
                        guardrails: {
                          ...prev.guardrails,
                          fidelity_gate: {
                            ...prev.guardrails.fidelity_gate,
                            enabled: e.target.checked,
                          },
                        },
                      }))
                    }
                  />
                  <span>{t("hub.compression.settings.fidelityGate")}</span>
                </label>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                  <label className="space-y-1">
                    <span className="block text-[11px] text-[var(--text-2)]">
                      {t("hub.compression.settings.minPreservedRatio")}
                    </span>
                    <input
                      type="number"
                      min={0}
                      max={1}
                      step={0.01}
                      disabled={!draft.guardrails.fidelity_gate.enabled}
                      value={draft.guardrails.fidelity_gate.min_preserved_ratio}
                      onChange={(e) =>
                        updateDraft((prev) => ({
                          ...prev,
                          guardrails: {
                            ...prev.guardrails,
                            fidelity_gate: {
                              ...prev.guardrails.fidelity_gate,
                              min_preserved_ratio: parseClampedFloat(
                                e.target.value,
                                0,
                                1,
                                prev.guardrails.fidelity_gate.min_preserved_ratio,
                              ),
                            },
                          },
                        }))
                      }
                      className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                    />
                  </label>

                  <label className="space-y-1">
                    <span className="block text-[11px] text-[var(--text-2)]">
                      {t("hub.compression.settings.minJsonKeyRatio")}
                    </span>
                    <input
                      type="number"
                      min={0}
                      max={1}
                      step={0.01}
                      disabled={!draft.guardrails.fidelity_gate.enabled}
                      value={draft.guardrails.fidelity_gate.min_json_key_ratio}
                      onChange={(e) =>
                        updateDraft((prev) => ({
                          ...prev,
                          guardrails: {
                            ...prev.guardrails,
                            fidelity_gate: {
                              ...prev.guardrails.fidelity_gate,
                              min_json_key_ratio: parseClampedFloat(
                                e.target.value,
                                0,
                                1,
                                prev.guardrails.fidelity_gate.min_json_key_ratio,
                              ),
                            },
                          },
                        }))
                      }
                      className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                    />
                  </label>
                </div>
              </div>

              <div className="panel-subtle p-2.5 space-y-2">
                <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={draft.guardrails.circuit_breaker.enabled}
                    onChange={(e) =>
                      updateDraft((prev) => ({
                        ...prev,
                        guardrails: {
                          ...prev.guardrails,
                          circuit_breaker: {
                            ...prev.guardrails.circuit_breaker,
                            enabled: e.target.checked,
                          },
                        },
                      }))
                    }
                  />
                  <span>{t("hub.compression.settings.circuitBreaker")}</span>
                </label>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                  <label className="space-y-1">
                    <span className="block text-[11px] text-[var(--text-2)]">
                      {t("hub.compression.settings.failureThreshold")}
                    </span>
                    <input
                      type="number"
                      min={1}
                      max={100}
                      disabled={!draft.guardrails.circuit_breaker.enabled}
                      value={draft.guardrails.circuit_breaker.failure_threshold}
                      onChange={(e) =>
                        updateDraft((prev) => ({
                          ...prev,
                          guardrails: {
                            ...prev.guardrails,
                            circuit_breaker: {
                              ...prev.guardrails.circuit_breaker,
                              failure_threshold: Math.max(
                                1,
                                parseNonNegativeInt(e.target.value, 3),
                              ),
                            },
                          },
                        }))
                      }
                      className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                    />
                  </label>

                  <label className="space-y-1">
                    <span className="block text-[11px] text-[var(--text-2)]">
                      {t("hub.compression.settings.cooldownSec")}
                    </span>
                    <input
                      type="number"
                      min={1}
                      max={3600}
                      disabled={!draft.guardrails.circuit_breaker.enabled}
                      value={draft.guardrails.circuit_breaker.cooldown_sec}
                      onChange={(e) =>
                        updateDraft((prev) => ({
                          ...prev,
                          guardrails: {
                            ...prev.guardrails,
                            circuit_breaker: {
                              ...prev.guardrails.circuit_breaker,
                              cooldown_sec: Math.max(
                                1,
                                parseNonNegativeInt(e.target.value, 30),
                              ),
                            },
                          },
                        }))
                      }
                      className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                    />
                  </label>
                </div>
              </div>

              <label className="flex items-start gap-2 cursor-pointer pt-1">
                <input
                  type="checkbox"
                  className="u-checkbox mt-0.5 shrink-0"
                  checked={draft.allow_request_header_override}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      allow_request_header_override: e.target.checked,
                    }))
                  }
                />
                <span className="min-w-0">
                  <span className="block text-xs font-medium text-[var(--text-1)]">
                    {t("hub.compression.settings.allowHeaderOverride")}
                  </span>
                  <span className="block text-[11px] text-[var(--text-3)]">
                    {t("hub.compression.settings.allowHeaderOverrideHint")}
                  </span>
                </span>
              </label>
            </div>
          </section>

          {/* Adaptive Context Budget & Auto-Trigger */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="space-y-0.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.settings.budgetTitle")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">
                {t("hub.compression.settings.budgetDesc")}
              </p>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.autoTriggerTokens")}
                </span>
                <input
                  type="number"
                  min={0}
                  step={512}
                  value={draft.auto_trigger_tokens}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      auto_trigger_tokens: parseNonNegativeInt(e.target.value, 0),
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
                <span className="block text-[11px] text-[var(--text-3)]">
                  {t("hub.compression.settings.autoTriggerTokensHint")}
                </span>
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.autoTriggerMode")}
                </span>
                <select
                  value={draft.auto_trigger_mode}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      auto_trigger_mode: e.target.value as CompressionMode,
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  {AUTO_TRIGGER_MODES.map((m) => (
                    <option key={m} value={m}>
                      {t(COMPRESSION_MODE_LABEL_KEYS[m])}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 pt-1 border-t border-[var(--border-1)]">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.budgetMode")}
                </span>
                <select
                  value={draft.context_budget.mode}
                  onChange={(e) => {
                    const nextMode = e.target.value as ContextBudgetMode;
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        mode: nextMode,
                        absolute_budget:
                          nextMode !== "off" &&
                          prev.context_budget.policy === "absolute" &&
                          prev.context_budget.absolute_budget < 1024
                            ? 32768
                            : prev.context_budget.absolute_budget,
                      },
                    }));
                  }}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="off">{t("hub.compression.settings.budgetMode.off")}</option>
                  <option value="floor">
                    {t("hub.compression.settings.budgetMode.floor")}
                  </option>
                  <option value="replace-autotrigger">
                    {t("hub.compression.settings.budgetMode.replace")}
                  </option>
                </select>
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.budgetPolicy")}
                </span>
                <select
                  value={draft.context_budget.policy}
                  onChange={(e) => {
                    const nextPolicy = e.target.value as ContextBudgetPolicy;
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        policy: nextPolicy,
                        absolute_budget:
                          nextPolicy === "absolute" && prev.context_budget.absolute_budget < 1024
                            ? 32768
                            : prev.context_budget.absolute_budget,
                      },
                    }));
                  }}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="reserve-output">
                    {t("hub.compression.settings.budgetPolicy.reserveOutput")}
                  </option>
                  <option value="percentage">
                    {t("hub.compression.settings.budgetPolicy.percentage")}
                  </option>
                  <option value="absolute">
                    {t("hub.compression.settings.budgetPolicy.absolute")}
                  </option>
                </select>
              </label>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.outputReserve")}
                </span>
                <input
                  type="number"
                  min={0}
                  step={256}
                  value={draft.context_budget.output_reserve}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        output_reserve: parseNonNegativeInt(e.target.value, 0),
                      },
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.safetyMargin")}
                </span>
                <input
                  type="number"
                  min={0}
                  step={256}
                  value={draft.context_budget.safety_margin}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        safety_margin: parseNonNegativeInt(e.target.value, 0),
                      },
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.budgetPercentage")}
                </span>
                <input
                  type="number"
                  min={0}
                  max={1}
                  step={0.05}
                  value={draft.context_budget.percentage}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        percentage: parseClampedFloat(
                          e.target.value,
                          0,
                          1,
                          prev.context_budget.percentage,
                        ),
                      },
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.settings.absoluteBudget")}
                </span>
                <input
                  type="number"
                  min={0}
                  step={1024}
                  value={draft.context_budget.absolute_budget}
                  onChange={(e) =>
                    updateDraft((prev) => ({
                      ...prev,
                      context_budget: {
                        ...prev.context_budget,
                        absolute_budget: parseNonNegativeInt(e.target.value, 0),
                      },
                    }))
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>
          </section>

          {/* Exclusions */}
          <section className="panel-surface p-3 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.settings.exclusionsTitle")}
              </h2>
              <StatusTag tone="neutral">
                {t("hub.compression.settings.exclusionsCount", exclusionsCount)}
              </StatusTag>
            </div>
            <p className="text-xs text-[var(--text-2)]">
              {t("hub.compression.settings.exclusionsDesc")}
            </p>
            <textarea
              rows={4}
              value={exclusionsText}
              onChange={(e) => {
                const next = e.target.value;
                setExclusionsText(next);
                updateDraft((prev) => ({
                  ...prev,
                  exclusions: parseExclusionsText(next),
                }));
              }}
              placeholder={t("hub.compression.settings.exclusionsPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-2 font-mono text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
            />
          </section>
        </div>
      </div>
    </form>
  );
}
