import { useMemo, useState, type FormEvent } from "react";
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  Check,
  Pencil,
  Plus,
  RefreshCw,
  Save,
  Trash2,
  X,
} from "lucide-react";
import { apiRequest } from "../../lib/api";
import { useI18n } from "../../i18n";
import { ConfirmModal } from "../../components/ConfirmModal";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  CompressionCombo,
  CompressionComboActivateResponse,
  CompressionComboInput,
  CompressionComboMutationResponse,
  CompressionEngineId,
  OutputStyleLevel,
  OutputStylesConfig,
  PipelineStep,
} from "../../types/compression";
import type { CompressionPanelCommonProps } from "./HubCompressionPage";
import {
  addPipelineStep,
  BUILTIN_COMBO_DESC_KEYS,
  BUILTIN_COMBO_NAME_KEYS,
  CAVEMAN_INTENSITIES,
  coerceEngineIntensity,
  ENGINE_LABEL_KEYS,
  engineHasIntensity,
  FALLBACK_ENGINES,
  FALLBACK_OUTPUT_STYLES,
  getComboCardStatus,
  INTENSITY_LABEL_KEYS,
  OUTPUT_STYLE_LABEL_KEYS,
  OUTPUT_STYLE_LEVELS,
  removePipelineStep,
  reorderPipelineSteps,
  RTK_INTENSITIES,
  SUPPORTED_LANGUAGE_PACKS,
  updatePipelineStepIntensity,
} from "./helpers";

interface ComboEditorDraft {
  editingId: string | null;
  name: string;
  description: string;
  pipeline: PipelineStep[];
  language_packs: string[];
  output_styles: OutputStylesConfig;
}

function createEmptyComboDraft(): ComboEditorDraft {
  return {
    editingId: null,
    name: "",
    description: "",
    pipeline: [{ engine: "session-dedup" }, { engine: "lite" }],
    language_packs: ["en", "vi"],
    output_styles: {
      enabled: false,
      auto_clarity: true,
      styles: [],
    },
  };
}

function comboToDraft(combo: CompressionCombo): ComboEditorDraft {
  return {
    editingId: combo.id,
    name: combo.name,
    description: combo.description ?? "",
    pipeline:
      combo.pipeline.length > 0
        ? combo.pipeline.map((step) => ({
            engine: step.engine,
            ...(step.intensity ? { intensity: step.intensity } : {}),
          }))
        : [{ engine: "lite" }],
    language_packs:
      combo.language_packs && combo.language_packs.length > 0
        ? [...combo.language_packs]
        : ["en", "vi"],
    output_styles: {
      enabled: Boolean(combo.output_styles?.enabled),
      auto_clarity: combo.output_styles?.auto_clarity ?? true,
      styles: (combo.output_styles?.styles ?? []).map((s) => ({
        id: s.id,
        level: s.level,
      })),
    },
  };
}

export function CompressionCombosPanel({
  settingsView,
  combos,
  activeComboId,
  loading,
  onReloadAll,
  onSettingsUpdated,
}: CompressionPanelCommonProps) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<ComboEditorDraft>(createEmptyComboDraft);
  const [stepEngineToAdd, setStepEngineToAdd] = useState<CompressionEngineId>("rtk");
  const [saving, setSaving] = useState(false);
  const [busyComboId, setBusyComboId] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<CompressionCombo | null>(null);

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
  const comboDisplayName = (combo: CompressionCombo) => {
    const k = combo.is_builtin ? BUILTIN_COMBO_NAME_KEYS[combo.id] : undefined;
    return k ? t(k) : combo.name;
  };

  const selectedStyleMap = useMemo(() => {
    const map = new Map<string, OutputStyleLevel>();
    for (const sel of draft.output_styles.styles ?? []) {
      map.set(sel.id, sel.level);
    }
    return map;
  }, [draft.output_styles.styles]);

  const handleToggleLanguagePack = (langCode: string, checked: boolean) => {
    setDraft((prev) => {
      const next = checked
        ? Array.from(new Set([...prev.language_packs, langCode]))
        : prev.language_packs.filter((code) => code !== langCode);
      return {
        ...prev,
        language_packs: next.length > 0 ? next : [langCode],
      };
    });
  };

  const handleToggleStyle = (styleId: string, checked: boolean) => {
    setDraft((prev) => {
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

  const handleStyleLevel = (styleId: string, level: OutputStyleLevel) => {
    setDraft((prev) => {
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

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedName = draft.name.trim();
    if (!trimmedName) {
      pushToast(t("hub.compression.combos.nameRequired"), "bad");
      return;
    }
    if (draft.pipeline.length === 0) {
      pushToast(t("hub.compression.combos.minStepHint"), "bad");
      return;
    }

    const payload: CompressionComboInput = {
      name: trimmedName,
      description: draft.description.trim(),
      pipeline: draft.pipeline.map((step) => {
        const coerced = coerceEngineIntensity(step.engine, step.intensity);
        return coerced ? { engine: step.engine, intensity: coerced } : { engine: step.engine };
      }),
      language_packs: draft.language_packs,
      output_styles: {
        enabled: draft.output_styles.enabled,
        auto_clarity: draft.output_styles.auto_clarity,
        styles: draft.output_styles.styles ?? [],
      },
    };

    setSaving(true);
    try {
      if (draft.editingId) {
        await apiRequest<CompressionComboMutationResponse>(
          `/api/hub/compression/combos/${encodeURIComponent(draft.editingId)}`,
          {
            method: "PUT",
            body: JSON.stringify(payload),
          },
        );
        pushToast(t("hub.compression.combos.updated"), "ok");
      } else {
        await apiRequest<CompressionComboMutationResponse>(
          "/api/hub/compression/combos",
          {
            method: "POST",
            body: JSON.stringify(payload),
          },
        );
        pushToast(t("hub.compression.combos.created"), "ok");
      }
      setDraft(createEmptyComboDraft());
      await onReloadAll();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleActivate = async (combo: CompressionCombo) => {
    setBusyComboId(combo.id);
    try {
      const res = await apiRequest<CompressionComboActivateResponse>(
        `/api/hub/compression/combos/${encodeURIComponent(combo.id)}/activate`,
        {
          method: "POST",
          body: "{}",
        },
      );
      if (res.settings) {
        onSettingsUpdated(res.settings);
      }
      await onReloadAll();
      pushToast(t("hub.compression.combos.activated", combo.name), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyComboId("");
    }
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    setBusyComboId(deleteTarget.id);
    try {
      await apiRequest<{ deleted: boolean }>(
        `/api/hub/compression/combos/${encodeURIComponent(deleteTarget.id)}`,
        { method: "DELETE" },
      );
      if (draft.editingId === deleteTarget.id) {
        setDraft(createEmptyComboDraft());
      }
      setDeleteTarget(null);
      pushToast(t("hub.compression.combos.deleted"), "ok");
      await onReloadAll();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyComboId("");
    }
  };

  return (
    <div className="grid grid-cols-1 xl:grid-cols-[1.2fr_1fr] gap-2.5 items-start pb-4">
      {/* Left Column: Combo Catalog */}
      <section className="flex flex-col gap-2.5 min-w-0">
        <div className="panel-surface p-3 flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 space-y-0.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.combos.title")}
            </h2>
            <p className="text-xs text-[var(--text-2)]">
              {t("hub.compression.combos.subtitle")}
            </p>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              disabled={loading}
              onClick={() => void onReloadAll()}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{t("common.refresh")}</span>
            </button>
            <button
              type="button"
              onClick={() => setDraft(createEmptyComboDraft())}
              className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.compression.combos.newCombo")}</span>
            </button>
          </div>
        </div>

        {combos.length === 0 ? (
          <div className="panel-surface p-6 text-center text-xs text-[var(--text-3)]">
            {loading ? t("common.loading") : t("hub.compression.combos.empty")}
          </div>
        ) : (
          <div className="flex flex-col gap-2">
            {combos.map((combo) => {
              const { isActiveDefault, isProtected } = getComboCardStatus(combo, activeComboId);
              const isBusy = busyComboId === combo.id;
              const isEditingThis = draft.editingId === combo.id;
              const styleCount = combo.output_styles?.enabled
                ? (combo.output_styles.styles ?? []).length
                : 0;

              return (
                <article
                  key={combo.id}
                  className={`panel-surface p-3 space-y-2.5 ${
                    isEditingThis ? "border-[var(--accent-border)]" : ""
                  }`}
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <h3 className="text-sm font-semibold text-[var(--text-1)]">
                          {comboDisplayName(combo)}
                        </h3>
                        <code className="font-mono text-[11px] text-[var(--text-3)]">
                          {combo.id}
                        </code>
                        {isActiveDefault && (
                          <StatusTag tone="ok">
                            {t("hub.compression.combos.activeDefault")}
                          </StatusTag>
                        )}
                        <StatusTag tone="neutral">
                          {combo.is_builtin
                            ? t("hub.compression.combos.builtin")
                            : t("hub.compression.combos.custom")}
                        </StatusTag>
                      </div>
                      {(() => {
                        const builtinDescKey = combo.is_builtin
                          ? BUILTIN_COMBO_DESC_KEYS[combo.id]
                          : undefined;
                        const desc = builtinDescKey ? t(builtinDescKey) : combo.description;
                        return desc ? (
                          <p className="text-xs text-[var(--text-2)] leading-relaxed">
                            {desc}
                          </p>
                        ) : null;
                      })()}
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                      <button
                        type="button"
                        disabled={isActiveDefault || isBusy}
                        onClick={() => void handleActivate(combo)}
                        className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                      >
                        <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
                        <span>{t("hub.compression.combos.setDefault")}</span>
                      </button>
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => setDraft(comboToDraft(combo))}
                        className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                      >
                        <Pencil className="h-3 w-3" strokeWidth={1.75} />
                        <span>{t("common.edit")}</span>
                      </button>
                      <button
                        type="button"
                        disabled={isProtected || isBusy}
                        title={
                          isProtected
                            ? t("hub.compression.combos.protectedHint")
                            : t("common.delete")
                        }
                        aria-label={t("common.delete")}
                        onClick={() => setDeleteTarget(combo)}
                        className="btn-danger inline-flex h-7 w-7 items-center justify-center disabled:opacity-45"
                      >
                        <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                      </button>
                    </div>
                  </div>

                  {/* Ordered pipeline chain */}
                  <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-2 flex flex-wrap items-center gap-1.5">
                    {combo.pipeline.map((step, idx) => (
                      <div
                        key={`${combo.id}-${step.engine}-${idx}`}
                        className="inline-flex items-center gap-1.5"
                      >
                        <StatusTag tone="ink">
                          <span className="font-mono tabular-nums">{idx + 1}.</span>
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
                        {idx < combo.pipeline.length - 1 && (
                          <ArrowRight
                            className="h-3 w-3 text-[var(--text-3)] shrink-0"
                            strokeWidth={1.75}
                          />
                        )}
                      </div>
                    ))}
                  </div>

                  <div className="flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-3)]">
                    <div className="inline-flex items-center gap-1">
                      {(combo.language_packs ?? ["en", "vi"]).map((code) => (
                        <StatusTag key={code} tone="neutral">
                          {code.toUpperCase()}
                        </StatusTag>
                      ))}
                    </div>
                    {styleCount > 0 && (
                      <StatusTag tone="warn">
                        {t("hub.compression.combos.stylesCount", styleCount)}
                      </StatusTag>
                    )}
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {/* Right Column: Create / Edit Combo Form */}
      <form onSubmit={handleSubmit} className="panel-surface p-3 space-y-3 min-w-0">
        <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
          <div className="flex flex-wrap items-center gap-1.5 min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {draft.editingId
                ? t("hub.compression.combos.editCombo")
                : t("hub.compression.combos.newCombo")}
            </h2>
            {draft.editingId && (
              <code className="font-mono text-[11px] text-[var(--text-3)]">
                {draft.editingId}
              </code>
            )}
          </div>
          {draft.editingId && (
            <button
              type="button"
              onClick={() => setDraft(createEmptyComboDraft())}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs"
            >
              <X className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("common.cancel")}</span>
            </button>
          )}
        </div>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("hub.compression.combos.name")}
          </span>
          <input
            type="text"
            required
            maxLength={120}
            value={draft.name}
            onChange={(e) => setDraft((prev) => ({ ...prev, name: e.target.value }))}
            placeholder={t("hub.compression.combos.namePlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("hub.compression.combos.description")}
          </span>
          <textarea
            rows={2}
            value={draft.description}
            onChange={(e) =>
              setDraft((prev) => ({ ...prev, description: e.target.value }))
            }
            placeholder={t("hub.compression.combos.descriptionPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>

        {/* Pipeline Step Editor */}
        <div className="space-y-2 border-t border-[var(--border-1)] pt-2.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-1)]">
              {t("hub.compression.combos.pipelineSteps")}
            </span>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              {draft.pipeline.length}
            </span>
          </div>

          <div className="space-y-1.5">
            {draft.pipeline.map((step, idx) => {
              const hasLevel = engineHasIntensity(step.engine);
              const levelOptions =
                step.engine === "rtk"
                  ? RTK_INTENSITIES
                  : step.engine === "caveman"
                    ? CAVEMAN_INTENSITIES
                    : [];
              const currentLevel = coerceEngineIntensity(step.engine, step.intensity);
              return (
                <div
                  key={`${step.engine}-${idx}`}
                  className="panel-subtle flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5"
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-mono text-[11px] font-medium text-[var(--text-3)] tabular-nums w-4">
                      {idx + 1}.
                    </span>
                    <span className="text-xs font-medium text-[var(--text-1)] truncate">
                      {engineLabelMap.get(step.engine) ?? step.engine}
                    </span>
                    <code className="font-mono text-[10.5px] text-[var(--text-3)]">
                      {step.engine}
                    </code>
                  </div>

                  <div className="flex items-center gap-1 shrink-0">
                    {hasLevel && (
                      <select
                        aria-label={t(
                          "hub.compression.combos.stepIntensityAria",
                          engineLabelMap.get(step.engine) ?? step.engine,
                        )}
                        value={currentLevel}
                        onChange={(e) =>
                          setDraft((prev) => ({
                            ...prev,
                            pipeline: updatePipelineStepIntensity(
                              prev.pipeline,
                              idx,
                              e.target.value,
                            ),
                          }))
                        }
                        className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--input-bg)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                      >
                        {levelOptions.map((lvl) => (
                          <option key={lvl} value={lvl}>
                            {t(INTENSITY_LABEL_KEYS[lvl])}
                          </option>
                        ))}
                      </select>
                    )}
                    <button
                      type="button"
                      disabled={idx === 0}
                      title={t("hub.compression.combos.moveUp")}
                      aria-label={t("hub.compression.combos.moveUp")}
                      onClick={() =>
                        setDraft((prev) => ({
                          ...prev,
                          pipeline: reorderPipelineSteps(prev.pipeline, idx, idx - 1),
                        }))
                      }
                      className="btn-secondary inline-flex h-6 w-6 items-center justify-center disabled:opacity-40"
                    >
                      <ArrowUp className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                    <button
                      type="button"
                      disabled={idx === draft.pipeline.length - 1}
                      title={t("hub.compression.combos.moveDown")}
                      aria-label={t("hub.compression.combos.moveDown")}
                      onClick={() =>
                        setDraft((prev) => ({
                          ...prev,
                          pipeline: reorderPipelineSteps(prev.pipeline, idx, idx + 1),
                        }))
                      }
                      className="btn-secondary inline-flex h-6 w-6 items-center justify-center disabled:opacity-40"
                    >
                      <ArrowDown className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                    <button
                      type="button"
                      disabled={draft.pipeline.length <= 1}
                      title={t("hub.compression.combos.removeStep")}
                      aria-label={t("hub.compression.combos.removeStep")}
                      onClick={() =>
                        setDraft((prev) => ({
                          ...prev,
                          pipeline: removePipelineStep(prev.pipeline, idx),
                        }))
                      }
                      className="btn-danger inline-flex h-6 w-6 items-center justify-center disabled:opacity-40"
                    >
                      <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>

          <div className="flex items-center gap-1.5">
            <select
              aria-label={t("hub.compression.combos.addStep")}
              value={stepEngineToAdd}
              onChange={(e) =>
                setStepEngineToAdd(e.target.value as CompressionEngineId)
              }
              className="flex-1 min-w-0 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              {engines.map((engine) => (
                <option key={engine.id} value={engine.id}>
                  {engine.label} ({engine.id})
                </option>
              ))}
            </select>
            <button
              type="button"
              onClick={() =>
                setDraft((prev) => ({
                  ...prev,
                  pipeline: addPipelineStep(prev.pipeline, stepEngineToAdd),
                }))
              }
              className="btn-secondary inline-flex h-8 items-center gap-1 px-2.5 text-xs font-medium shrink-0"
            >
              <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.compression.combos.addStep")}</span>
            </button>
          </div>
          {draft.pipeline.length <= 1 && (
            <p className="text-[11px] text-[var(--text-3)]">
              {t("hub.compression.combos.minStepHint")}
            </p>
          )}
        </div>

        {/* Language Packs */}
        <div className="space-y-1.5 border-t border-[var(--border-1)] pt-2.5">
          <span className="block text-xs font-medium text-[var(--text-1)]">
            {t("hub.compression.combos.languagePacks")}
          </span>
          <div className="flex flex-wrap gap-3">
            {SUPPORTED_LANGUAGE_PACKS.map((code) => (
              <label
                key={code}
                className="inline-flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer"
              >
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={draft.language_packs.includes(code)}
                  onChange={(e) =>
                    handleToggleLanguagePack(code, e.target.checked)
                  }
                />
                <span className="font-mono uppercase">{code}</span>
              </label>
            ))}
          </div>
        </div>

        {/* Per-combo Output Styles */}
        <div className="space-y-2 border-t border-[var(--border-1)] pt-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-1)]">
              {t("hub.compression.combos.outputStyles")}
            </span>
            <label className="inline-flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.output_styles.enabled}
                onChange={(e) =>
                  setDraft((prev) => ({
                    ...prev,
                    output_styles: {
                      ...prev.output_styles,
                      enabled: e.target.checked,
                    },
                  }))
                }
              />
              <span>{t("common.enabled")}</span>
            </label>
          </div>

          {draft.output_styles.enabled && (
            <div className="space-y-2">
              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-2)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={draft.output_styles.auto_clarity}
                  onChange={(e) =>
                    setDraft((prev) => ({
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

              <div className="space-y-1.5">
                {outputStyleCatalog.map((style) => {
                  const lvl = selectedStyleMap.get(style.id);
                  const checked = lvl !== undefined;
                  const styleLabelKey = OUTPUT_STYLE_LABEL_KEYS[style.id];
                  const styleLabel = styleLabelKey ? t(styleLabelKey) : style.label;
                  return (
                    <div
                      key={style.id}
                      className="panel-subtle flex items-center justify-between gap-2 px-2.5 py-1.5"
                    >
                      <label className="flex items-center gap-2 min-w-0 cursor-pointer">
                        <input
                          type="checkbox"
                          className="u-checkbox shrink-0"
                          checked={checked}
                          onChange={(e) =>
                            handleToggleStyle(style.id, e.target.checked)
                          }
                        />
                        <span className="text-xs text-[var(--text-1)] truncate">
                          {styleLabel}
                        </span>
                      </label>
                      <select
                        aria-label={t("hub.compression.settings.styleLevelAria", styleLabel)}
                        disabled={!checked}
                        value={lvl ?? "full"}
                        onChange={(e) =>
                          handleStyleLevel(
                            style.id,
                            e.target.value as OutputStyleLevel,
                          )
                        }
                        className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--input-bg)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-50"
                      >
                        {OUTPUT_STYLE_LEVELS.map((opt) => (
                          <option key={opt} value={opt}>
                            {t(INTENSITY_LABEL_KEYS[opt])}
                          </option>
                        ))}
                      </select>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>

        <button
          type="submit"
          disabled={saving}
          className="btn-primary w-full h-8 inline-flex items-center justify-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
        >
          <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>
            {saving
              ? t("common.saving")
              : draft.editingId
                ? t("common.save")
                : t("common.create")}
          </span>
        </button>
      </form>

      <ConfirmModal
        open={deleteTarget !== null}
        title={t("hub.compression.combos.deleteTitle")}
        message={
          deleteTarget
            ? t("hub.compression.combos.deleteConfirm", deleteTarget.name)
            : ""
        }
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={busyComboId !== "" && busyComboId === deleteTarget?.id}
        onConfirm={() => void handleDeleteConfirm()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
