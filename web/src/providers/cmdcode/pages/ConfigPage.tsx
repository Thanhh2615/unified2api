import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { RefreshCw, RotateCcw, Save } from "lucide-react";
import { cmdcodeApi } from "../api";
import { computeSettingsDirtyCount, isValidBaseUrl } from "../helpers";
import type {
  CmdCodeGlobalMoat,
  CmdCodeGlobalZDR,
  CmdCodeNewModelsDefault,
  CmdCodeSettings,
} from "../types";
import { useI18n } from "../../../i18n";
import { formatNumber } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

const NEW_MODEL_OPTIONS: readonly CmdCodeNewModelsDefault[] = ["expose", "hide"];
const ZDR_OPTIONS: readonly CmdCodeGlobalZDR[] = ["off", "on", "passthrough"];
const MOAT_OPTIONS: readonly CmdCodeGlobalMoat[] = ["off", "on", "passthrough"];

export function CmdCodeConfigPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [snapshot, setSnapshot] = useState<CmdCodeSettings | null>(null);
  const [draft, setDraft] = useState<CmdCodeSettings | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError(null);
      try {
        const res = await cmdcodeApi.getSettings(signal);
        if (signal?.aborted) return;
        setSnapshot(res);
        setDraft(res);
        setLoadError(null);
      } catch (err) {
        if (signal?.aborted) return;
        setLoadError(err instanceof Error ? err.message : "");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const dirtyCount = useMemo(
    () => computeSettingsDirtyCount(snapshot, draft),
    [snapshot, draft],
  );

  const handleDiscard = () => {
    if (snapshot) setDraft(snapshot);
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!draft) return;
    const trimmedBase = draft.base_url.trim();
    if (!isValidBaseUrl(trimmedBase)) {
      pushToast(t("cc.config.invalidBaseUrl"), "bad");
      return;
    }
    setSaving(true);
    try {
      const saved = await cmdcodeApi.saveSettings({
        base_url: trimmedBase,
        new_models_default: draft.new_models_default,
        zdr: draft.zdr,
        moat_credits: draft.moat_credits,
        disable_session_identity: draft.disable_session_identity,
        debug: draft.debug,
      });
      setSnapshot(saved);
      setDraft(saved);
      pushToast(t("cc.config.savedToast"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  if (loading && !draft) {
    return (
      <div className="flex-1 flex items-center justify-center p-6 text-xs text-[var(--text-3)]">
        {t("common.loading")}
      </div>
    );
  }

  if (!draft) {
    return (
      <div className="flex-1 flex flex-col items-center justify-center gap-2.5 p-6 text-center text-xs">
        <p role={loadError !== null ? "alert" : undefined} className={loadError !== null ? "text-[var(--bad)]" : "text-[var(--text-3)]"}>
          {loadError || t(loadError !== null ? "status.error" : "common.noData")}
        </p>
        <button
          type="button"
          onClick={() => void load()}
          className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
        >
          <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.5} />
          <span>{t("cc.common.retry")}</span>
        </button>
      </div>
    );
  }

  return (
    <form
      onSubmit={handleSubmit}
      className={
        embedded
          ? "panel-surface flex flex-col"
          : "flex-1 min-h-0 flex flex-col gap-2.5"
      }
    >
      <div
        className={
          embedded
            ? "shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2"
            : "shrink-0 flex flex-wrap items-center justify-between gap-2"
        }
      >
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          {embedded ? (
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.config.title")}</h2>
          ) : (
            <>
              <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
                {t("cc.config.title")}
              </h1>
              <p className="text-xs text-[var(--text-2)]">{t("cc.config.subtitle")}</p>
            </>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          {dirtyCount > 0 && (
            <Badge tone="warn">{t("cc.config.unsaved", formatNumber(dirtyCount, locale))}</Badge>
          )}
          <button
            type="button"
            disabled={dirtyCount === 0 || saving}
            onClick={handleDiscard}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-45"
          >
            <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("cc.config.discard")}</span>
          </button>
          <button
            type="submit"
            disabled={dirtyCount === 0 || saving}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{saving ? t("common.saving") : t("common.save")}</span>
          </button>
        </div>
      </div>

      <div className={embedded ? "p-3.5 space-y-3" : "flex-1 min-h-0 overflow-y-auto pr-0.5"}>
        <div className={embedded ? "space-y-3" : "grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start"}>
          <section className={embedded ? "space-y-2.5" : "panel-surface p-3.5 space-y-3"}>
            <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
              {t("cc.config.upstreamSection")}
            </h2>

            <label className="block space-y-1">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("cc.config.baseUrl")}
              </span>
              <input
                type="text"
                value={draft.base_url}
                onChange={(e) => setDraft({ ...draft, base_url: e.target.value })}
                placeholder="https://api.commandcode.ai"
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
              <p className="text-[11px] text-[var(--text-3)]">{t("cc.config.baseUrlHint")}</p>
            </label>

            <div className="space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("cc.config.newModelsDefault")}
              </span>
              <div className="seg-track grid w-full grid-cols-2 gap-1 p-1">
                {NEW_MODEL_OPTIONS.map((opt) => {
                  const active = draft.new_models_default === opt;
                  return (
                    <button
                      key={opt}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setDraft({ ...draft, new_models_default: opt })}
                      className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                        active
                          ? "seg-tab-active font-semibold"
                          : "font-medium"
                      }`}
                    >
                      {opt === "expose"
                        ? t("cc.config.newModelsExpose")
                        : t("cc.config.newModelsHide")}
                    </button>
                  );
                })}
              </div>
              <p className="text-[11px] text-[var(--text-3)]">{t("cc.config.newModelsHint")}</p>
            </div>
          </section>

          <section className={embedded ? "space-y-2.5 border-t border-[var(--border-1)] pt-3" : "panel-surface p-3.5 space-y-3"}>
            <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
              {t("cc.config.privacySection")}
            </h2>

            <div className="space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("cc.config.zdr")}
              </span>
              <div className="seg-track grid w-full grid-cols-3 gap-1 p-1">
                {ZDR_OPTIONS.map((opt) => {
                  const active = draft.zdr === opt;
                  const label =
                    opt === "off"
                      ? t("cc.config.zdrOff")
                      : opt === "on"
                        ? t("cc.config.zdrOn")
                        : t("cc.config.zdrPassthrough");
                  return (
                    <button
                      key={opt}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setDraft({ ...draft, zdr: opt })}
                      className={`seg-tab px-2 py-1 text-xs transition-colors ${
                        active
                          ? "seg-tab-active font-semibold"
                          : "font-medium"
                      }`}
                    >
                      {label}
                    </button>
                  );
                })}
              </div>
              <p className="text-[11px] text-[var(--text-3)]">{t("cc.config.zdrHint")}</p>
            </div>

            <div className="space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("cc.config.moatCredits")}
              </span>
              <div className="seg-track grid w-full grid-cols-3 gap-1 p-1">
                {MOAT_OPTIONS.map((opt) => {
                  const active = draft.moat_credits === opt;
                  const label =
                    opt === "off"
                      ? t("cc.config.moatCreditsOff")
                      : opt === "on"
                        ? t("cc.config.moatCreditsOn")
                        : t("cc.config.moatCreditsPassthrough");
                  return (
                    <button
                      key={opt}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setDraft({ ...draft, moat_credits: opt })}
                      className={`seg-tab px-2 py-1 text-xs transition-colors ${
                        active ? "seg-tab-active font-semibold" : "font-medium"
                      }`}
                    >
                      {label}
                    </button>
                  );
                })}
              </div>
              <p className="text-[11px] text-[var(--text-3)]">{t("cc.config.moatCreditsHint")}</p>
            </div>

            <div className="space-y-2.5 pt-1">
              <label className="flex items-start gap-2 text-xs cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox mt-0.5"
                  checked={draft.disable_session_identity}
                  onChange={(e) =>
                    setDraft({ ...draft, disable_session_identity: e.target.checked })
                  }
                />
                <span className="space-y-0.5">
                  <span className="block font-medium text-[var(--text-1)]">
                    {t("cc.config.disableSessionIdentity")}
                  </span>
                  <span className="block text-[11px] text-[var(--text-3)]">
                    {t("cc.config.disableSessionIdentityHint")}
                  </span>
                </span>
              </label>

              <label className="flex items-start gap-2 text-xs cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox mt-0.5"
                  checked={draft.debug}
                  onChange={(e) => setDraft({ ...draft, debug: e.target.checked })}
                />
                <span className="space-y-0.5">
                  <span className="block font-medium text-[var(--text-1)]">
                    {t("cc.config.debug")}
                  </span>
                  <span className="block text-[11px] text-[var(--text-3)]">
                    {t("cc.config.debugHint")}
                  </span>
                </span>
              </label>
            </div>
          </section>
        </div>
      </div>
    </form>
  );
}
