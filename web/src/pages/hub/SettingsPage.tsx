import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  Download,
  FolderOpen,
  GitBranch,
  Globe,
  Lock,
  LockOpen,
  Plus,
  RefreshCw,
  RotateCw,
  Save,
  ShieldCheck,
  SlidersHorizontal,
  Trash2,
  Upload,
} from "lucide-react";
import { apiRequest, updateRevealPolicy } from "../../lib/api";
import { formatDateTime } from "../../lib/format";
import { useSecurityPolicy } from "../../lib/securityPolicy";
import { useI18n } from "../../i18n";
import { useToast } from "../../components/Toast";
import { Badge } from "../../components/Badge";
import { PromptModal } from "../../components/ConfirmModal";
import { StatusTag } from "../../components/StatusIndicator";
import { DataTransferModal, type DataTransferMode } from "../../components/DataTransferModal";
import { TunnelPublishPanel } from "../../components/TunnelPublishPanel";
import type { HubSettingsView, RoutingRule, SessionInfo } from "../../types/hub";

export type HubSettingsTab = "general" | "routing" | "publish" | "account";

const DEFAULT_SEARCH_ORDER = ["gemini", "brave", "exa", "tavily"] as const;

export interface HubSettingsDraftSnapshot {
  gatewayListen: string;
  webuiListen: string;
  webuiEnabled: boolean;
  defaultProvider: string;
  priorityText: string;
  crossFailover: boolean;
  exposePrefixed: boolean;
  rules: RoutingRule[];
  searchEnabled: boolean;
  searchOrderText: string;
  searchTimeout: number;
  braveKey: string;
  exaKey: string;
  tavilyKey: string;
}

export function hasHubSettingsUnsavedChanges(
  settings: HubSettingsView | null,
  draft: HubSettingsDraftSnapshot,
): boolean {
  if (!settings) return false;
  const baselineOrder = (
    settings.search?.order?.length ? settings.search.order : DEFAULT_SEARCH_ORDER
  ).join(", ");
  return (
    draft.gatewayListen !== settings.gateway_listen ||
    draft.webuiListen !== settings.webui_listen ||
    draft.webuiEnabled !== settings.webui_enabled ||
    draft.defaultProvider !== settings.routing.default_provider ||
    draft.priorityText !== (settings.routing.priority ?? []).join(", ") ||
    draft.crossFailover !== settings.routing.cross_failover ||
    draft.exposePrefixed !== settings.routing.expose_prefixed_models ||
    JSON.stringify(draft.rules) !== JSON.stringify(settings.routing.rules ?? []) ||
    draft.searchEnabled !== (settings.search?.enabled ?? false) ||
    draft.searchOrderText !== baselineOrder ||
    draft.searchTimeout !== (settings.search?.timeout_sec ?? 20) ||
    draft.braveKey.trim() !== "" ||
    draft.exaKey.trim() !== "" ||
    draft.tavilyKey.trim() !== ""
  );
}

export function validateHubSettingsDraft(
  draft: Pick<HubSettingsDraftSnapshot, "searchTimeout">,
): { tab: HubSettingsTab; fieldId: string; messageKey: "hub.settings.searchTimeoutRange" } | null {
  if (
    !Number.isFinite(draft.searchTimeout) ||
    draft.searchTimeout < 3 ||
    draft.searchTimeout > 120
  ) {
    return {
      tab: "routing",
      fieldId: "hub-search-timeout",
      messageKey: "hub.settings.searchTimeoutRange",
    };
  }
  return null;
}

export function HubSettingsPage({
  session,
  onAccountUpdated,
  onRequestRestart,
  onTransferBusyChange,
  initialTab = "general",
}: {
  session: SessionInfo;
  onAccountUpdated: () => void;
  onRequestRestart?: (reason?: string) => void;
  onTransferBusyChange?: (busy: boolean) => void;
  initialTab?: HubSettingsTab;
}) {
  const { t, locale } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();
  const setRequireReauthRef = useRef(setRequireReauthForReveal);
  setRequireReauthRef.current = setRequireReauthForReveal;
  const [tab, setTab] = useState<HubSettingsTab>(initialTab);
  const [settings, setSettings] = useState<HubSettingsView | null>(null);
  const [gatewayListen, setGatewayListen] = useState("");
  const [webuiListen, setWebuiListen] = useState("");
  const [webuiEnabled, setWebuiEnabled] = useState(true);
  const [defaultProvider, setDefaultProvider] = useState("");
  const [priorityText, setPriorityText] = useState("");
  const [crossFailover, setCrossFailover] = useState(false);
  const [exposePrefixed, setExposePrefixed] = useState(false);
  const [rules, setRules] = useState<RoutingRule[]>([]);
  const [saving, setSaving] = useState(false);
  const [searchEnabled, setSearchEnabled] = useState(false);
  const [searchOrderText, setSearchOrderText] = useState(DEFAULT_SEARCH_ORDER.join(", "));
  const [searchTimeout, setSearchTimeout] = useState(20);
  const [braveKey, setBraveKey] = useState("");
  const [exaKey, setExaKey] = useState("");
  const [tavilyKey, setTavilyKey] = useState("");

  const [currentPassword, setCurrentPassword] = useState("");
  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [updatingAccount, setUpdatingAccount] = useState(false);
  const [pendingRevealPolicyTarget, setPendingRevealPolicyTarget] = useState<boolean | null>(null);
  const [updatingRevealPolicy, setUpdatingRevealPolicy] = useState(false);
  const [transferModal, setTransferModal] = useState<{ open: boolean; mode: DataTransferMode }>({
    open: false,
    mode: "export",
  });

  const syncFromView = (res: HubSettingsView) => {
    setSettings(res);
    if (typeof res.require_reauth_for_reveal === "boolean") {
      setRequireReauthRef.current(res.require_reauth_for_reveal);
    }
    setGatewayListen(res.gateway_listen);
    setWebuiListen(res.webui_listen);
    setWebuiEnabled(res.webui_enabled);
    setDefaultProvider(res.routing.default_provider);
    setPriorityText((res.routing.priority ?? []).join(", "));
    setCrossFailover(res.routing.cross_failover);
    setExposePrefixed(res.routing.expose_prefixed_models);
    setRules(res.routing.rules ?? []);
    setSearchEnabled(res.search?.enabled ?? false);
    setSearchOrderText(
      (res.search?.order?.length ? res.search.order : DEFAULT_SEARCH_ORDER).join(", "),
    );
    setSearchTimeout(res.search?.timeout_sec ?? 20);
    setBraveKey("");
    setExaKey("");
    setTavilyKey("");
  };

  const load = useCallback(async () => {
    try {
      const res = await apiRequest<HubSettingsView>("/api/hub/settings");
      syncFromView(res);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : tRef.current("status.error"), "bad");
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    const validationError = validateHubSettingsDraft({ searchTimeout });
    if (validationError) {
      setTab(validationError.tab);
      pushToast(t(validationError.messageKey), "bad");
      window.requestAnimationFrame(() => {
        const el = document.getElementById(validationError.fieldId);
        if (el instanceof HTMLInputElement) {
          el.focus();
          el.select();
        }
      });
      return;
    }
    setSaving(true);
    try {
      const priority = priorityText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await apiRequest<HubSettingsView>("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify({
          gateway_listen: gatewayListen.trim(),
          webui_listen: webuiListen.trim(),
          webui_enabled: webuiEnabled,
          routing: {
            default_provider: defaultProvider.trim(),
            priority,
            rules: rules.filter((r) => r.match.trim() !== "" && r.providers.length > 0),
            cross_failover: crossFailover,
            expose_prefixed_models: exposePrefixed,
          },
          search: {
            enabled: searchEnabled,
            order: searchOrderText
              .split(",")
              .map((s) => s.trim())
              .filter(Boolean),
            timeout_sec: searchTimeout,
            ...(braveKey.trim() ? { brave_key: braveKey.trim() } : {}),
            ...(exaKey.trim() ? { exa_key: exaKey.trim() } : {}),
            ...(tavilyKey.trim() ? { tavily_key: tavilyKey.trim() } : {}),
          },
        }),
      });
      syncFromView(res);
      pushToast(t("hub.settings.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleToggleProvider = async (id: string, enabled: boolean) => {
    try {
      const res = await apiRequest<HubSettingsView>("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify({ provider_toggles: { [id]: enabled } }),
      });
      syncFromView(res);
      pushToast(t("hub.settings.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  };

  const clearSearchKey = async (vendor: "brave" | "exa" | "tavily") => {
    try {
      const body = { search: { [`${vendor}_key`]: "" } };
      const res = await apiRequest<HubSettingsView>("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify(body),
      });
      syncFromView(res);
      pushToast(t("hub.settings.searchKeyCleared"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  };

  const handleReload = async () => {
    try {
      const res = await apiRequest<HubSettingsView>("/api/hub/config/reload", { method: "POST" });
      await load();
      if (res?.pool_sync_warning) {
        pushToast(res.pool_sync_warning, "bad");
      } else {
        pushToast(t("hub.settings.reloaded"), "ok");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  };

  const handleUpdateAccount = async (e: FormEvent) => {
    e.preventDefault();
    setUpdatingAccount(true);
    try {
      await apiRequest("/api/hub/account", {
        method: "PUT",
        body: JSON.stringify({
          current_password: currentPassword,
          username: newUsername.trim() || undefined,
          new_password: newPassword || undefined,
        }),
      });
      pushToast(t("hub.settings.accountUpdated"), "ok");
      onAccountUpdated();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setUpdatingAccount(false);
    }
  };

  const revealReauthEnabled = settings?.require_reauth_for_reveal ?? requireReauthForReveal;

  const handleRevealPolicySubmit = async (password: string) => {
    if (pendingRevealPolicyTarget === null) return;
    const targetValue = pendingRevealPolicyTarget;
    if (!password.trim()) {
      pushToast(t("hub.settings.revealPolicy.passwordRequired"), "bad");
      return;
    }
    setUpdatingRevealPolicy(true);
    try {
      const res = await updateRevealPolicy({
        password,
        require_reauth_for_reveal: targetValue,
      });
      const applied = Boolean(res.require_reauth_for_reveal);
      setRequireReauthForReveal(applied);
      setSettings((prev) =>
        prev ? { ...prev, require_reauth_for_reveal: applied } : prev,
      );
      setPendingRevealPolicyTarget(null);
      pushToast(
        applied
          ? t("hub.settings.revealPolicy.enabledToast")
          : t("hub.settings.revealPolicy.disabledToast"),
        "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setUpdatingRevealPolicy(false);
    }
  };

  const mirrorEntries = Object.entries(settings?.effective?.mirrors ?? {}).filter(([, addr]) => Boolean(addr));

  const hasUnsavedChanges = useMemo(
    () =>
      hasHubSettingsUnsavedChanges(settings, {
        gatewayListen,
        webuiListen,
        webuiEnabled,
        defaultProvider,
        priorityText,
        crossFailover,
        exposePrefixed,
        rules,
        searchEnabled,
        searchOrderText,
        searchTimeout,
        braveKey,
        exaKey,
        tavilyKey,
      }),
    [
      braveKey,
      crossFailover,
      defaultProvider,
      exaKey,
      exposePrefixed,
      gatewayListen,
      priorityText,
      rules,
      searchEnabled,
      searchOrderText,
      searchTimeout,
      settings,
      tavilyKey,
      webuiEnabled,
      webuiListen,
    ],
  );

  const settingsTabs: ReadonlyArray<{
    id: HubSettingsTab;
    label: string;
    icon: typeof SlidersHorizontal;
  }> = [
    { id: "general", label: t("hub.settings.tab.general"), icon: SlidersHorizontal },
    { id: "routing", label: t("hub.settings.tab.routing"), icon: GitBranch },
    { id: "publish", label: t("hub.settings.tab.publish"), icon: Globe },
    { id: "account", label: t("hub.settings.tab.account"), icon: ShieldCheck },
  ];

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <form id="hub-settings-form" noValidate onSubmit={handleSave} className="hidden" />

      <div className="shrink-0 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
        <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
          {t("hub.settings.title")}
        </h1>
        <p className="text-xs text-[var(--text-2)]">{t("hub.settings.subtitle")}</p>
      </div>

      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div
          role="tablist"
          aria-label={t("hub.settings.title")}
          className="seg-track inline-flex flex-wrap rounded-[var(--r-md)] p-0.5"
        >
          {settingsTabs.map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(item.id)}
                className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
                  active ? "seg-tab-active font-semibold" : "seg-tab"
                }`}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{item.label}</span>
              </button>
            );
          })}
        </div>

        <div className="flex items-center gap-2">
          {hasUnsavedChanges && <Badge tone="warn">{t("common.unsaved")}</Badge>}
          <button
            type="button"
            onClick={() => void handleReload()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.settings.reloadConfig")}</span>
          </button>
          <button
            type="submit"
            form="hub-settings-form"
            disabled={saving}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{saving ? t("common.saving") : t("common.save")}</span>
          </button>
        </div>
      </div>

      {settings?.restart_required && (
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 text-xs text-[var(--warn)]">
          <span>{t("hub.settings.restartNotice", settings.restart_fields.join(", "))}</span>
          {onRequestRestart && (
            <button
              type="button"
              onClick={() =>
                onRequestRestart(t("hub.settings.restartNotice", settings.restart_fields.join(", ")))
              }
              className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              <RotateCw className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.restart.btnShort")}</span>
            </button>
          )}
        </div>
      )}

      <div className="flex-1 min-h-0 flex flex-col">
        {/* Tab 1: General & Ports (default; contains Listeners, Data Backup & Restore, Provider Toggles) */}
        <div
          className={
            tab === "general"
              ? "flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start overflow-y-auto lg:overflow-y-auto pr-0.5"
              : "hidden"
          }
        >
          <div className="flex flex-col gap-2.5 min-w-0">
            <section className="panel-surface p-3 space-y-2.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.settings.listeners")}</h2>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <label className="space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">{t("hub.settings.gatewayListen")}</span>
                  <input
                    type="text"
                    form="hub-settings-form"
                    value={gatewayListen}
                    onChange={(e) => setGatewayListen(e.target.value)}
                    className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>
                <label className="space-y-1">
                  <span className="block text-xs text-[var(--text-2)]">{t("hub.settings.webuiListen")}</span>
                  <input
                    type="text"
                    form="hub-settings-form"
                    value={webuiListen}
                    onChange={(e) => setWebuiListen(e.target.value)}
                    className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </label>
              </div>
              <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                <input
                  type="checkbox"
                  form="hub-settings-form"
                  className="u-checkbox"
                  checked={webuiEnabled}
                  onChange={(e) => setWebuiEnabled(e.target.checked)}
                />
                <span>{t("hub.settings.webuiEnabled")}</span>
              </label>

              <div className="space-y-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 text-xs">
                {settings?.effective && (
                  <div className="font-mono text-[var(--text-2)] tabular-nums">
                    {t(
                      "hub.settings.effectiveRuntime",
                      settings.effective.gateway_listen,
                      settings.effective.webui_listen,
                    )}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-1.5 text-[var(--text-2)]">
                  <FolderOpen className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
                  <span className="text-[11px] font-medium text-[var(--text-3)]">
                    {t("hub.settings.dataDir")}:
                  </span>
                  <code className="font-mono text-[11px] text-[var(--text-1)] break-all">
                    {settings?.data_dir || "—"}
                  </code>
                </div>

                <div className="flex flex-wrap items-center gap-1.5 text-[var(--text-2)]">
                  <span className="text-[11px] font-medium text-[var(--text-3)]">
                    {t("hub.settings.mirrorsRuntime")}:
                  </span>
                  {mirrorEntries.length === 0 ? (
                    <span className="text-[11px] text-[var(--text-3)]">{t("common.none")}</span>
                  ) : (
                    mirrorEntries.map(([pid, addr]) => (
                      <Badge key={pid} tone="neutral">
                        <span className="font-mono tabular-nums">
                          {pid}: {addr}
                        </span>
                      </Badge>
                    ))
                  )}
                </div>
              </div>
            </section>

            <section className="panel-surface p-3 space-y-2.5">
              <div className="min-w-0 space-y-0.5">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("hub.settings.dataTransfer.title")}
                </h2>
                <p className="text-xs leading-relaxed text-[var(--text-2)]">
                  {t("hub.settings.dataTransfer.desc")}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => setTransferModal({ open: true, mode: "export" })}
                  className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                >
                  <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("hub.settings.dataTransfer.exportBtn")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setTransferModal({ open: true, mode: "import" })}
                  className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                >
                  <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("hub.settings.dataTransfer.importBtn")}</span>
                </button>
              </div>
            </section>
          </div>

          <section className="panel-surface p-3 space-y-2.5 min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.settings.providersToggle")}
            </h2>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              {(settings?.providers ?? []).map((p) => (
                <div key={p.id} className="panel-subtle flex items-center justify-between px-3 py-2">
                  <div className="min-w-0">
                    <div className="text-xs font-medium text-[var(--text-1)] truncate">{p.name}</div>
                    <div className="font-mono text-[11px] text-[var(--text-3)]">{p.id}</div>
                  </div>
                  <button
                    type="button"
                    onClick={() => void handleToggleProvider(p.id, !p.enabled)}
                    className={`inline-flex h-7 items-center px-2.5 text-xs font-medium ${
                      p.enabled ? "btn-soft-emerald" : "btn-secondary"
                    }`}
                  >
                    {p.enabled ? t("common.enabled") : t("common.disabled")}
                  </button>
                </div>
              ))}
            </div>
          </section>
        </div>

        {/* Tab 2: Routing Rules (full-height scrollable) & Web Search */}
        <div
          className={
            tab === "routing"
              ? "flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-[1.35fr_1fr] gap-2.5"
              : "hidden"
          }
        >
          <section className="panel-surface p-3 flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
            <h2 className="shrink-0 text-sm font-semibold text-[var(--text-1)]">
              {t("hub.settings.routing")}
            </h2>
            <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.settings.defaultProvider")}
                </span>
                <select
                  form="hub-settings-form"
                  value={defaultProvider}
                  onChange={(e) => setDefaultProvider(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  {(settings?.providers ?? []).map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name} ({p.id})
                    </option>
                  ))}
                </select>
              </label>
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">{t("hub.settings.priority")}</span>
                <input
                  type="text"
                  form="hub-settings-form"
                  value={priorityText}
                  onChange={(e) => setPriorityText(e.target.value)}
                  placeholder="claude, cmdcode, opencode"
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>

            <div className="shrink-0 flex flex-wrap gap-x-4 gap-y-1.5">
              <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                <input
                  type="checkbox"
                  form="hub-settings-form"
                  className="u-checkbox"
                  checked={crossFailover}
                  onChange={(e) => setCrossFailover(e.target.checked)}
                />
                <span>{t("hub.settings.crossFailover")}</span>
              </label>
              <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                <input
                  type="checkbox"
                  form="hub-settings-form"
                  className="u-checkbox"
                  checked={exposePrefixed}
                  onChange={(e) => setExposePrefixed(e.target.checked)}
                />
                <span>{t("hub.settings.exposePrefixed")}</span>
              </label>
            </div>

            <div className="flex-1 min-h-0 flex flex-col gap-1.5 pt-2 border-t border-[var(--border-1)]">
              <div className="shrink-0 flex items-center justify-between">
                <span className="text-xs font-medium text-[var(--text-1)]">{t("hub.settings.rules")}</span>
                <button
                  type="button"
                  onClick={() => setRules((prev) => [...prev, { match: "", providers: [] }])}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
                >
                  <Plus className="h-3 w-3" strokeWidth={1.75} />
                  <span>{t("hub.settings.addRule")}</span>
                </button>
              </div>
              {rules.length === 0 ? (
                <div className="flex-1 flex items-center justify-center rounded-[var(--r-md)] border border-dashed border-[var(--border-2)] p-4 text-xs text-[var(--text-3)]">
                  {t("hub.settings.noRules")}
                </div>
              ) : (
                <div className="flex-1 min-h-0 overflow-y-auto space-y-1.5 pr-1">
                  {rules.map((rule, idx) => (
                    <div key={idx} className="grid grid-cols-[1fr_1.4fr_auto] gap-1.5 items-center">
                      <input
                        type="text"
                        form="hub-settings-form"
                        value={rule.match}
                        placeholder={t("hub.settings.ruleMatch")}
                        onChange={(e) =>
                          setRules((prev) =>
                            prev.map((r, i) => (i === idx ? { ...r, match: e.target.value } : r)),
                          )
                        }
                        className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                      />
                      <input
                        type="text"
                        form="hub-settings-form"
                        value={rule.providers.join(", ")}
                        placeholder={t("hub.settings.ruleProviders")}
                        onChange={(e) =>
                          setRules((prev) =>
                            prev.map((r, i) =>
                              i === idx
                                ? {
                                    ...r,
                                    providers: e.target.value
                                      .split(",")
                                      .map((s) => s.trim())
                                      .filter(Boolean),
                                  }
                                : r,
                            ),
                          )
                        }
                        className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                      />
                      <button
                        type="button"
                        onClick={() => setRules((prev) => prev.filter((_, i) => i !== idx))}
                        className="btn-danger inline-flex h-7 w-7 items-center justify-center"
                        aria-label={t("common.delete")}
                      >
                        <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </section>

          <section className="panel-surface p-3 space-y-2.5 self-start min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.settings.search")}</h2>
            <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
              <input
                type="checkbox"
                form="hub-settings-form"
                className="u-checkbox"
                checked={searchEnabled}
                onChange={(e) => setSearchEnabled(e.target.checked)}
              />
              <span>{t("hub.settings.searchEnabled")}</span>
            </label>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">{t("hub.settings.searchOrder")}</span>
                <input
                  type="text"
                  form="hub-settings-form"
                  value={searchOrderText}
                  onChange={(e) => setSearchOrderText(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">{t("hub.settings.searchTimeout")}</span>
                <input
                  id="hub-search-timeout"
                  type="number"
                  min={3}
                  max={120}
                  form="hub-settings-form"
                  value={searchTimeout}
                  onChange={(e) => setSearchTimeout(Number(e.target.value) || 0)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>
            {[
              { vendor: "brave" as const, label: "Brave", value: braveKey, setValue: setBraveKey, stored: settings?.search?.has_brave_key },
              { vendor: "exa" as const, label: "Exa", value: exaKey, setValue: setExaKey, stored: settings?.search?.has_exa_key },
              { vendor: "tavily" as const, label: "Tavily", value: tavilyKey, setValue: setTavilyKey, stored: settings?.search?.has_tavily_key },
            ].map((entry) => (
              <div key={entry.vendor} className="flex items-center gap-1.5">
                <input
                  type="password"
                  form="hub-settings-form"
                  value={entry.value}
                  onChange={(e) => entry.setValue(e.target.value)}
                  placeholder={entry.stored ? t("hub.settings.searchKeyStored") : t("hub.settings.searchKeyEmpty")}
                  aria-label={entry.label}
                  className="flex-1 min-w-0 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
                {entry.stored && (
                  <button
                    type="button"
                    onClick={() => void clearSearchKey(entry.vendor)}
                    className="btn-danger inline-flex h-7 items-center px-2 text-[11px] font-medium"
                  >
                    {t("common.delete")}
                  </button>
                )}
              </div>
            ))}
          </section>
        </div>

        {/* Tab 3: Publish & Tunnel (kept mounted so unsaved token drafts & polling survive tab switches) */}
        <div
          className={
            tab === "publish"
              ? "flex-1 min-h-0 flex flex-col overflow-y-auto lg:overflow-y-auto pr-0.5"
              : "hidden"
          }
        >
          <TunnelPublishPanel
            gatewayListen={settings?.effective?.gateway_listen ?? session.listeners.gateway_listen}
            publicGatewayUrl={settings?.public_gateway_url ?? session.listeners.public_gateway_url ?? ""}
            onPublicGatewayUrlSaved={(next) =>
              setSettings((prev) => (prev ? { ...prev, public_gateway_url: next } : prev))
            }
          />
        </div>

        {/* Tab 4: Account & Session Policy */}
        <div
          className={
            tab === "account"
              ? "flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start overflow-y-auto lg:overflow-y-auto pr-0.5"
              : "hidden"
          }
        >
          <form onSubmit={handleUpdateAccount} className="panel-surface p-3 space-y-2.5 min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.settings.accountTitle")}</h2>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.settings.currentPassword")}
                </span>
                <input
                  type="password"
                  required
                  value={currentPassword}
                  onChange={(e) => setCurrentPassword(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.settings.newUsername")}
                </span>
                <input
                  type="text"
                  value={newUsername}
                  onChange={(e) => setNewUsername(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.settings.newPassword")}
                </span>
                <input
                  type="password"
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] text-[var(--text-3)]">
                {t("hub.settings.passwordRevokeNote")}
              </span>
              <button
                type="submit"
                disabled={updatingAccount}
                className="btn-primary inline-flex h-8 items-center px-3 text-xs font-medium disabled:opacity-60"
              >
                {updatingAccount ? t("common.saving") : t("hub.settings.updateAccount")}
              </button>
            </div>
          </form>

          <section className="panel-surface p-3 space-y-2.5 min-w-0">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <ShieldCheck className="h-4 w-4 text-[var(--ok)]" strokeWidth={1.75} />
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("hub.settings.sessionPolicy")}
                </h2>
              </div>
              <Badge tone="ok">{session.username}</Badge>
            </div>

            <div className="panel-subtle p-2.5 flex flex-wrap items-center justify-between gap-2 text-xs">
              <span className="text-[var(--text-2)]">{t("hub.settings.sessionExpiresAt")}</span>
              <span className="font-mono font-medium text-[var(--text-1)] tabular-nums">
                {formatDateTime(session.expires_at, locale)}
              </span>
            </div>

            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 space-y-2">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    {revealReauthEnabled ? (
                      <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--ok)]" strokeWidth={1.75} />
                    ) : (
                      <LockOpen className="h-3.5 w-3.5 shrink-0 text-[var(--warn)]" strokeWidth={1.75} />
                    )}
                    <span className="text-xs font-semibold text-[var(--text-1)]">
                      {t("hub.settings.revealPolicy.title")}
                    </span>
                    <StatusTag tone={revealReauthEnabled ? "ok" : "warn"}>
                      {revealReauthEnabled
                        ? t("hub.settings.revealPolicy.statusRequired")
                        : t("hub.settings.revealPolicy.statusDisabled")}
                    </StatusTag>
                  </div>
                  <p className="text-[11px] leading-relaxed text-[var(--text-2)]">
                    {t("hub.settings.revealPolicy.desc")}
                  </p>
                </div>

                <button
                  type="button"
                  disabled={updatingRevealPolicy}
                  onClick={() => setPendingRevealPolicyTarget(!revealReauthEnabled)}
                  className={`inline-flex h-7 shrink-0 items-center px-2.5 text-xs font-medium disabled:opacity-50 ${
                    revealReauthEnabled ? "btn-secondary" : "btn-primary"
                  }`}
                >
                  {revealReauthEnabled
                    ? t("hub.settings.revealPolicy.disableBtn")
                    : t("hub.settings.revealPolicy.enableBtn")}
                </button>
              </div>

              {!revealReauthEnabled && (
                <div
                  role="note"
                  className="flex items-start gap-2 rounded-[var(--r-sm)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-[11px] leading-relaxed text-[var(--warn)]"
                >
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                  <span>{t("hub.settings.revealPolicy.disabledCaution")}</span>
                </div>
              )}
            </div>

            <ul className="space-y-1.5 text-xs text-[var(--text-2)] list-disc pl-4">
              <li>{t("hub.settings.sessionSecurityNote")}</li>
              <li>{t("hub.settings.sessionTtlInfo")}</li>
              <li>{t("hub.settings.passwordRevokeNote")}</li>
            </ul>
          </section>
        </div>
      </div>

      <PromptModal
        open={pendingRevealPolicyTarget !== null}
        title={
          pendingRevealPolicyTarget
            ? t("hub.settings.revealPolicy.enableModalTitle")
            : t("hub.settings.revealPolicy.disableModalTitle")
        }
        label={
          pendingRevealPolicyTarget
            ? t("hub.settings.revealPolicy.enableModalLabel")
            : t("hub.settings.revealPolicy.disableModalLabel")
        }
        inputType="password"
        confirmLabel={
          pendingRevealPolicyTarget
            ? t("hub.settings.revealPolicy.enableConfirm")
            : t("hub.settings.revealPolicy.disableConfirm")
        }
        cancelLabel={t("common.cancel")}
        busy={updatingRevealPolicy}
        onSubmit={(pw) => void handleRevealPolicySubmit(pw)}
        onCancel={() => {
          if (!updatingRevealPolicy) setPendingRevealPolicyTarget(null);
        }}
      />

      <DataTransferModal
        open={transferModal.open}
        mode={transferModal.mode}
        onClose={() => setTransferModal((prev) => ({ ...prev, open: false }))}
        onBusyChange={onTransferBusyChange}
      />
    </div>
  );
}
