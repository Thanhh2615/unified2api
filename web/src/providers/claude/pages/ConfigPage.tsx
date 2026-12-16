import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { AlertTriangle, CheckCircle2, History, RefreshCw, RotateCw } from "lucide-react";
import { claudeApi } from "../api";
import { ChangelogModal } from "../components/ChangelogModal";
import { hasMirrorRestartChange } from "../helpers";
import type { ClaudeConfigView, ClaudeVersionInfo } from "../types";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";

export function ClaudeConfigPage({
  embedded = false,
  onRequestRestart,
}: {
  embedded?: boolean;
  onRequestRestart?: (reason?: string) => void;
} = {}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [cfg, setCfg] = useState<ClaudeConfigView | null>(null);
  const [savedMirror, setSavedMirror] = useState<ClaudeConfigView["mirror"] | null>(null);
  const [serverRestartRequired, setServerRestartRequired] = useState(false);
  const [serverRestartFields, setServerRestartFields] = useState<string[]>([]);
  const [versionInfo, setVersionInfo] = useState<ClaudeVersionInfo | null>(null);
  const [changelogOpen, setChangelogOpen] = useState(false);
  const [saving, setSaving] = useState(false);

  const load = useCallback(async () => {
    try {
      const [cRes, vRes] = await Promise.all([claudeApi.getConfig(), claudeApi.getVersion()]);
      setCfg(cRes.config);
      setSavedMirror({ ...cRes.config.mirror });
      setServerRestartRequired(Boolean(cRes.restart_required));
      setServerRestartFields(cRes.restart_fields ?? []);
      setVersionInfo(vRes);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  }, [pushToast, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const draftMirrorChanges = useMemo(
    () => hasMirrorRestartChange(savedMirror, cfg?.mirror ?? null),
    [savedMirror, cfg?.mirror],
  );

  const restartFields = useMemo(() => {
    const merged = new Set<string>();
    if (serverRestartRequired) {
      for (const f of serverRestartFields) merged.add(f);
    }
    for (const f of draftMirrorChanges) merged.add(f);
    return Array.from(merged);
  }, [serverRestartRequired, serverRestartFields, draftMirrorChanges]);

  const showRestartBanner = serverRestartRequired || draftMirrorChanges.length > 0;

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!cfg) return;
    setSaving(true);
    try {
      const res = await claudeApi.saveConfig(cfg);
      setCfg(res.config);
      setSavedMirror({ ...res.config.mirror });
      setServerRestartRequired(Boolean(res.restart_required));
      setServerRestartFields(res.restart_fields ?? []);
      pushToast(t("claude.config.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  if (!cfg) {
    return (
      <div className="flex-1 flex items-center justify-center p-6 text-[13px] text-[var(--text-3)]">
        {t("common.loading")}
      </div>
    );
  }

  return (
    <form onSubmit={handleSubmit} className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className={`shrink-0 flex flex-wrap items-center gap-2 ${embedded ? "justify-end" : "justify-between"}`}>
        {!embedded && (
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("claude.config.title")}
          </h1>
        )}
        <div className="flex flex-wrap items-center gap-1.5">
          {versionInfo?.version && (
            <Badge tone={versionInfo.update_available ? "warn" : "neutral"} className="font-mono tabular-nums">
              {t("claude.config.engineVersion")}: {versionInfo.version}
            </Badge>
          )}
          <button
            type="button"
            onClick={() => void load()}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-7 w-7 items-center justify-center"
          >
            <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.5} />
          </button>
          <button
            type="button"
            onClick={() => setChangelogOpen(true)}
            className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <History className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("claude.config.versionHistory")}</span>
          </button>
          <button
            type="submit"
            disabled={saving}
            className="btn-primary inline-flex h-7 items-center px-3 text-xs font-medium disabled:opacity-60"
          >
            {saving ? t("common.saving") : t("common.save")}
          </button>
        </div>
      </div>

      {showRestartBanner && (
        <div
          role="status"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--warn)] bg-[var(--warn-bg)] px-3 py-2 flex flex-wrap items-center gap-2 text-xs text-[var(--warn)]"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" strokeWidth={1.5} />
          <span className="font-medium">{t("claude.config.mirrorRestartWarn")}</span>
          {restartFields.length > 0 && (
            <div className="flex flex-wrap items-center gap-1">
              {restartFields.map((field) => (
                <code
                  key={field}
                  className="rounded-[var(--r-sm)] border border-[var(--warn)]/30 bg-[var(--surface)]/70 px-1.5 py-0.5 font-mono text-[11px] text-[var(--warn)]"
                >
                  {field}
                </code>
              ))}
            </div>
          )}
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start">
          <section className="panel-surface p-3.5 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("claude.config.generalSection")}
              </h2>
              <span className="inline-flex items-center gap-1 text-[11px] text-[var(--ok)]">
                <CheckCircle2 className="h-3 w-3 shrink-0" strokeWidth={1.5} />
                <span>{t("claude.config.instantNote")}</span>
              </span>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1 sm:col-span-2">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.proxy")}</span>
                <input
                  type="text"
                  value={cfg.proxy}
                  onChange={(e) => setCfg({ ...cfg, proxy: e.target.value })}
                  placeholder={t("claude.config.proxyPlaceholder")}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1 sm:col-span-2">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.ucHost")}</span>
                <input
                  type="text"
                  value={cfg.web_uc_host}
                  onChange={(e) => setCfg({ ...cfg, web_uc_host: e.target.value })}
                  placeholder="uc.localhost"
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.statusInterval")}</span>
                <input
                  type="number"
                  min={21600}
                  value={cfg.status_check_interval_seconds}
                  placeholder={t("claude.config.intervalPlaceholder")}
                  onChange={(e) =>
                    setCfg({ ...cfg, status_check_interval_seconds: Number(e.target.value) || 21600 })
                  }
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.retryCount")}</span>
                <input
                  type="number"
                  min={0}
                  max={8}
                  value={cfg.retry_count}
                  placeholder={t("claude.config.retryPlaceholder")}
                  onChange={(e) => setCfg({ ...cfg, retry_count: Number(e.target.value) || 0 })}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>

              <label className="space-y-1 sm:col-span-2">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.maxHistory")}</span>
                <input
                  type="number"
                  min={1000}
                  value={cfg.max_chat_history_length}
                  placeholder="12000"
                  onChange={(e) =>
                    setCfg({ ...cfg, max_chat_history_length: Number(e.target.value) || 12000 })
                  }
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>
          </section>

          <div className="flex flex-col gap-2.5">
            <section className="panel-surface p-3.5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("claude.config.behaviorSection")}
                </h2>
                <span className="inline-flex items-center gap-1 text-[11px] text-[var(--ok)]">
                  <CheckCircle2 className="h-3 w-3 shrink-0" strokeWidth={1.5} />
                  <span>{t("claude.config.instantNote")}</span>
                </span>
              </div>
              <div className="flex flex-col gap-2">
                <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={cfg.chat_delete}
                    onChange={(e) => setCfg({ ...cfg, chat_delete: e.target.checked })}
                  />
                  <span>{t("claude.config.deleteChat")}</span>
                </label>
                <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={cfg.remove_invalid_account}
                    onChange={(e) => setCfg({ ...cfg, remove_invalid_account: e.target.checked })}
                  />
                  <span>{t("claude.config.removeInvalid")}</span>
                </label>
                <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={cfg.detailed_api_log}
                    onChange={(e) => setCfg({ ...cfg, detailed_api_log: e.target.checked })}
                  />
                  <span>{t("claude.config.detailedLog")}</span>
                </label>
              </div>
            </section>

            <section className="panel-surface p-3.5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("claude.config.mirrorSection")}
                </h2>
                {showRestartBanner && (
                  <div className="flex items-center gap-2">
                    <Badge tone="warn">
                      <AlertTriangle className="h-3 w-3" strokeWidth={1.5} />
                      <span>{restartFields.join(", ") || "mirror"}</span>
                    </Badge>
                    {serverRestartRequired && onRequestRestart && (
                      <button
                        type="button"
                        onClick={() => onRequestRestart(t("hub.settings.restartNotice", restartFields.join(", ") || "mirror"))}
                        className="btn-secondary inline-flex h-7 items-center gap-1 border-[var(--warn-border)] px-2 text-[11px] font-medium text-[var(--warn-text)]"
                      >
                        <RotateCw className="h-3 w-3" strokeWidth={1.5} />
                        <span>{t("hub.restart.btnShort")}</span>
                      </button>
                    )}
                  </div>
                )}
              </div>
              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={cfg.mirror.enabled}
                  onChange={(e) => setCfg({ ...cfg, mirror: { ...cfg.mirror, enabled: e.target.checked } })}
                />
                <span>{t("claude.config.mirrorEnabled")}</span>
              </label>
              <label className="block space-y-1">
                <span className="block text-xs font-medium text-[var(--text-2)]">{t("claude.config.mirrorListen")}</span>
                <input
                  type="text"
                  value={cfg.mirror.listen}
                  placeholder="127.0.0.1:8789"
                  onChange={(e) => setCfg({ ...cfg, mirror: { ...cfg.mirror, listen: e.target.value } })}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={cfg.mirror.legacy_api_enabled}
                  onChange={(e) =>
                    setCfg({ ...cfg, mirror: { ...cfg.mirror, legacy_api_enabled: e.target.checked } })
                  }
                />
                <span>{t("claude.config.mirrorLegacyApi")}</span>
              </label>
            </section>
          </div>
        </div>
      </div>

      <ChangelogModal
        open={changelogOpen}
        onClose={() => setChangelogOpen(false)}
        initialVersion={versionInfo}
        onVersionUpdate={setVersionInfo}
      />
    </form>
  );
}
