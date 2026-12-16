import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Copy, Eye, EyeOff, Pencil, Plus, RefreshCw, Search, Shield, Trash2, X } from "lucide-react";
import { apiRequest, fetchGatewayPublishContext, resolveGatewayOrigin, type GatewayPublishContext } from "../../lib/api";
import { copyText, formatDateTime, formatNumber } from "../../lib/format";
import { isReauthRequiredError, useSecurityPolicy } from "../../lib/securityPolicy";
import {
  buildMultiProviderScopesPayload,
  emptyChatGPTScopeDraft,
  emptyClaudeScopeDraft,
  emptyCmdCodeScopeDraft,
  emptyCodeBuddyScopeDraft,
  extractChatGPTScopeDraft,
  extractClaudeScopeDraft,
  extractCmdCodeScopeDraft,
  extractCodeBuddyScopeDraft,
  matchesKeySearch,
  type ChatGPTScopeAccountOption,
  type ChatGPTScopeDraft,
  type ClaudeScopeAccountOption,
  type ClaudeScopeDraft,
  type CmdCodeScopeAccountOption,
  type CmdCodeScopeDraft,
  type CodeBuddyScopeAccountOption,
  type CodeBuddyScopeDraft,
} from "../../lib/scopes";
import { useI18n } from "../../i18n";
import { DataTable, type ColumnDef } from "../../components/DataTable";
import { Badge } from "../../components/Badge";
import { HubQuickEndpointsBar } from "../../components/HubQuickEndpointsBar";
import { ConfirmModal, PromptModal } from "../../components/ConfirmModal";
import { useToast } from "../../components/Toast";
import {
  KeyScopesModal,
  ScopeSummaryBadges,
  validateKeyScopesDraft,
  type KeyScopesDraftValue,
} from "./KeyScopesModal";
import type { CmdCodeAccount } from "../../providers/cmdcode/types";
import type { CodeBuddyAccount } from "../../providers/codebuddy/types";
import type { ChatGPTAccount } from "../../providers/chatgpt/types";
import type {
  APIKeyView,
  CreatedAPIKeyResponse,
  ProviderSummary,
} from "../../types/hub";
import type {
  CompressionCombo,
  CompressionComboListResponse,
  KeyCompressionMode,
  KeyCompressionOverride,
} from "../../types/compression";
import {
  buildKeyCompressionCreatePayload,
  buildKeyCompressionPatchFields,
  normalizeKeyCompressionOverride,
  validateKeyCompressionOverride,
} from "../compression/helpers";

type ScopesModalState =
  | { mode: "create" }
  | { mode: "edit"; target: APIKeyView }
  | null;

export function HubApiKeysPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();
  const [keys, setKeys] = useState<APIKeyView[]>([]);
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeScopeAccountOption[]>([]);
  const [cmdcodeAccounts, setCmdcodeAccounts] = useState<CmdCodeScopeAccountOption[]>([]);
  const [codebuddyAccounts, setCodebuddyAccounts] = useState<CodeBuddyScopeAccountOption[]>([]);
  const [chatgptAccounts, setChatgptAccounts] = useState<ChatGPTScopeAccountOption[]>([]);
  const [compressionCombos, setCompressionCombos] = useState<CompressionCombo[]>([]);
  const [publishContext, setPublishContext] = useState<GatewayPublishContext>({ gatewayListen: ":8080" });
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState("");
  const [searchQuery, setSearchQuery] = useState("");

  const [name, setName] = useState("");
  const [customKey, setCustomKey] = useState("");
  const [showCustomKey, setShowCustomKey] = useState(false);
  const [scopes, setScopes] = useState<string[]>(["*"]);
  const [claudeScopeDraft, setClaudeScopeDraft] = useState<ClaudeScopeDraft>(emptyClaudeScopeDraft);
  const [cmdcodeScopeDraft, setCmdcodeScopeDraft] = useState<CmdCodeScopeDraft>(emptyCmdCodeScopeDraft);
  const [codebuddyScopeDraft, setCodebuddyScopeDraft] = useState<CodeBuddyScopeDraft>(emptyCodeBuddyScopeDraft);
  const [chatgptScopeDraft, setChatgptScopeDraft] = useState<ChatGPTScopeDraft>(emptyChatGPTScopeDraft);
  const [compressionDraft, setCompressionDraft] = useState<KeyCompressionOverride>({ mode: "inherit" });
  const [creating, setCreating] = useState(false);

  const [createdBanner, setCreatedBanner] = useState<{ rawKey: string; label: string } | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [copiedEnv, setCopiedEnv] = useState(false);

  const [renameTarget, setRenameTarget] = useState<APIKeyView | null>(null);
  const [scopesModalState, setScopesModalState] = useState<ScopesModalState>(null);
  const [deleteTarget, setDeleteTarget] = useState<APIKeyView | null>(null);
  const [copyTarget, setCopyTarget] = useState<APIKeyView | null>(null);
  const [copyingKey, setCopyingKey] = useState(false);
  const [manualCopyKey, setManualCopyKey] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [
        keysRes,
        provRes,
        publishRes,
        claudeAcctsRes,
        cmdcodeAcctsRes,
        codebuddyAcctsRes,
        chatgptAcctsRes,
        compressionCombosRes,
      ] = await Promise.all([
        apiRequest<{ keys: APIKeyView[] }>("/api/hub/api-keys"),
        apiRequest<{ providers: ProviderSummary[] }>("/api/hub/providers"),
        fetchGatewayPublishContext(),
        apiRequest<{ accounts: ClaudeScopeAccountOption[] }>("/api/providers/claude/accounts").catch(() => ({
          accounts: [],
        })),
        apiRequest<{ accounts: CmdCodeAccount[] }>("/api/providers/cmdcode/accounts").catch(() => ({
          accounts: [],
        })),
        apiRequest<{ accounts: CodeBuddyAccount[] }>("/api/providers/codebuddy/accounts").catch(() => ({
          accounts: [],
        })),
        apiRequest<{ accounts: ChatGPTAccount[] }>("/api/providers/chatgpt/accounts").catch(() => ({
          accounts: [],
        })),
        apiRequest<CompressionComboListResponse>("/api/hub/compression/combos").catch(() => ({
          combos: [],
          active_combo_id: "",
        })),
      ]);
      setKeys(keysRes.keys ?? []);
      setProviders(provRes.providers ?? []);
      setCompressionCombos(compressionCombosRes.combos ?? []);
      setClaudeAccounts(claudeAcctsRes.accounts ?? []);
      setCmdcodeAccounts(
        (cmdcodeAcctsRes.accounts ?? []).map((acc) => ({
          id: acc.id,
          name: acc.name,
          key_masked: acc.key_masked,
          status: acc.status,
          enabled: acc.enabled,
          plan: acc.quota?.plan,
        })),
      );
      setCodebuddyAccounts(
        (codebuddyAcctsRes.accounts ?? []).map((acc) => ({
          id: acc.id,
          name: acc.name || acc.email || acc.id,
          subtitle: acc.credential_masked || acc.email,
          status: acc.status,
          enabled: acc.enabled,
          plan: acc.region,
          plans: [acc.region, acc.auth_kind, ...(acc.quota?.plan ? [acc.quota.plan] : [])],
        })),
      );
      setChatgptAccounts(
        (chatgptAcctsRes.accounts ?? []).map((acc) => ({
          id: acc.id,
          name: acc.email || acc.name || acc.id,
          subtitle: acc.token_masked,
          status: acc.status,
          enabled: acc.enabled,
          plan: acc.plan,
        })),
      );
      setPublishContext(publishRes);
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

  const activeTunnelUrl = publishContext.activeTunnelUrl?.trim() ?? "";
  const publicGatewayUrl = publishContext.publicGatewayUrl?.trim() ?? "";
  const isPublicOrigin = activeTunnelUrl !== "" || publicGatewayUrl !== "";
  const gatewayOrigin = useMemo(
    () =>
      resolveGatewayOrigin(
        publishContext.gatewayListen,
        publicGatewayUrl,
        activeTunnelUrl,
      ),
    [activeTunnelUrl, publicGatewayUrl, publishContext.gatewayListen],
  );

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
  const availableProviderIds = useMemo(
    () => new Set(providers.map((p) => p.id)),
    [providers],
  );
  const hasClaudeProvider = availableProviderIds.has("claude");
  const hasCmdCodeProvider = availableProviderIds.has("cmdcode");
  const hasCodeBuddyProvider = availableProviderIds.has("codebuddy");
  const hasChatGPTProvider = availableProviderIds.has("chatgpt");
  const cmdcodeAccountNameMap = useMemo(
    () => new Map(cmdcodeAccounts.map((acc) => [acc.id, acc.name])),
    [cmdcodeAccounts],
  );
  const codebuddyAccountNameMap = useMemo(
    () => new Map(codebuddyAccounts.map((acc) => [acc.id, acc.name])),
    [codebuddyAccounts],
  );
  const chatgptAccountNameMap = useMemo(
    () => new Map(chatgptAccounts.map((acc) => [acc.id, acc.name])),
    [chatgptAccounts],
  );
  const compressionComboNameMap = useMemo(
    () => new Map(compressionCombos.map((combo) => [combo.id, combo.name])),
    [compressionCombos],
  );

  const buildProviderScopesForDraft = useCallback(
    (
      draftValue: KeyScopesDraftValue,
      includeReset: boolean,
      existing?: APIKeyView["provider_scopes"],
    ) => {
      if (
        !hasClaudeProvider &&
        !hasCmdCodeProvider &&
        !hasCodeBuddyProvider &&
        !hasChatGPTProvider
      ) {
        return undefined;
      }
      return buildMultiProviderScopesPayload(
        draftValue.scopes,
        {
          ...(hasClaudeProvider ? { claude: draftValue.claude } : {}),
          ...(hasCmdCodeProvider ? { cmdcode: draftValue.cmdcode } : {}),
          ...(hasCodeBuddyProvider ? { codebuddy: draftValue.codebuddy } : {}),
          ...(hasChatGPTProvider ? { chatgpt: draftValue.chatgpt } : {}),
        },
        includeReset,
        existing,
      );
    },
    [hasChatGPTProvider, hasClaudeProvider, hasCmdCodeProvider, hasCodeBuddyProvider],
  );

  const createScopePreviewRow = useMemo<
    Pick<APIKeyView, "scopes" | "provider_scopes" | "compression">
  >(
    () => ({
      scopes,
      provider_scopes: buildProviderScopesForDraft(
        {
          scopes,
          claude: claudeScopeDraft,
          cmdcode: cmdcodeScopeDraft,
          codebuddy: codebuddyScopeDraft,
          chatgpt: chatgptScopeDraft,
        },
        false,
      ),
      compression: buildKeyCompressionCreatePayload(compressionDraft),
    }),
    [
      buildProviderScopesForDraft,
      chatgptScopeDraft,
      claudeScopeDraft,
      cmdcodeScopeDraft,
      codebuddyScopeDraft,
      compressionDraft,
      scopes,
    ],
  );

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (trimmedCustomKey !== "" && (trimmedCustomKey.length < 16 || trimmedCustomKey.length > 256)) {
      pushToast(t("hub.keys.customHint"), "bad");
      return;
    }
    const createDraft: KeyScopesDraftValue = {
      scopes,
      claude: claudeScopeDraft,
      cmdcode: cmdcodeScopeDraft,
      codebuddy: codebuddyScopeDraft,
      chatgpt: chatgptScopeDraft,
    };
    const scopeError = validateKeyScopesDraft(createDraft, availableProviderIds);
    if (scopeError) {
      pushToast(t(scopeError.messageKey), "bad");
      setScopesModalState({ mode: "create" });
      return;
    }
    const compError = validateKeyCompressionOverride(compressionDraft);
    if (compError) {
      pushToast(t(compError), "bad");
      return;
    }
    const providerScopesPayload = buildProviderScopesForDraft(createDraft, false);
    const compressionPayload = buildKeyCompressionCreatePayload(compressionDraft);
    setCreating(true);
    try {
      const res = await apiRequest<CreatedAPIKeyResponse>("/api/hub/api-keys", {
        method: "POST",
        body: JSON.stringify({
          name: name.trim(),
          key: trimmedCustomKey,
          scopes,
          ...(providerScopesPayload ? { provider_scopes: providerScopesPayload } : {}),
          ...(compressionPayload ? { compression: compressionPayload } : {}),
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
      setCmdcodeScopeDraft(emptyCmdCodeScopeDraft());
      setCodebuddyScopeDraft(emptyCodeBuddyScopeDraft());
      setChatgptScopeDraft(emptyChatGPTScopeDraft());
      setCompressionDraft({ mode: "inherit" });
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

  const handleScopesModalConfirm = async (next: KeyScopesDraftValue) => {
    if (!scopesModalState) return;
    if (scopesModalState.mode === "create") {
      setScopes(next.scopes);
      setClaudeScopeDraft(next.claude);
      setCmdcodeScopeDraft(next.cmdcode);
      setCodebuddyScopeDraft(next.codebuddy);
      setChatgptScopeDraft(next.chatgpt);
      const nextComp = normalizeKeyCompressionOverride(next.compression);
      setCompressionDraft(
        nextComp.mode === "combo"
          ? { mode: "combo", combo_id: nextComp.combo_id }
          : { mode: nextComp.mode },
      );
      setScopesModalState(null);
      return;
    }
    const target = scopesModalState.target;
    const providerScopesPayload = buildProviderScopesForDraft(
      next,
      true,
      target.provider_scopes,
    );
    const compressionPatchFields = buildKeyCompressionPatchFields(next.compression);
    setBusyId(target.id);
    try {
      await apiRequest(`/api/hub/api-keys/${encodeURIComponent(target.id)}`, {
        method: "PATCH",
        body: JSON.stringify({
          scopes: next.scopes,
          ...(providerScopesPayload !== undefined ? { provider_scopes: providerScopesPayload } : {}),
          ...compressionPatchFields,
        }),
      });
      setScopesModalState(null);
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

  const executeCopyRow = async (target: APIKeyView, password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    setManualCopyKey("");
    setCopyingKey(true);
    try {
      const res = await apiRequest<{ id: string; raw_key: string }>(
        `/api/hub/api-keys/${encodeURIComponent(target.id)}/reveal`,
        {
          method: "POST",
          body: JSON.stringify({ password }),
        },
      );
      setCopyTarget(null);
      const ok = await copyText(res.raw_key);
      if (ok) {
        pushToast(t("hub.keys.copiedKey"), "ok");
      } else {
        setManualCopyKey(res.raw_key);
        pushToast(t("common.copyFailed"), "bad");
      }
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setCopyTarget(target);
      }
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setCopyingKey(false);
    }
  };

  const handleRequestCopyRow = (target: APIKeyView) => {
    if (copyingKey) return;
    if (!requireReauthForReveal) {
      void executeCopyRow(target, "");
      return;
    }
    setCopyTarget(target);
  };

  const handleCopyRowSubmit = async (password: string) => {
    if (!copyTarget) return;
    await executeCopyRow(copyTarget, password);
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
      render: (r) => (
        <ScopeSummaryBadges
          row={r}
          cmdcodeAccountNameMap={cmdcodeAccountNameMap}
          codebuddyAccountNameMap={codebuddyAccountNameMap}
          chatgptAccountNameMap={chatgptAccountNameMap}
          compressionComboNameMap={compressionComboNameMap}
        />
      ),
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
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs"
              title={t("common.rename")}
            >
              <Pencil className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("common.rename")}</span>
            </button>
            <button
              type="button"
              disabled={isBusy || copyingKey}
              onClick={() => handleRequestCopyRow(r)}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs"
              title={t("hub.keys.copyRowTitle")}
            >
              <Copy className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("hub.keys.copyRow")}</span>
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => setScopesModalState({ mode: "edit", target: r })}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs"
              title={t("hub.keys.editScopes")}
            >
              <Shield className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("hub.keys.editScopes")}</span>
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => void handleToggleEnabled(r)}
              className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
            >
              {r.enabled ? t("common.disable") : t("common.enable")}
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => setDeleteTarget(r)}
              className="btn-danger inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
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
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("hub.keys.title")}
          </h1>
          <p className="text-xs text-[var(--text-2)]">{t("hub.keys.subtitle")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <HubQuickEndpointsBar
            gatewayOrigin={gatewayOrigin}
            activeTunnelUrl={activeTunnelUrl}
            isPublicOrigin={isPublicOrigin}
          />
          <button
            type="button"
            onClick={() => void load()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      {manualCopyKey && (
        <section role="status" className="shrink-0 rounded-[var(--r-lg)] border border-[var(--border-2)] bg-[var(--surface)] p-3 space-y-2">
          <div className="flex items-center justify-between gap-2">
            <p className="text-xs text-[var(--text-2)]">{t("hub.keys.manualCopyHint")}</p>
            <button type="button" className="btn-secondary px-2 py-1 text-xs" onClick={() => setManualCopyKey("")}>
              {t("common.dismiss")}
            </button>
          </div>
          <pre className="m-0 overflow-x-auto font-mono text-xs text-[var(--text-1)]"><code>{manualCopyKey}</code></pre>
        </section>
      )}

      {createdBanner && (
        <section
          role="status"
          className="shrink-0 rounded-[var(--r-lg)] border border-[var(--btn-blue-border)] bg-[var(--accent-soft)] p-3 space-y-2"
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
              className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-xs font-medium"
            >
              <X className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("common.dismiss")}</span>
            </button>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5">
            <div className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2.5 space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--text-2)]">API Key</span>
                <button
                  type="button"
                  onClick={() => void handleCopyKey()}
                  className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium"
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
                <div className="flex items-center gap-1.5">
                  <span className="text-xs font-medium text-[var(--text-2)]">.env</span>
                  {isPublicOrigin && (
                    <Badge tone="ok" className="text-[10px] py-0">
                      {activeTunnelUrl !== "" ? t("hub.publish.tunnelBadge") : t("hub.publish.publicBadge")}
                    </Badge>
                  )}
                </div>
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
        <form onSubmit={handleCreate} className="panel-surface p-3 flex flex-col gap-2.5 lg:self-start lg:max-h-full lg:overflow-y-auto">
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
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-2.5 pr-8 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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

          <div className="space-y-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--text-2)]">{t("hub.keys.scopes")}</span>
              <button
                type="button"
                onClick={() => setScopesModalState({ mode: "create" })}
                className="btn-soft-blue inline-flex h-7 shrink-0 whitespace-nowrap items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Shield className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.keys.configureScopes")}</span>
              </button>
            </div>

            <ScopeSummaryBadges
              row={createScopePreviewRow}
              cmdcodeAccountNameMap={cmdcodeAccountNameMap}
              codebuddyAccountNameMap={codebuddyAccountNameMap}
              chatgptAccountNameMap={chatgptAccountNameMap}
              compressionComboNameMap={compressionComboNameMap}
            />

            {!createScopePreviewRow.provider_scopes && (
              <p className="text-[11px] text-[var(--text-3)]">
                {scopes.includes("*")
                  ? t("hub.keys.scopeSummaryAll")
                  : t("hub.keys.scopeSummaryProvidersOnly")}
              </p>
            )}
          </div>

          <div className="space-y-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-2.5">
            <label className="block space-y-1">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("hub.keys.compression")}
              </span>
              <select
                value={normalizeKeyCompressionOverride(compressionDraft).mode}
                onChange={(e) => {
                  const nextMode = e.target.value as KeyCompressionMode;
                  setCompressionDraft(
                    nextMode === "combo"
                      ? {
                          mode: "combo",
                          combo_id:
                            compressionDraft.combo_id || compressionCombos[0]?.id || "",
                        }
                      : { mode: nextMode },
                  );
                }}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="inherit">{t("hub.keys.compressionMode.inherit")}</option>
                <option value="off">{t("hub.keys.compressionMode.off")}</option>
                <option value="safe">{t("hub.keys.compressionMode.safe")}</option>
                <option value="combo">{t("hub.keys.compressionMode.combo")}</option>
              </select>
            </label>

            {normalizeKeyCompressionOverride(compressionDraft).mode === "combo" && (
              <label className="block space-y-1">
                <span className="block text-[11px] font-medium text-[var(--text-2)]">
                  {t("hub.keys.compressionCombo")}
                </span>
                <select
                  value={compressionDraft.combo_id ?? ""}
                  onChange={(e) =>
                    setCompressionDraft({ mode: "combo", combo_id: e.target.value })
                  }
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="">{t("hub.keys.compressionComboPlaceholder")}</option>
                  {compressionCombos.map((combo) => (
                    <option key={combo.id} value={combo.id}>
                      {combo.name} ({combo.id})
                    </option>
                  ))}
                </select>
              </label>
            )}
          </div>

          <button
            type="submit"
            disabled={creating}
            className="btn-primary w-full h-8 inline-flex items-center justify-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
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
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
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

      <PromptModal
        open={copyTarget !== null}
        title={t("hub.keys.copyRowTitle")}
        label={t("hub.keys.copyRowLabel", copyTarget?.name || copyTarget?.masked_key || "")}
        inputType="password"
        confirmLabel={t("hub.keys.copyRowConfirm")}
        cancelLabel={t("common.cancel")}
        busy={copyingKey}
        onSubmit={(pw) => void handleCopyRowSubmit(pw)}
        onCancel={() => setCopyTarget(null)}
      />

      <KeyScopesModal
        open={scopesModalState !== null}
        title={
          scopesModalState?.mode === "edit"
            ? t("hub.keys.editScopesTitle")
            : t("hub.keys.configureScopesTitle")
        }
        subtitle={
          scopesModalState?.mode === "edit"
            ? scopesModalState.target.name || scopesModalState.target.masked_key
            : name.trim() || undefined
        }
        confirmLabel={
          scopesModalState?.mode === "edit"
            ? t("common.save")
            : t("hub.keys.applyScopes")
        }
        busy={
          scopesModalState?.mode === "edit" &&
          busyId !== "" &&
          busyId === scopesModalState.target.id
        }
        initialValue={
          scopesModalState?.mode === "edit"
            ? {
                scopes:
                  scopesModalState.target.scopes.length > 0
                    ? [...scopesModalState.target.scopes]
                    : ["*"],
                claude: extractClaudeScopeDraft(scopesModalState.target.provider_scopes),
                cmdcode: extractCmdCodeScopeDraft(scopesModalState.target.provider_scopes),
                codebuddy: extractCodeBuddyScopeDraft(scopesModalState.target.provider_scopes),
                chatgpt: extractChatGPTScopeDraft(scopesModalState.target.provider_scopes),
                compression: normalizeKeyCompressionOverride(scopesModalState.target.compression),
              }
            : {
                scopes,
                claude: claudeScopeDraft,
                cmdcode: cmdcodeScopeDraft,
                codebuddy: codebuddyScopeDraft,
                chatgpt: chatgptScopeDraft,
                compression: normalizeKeyCompressionOverride(compressionDraft),
              }
        }
        providers={providers}
        claudeAccounts={claudeAccounts}
        cmdcodeAccounts={cmdcodeAccounts}
        codebuddyAccounts={codebuddyAccounts}
        chatgptAccounts={chatgptAccounts}
        compressionCombos={compressionCombos}
        onClose={() => setScopesModalState(null)}
        onConfirm={handleScopesModalConfirm}
      />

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
