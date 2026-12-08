import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Copy, Eye, EyeOff, Pencil, Plus, RefreshCw, Search, Shield, Trash2, X } from "lucide-react";
import { apiRequest, derivedGatewayOrigin } from "../../lib/api";
import { copyText, formatDateTime, formatNumber } from "../../lib/format";
import {
  allowsProvider,
  buildProviderScopesPayload,
  emptyClaudeScopeDraft,
  extractClaudeScopeDraft,
  matchesKeySearch,
  summarizeClaudeScope,
  validateClaudeScopeDraft,
  type ClaudeScopeAccountOption,
  type ClaudeScopeDraft,
} from "../../lib/scopes";
import { useI18n } from "../../i18n";
import { DataTable, type ColumnDef } from "../../components/DataTable";
import { Badge } from "../../components/Badge";
import { Modal } from "../../components/Modal";
import { ConfirmModal, PromptModal } from "../../components/ConfirmModal";
import { useToast } from "../../components/Toast";
import { ClaudeScopePicker } from "./ClaudeScopePicker";
import type {
  APIKeyView,
  CreatedAPIKeyResponse,
  HubSettingsView,
  ProviderSummary,
} from "../../types/hub";

function toggleScopeList(current: string[], target: string): string[] {
  if (target === "*") {
    return ["*"];
  }
  const specifics = current.filter((s) => s !== "*");
  if (specifics.includes(target)) {
    const next = specifics.filter((s) => s !== target);
    return next.length > 0 ? next : ["*"];
  }
  return [...specifics, target];
}

export function HubApiKeysPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [keys, setKeys] = useState<APIKeyView[]>([]);
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeScopeAccountOption[]>([]);
  const [gatewayListen, setGatewayListen] = useState(":8080");
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState("");
  const [searchQuery, setSearchQuery] = useState("");

  const [name, setName] = useState("");
  const [customKey, setCustomKey] = useState("");
  const [showCustomKey, setShowCustomKey] = useState(false);
  const [scopes, setScopes] = useState<string[]>(["*"]);
  const [claudeScopeDraft, setClaudeScopeDraft] = useState<ClaudeScopeDraft>(emptyClaudeScopeDraft);
  const [creating, setCreating] = useState(false);

  const [createdBanner, setCreatedBanner] = useState<{ rawKey: string; label: string } | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [copiedEnv, setCopiedEnv] = useState(false);

  const [renameTarget, setRenameTarget] = useState<APIKeyView | null>(null);
  const [editScopesTarget, setEditScopesTarget] = useState<APIKeyView | null>(null);
  const [editScopesDraft, setEditScopesDraft] = useState<string[]>(["*"]);
  const [editClaudeScopeDraft, setEditClaudeScopeDraft] = useState<ClaudeScopeDraft>(emptyClaudeScopeDraft);
  const [deleteTarget, setDeleteTarget] = useState<APIKeyView | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [keysRes, provRes, settingsRes, claudeAcctsRes] = await Promise.all([
        apiRequest<{ keys: APIKeyView[] }>("/api/hub/api-keys"),
        apiRequest<{ providers: ProviderSummary[] }>("/api/hub/providers"),
        apiRequest<HubSettingsView>("/api/hub/settings").catch(() => null),
        apiRequest<{ accounts: ClaudeScopeAccountOption[] }>("/api/providers/claude/accounts").catch(() => ({
          accounts: [],
        })),
      ]);
      setKeys(keysRes.keys ?? []);
      setProviders(provRes.providers ?? []);
      setClaudeAccounts(claudeAcctsRes.accounts ?? []);
      if (settingsRes?.effective?.gateway_listen) {
        setGatewayListen(settingsRes.effective.gateway_listen);
      }
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const gatewayOrigin = useMemo(() => derivedGatewayOrigin(gatewayListen), [gatewayListen]);

  const envSnippet = useMemo(() => {
    if (!createdBanner) return "";
    return [
      `OPENAI_API_KEY=${createdBanner.rawKey}`,
      `OPENAI_BASE_URL=${gatewayOrigin}/v1`,
      `ANTHROPIC_API_KEY=${createdBanner.rawKey}`,
      `ANTHROPIC_BASE_URL=${gatewayOrigin}`,
    ].join("\n");
  }, [createdBanner, gatewayOrigin]);

  const trimmedCustomKey = customKey.trim();
  const hasClaudeProvider = useMemo(() => providers.some((p) => p.id === "claude"), [providers]);

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (trimmedCustomKey !== "" && (trimmedCustomKey.length < 16 || trimmedCustomKey.length > 256)) {
      pushToast(t("hub.keys.customHint"), "bad");
      return;
    }
    const scopeError = hasClaudeProvider ? validateClaudeScopeDraft(scopes, claudeScopeDraft) : null;
    if (scopeError === "accounts_required") {
      pushToast(t("hub.keys.claudeScopeAccountsRequired"), "bad");
      return;
    }
    if (scopeError === "plans_required") {
      pushToast(t("hub.keys.claudeScopePlansRequired"), "bad");
      return;
    }
    const providerScopesPayload = hasClaudeProvider
      ? buildProviderScopesPayload(scopes, claudeScopeDraft, false)
      : undefined;
    setCreating(true);
    try {
      const res = await apiRequest<CreatedAPIKeyResponse>("/api/hub/api-keys", {
        method: "POST",
        body: JSON.stringify({
          name: name.trim(),
          key: trimmedCustomKey,
          scopes,
          ...(providerScopesPayload ? { provider_scopes: providerScopesPayload } : {}),
        }),
      });
      setCreatedBanner({
        rawKey: res.raw_key,
        label: res.key.name || res.key.masked_key,
      });
      setName("");
      setCustomKey("");
      setShowCustomKey(false);
      setScopes(["*"]);
      setClaudeScopeDraft(emptyClaudeScopeDraft());
      pushToast(t("hub.keys.created"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setCreating(false);
    }
  };

  const handleToggleEnabled = async (row: APIKeyView) => {
    setBusyId(row.id);
    try {
      await apiRequest(`/api/hub/api-keys/${encodeURIComponent(row.id)}`, {
        method: "PATCH",
        body: JSON.stringify({ enabled: !row.enabled }),
      });
      pushToast(t("hub.keys.saved"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleRenameSubmit = async (nextName: string) => {
    if (!renameTarget) return;
    setBusyId(renameTarget.id);
    try {
      await apiRequest(`/api/hub/api-keys/${encodeURIComponent(renameTarget.id)}`, {
        method: "PATCH",
        body: JSON.stringify({ name: nextName.trim() }),
      });
      setRenameTarget(null);
      pushToast(t("hub.keys.saved"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleSaveScopes = async () => {
    if (!editScopesTarget) return;
    const scopeError = hasClaudeProvider
      ? validateClaudeScopeDraft(editScopesDraft, editClaudeScopeDraft)
      : null;
    if (scopeError === "accounts_required") {
      pushToast(t("hub.keys.claudeScopeAccountsRequired"), "bad");
      return;
    }
    if (scopeError === "plans_required") {
      pushToast(t("hub.keys.claudeScopePlansRequired"), "bad");
      return;
    }
    const providerScopesPayload = hasClaudeProvider
      ? buildProviderScopesPayload(
          editScopesDraft,
          editClaudeScopeDraft,
          true,
          editScopesTarget.provider_scopes,
        )
      : undefined;
    setBusyId(editScopesTarget.id);
    try {
      await apiRequest(`/api/hub/api-keys/${encodeURIComponent(editScopesTarget.id)}`, {
        method: "PATCH",
        body: JSON.stringify({
          scopes: editScopesDraft,
          ...(providerScopesPayload !== undefined ? { provider_scopes: providerScopesPayload } : {}),
        }),
      });
      setEditScopesTarget(null);
      pushToast(t("hub.keys.saved"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    setBusyId(deleteTarget.id);
    try {
      await apiRequest(`/api/hub/api-keys/${encodeURIComponent(deleteTarget.id)}`, {
        method: "DELETE",
      });
      setDeleteTarget(null);
      pushToast(t("hub.keys.deleted"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleCopyKey = async () => {
    if (!createdBanner) return;
    const ok = await copyText(createdBanner.rawKey);
    if (ok) {
      setCopiedKey(true);
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopiedKey(false), 1600);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const handleCopyEnv = async () => {
    if (!envSnippet) return;
    const ok = await copyText(envSnippet);
    if (ok) {
      setCopiedEnv(true);
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopiedEnv(false), 1600);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const enabledCount = keys.filter((k) => k.enabled).length;

  const filteredKeys = useMemo(() => {
    if (!searchQuery.trim()) return keys;
    return keys.filter((k) => matchesKeySearch(k, searchQuery));
  }, [keys, searchQuery]);

  const columns: ColumnDef<APIKeyView>[] = [
    {
      key: "name",
      header: t("hub.keys.name"),
      render: (r) => <span className="font-medium text-[var(--text-1)]">{r.name || "—"}</span>,
    },
    {
      key: "key",
      header: t("hub.keys.masked"),
      render: (r) => <code className="font-mono text-xs text-[var(--text-2)]">{r.masked_key}</code>,
    },
    {
      key: "scopes",
      header: t("hub.keys.scopes"),
      render: (r) => {
        const claudeSummary = summarizeClaudeScope(r);
        return (
          <div className="flex flex-wrap gap-1">
            {r.scopes.map((s) => (
              <Badge key={s} tone={s === "*" ? "accent" : "neutral"}>
                {s === "*" ? t("hub.keys.scopeAll") : s}
              </Badge>
            ))}
            {claudeSummary && (
              <span title={claudeSummary.title} className="inline-flex">
                <Badge tone="warn">
                  {claudeSummary.mode === "accounts"
                    ? claudeSummary.singleEmail
                      ? `Claude: ${claudeSummary.singleEmail}`
                      : t("hub.keys.claudeScopeBadgeAccounts", claudeSummary.count)
                    : t("hub.keys.claudeScopeBadgePlans", claudeSummary.formattedPlans)}
                </Badge>
              </span>
            )}
          </div>
        );
      },
    },
    {
      key: "status",
      header: t("common.status"),
      render: (r) => (
        <Badge tone={r.enabled ? "ok" : "neutral"}>
          {r.enabled ? t("common.enabled") : t("common.disabled")}
        </Badge>
      ),
    },
    {
      key: "usage",
      header: t("hub.keys.usage"),
      align: "right",
      render: (r) => {
        const providerEntries = Object.entries(r.usage.by_provider ?? {}).filter(([, count]) => count > 0);
        return (
          <div className="flex flex-col items-end gap-0.5">
            <span className="font-mono text-xs font-medium tabular-nums">
              {formatNumber(r.usage.requests, locale)}
            </span>
            {providerEntries.length > 0 && (
              <div className="flex flex-wrap justify-end gap-1">
                {providerEntries.map(([pid, count]) => (
                  <span
                    key={pid}
                    className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-2)] tabular-nums"
                  >
                    {pid}: {formatNumber(count, locale)}
                  </span>
                ))}
              </div>
            )}
          </div>
        );
      },
    },
    {
      key: "created_at",
      header: t("hub.keys.createdAt"),
      render: (r) => (
        <span className="text-xs text-[var(--text-3)] tabular-nums whitespace-nowrap">
          {formatDateTime(r.created_at, locale)}
        </span>
      ),
    },
    {
      key: "last_used",
      header: t("hub.keys.lastUsed"),
      render: (r) => (
        <span className="text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
          {formatDateTime(r.usage.last_used_at, locale)}
        </span>
      ),
    },
    {
      key: "actions",
      header: t("common.actions"),
      align: "right",
      render: (r) => {
        const isBusy = busyId === r.id;
        return (
          <div className="inline-flex flex-wrap items-center justify-end gap-1">
            <button
              type="button"
              disabled={isBusy}
              onClick={() => setRenameTarget(r)}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] px-2 py-1 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              title={t("common.rename")}
            >
              <Pencil className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("common.rename")}</span>
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => {
                setEditScopesTarget(r);
                setEditScopesDraft(r.scopes.length > 0 ? [...r.scopes] : ["*"]);
                setEditClaudeScopeDraft(extractClaudeScopeDraft(r.provider_scopes));
              }}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] px-2 py-1 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              title={t("hub.keys.editScopes")}
            >
              <Shield className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("hub.keys.editScopes")}</span>
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => void handleToggleEnabled(r)}
              className="rounded-[var(--r-sm)] border border-[var(--border-1)] px-2 py-1 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              {r.enabled ? t("common.disable") : t("common.enable")}
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => setDeleteTarget(r)}
              className="rounded-[var(--r-sm)] p-1.5 text-[var(--text-3)] hover:bg-[var(--bad-bg)] hover:text-[var(--bad)] disabled:opacity-50"
              title={t("common.delete")}
              aria-label={t("common.delete")}
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          </div>
        );
      },
    },
  ];

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <h1 className="text-base font-semibold text-[var(--text-1)]">{t("hub.keys.title")}</h1>
          <p className="text-xs text-[var(--text-2)]">{t("hub.keys.subtitle")}</p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
          <span>{t("common.refresh")}</span>
        </button>
      </div>

      {createdBanner && (
        <section
          role="status"
          className="shrink-0 panel-surface border-[var(--accent-border)] bg-[var(--accent-soft)] p-3 space-y-2"
        >
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.keys.createdModalTitle")} · {createdBanner.label}
              </h2>
              <p className="mt-0.5 text-xs text-[var(--warn)]">{t("hub.keys.createdWarning")}</p>
            </div>
            <button
              type="button"
              onClick={() => setCreatedBanner(null)}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              <X className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("common.dismiss")}</span>
            </button>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5">
            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--text-2)]">API Key</span>
                <button
                  type="button"
                  onClick={() => void handleCopyKey()}
                  className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  {copiedKey ? (
                    <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
                  ) : (
                    <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
                  )}
                  <span>{copiedKey ? t("common.copied") : t("hub.keys.copyKey")}</span>
                </button>
              </div>
              <pre className="m-0 overflow-x-auto font-mono text-xs text-[var(--text-1)]">
                <code>{createdBanner.rawKey}</code>
              </pre>
            </div>

            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--text-2)]">.env</span>
                <button
                  type="button"
                  onClick={() => void handleCopyEnv()}
                  className="btn-primary inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium"
                >
                  {copiedEnv ? (
                    <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
                  ) : (
                    <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
                  )}
                  <span>{copiedEnv ? t("common.copied") : t("hub.keys.copyEnv")}</span>
                </button>
              </div>
              <pre className="m-0 overflow-x-auto font-mono text-xs text-[var(--text-1)]">
                <code>{envSnippet}</code>
              </pre>
            </div>
          </div>
        </section>
      )}

      <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-[324px_1fr] gap-2.5">
        <form onSubmit={handleCreate} className="panel-surface p-3 flex flex-col gap-2.5 lg:overflow-y-auto">
          <div>
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.keys.new")}</h2>
            <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("hub.keys.createCaption")}</p>
          </div>

          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.keys.name")}</span>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t("hub.keys.namePlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
            />
          </label>

          <div className="space-y-1">
            <label htmlFor="hub-custom-key-input" className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.keys.customValue")}
            </label>
            <div className="relative">
              <input
                id="hub-custom-key-input"
                type={showCustomKey ? "text" : "password"}
                value={customKey}
                onChange={(e) => setCustomKey(e.target.value)}
                minLength={trimmedCustomKey.length > 0 ? 16 : undefined}
                maxLength={256}
                autoComplete="new-password"
                placeholder="sk-u2a-..."
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-2.5 pr-8 py-1.5 font-mono text-xs"
              />
              <button
                type="button"
                onClick={() => setShowCustomKey((v) => !v)}
                className="absolute right-2 top-1/2 -translate-y-1/2 rounded-[var(--r-sm)] p-0.5 text-[var(--text-3)] hover:text-[var(--text-1)]"
                aria-label={showCustomKey ? t("hub.keys.hideKey") : t("hub.keys.showKey")}
                title={showCustomKey ? t("hub.keys.hideKey") : t("hub.keys.showKey")}
              >
                {showCustomKey ? (
                  <EyeOff className="h-3.5 w-3.5" strokeWidth={1.75} />
                ) : (
                  <Eye className="h-3.5 w-3.5" strokeWidth={1.75} />
                )}
              </button>
            </div>
            <p className="text-[11px] text-[var(--text-3)]">{t("hub.keys.customHint")}</p>
          </div>

          <div className="space-y-1.5">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.keys.scopes")}</span>
            <div className="space-y-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5">
              <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={scopes.includes("*")}
                  onChange={() => setScopes(toggleScopeList(scopes, "*"))}
                />
                <span>{t("hub.keys.scopeAll")}</span>
              </label>

              {providers.map((p) => {
                const checked = !scopes.includes("*") && scopes.includes(p.id);
                return (
                  <label
                    key={p.id}
                    className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer"
                  >
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      checked={checked}
                      onChange={() => setScopes(toggleScopeList(scopes, p.id))}
                    />
                    <span>
                      {p.name} <span className="font-mono text-[11px] text-[var(--text-3)]">({p.id})</span>
                    </span>
                  </label>
                );
              })}
            </div>
          </div>

          {hasClaudeProvider && allowsProvider(scopes, "claude") && (
            <ClaudeScopePicker
              draft={claudeScopeDraft}
              onChange={setClaudeScopeDraft}
              accounts={claudeAccounts}
            />
          )}

          <button
            type="submit"
            disabled={creating}
            className="btn-primary w-full inline-flex items-center justify-center gap-1.5 px-3 py-1.5 text-xs font-medium disabled:opacity-60 mt-auto"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{creating ? t("common.saving") : t("hub.keys.new")}</span>
          </button>
        </form>

        <section className="panel-surface flex flex-col min-h-0 overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.keys.listTitle")}</h2>
              <span className="text-xs text-[var(--text-3)] tabular-nums">
                {t("hub.keys.count", keys.length, enabledCount)}
              </span>
            </div>

            <div className="relative w-full sm:w-60">
              <Search
                className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                strokeWidth={1.75}
              />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t("hub.keys.searchPlaceholder")}
                aria-label={t("hub.keys.searchPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
              />
              {searchQuery && (
                <button
                  type="button"
                  onClick={() => setSearchQuery("")}
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                  aria-label={t("common.clear")}
                >
                  <X className="h-3 w-3" strokeWidth={1.75} />
                </button>
              )}
            </div>
          </div>

          <DataTable
            rows={filteredKeys}
            columns={columns}
            rowKey={(r) => r.id}
            fillHeight
            emptyText={loading ? t("common.loading") : t("common.noData")}
          />
        </section>
      </div>

      <PromptModal
        open={renameTarget !== null}
        title={t("hub.keys.renameTitle")}
        label={t("hub.keys.renameLabel")}
        initialValue={renameTarget?.name ?? ""}
        placeholder={t("hub.keys.namePlaceholder")}
        confirmLabel={t("common.save")}
        cancelLabel={t("common.cancel")}
        busy={busyId !== "" && busyId === renameTarget?.id}
        onSubmit={(val) => void handleRenameSubmit(val)}
        onCancel={() => setRenameTarget(null)}
      />

      <Modal
        open={editScopesTarget !== null}
        onClose={() => setEditScopesTarget(null)}
        title={t("hub.keys.editScopesTitle")}
        subtitle={editScopesTarget ? editScopesTarget.name || editScopesTarget.masked_key : undefined}
        maxWidth="max-w-lg"
        footer={
          <>
            <button
              type="button"
              onClick={() => setEditScopesTarget(null)}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("common.cancel")}
            </button>
            <button
              type="button"
              disabled={busyId !== "" && busyId === editScopesTarget?.id}
              onClick={() => void handleSaveScopes()}
              className="btn-primary px-3.5 py-1.5 text-[13px] font-medium disabled:opacity-50"
            >
              {t("common.save")}
            </button>
          </>
        }
      >
        <div className="space-y-3">
          <div className="space-y-2">
            <label className="flex items-center gap-2 text-[13px] text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={editScopesDraft.includes("*")}
                onChange={() => setEditScopesDraft((prev) => toggleScopeList(prev, "*"))}
              />
              <span>{t("hub.keys.scopeAll")}</span>
            </label>
            {providers.map((p) => (
              <label
                key={p.id}
                className="flex items-center gap-2 text-[13px] text-[var(--text-1)] cursor-pointer"
              >
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={!editScopesDraft.includes("*") && editScopesDraft.includes(p.id)}
                  onChange={() => setEditScopesDraft((prev) => toggleScopeList(prev, p.id))}
                />
                <span>
                  {p.name} <span className="font-mono text-xs text-[var(--text-3)]">({p.id})</span>
                </span>
              </label>
            ))}
          </div>

          {hasClaudeProvider && allowsProvider(editScopesDraft, "claude") && (
            <ClaudeScopePicker
              draft={editClaudeScopeDraft}
              onChange={setEditClaudeScopeDraft}
              accounts={claudeAccounts}
            />
          )}
        </div>
      </Modal>

      <ConfirmModal
        open={deleteTarget !== null}
        title={t("hub.keys.deleteTitle")}
        message={
          deleteTarget
            ? t("hub.keys.deleteConfirm", deleteTarget.name || deleteTarget.masked_key)
            : ""
        }
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={busyId !== "" && busyId === deleteTarget?.id}
        onConfirm={() => void handleDeleteConfirm()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
