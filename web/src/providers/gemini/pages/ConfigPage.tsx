import { useCallback, useEffect, useState } from "react";
import { RefreshCw, RotateCw, Save } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { apiRequest } from "../../../lib/api";
import type { HubSettingsView } from "../../../types/hub";
import { getGeminiConfig, mergeGeminiRuntimeConfig, updateGeminiConfig } from "../api";
import type { GeminiDeployInfo, GeminiMirrorConfig, GeminiRuntimeConfig } from "../types";

const IMPERSONATE_PRESETS = [
  "chrome_146",
  "chrome_133",
  "chrome_131",
  "firefox_147",
  "firefox_135",
  "safari_18_0",
] as const;

function coerceInt(val: string, fallback: number): number {
  const trimmed = val.trim();
  if (!trimmed) return fallback;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) ? Math.trunc(parsed) : fallback;
}

export function ConfigPage({
  embedded = false,
  onRequestRestart,
}: {
  embedded?: boolean;
  onRequestRestart?: (reason?: string) => void;
} = {}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<GeminiRuntimeConfig | null>(null);
  const [rawLoaded, setRawLoaded] = useState<Record<string, unknown> | undefined>(undefined);
  const [models, setModels] = useState<string[]>([]);
  const [deploy, setDeploy] = useState<GeminiDeployInfo>({});
  const [mirrorCfg, setMirrorCfg] = useState<GeminiMirrorConfig>({
    enabled: false,
    listen: "127.0.0.1:8790",
    legacy_api_enabled: false,
  });
  const [restartRequired, setRestartRequired] = useState(false);
  const [hubEnabled, setHubEnabled] = useState(true);
  const [togglingHub, setTogglingHub] = useState(false);

  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sectionTab, setSectionTab] = useState<"essential" | "network" | "media">("essential");

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [cfgRes, settingsRes] = await Promise.all([
        getGeminiConfig(),
        apiRequest<HubSettingsView>("/api/hub/settings").catch(() => null),
      ]);
      setDraft(cfgRes.config);
      setRawLoaded(cfgRes.raw);
      setModels(cfgRes.models);
      setDeploy(cfgRes.deploy);
      if (cfgRes.mirror) {
        setMirrorCfg({
          enabled: Boolean(cfgRes.mirror.enabled),
          listen: cfgRes.mirror.listen || "127.0.0.1:8790",
          legacy_api_enabled: Boolean(cfgRes.mirror.legacy_api_enabled),
        });
      }
      setRestartRequired(Boolean(cfgRes.restart_required));
      const gemEntry = settingsRes?.providers?.find((p) => p.id === "gemini");
      if (gemEntry) {
        setHubEnabled(gemEntry.enabled);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleToggleHub = async () => {
    const next = !hubEnabled;
    setTogglingHub(true);
    try {
      await apiRequest("/api/hub/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ provider_toggles: { gemini: next } }),
      });
      setHubEnabled(next);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setTogglingHub(false);
    }
  };

  const handleSave = async () => {
    if (!draft) return;
    setSaving(true);
    setError(null);
    try {
      const payload = {
        ...mergeGeminiRuntimeConfig(draft, rawLoaded, {}),
        mirror: mirrorCfg,
      };
      const res = await updateGeminiConfig(payload);
      setDraft(res.config);
      setRawLoaded({ ...res.config });
      if (res.mirror) setMirrorCfg(res.mirror);
      setRestartRequired(Boolean(res.restart_required));
      pushToast(t("gemini.common.saved"), "ok");
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg);
      pushToast(msg, "bad");
    } finally {
      setSaving(false);
    }
  };

  const setNum = (key: keyof GeminiRuntimeConfig, value: string) => {
    setDraft((prev) =>
      prev ? { ...prev, [key]: coerceInt(value, prev[key] as number) } : prev,
    );
  };

  const setBool = (key: keyof GeminiRuntimeConfig, checked: boolean) => {
    setDraft((prev) => (prev ? { ...prev, [key]: checked } : prev));
  };

  const setStr = (key: keyof GeminiRuntimeConfig, value: string) => {
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev));
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto lg:overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          {!embedded && (
            <div>
              <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
                {t("gemini.config.title")}
              </h1>
              <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.config.subtitle")}</p>
            </div>
          )}
          <div
            role="tablist"
            className="seg-track inline-flex items-center gap-0.5 p-0.5"
          >
            {(
              [
                { id: "essential", label: t("gemini.config.tabEssential") },
                { id: "network", label: t("gemini.config.tabNetwork") },
                { id: "media", label: t("gemini.config.tabMedia") },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={sectionTab === item.id}
                onClick={() => setSectionTab(item.id)}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  sectionTab === item.id
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {item.label}
              </button>
            ))}
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("gemini.common.refresh")}</span>
          </button>
          <button
            type="button"
            disabled={!draft || saving}
            onClick={() => void handleSave()}
            className="btn-primary inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] px-3 text-xs font-medium disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{saving ? t("gemini.common.saving") : t("gemini.common.save")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          {error}
        </div>
      )}

      {!draft && loading && (
        <div className="panel-surface flex-1 flex items-center justify-center p-8 text-xs text-[var(--text-3)]">
          {t("common.loading")}
        </div>
      )}

      {draft && (
        <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
          {sectionTab === "essential" && (
            <div className="grid gap-2.5 lg:grid-cols-2 items-start">
              <div className="space-y-2.5">
                <div className="panel-surface flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                  <div className="flex items-center gap-2">
                    <span className="text-xs font-semibold text-[var(--text-1)]">
                      {t("gemini.config.hubToggle")}
                    </span>
                    <Badge tone={hubEnabled ? "ok" : "neutral"}>
                      {hubEnabled ? t("gemini.common.enabled") : t("gemini.common.disabled")}
                    </Badge>
                  </div>
                  <button
                    type="button"
                    disabled={togglingHub}
                    onClick={() => void handleToggleHub()}
                    className="btn-secondary px-2.5 py-1 text-xs font-medium disabled:opacity-50"
                  >
                    {hubEnabled ? t("gemini.common.disable") : t("gemini.common.enable")}
                  </button>
                </div>

                <section className="panel-surface p-3.5 space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                    <h2 className="text-sm font-semibold text-[var(--text-1)]">
                      {t("gemini.config.groupMirror")}
                    </h2>
                    <Badge tone={mirrorCfg.enabled ? "ok" : "neutral"} className="font-mono">
                      {mirrorCfg.enabled ? t("gemini.common.enabled") : t("gemini.common.disabled")}
                    </Badge>
                  </div>
                  <div className="space-y-2.5 text-xs">
                    <BoolField
                      label={t("gemini.config.mirrorEnabled")}
                      checked={mirrorCfg.enabled}
                      onChange={(checked) => setMirrorCfg((prev) => ({ ...prev, enabled: checked }))}
                    />
                    <label className="block space-y-1">
                      <span className="block text-xs font-medium text-[var(--text-2)]">
                        {t("gemini.config.mirrorListen")}
                      </span>
                      <input
                        type="text"
                        value={mirrorCfg.listen}
                        onChange={(e) => setMirrorCfg((prev) => ({ ...prev, listen: e.target.value }))}
                        placeholder="127.0.0.1:8790"
                        className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                      />
                    </label>
                  </div>
                  {restartRequired && (
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 text-xs text-[var(--warn)]">
                      <span>{t("gemini.config.mirrorRestartHint")}</span>
                      {onRequestRestart && (
                        <button
                          type="button"
                          onClick={() => onRequestRestart(t("gemini.config.mirrorRestartHint"))}
                          className="btn-secondary inline-flex h-7 items-center gap-1.5 border-[var(--warn-border)] px-2.5 text-xs font-medium text-[var(--warn-text)]"
                        >
                          <RotateCw className="h-3.5 w-3.5" strokeWidth={1.75} />
                          <span>{t("gemini.mirror.restartNow")}</span>
                        </button>
                      )}
                    </div>
                  )}
                </section>

                {Object.keys(deploy).length > 0 && (
                  <section className="panel-surface p-3 space-y-1.5">
                    <h2 className="text-xs font-semibold text-[var(--text-1)]">
                      {t("gemini.config.deployTitle")}
                    </h2>
                    <div className="flex flex-wrap gap-x-4 gap-y-1 font-mono text-[11px] text-[var(--text-2)]">
                      {deploy.db_path && <span className="truncate">db: {deploy.db_path}</span>}
                      {deploy.cookie_file && <span className="truncate">cookies: {deploy.cookie_file}</span>}
                      {deploy.host && (
                        <span>
                          listen: {deploy.host}:{deploy.port ?? ""}
                        </span>
                      )}
                    </div>
                  </section>
                )}
              </div>

              <section className="panel-surface p-3.5 space-y-3">
                <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
                  {t("gemini.config.groupCore")}
                </h2>
                <div className="grid gap-2.5 sm:grid-cols-2 text-xs">
                  <label className="block space-y-1 sm:col-span-2">
                    <span className="block text-xs font-medium text-[var(--text-2)]">
                      {t("gemini.config.default_model")}
                    </span>
                    <select
                      value={draft.default_model}
                      onChange={(e) => setStr("default_model", e.target.value)}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                    >
                      {(models.length > 0 ? models : [draft.default_model]).map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                  </label>

                  <NumberField
                    label={t("gemini.config.retry_attempts")}
                    value={draft.retry_attempts}
                    min={1}
                    max={10}
                    onChange={(v) => setNum("retry_attempts", v)}
                  />
                  <NumberField
                    label={t("gemini.config.retry_delay_sec")}
                    value={draft.retry_delay_sec}
                    min={0}
                    max={60}
                    onChange={(v) => setNum("retry_delay_sec", v)}
                  />
                  <NumberField
                    label={t("gemini.config.request_timeout_sec")}
                    value={draft.request_timeout_sec}
                    min={5}
                    max={1200}
                    onChange={(v) => setNum("request_timeout_sec", v)}
                  />
                  <div className="flex items-end pb-1.5">
                    <BoolField
                      label={t("gemini.config.retry_on_timeout")}
                      checked={draft.retry_on_timeout}
                      onChange={(v) => setBool("retry_on_timeout", v)}
                    />
                  </div>
                </div>
              </section>
            </div>
          )}

          {sectionTab === "network" && (
            <div className="grid gap-2.5 lg:grid-cols-2 items-start">
              <section className="panel-surface p-3.5 space-y-3">
                <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
                  {t("gemini.config.groupNetwork")}
                </h2>
                <div className="grid gap-2.5 sm:grid-cols-2 text-xs">
                  <NumberField
                    label={t("gemini.config.per_ip_concurrent")}
                    value={draft.per_ip_concurrent}
                    min={0}
                    onChange={(v) => setNum("per_ip_concurrent", v)}
                  />
                  <NumberField
                    label={t("gemini.config.per_ip_rpm")}
                    value={draft.per_ip_rpm}
                    min={0}
                    onChange={(v) => setNum("per_ip_rpm", v)}
                  />
                  <NumberField
                    label={t("gemini.config.per_ip_rph")}
                    value={draft.per_ip_rph}
                    min={0}
                    onChange={(v) => setNum("per_ip_rph", v)}
                  />
                  <NumberField
                    label={t("gemini.config.per_account_concurrent")}
                    value={draft.per_account_concurrent}
                    min={0}
                    max={20}
                    onChange={(v) => setNum("per_account_concurrent", v)}
                  />
                  <NumberField
                    label={t("gemini.config.per_account_min_interval_sec")}
                    value={draft.per_account_min_interval_sec}
                    min={0}
                    max={300}
                    onChange={(v) => setNum("per_account_min_interval_sec", v)}
                  />
                  <NumberField
                    label={t("gemini.config.proxy_cooldown_min")}
                    value={draft.proxy_cooldown_min}
                    min={0}
                    onChange={(v) => setNum("proxy_cooldown_min", v)}
                  />
                  <BoolField
                    label={t("gemini.config.fallback_direct")}
                    checked={draft.fallback_direct}
                    onChange={(v) => setBool("fallback_direct", v)}
                  />
                  <BoolField
                    label={t("gemini.config.strict_proxy_binding")}
                    checked={draft.strict_proxy_binding}
                    onChange={(v) => setBool("strict_proxy_binding", v)}
                  />
                  <BoolField
                    label={t("gemini.config.fallback_anon")}
                    checked={draft.fallback_anon}
                    onChange={(v) => setBool("fallback_anon", v)}
                  />
                  <BoolField
                    label={t("gemini.config.anon_first")}
                    checked={draft.anon_first}
                    onChange={(v) => setBool("anon_first", v)}
                  />
                </div>
              </section>

              <section className="panel-surface p-3.5 space-y-3">
                <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
                  {t("gemini.config.groupProtocol")}
                </h2>
                <div className="grid gap-2.5 sm:grid-cols-2 text-xs">
                  <label className="block space-y-1">
                    <span className="block text-xs font-medium text-[var(--text-2)]">
                      {t("gemini.config.impersonate")}
                    </span>
                    <input
                      type="text"
                      list="gemini-impersonate-presets"
                      value={draft.impersonate}
                      onChange={(e) => setStr("impersonate", e.target.value)}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                    />
                    <datalist id="gemini-impersonate-presets">
                      {IMPERSONATE_PRESETS.map((p) => (
                        <option key={p} value={p} />
                      ))}
                    </datalist>
                  </label>

                  <label className="block space-y-1">
                    <span className="block text-xs font-medium text-[var(--text-2)]">
                      {t("gemini.config.gemini_bl")}
                    </span>
                    <input
                      type="text"
                      value={draft.gemini_bl}
                      onChange={(e) => setStr("gemini_bl", e.target.value)}
                      className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                    />
                  </label>

                  <BoolField
                    label={t("gemini.config.gemini_bl_auto")}
                    checked={draft.gemini_bl_auto}
                    onChange={(v) => setBool("gemini_bl_auto", v)}
                  />
                  <BoolField
                    label={t("gemini.config.web_channel")}
                    checked={draft.web_channel}
                    onChange={(v) => setBool("web_channel", v)}
                  />
                  <BoolField
                    label={t("gemini.config.firefox_fingerprint")}
                    checked={draft.firefox_fingerprint}
                    onChange={(v) => setBool("firefox_fingerprint", v)}
                  />
                  <BoolField
                    label={t("gemini.config.multi_turn")}
                    checked={draft.multi_turn}
                    onChange={(v) => setBool("multi_turn", v)}
                  />
                  <BoolField
                    label={t("gemini.config.temporary_chat")}
                    checked={draft.temporary_chat}
                    onChange={(v) => setBool("temporary_chat", v)}
                  />
                  <BoolField
                    label={t("gemini.config.auto_delete_conversation")}
                    checked={draft.auto_delete_conversation}
                    onChange={(v) => setBool("auto_delete_conversation", v)}
                  />
                </div>
              </section>
            </div>
          )}

          {sectionTab === "media" && (
            <section className="panel-surface p-3.5 space-y-3 max-w-3xl">
              <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
                {t("gemini.config.groupMediaLog")}
              </h2>
              <div className="grid gap-2.5 sm:grid-cols-2 text-xs">
                <NumberField
                  label={t("gemini.config.strict_model_cooldown_min")}
                  value={draft.strict_model_cooldown_min}
                  min={0}
                  onChange={(v) => setNum("strict_model_cooldown_min", v)}
                />
                <NumberField
                  label={t("gemini.config.max_prompt_bytes")}
                  value={draft.max_prompt_bytes}
                  min={0}
                  onChange={(v) => setNum("max_prompt_bytes", v)}
                />
                <NumberField
                  label={t("gemini.config.stream_keepalive_sec")}
                  value={draft.stream_keepalive_sec}
                  min={0}
                  onChange={(v) => setNum("stream_keepalive_sec", v)}
                />
                <NumberField
                  label={t("gemini.config.stream_idle_timeout_sec")}
                  value={draft.stream_idle_timeout_sec}
                  min={0}
                  onChange={(v) => setNum("stream_idle_timeout_sec", v)}
                />
                <NumberField
                  label={t("gemini.config.retention_days")}
                  value={draft.retention_days}
                  min={1}
                  onChange={(v) => setNum("retention_days", v)}
                />
                <div className="space-y-2 pt-1">
                  <BoolField
                    label={t("gemini.config.log_requests")}
                    checked={draft.log_requests}
                    onChange={(v) => setBool("log_requests", v)}
                  />
                  <BoolField
                    label={t("gemini.config.strict_model")}
                    checked={draft.strict_model}
                    onChange={(v) => setBool("strict_model", v)}
                  />
                  <BoolField
                    label={t("gemini.config.image_upscale")}
                    checked={draft.image_upscale}
                    onChange={(v) => setBool("image_upscale", v)}
                  />
                </div>
                <label className="block space-y-1 sm:col-span-2">
                  <span className="block text-xs font-medium text-[var(--text-2)]">
                    {t("gemini.config.image_fallback_models")}
                  </span>
                  <input
                    type="text"
                    value={draft.image_fallback_models ?? ""}
                    placeholder="gemini-4-carbon,gemini-4-neon"
                    onChange={(e) => setStr("image_fallback_models", e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                  />
                  <span className="block text-[11px] leading-relaxed text-[var(--text-3)]">
                    {t("gemini.config.image_fallback_modelsHint")}
                  </span>
                </label>
              </div>
            </section>
          )}
        </div>
      )}
    </div>
  );
}

function NumberField({
  label,
  value,
  min,
  max,
  onChange,
}: {
  label: string;
  value: number;
  min?: number;
  max?: number;
  onChange: (raw: string) => void;
}) {
  return (
    <label className="block space-y-1">
      <span className="block text-xs font-medium text-[var(--text-2)]">{label}</span>
      <input
        type="number"
        min={min}
        max={max}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
      />
    </label>
  );
}

function BoolField({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (next: boolean) => void;
}) {
  return (
    <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer select-none">
      <input
        type="checkbox"
        className="u-checkbox"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>{label}</span>
    </label>
  );
}
