import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Copy, Pause, Play, RefreshCw, RotateCcw, Save, Search } from "lucide-react";
import { codebuddyApi } from "../api";
import type { CodeBuddyLogEntry, CodeBuddySettings } from "../types";
import { filterCodeBuddyLogs } from "../helpers";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function CodeBuddyConfigLogsPage({ embedded = false }: { embedded?: boolean }) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [savedSettings, setSavedSettings] = useState<CodeBuddySettings | null>(null);
  const [settings, setSettings] = useState<CodeBuddySettings | null>(null);
  const [logs, setLogs] = useState<CodeBuddyLogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testingProxy, setTestingProxy] = useState(false);

  // Logs controls (standalone mode)
  const [logSearch, setLogSearch] = useState("");
  const [logLevel, setLogLevel] = useState<"all" | "info" | "warn" | "error">("all");
  const [logsLive, setLogsLive] = useState(true);
  const [copiedLogs, setCopiedLogs] = useState(false);

  const load = useCallback(async () => {
    try {
      if (embedded) {
        const cfg = await codebuddyApi.getSettings();
        setSavedSettings(cfg);
        setSettings(cfg);
      } else {
        const [cfg, logRes] = await Promise.all([
          codebuddyApi.getSettings(),
          codebuddyApi.getLogs(),
        ]);
        setSavedSettings(cfg);
        setSettings(cfg);
        setLogs(logRes.logs ?? []);
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [embedded, pushToast]);

  const reloadLogsOnly = useCallback(async () => {
    if (embedded) return;
    try {
      const logRes = await codebuddyApi.getLogs();
      setLogs(logRes.logs ?? []);
    } catch {
      // silent during polling
    }
  }, [embedded]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (embedded || !logsLive) return;
    const id = window.setInterval(() => {
      if (!document.hidden) void reloadLogsOnly();
    }, 4000);
    return () => window.clearInterval(id);
  }, [embedded, logsLive, reloadLogsOnly]);

  const isDirty = useMemo(() => {
    if (!settings || !savedSettings) return false;
    return JSON.stringify(settings) !== JSON.stringify(savedSettings);
  }, [settings, savedSettings]);

  const filteredLogs = useMemo(
    () => filterCodeBuddyLogs(logs, logLevel, logSearch),
    [logs, logLevel, logSearch],
  );

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!settings) return;
    setSaving(true);
    try {
      const updated = await codebuddyApi.saveSettings(settings);
      setSavedSettings(updated);
      setSettings(updated);
      pushToast(t("codebuddy.config.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleTestProxy = async () => {
    if (!settings) return;
    setTestingProxy(true);
    try {
      const result = await codebuddyApi.testProxy(settings.proxy_url);
      pushToast(result.ok ? t("codebuddy.config.proxyOk", result.status, result.latency_ms) : t("codebuddy.config.proxyFail", result.error || t("status.error")), result.ok ? "ok" : "bad");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setTestingProxy(false);
    }
  };

  const handleReset = () => {
    if (savedSettings) setSettings(savedSettings);
  };

  const handleCopyLogs = async () => {
    const text = filteredLogs
      .map((row) => `${row.time} [${row.level.toUpperCase()}] ${row.message}`)
      .join("\n");
    if (!text) return;
    try {
      await copyText(text);
      setCopiedLogs(true);
      pushToast(t("codebuddy.config.logsCopied"), "ok");
      window.setTimeout(() => setCopiedLogs(false), 1500);
    } catch {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  if (loading && !settings) {
    return (
      <div className="flex-1 flex items-center justify-center p-6 text-xs text-[var(--text-3)]">
        {t("common.loading")}
      </div>
    );
  }

  const configFields = settings && (
    <div className="space-y-4">
      <div className="space-y-2.5">
        <div className="text-xs font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
          {t("codebuddy.config.sectionRuntime")}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("codebuddy.config.defaultRegion")}
            </span>
            <select
              value={settings.default_region}
              onChange={(e) =>
                setSettings({ ...settings, default_region: e.target.value === "cn" ? "cn" : "intl" })
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
            >
              <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
              <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("codebuddy.config.newModelsDefault")}
            </span>
            <select
              value={settings.new_models_default}
              onChange={(e) =>
                setSettings({
                  ...settings,
                  new_models_default: e.target.value === "hide" ? "hide" : "expose",
                })
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
            >
              <option value="expose">{t("codebuddy.config.newModelsExpose")}</option>
              <option value="hide">{t("codebuddy.config.newModelsHide")}</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("codebuddy.config.autoCheckinHour")}
            </span>
            <input
              type="number"
              min={0}
              max={23}
              value={settings.auto_checkin_hour}
              onChange={(e) =>
                setSettings({
                  ...settings,
                  auto_checkin_hour: Math.max(0, Math.min(23, Number(e.target.value) || 0)),
                })
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs tabular-nums text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("codebuddy.config.proxyUrl")}
            </span>
            <input
              type="text"
              value={settings.proxy_url}
              onChange={(e) => setSettings({ ...settings, proxy_url: e.target.value })}
              placeholder="http://127.0.0.1:7890"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
            <button type="button" disabled={testingProxy} onClick={() => void handleTestProxy()} className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] px-2 text-xs text-[var(--text-2)] disabled:opacity-50">
              <Play className="h-3 w-3" strokeWidth={1.75} />
              {t("codebuddy.config.testProxy")}
            </button>
          </label>
        </div>
      </div>

      <div className="space-y-2">
        <div className="text-xs font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
          {t("codebuddy.config.sectionPolicy")}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
          {(
            [
              ["auto_checkin", t("codebuddy.config.autoCheckin")],
              ["server_tools_enabled", t("codebuddy.config.serverTools")],
              ["sanitize_agent_prompt", t("codebuddy.config.sanitizeAgent")],
              ["thinking_ladder_enabled", t("codebuddy.config.thinkingLadder")],
              ["prompt_cache_enabled", t("codebuddy.config.promptCache")],
              ["debug", t("codebuddy.config.debug")],
            ] as const
          ).map(([key, label]) => (
            <label
              key={key}
              className="panel-subtle flex items-center gap-2 px-2.5 py-2 text-xs text-[var(--text-1)] cursor-pointer hover:border-[var(--border-2)]"
            >
              <input
                type="checkbox"
                className="u-checkbox"
                checked={settings[key]}
                onChange={(e) => setSettings({ ...settings, [key]: e.target.checked })}
              />
              <span className="min-w-0 truncate">{label}</span>
            </label>
          ))}
        </div>
      </div>
    </div>
  );

  if (embedded) {
    return (
      <form onSubmit={handleSave} className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
        <div className="shrink-0 flex items-center justify-end gap-1.5">
          <button
            type="button"
            disabled={!isDirty || saving}
            onClick={handleReset}
            className="inline-flex h-8 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.config.reset")}</span>
          </button>
          <button
            type="submit"
            disabled={saving || !settings}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("codebuddy.config.save")}</span>
          </button>
        </div>

        <div className="panel-surface flex-1 min-h-0 overflow-y-auto p-4">{configFields}</div>
      </form>
    );
  }

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("codebuddy.config.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("codebuddy.config.subtitle")}</p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
        >
          <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>{t("common.refresh")}</span>
        </button>
      </header>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-12 gap-2.5 overflow-hidden">
        <form
          onSubmit={handleSave}
          className="xl:col-span-5 panel-surface flex flex-col min-h-0 overflow-hidden"
        >
          <div className="flex-1 min-h-0 overflow-y-auto p-4">{configFields}</div>
          <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5 flex items-center justify-end gap-2">
            <button
              type="button"
              disabled={!isDirty || saving}
              onClick={handleReset}
              className="inline-flex h-8 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("codebuddy.config.reset")}</span>
            </button>
            <button
              type="submit"
              disabled={saving || !settings}
              className="btn-primary h-8 px-3.5 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{saving ? t("common.saving") : t("codebuddy.config.save")}</span>
            </button>
          </div>
        </form>

        <section className="xl:col-span-7 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 border-b border-[var(--border-1)] px-3.5 py-2 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <h2 className="text-xs font-semibold text-[var(--text-1)]">
                {t("codebuddy.config.logsTitle")}
              </h2>
              <StatusTag tone={logsLive ? "ok" : "neutral"} className="font-mono">
                {logsLive ? t("codebuddy.config.logsLive") : t("codebuddy.config.logsPaused")}
              </StatusTag>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <div className="relative w-44">
                <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
                <input
                  type="text"
                  value={logSearch}
                  onChange={(e) => setLogSearch(e.target.value)}
                  placeholder={t("codebuddy.config.logsSearchPlaceholder")}
                  className="h-7 w-full rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] pl-6 pr-2 text-[11px] text-[var(--text-1)]"
                />
              </div>

              <div className="inline-flex items-center rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
                {(["all", "info", "warn", "error"] as const).map((lv) => (
                  <button
                    key={lv}
                    type="button"
                    onClick={() => setLogLevel(lv)}
                    className={`rounded-[var(--r-sm)] px-1.5 py-0.5 text-[11px] font-medium ${
                      logLevel === lv
                        ? "bg-[var(--surface)] text-[var(--text-1)] shadow-[var(--shadow-sm)]"
                        : "text-[var(--text-3)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    {lv === "all" ? t("codebuddy.accounts.filterAll") : lv}
                  </button>
                ))}
              </div>

              <button
                type="button"
                onClick={() => setLogsLive((v) => !v)}
                className="inline-flex h-7 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              >
                <StatusBar tone={logsLive ? "ok" : "neutral"} size="xs" />
                {logsLive ? <Pause className="h-3 w-3" /> : <Play className="h-3 w-3" />}
              </button>

              <button
                type="button"
                disabled={filteredLogs.length === 0}
                onClick={() => void handleCopyLogs()}
                className="inline-flex h-7 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              >
                {copiedLogs ? <Check className="h-3 w-3 text-[var(--ok)]" /> : <Copy className="h-3 w-3" />}
                <span>{t("codebuddy.config.logsCopy")}</span>
              </button>
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-auto p-3 font-mono text-[11px] leading-relaxed">
            {filteredLogs.length === 0 ? (
              <div className="py-10 text-center font-sans text-xs text-[var(--text-3)]">
                {t("codebuddy.config.logsEmpty")}
              </div>
            ) : (
              filteredLogs.map((entry, idx) => {
                const lvl = entry.level.toLowerCase();
                const lvlTone = lvl === "error" ? "bad" : lvl === "warn" ? "warn" : "neutral";
                return (
                  <div
                    key={`${entry.time}-${idx}`}
                    className="flex items-start gap-2 border-b border-[var(--border-1)]/60 py-1 last:border-b-0"
                  >
                    <span className="shrink-0 text-[var(--text-3)] tabular-nums">{entry.time}</span>
                    <StatusTag tone={lvlTone} className="shrink-0">
                      {entry.level}
                    </StatusTag>
                    <span className="min-w-0 text-[var(--text-1)] break-all">{entry.message}</span>
                  </div>
                );
              })
            )}
          </div>
        </section>
      </div>
    </div>
  );
}
