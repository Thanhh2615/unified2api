import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Activity,
  Check,
  Copy,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
} from "lucide-react";
import { chatgptApi } from "../api";
import type { ChatGPTLogEntry, ChatGPTSettings } from "../types";
import { filterChatGPTLogs } from "../helpers";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function ChatGPTConfigLogsPage({ embedded = false }: { embedded?: boolean }) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [saved, setSaved] = useState<ChatGPTSettings | null>(null);
  const [settings, setSettings] = useState<ChatGPTSettings | null>(null);
  const [cfClearance, setCfClearance] = useState("");
  const [cfCookies, setCfCookies] = useState("");
  const [clearCfClearance, setClearCfClearance] = useState(false);
  const [clearCfCookies, setClearCfCookies] = useState(false);

  const [logs, setLogs] = useState<ChatGPTLogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testingProxy, setTestingProxy] = useState(false);

  const [logSearch, setLogSearch] = useState("");
  const [logLevel, setLogLevel] = useState<"all" | "info" | "warn" | "error">("all");
  const [logsLive, setLogsLive] = useState(true);
  const [copiedLogs, setCopiedLogs] = useState(false);

  const load = useCallback(async () => {
    try {
      if (embedded) {
        const cfg = await chatgptApi.getSettings();
        setSaved(cfg);
        setSettings(cfg);
      } else {
        const [cfg, logsRes] = await Promise.all([chatgptApi.getSettings(), chatgptApi.getLogs()]);
        setSaved(cfg);
        setSettings(cfg);
        setLogs(logsRes.logs ?? []);
      }
      setCfClearance("");
      setCfCookies("");
      setClearCfClearance(false);
      setClearCfCookies(false);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [embedded, pushToast]);

  const reloadLogsOnly = useCallback(async () => {
    if (embedded) return;
    try {
      const logsRes = await chatgptApi.getLogs();
      setLogs(logsRes.logs ?? []);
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
      void reloadLogsOnly();
    }, 4000);
    return () => window.clearInterval(id);
  }, [embedded, logsLive, reloadLogsOnly]);

  const isDirty = useMemo(() => {
    if (!settings || !saved) return false;
    return (
      JSON.stringify(settings) !== JSON.stringify(saved) ||
      cfClearance.trim() !== "" ||
      cfCookies.trim() !== "" ||
      clearCfClearance ||
      clearCfCookies
    );
  }, [settings, saved, cfClearance, cfCookies, clearCfClearance, clearCfCookies]);

  const filteredLogs = useMemo(
    () => filterChatGPTLogs(logs, logLevel, logSearch),
    [logs, logLevel, logSearch],
  );

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!settings) return;
    setSaving(true);
    try {
      const updated = await chatgptApi.saveSettings({
        ...settings,
        ...(cfClearance.trim() ? { cf_clearance: cfClearance.trim() } : {}),
        ...(cfCookies.trim() ? { cf_cookies: cfCookies.trim() } : {}),
        ...(clearCfClearance ? { clear_cf_clearance: true } : {}),
        ...(clearCfCookies ? { clear_cf_cookies: true } : {}),
      });
      setSaved(updated);
      setSettings(updated);
      setCfClearance("");
      setCfCookies("");
      setClearCfClearance(false);
      setClearCfCookies(false);
      pushToast(t("chatgpt.config.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleReset = () => {
    if (saved) setSettings(saved);
    setCfClearance("");
    setCfCookies("");
    setClearCfClearance(false);
    setClearCfCookies(false);
  };

  const handleTestProxy = async () => {
    if (!settings) return;
    setTestingProxy(true);
    try {
      const res = await chatgptApi.testProxy(settings.proxy_url);
      pushToast(
        res.ok
          ? t("chatgpt.config.proxyOk", res.status, res.latency_ms)
          : t("chatgpt.config.proxyFail", res.error || t("status.error")),
        res.ok ? "ok" : "bad",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setTestingProxy(false);
    }
  };

  const handleCopyLogs = async () => {
    const text = filteredLogs
      .map((row) => `${row.time} [${row.level.toUpperCase()}] ${row.message}`)
      .join("\n");
    if (!text) return;
    try {
      await copyText(text);
      setCopiedLogs(true);
      pushToast(t("chatgpt.config.logsCopied"), "ok");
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
          {t("chatgpt.config.sectionCore")}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.defaultModel")}
            </span>
            <input
              type="text"
              value={settings.default_model}
              onChange={(e) => setSettings({ ...settings, default_model: e.target.value })}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.thinkingEffort")}
            </span>
            <select
              value={settings.thinking_effort}
              onChange={(e) => setSettings({ ...settings, thinking_effort: e.target.value })}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
            >
              <option value="auto">{t("chatgpt.config.effortAuto")}</option>
              <option value="low">low</option>
              <option value="medium">medium</option>
              <option value="high">high</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.timeoutSec")}
            </span>
            <input
              type="number"
              min={15}
              value={settings.timeout_sec}
              onChange={(e) =>
                setSettings({ ...settings, timeout_sec: Number(e.target.value) || 180 })
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs tabular-nums text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.refreshInterval")}
            </span>
            <input
              type="number"
              min={1}
              value={settings.refresh_interval_min}
              onChange={(e) =>
                setSettings({ ...settings, refresh_interval_min: Number(e.target.value) || 30 })
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs tabular-nums text-[var(--text-1)]"
            />
          </label>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] font-medium text-[var(--text-2)]">
            {t("chatgpt.config.proxyUrl")}
          </span>
          <div className="flex gap-1.5">
            <input
              type="text"
              value={settings.proxy_url}
              onChange={(e) => setSettings({ ...settings, proxy_url: e.target.value })}
              placeholder="http://127.0.0.1:7890"
              className="h-8 flex-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
            <button
              type="button"
              disabled={testingProxy}
              onClick={() => void handleTestProxy()}
              className="inline-flex h-8 shrink-0 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <Activity className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("chatgpt.config.testProxy")}</span>
            </button>
          </div>
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] font-medium text-[var(--text-2)]">
            {t("chatgpt.config.systemPrompt")}
          </span>
          <textarea
            rows={2}
            value={settings.system_prompt}
            onChange={(e) => setSettings({ ...settings, system_prompt: e.target.value })}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2.5 text-xs text-[var(--text-1)]"
          />
        </label>
      </div>

      <div className="space-y-2.5">
        <div className="text-xs font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
          {t("chatgpt.config.sectionClearance")}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.clearanceMode")}
            </span>
            <select
              value={settings.clearance_mode}
              onChange={(e) => {
                const v = e.target.value;
                setSettings({
                  ...settings,
                  clearance_mode: v === "manual" || v === "flaresolverr" ? v : "none",
                });
              }}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
            >
              <option value="none">{t("chatgpt.config.clearanceNone")}</option>
              <option value="manual">{t("chatgpt.config.clearanceManual")}</option>
              <option value="flaresolverr">{t("chatgpt.config.clearanceFlare")}</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.flaresolverrUrl")}
            </span>
            <input
              type="url"
              value={settings.flaresolverr_url}
              onChange={(e) => setSettings({ ...settings, flaresolverr_url: e.target.value })}
              placeholder="http://127.0.0.1:8191/v1"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1 sm:col-span-2">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("chatgpt.config.clearanceUa")}
            </span>
            <input
              type="text"
              value={settings.clearance_user_agent}
              onChange={(e) => setSettings({ ...settings, clearance_user_agent: e.target.value })}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-[var(--text-2)]">
                {t("chatgpt.config.cfClearance")}
              </span>
              {settings.cf_clearance_configured && (
                <button
                  type="button"
                  onClick={() => setClearCfClearance((v) => !v)}
                  className="text-[11px] text-[var(--bad)] hover:underline"
                >
                  {clearCfClearance ? t("common.undo") : t("chatgpt.config.clearSecret")}
                </button>
              )}
            </div>
            <input
              type="password"
              value={cfClearance}
              onChange={(e) => setCfClearance(e.target.value)}
              placeholder={
                settings.cf_clearance_configured && !clearCfClearance
                  ? t("chatgpt.config.secretSaved")
                  : ""
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
          <label className="block space-y-1">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-[var(--text-2)]">
                {t("chatgpt.config.cfCookies")}
              </span>
              {settings.cf_cookies_configured && (
                <button
                  type="button"
                  onClick={() => setClearCfCookies((v) => !v)}
                  className="text-[11px] text-[var(--bad)] hover:underline"
                >
                  {clearCfCookies ? t("common.undo") : t("chatgpt.config.clearSecret")}
                </button>
              )}
            </div>
            <input
              type="password"
              value={cfCookies}
              onChange={(e) => setCfCookies(e.target.value)}
              placeholder={
                settings.cf_cookies_configured && !clearCfCookies
                  ? t("chatgpt.config.secretSaved")
                  : ""
              }
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
        </div>
      </div>

      <div className="space-y-2">
        <div className="text-xs font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-1.5">
          {t("chatgpt.config.sectionRefresh")}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
          {(
            [
              ["auto_refresh", t("chatgpt.config.autoRefresh")],
              ["auto_remove_invalid", t("chatgpt.config.autoRemoveInvalid")],
              ["remove_conversation", t("chatgpt.config.removeConversation")],
              ["debug", t("chatgpt.config.debug")],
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
            <span>{t("chatgpt.config.reset")}</span>
          </button>
          <button
            type="submit"
            disabled={saving || !settings}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("chatgpt.config.save")}</span>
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
            {t("chatgpt.config.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("chatgpt.config.subtitle")}</p>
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
              <span>{t("chatgpt.config.reset")}</span>
            </button>
            <button
              type="submit"
              disabled={saving || !settings}
              className="btn-primary h-8 px-3.5 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{saving ? t("common.saving") : t("chatgpt.config.save")}</span>
            </button>
          </div>
        </form>

        <section className="xl:col-span-7 panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 border-b border-[var(--border-1)] px-3.5 py-2 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <h2 className="text-xs font-semibold text-[var(--text-1)]">
                {t("chatgpt.config.logsTitle")}
              </h2>
              <StatusTag tone={logsLive ? "ok" : "neutral"} className="font-mono">
                {logsLive ? t("chatgpt.config.logsLive") : t("chatgpt.config.logsPaused")}
              </StatusTag>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <div className="relative w-44">
                <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
                <input
                  type="text"
                  value={logSearch}
                  onChange={(e) => setLogSearch(e.target.value)}
                  placeholder={t("chatgpt.config.logsSearchPlaceholder")}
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
                    {lv === "all" ? t("chatgpt.accounts.filterAll") : lv}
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
                <span>{t("chatgpt.config.logsCopy")}</span>
              </button>
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-auto p-3 font-mono text-[11px] leading-relaxed">
            {filteredLogs.length === 0 ? (
              <div className="py-10 text-center font-sans text-xs text-[var(--text-3)]">
                {t("chatgpt.config.logsEmpty")}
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
