import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
} from "lucide-react";
import { codebuddyApi } from "../api";
import type { CodeBuddyLogEntry, CodeBuddySettings } from "../types";
import { filterCodeBuddyLogs } from "../helpers";
import {
  formatLogTime,
  normalizeLogLevel,
  truncateLogLine,
} from "../../_shared/freekit/diagnosticLogs";
import { getLogsText } from "../../_shared/freekit/logsText";
import { useI18n } from "../../../i18n";
import { copyText, formatDateTime } from "../../../lib/format";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function CodeBuddyConfigLogsPage({ embedded = false }: { embedded?: boolean }) {
  const { t, lang, locale } = useI18n();
  const copy = useMemo(() => getLogsText(lang), [lang]);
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
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(() => new Set());
  const [copiedRowKey, setCopiedRowKey] = useState<string | null>(null);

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

  const filteredLogsWithKeys = useMemo(() => {
    const filtered = filterCodeBuddyLogs(logs, logLevel, logSearch);
    const occurrences = new Map<string, number>();
    return filtered.map((entry) => {
      const base = `${entry.time}|${entry.level}|${entry.message}`;
      const occ = occurrences.get(base) ?? 0;
      occurrences.set(base, occ + 1);
      return { entry, key: `${base}:${occ}` };
    });
  }, [logs, logLevel, logSearch]);

  const toggleRow = (rowKey: string) => {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(rowKey)) next.delete(rowKey);
      else next.add(rowKey);
      return next;
    });
  };

  const handleCopyRow = async (rowKey: string, text: string) => {
    const ok = await copyText(text);
    if (ok) {
      setCopiedRowKey(rowKey);
      window.setTimeout(() => {
        setCopiedRowKey((curr) => (curr === rowKey ? null : curr));
      }, 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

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
    const text = filteredLogsWithKeys
      .map(({ entry: row }) => `${row.time} [${row.level.toUpperCase()}] ${row.message}`)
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

  const runtimeSection = settings && (
    <div className="space-y-3">
      <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
        {t("codebuddy.config.sectionRuntime")}
      </h2>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("codebuddy.config.defaultRegion")}
          </span>
          <select
            value={settings.default_region}
            onChange={(e) =>
              setSettings({ ...settings, default_region: e.target.value === "cn" ? "cn" : "intl" })
            }
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          >
            <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
            <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
          </select>
        </label>
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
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
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          >
            <option value="expose">{t("codebuddy.config.newModelsExpose")}</option>
            <option value="hide">{t("codebuddy.config.newModelsHide")}</option>
          </select>
        </label>
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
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
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs tabular-nums text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>
        <div className="space-y-1 sm:col-span-2">
          <label htmlFor="codebuddy-proxy-url" className="block text-xs font-medium text-[var(--text-2)]">
            {t("codebuddy.config.proxyUrl")}
          </label>
          <div className="flex gap-1.5">
            <input
              id="codebuddy-proxy-url"
              type="text"
              value={settings.proxy_url}
              onChange={(e) => setSettings({ ...settings, proxy_url: e.target.value })}
              placeholder="http://127.0.0.1:7890"
              className="h-8 flex-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
            <button
              type="button"
              disabled={testingProxy}
              onClick={() => void handleTestProxy()}
              className="btn-soft-blue inline-flex h-8 shrink-0 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("codebuddy.config.testProxy")}</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  );

  const policySection = settings && (
    <div className="space-y-3">
      <h2 className="text-sm font-semibold text-[var(--text-1)] border-b border-[var(--border-1)] pb-2">
        {t("codebuddy.config.sectionPolicy")}
      </h2>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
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
            className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer select-none"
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
  );

  const configFields = settings && (
    <div className="space-y-4">
      {runtimeSection}
      {policySection}
    </div>
  );

  if (embedded) {
    return (
      <form onSubmit={handleSave} className="flex-1 min-h-0 flex flex-col gap-2.5">
        <div className="shrink-0 flex items-center justify-end gap-1.5">
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
          </button>
          <button
            type="button"
            disabled={!isDirty || saving}
            onClick={handleReset}
            className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("codebuddy.config.reset")}</span>
          </button>
          <button
            type="submit"
            disabled={saving || !settings}
            className="btn-primary inline-flex h-7 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{saving ? t("common.saving") : t("codebuddy.config.save")}</span>
          </button>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start">
            <section className="panel-surface p-3.5">{runtimeSection}</section>
            <section className="panel-surface p-3.5">{policySection}</section>
          </div>
        </div>
      </form>
    );
  }

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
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
          className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
        >
          <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.5} />
          <span>{t("common.refresh")}</span>
        </button>
      </header>

      <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
        <div className="grid grid-cols-1 xl:grid-cols-12 gap-2.5 items-start">
          <form
            onSubmit={handleSave}
            className="xl:col-span-5 panel-surface overflow-hidden"
          >
            <div className="p-4">{configFields}</div>
            <div className="border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5 flex items-center justify-end gap-2">
              <button
                type="button"
                disabled={!isDirty || saving}
                onClick={handleReset}
                className="btn-secondary inline-flex h-8 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-50"
              >
                <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("codebuddy.config.reset")}</span>
              </button>
              <button
                type="submit"
                disabled={saving || !settings}
                className="btn-primary h-8 px-3.5 text-xs font-medium inline-flex items-center gap-1.5 disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{saving ? t("common.saving") : t("codebuddy.config.save")}</span>
              </button>
            </div>
          </form>

          <section className="xl:col-span-7 panel-surface flex flex-col min-h-[340px] xl:max-h-[calc(100vh-148px)] overflow-hidden">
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
                  <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.5} />
                  <input
                    type="text"
                    value={logSearch}
                    onChange={(e) => setLogSearch(e.target.value)}
                    placeholder={t("codebuddy.config.logsSearchPlaceholder")}
                    className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-6 pr-2 text-[11px] text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                </div>

                <div className="seg-track inline-flex h-7 items-center gap-0.5 p-0.5">
                  {(["all", "info", "warn", "error"] as const).map((lv) => (
                    <button
                      key={lv}
                      type="button"
                      onClick={() => setLogLevel(lv)}
                      className={`seg-tab inline-flex h-6 items-center px-1.5 text-[11px] transition-colors ${
                        logLevel === lv
                          ? "seg-tab-active font-semibold"
                          : "font-medium"
                      }`}
                    >
                      {lv === "all" ? t("codebuddy.accounts.filterAll") : lv}
                    </button>
                  ))}
                </div>

                <button
                  type="button"
                  onClick={() => setLogsLive((v) => !v)}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium"
                >
                  <StatusBar tone={logsLive ? "ok" : "neutral"} size="xs" />
                  {logsLive ? <Pause className="h-3 w-3" strokeWidth={1.5} /> : <Play className="h-3 w-3" strokeWidth={1.5} />}
                </button>

                <button
                  type="button"
                  disabled={filteredLogsWithKeys.length === 0}
                  onClick={() => void handleCopyLogs()}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                >
                  {copiedLogs ? <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} /> : <Copy className="h-3 w-3" strokeWidth={1.5} />}
                  <span>{t("codebuddy.config.logsCopy")}</span>
                </button>
              </div>
            </div>

            <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border-1)] font-mono text-[11px]">
              {filteredLogsWithKeys.length === 0 ? (
                <div className="py-10 text-center font-sans text-xs text-[var(--text-3)]">
                  {t("codebuddy.config.logsEmpty")}
                </div>
              ) : (
                filteredLogsWithKeys.map(({ entry, key }) => {
                  const lvl = normalizeLogLevel(entry.level);
                  const lvlTone = lvl === "error" ? "bad" : lvl === "warn" || lvl === "warning" ? "warn" : "neutral";
                  const isExpanded = expandedKeys.has(key);
                  return (
                    <div key={key} className={isExpanded ? "bg-[var(--surface-2)]/40" : ""}>
                      <button
                        type="button"
                        aria-expanded={isExpanded}
                        onClick={() => toggleRow(key)}
                        className={`w-full flex items-center gap-2 px-3 py-1.5 text-left transition-colors ${
                          isExpanded ? "bg-[var(--accent-soft)]/50" : "hover:bg-[var(--surface-2)]"
                        }`}
                      >
                        <span
                          title={formatDateTime(entry.time, locale)}
                          className="w-16 shrink-0 text-[var(--text-3)] tabular-nums whitespace-nowrap"
                        >
                          {formatLogTime(entry.time, locale)}
                        </span>
                        <StatusTag tone={lvlTone} className="shrink-0">
                          {(lvl || "info").toUpperCase()}
                        </StatusTag>
                        <span className="min-w-0 flex-1 truncate text-[var(--text-1)]">
                          {truncateLogLine(entry.message, 160)}
                        </span>
                        {isExpanded ? (
                          <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                        )}
                      </button>

                      {isExpanded && (
                        <div className="border-t border-[var(--border-1)] bg-[var(--surface-2)]/65 px-3 py-2.5 space-y-2 font-sans">
                          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-2)]">
                            <span className="font-mono tabular-nums">
                              {copy.metaTime}: {formatDateTime(entry.time, locale)} ({entry.time})
                            </span>
                            <button
                              type="button"
                              onClick={() => void handleCopyRow(key, entry.message)}
                              className="btn-secondary inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium"
                            >
                              {copiedRowKey === key ? (
                                <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.5} />
                              ) : (
                                <Copy className="h-3 w-3" strokeWidth={1.5} />
                              )}
                              <span>{copiedRowKey === key ? copy.copiedPayload : copy.copyPayload}</span>
                            </button>
                          </div>
                          <pre className="m-0 max-h-56 overflow-auto rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)] whitespace-pre-wrap break-words">
                            {entry.message}
                          </pre>
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          </section>
        </div>
      </div>
    </div>
  );
}
