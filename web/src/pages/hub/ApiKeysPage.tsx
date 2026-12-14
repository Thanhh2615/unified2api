import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Copy, Eye, EyeOff, Pencil, Plus, RefreshCw, Search, Shield, Trash2, X } from "lucide-react";
import { apiRequest, fetchGatewayPublishContext, resolveGatewayOrigin, type GatewayPublishContext } from "../../lib/api";
import { copyText, formatDateTime, formatNumber } from "../../lib/format";
import {
  allowsProvider,
  buildMultiProviderScopesPayload,
  emptyChatGPTScopeDraft,
  emptyClaudeScopeDraft,
  emptyCmdCodeScopeDraft,
  emptyCodeBuddyScopeDraft,
  extractChatGPTScopeDraft,
  extractClaudeScopeDraft,
  extractCmdCodeScopeDraft,
  extractCodeBuddyScopeDraft,
  formatChatGPTPlan,
  formatCodeBuddyPlan,
  matchesKeySearch,
  summarizeChatGPTScope,
  summarizeClaudeScope,
  summarizeCmdCodeScope,
  summarizeCodeBuddyScope,
  validateChatGPTScopeDraft,
  validateClaudeScopeDraft,
  validateCmdCodeScopeDraft,
  validateCodeBuddyScopeDraft,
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
import { Modal } from "../../components/Modal";
import { ConfirmModal, PromptModal } from "../../components/ConfirmModal";
import { useToast } from "../../components/Toast";
import { ClaudeScopePicker } from "./ClaudeScopePicker";
import { CmdCodeScopePicker } from "./CmdCodeScopePicker";
import { ProviderAccountScopePicker } from "./ProviderAccountScopePicker";
import type { CmdCodeAccount } from "../../providers/cmdcode/types";
import type { CodeBuddyAccount } from "../../providers/codebuddy/types";
import type { ChatGPTAccount } from "../../providers/chatgpt/types";
import type {
  APIKeyView,
  CreatedAPIKeyResponse,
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
  const [cmdcodeAccounts, setCmdcodeAccounts] = useState<CmdCodeScopeAccountOption[]>([]);
  const [codebuddyAccounts, setCodebuddyAccounts] = useState<CodeBuddyScopeAccountOption[]>([]);
  const [chatgptAccounts, setChatgptAccounts] = useState<ChatGPTScopeAccountOption[]>([]);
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
  const [creating, setCreating] = useState(false);

  const [createdBanner, setCreatedBanner] = useState<{ rawKey: string; label: string } | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [copiedEnv, setCopiedEnv] = useState(false);

  const [renameTarget, setRenameTarget] = useState<APIKeyView | null>(null);
  const [editScopesTarget, setEditScopesTarget] = useState<APIKeyView | null>(null);
  const [editScopesDraft, setEditScopesDraft] = useState<string[]>(["*"]);
  const [editClaudeScopeDraft, setEditClaudeScopeDraft] = useState<ClaudeScopeDraft>(emptyClaudeScopeDraft);
  const [editCmdcodeScopeDraft, setEditCmdcodeScopeDraft] = useState<CmdCodeScopeDraft>(emptyCmdCodeScopeDraft);
  const [editCodebuddyScopeDraft, setEditCodebuddyScopeDraft] = useState<CodeBuddyScopeDraft>(emptyCodeBuddyScopeDraft);
  const [editChatgptScopeDraft, setEditChatgptScopeDraft] = useState<ChatGPTScopeDraft>(emptyChatGPTScopeDraft);
  const [deleteTarget, setDeleteTarget] = useState<APIKeyView | null>(null);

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
      ]);
      setKeys(keysRes.keys ?? []);
      setProviders(provRes.providers ?? []);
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
  const hasClaudeProvider = useMemo(() => providers.some((p) => p.id === "claude"), [providers]);
  const hasCmdCodeProvider = useMemo(() => providers.some((p) => p.id === "cmdcode"), [providers]);
  const hasCodeBuddyProvider = useMemo(() => providers.some((p) => p.id === "codebuddy"), [providers]);
  const hasChatGPTProvider = useMemo(() => providers.some((p) => p.id === "chatgpt"), [providers]);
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

  const codebuddyScopeLabels = useMemo(
    () => ({
      title: t("hub.keys.codebuddyScope"),
      allLabel: t("hub.keys.codebuddyScopeAll"),
      accountsLabel: t("hub.keys.codebuddyScopeAccounts"),
      plansLabel: t("hub.keys.codebuddyScopePlans"),
      accountsHint: t("hub.keys.codebuddyScopeAccountsHint"),
      plansHint: t("hub.keys.codebuddyScopePlansHint"),
      searchPlaceholder: t("hub.keys.codebuddyScopeSearch"),
      noAccounts: t("hub.keys.codebuddyScopeNoAccounts"),
    }),
    [t],
  );

  const chatgptScopeLabels = useMemo(
    () => ({
      title: t("hub.keys.chatgptScope"),
      allLabel: t("hub.keys.chatgptScopeAll"),
      accountsLabel: t("hub.keys.chatgptScopeAccounts"),
      plansLabel: t("hub.keys.chatgptScopePlans"),
      accountsHint: t("hub.keys.chatgptScopeAccountsHint"),
      plansHint: t("hub.keys.chatgptScopePlansHint"),
      searchPlaceholder: t("hub.keys.chatgptScopeSearch"),
      noAccounts: t("hub.keys.chatgptScopeNoAccounts"),
    }),
    [t],
  );

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (trimmedCustomKey !== "" && (trimmedCustomKey.length < 16 || trimmedCustomKey.length > 256)) {
      pushToast(t("hub.keys.customHint"), "bad");
      return;
    }
    const claudeScopeError = hasClaudeProvider
      ? validateClaudeScopeDraft(scopes, claudeScopeDraft)
      : null;
    if (claudeScopeError === "accounts_required") {
      pushToast(t("hub.keys.claudeScopeAccountsRequired"), "bad");
      return;
    }
    if (claudeScopeError === "plans_required") {
      pushToast(t("hub.keys.claudeScopePlansRequired"), "bad");
      return;
    }
    const cmdcodeScopeError = hasCmdCodeProvider
      ? validateCmdCodeScopeDraft(scopes, cmdcodeScopeDraft)
      : null;
    if (cmdcodeScopeError === "accounts_required") {
      pushToast(t("hub.keys.cmdcodeScopeAccountsRequired"), "bad");
      return;
    }
    if (cmdcodeScopeError === "plans_required") {
      pushToast(t("hub.keys.cmdcodeScopePlansRequired"), "bad");
      return;
    }
    const codebuddyScopeError = hasCodeBuddyProvider
      ? validateCodeBuddyScopeDraft(scopes, codebuddyScopeDraft)
      : null;
    if (codebuddyScopeError === "accounts_required") {
      pushToast(t("hub.keys.codebuddyScopeAccountsRequired"), "bad");
      return;
    }
    if (codebuddyScopeError === "plans_required") {
      pushToast(t("hub.keys.codebuddyScopePlansRequired"), "bad");
      return;
    }
    const chatgptScopeError = hasChatGPTProvider
      ? validateChatGPTScopeDraft(scopes, chatgptScopeDraft)
      : null;
    if (chatgptScopeError === "accounts_required") {
      pushToast(t("hub.keys.chatgptScopeAccountsRequired"), "bad");
      return;
    }
    if (chatgptScopeError === "plans_required") {
      pushToast(t("hub.keys.chatgptScopePlansRequired"), "bad");
      return;
    }
    const providerScopesPayload =
      hasClaudeProvider || hasCmdCodeProvider || hasCodeBuddyProvider || hasChatGPTProvider
        ? buildMultiProviderScopesPayload(
            scopes,
            {
              ...(hasClaudeProvider ? { claude: claudeScopeDraft } : {}),
              ...(hasCmdCodeProvider ? { cmdcode: cmdcodeScopeDraft } : {}),
              ...(hasCodeBuddyProvider ? { codebuddy: codebuddyScopeDraft } : {}),
              ...(hasChatGPTProvider ? { chatgpt: chatgptScopeDraft } : {}),
            },
            false,
          )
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
      setCmdcodeScopeDraft(emptyCmdCodeScopeDraft());
      setCodebuddyScopeDraft(emptyCodeBuddyScopeDraft());
      setChatgptScopeDraft(emptyChatGPTScopeDraft());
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
    const claudeScopeError = hasClaudeProvider
      ? validateClaudeScopeDraft(editScopesDraft, editClaudeScopeDraft)
      : null;
    if (claudeScopeError === "accounts_required") {
      pushToast(t("hub.keys.claudeScopeAccountsRequired"), "bad");
      return;
    }
    if (claudeScopeError === "plans_required") {
      pushToast(t("hub.keys.claudeScopePlansRequired"), "bad");
      return;
    }
    const cmdcodeScopeError = hasCmdCodeProvider
      ? validateCmdCodeScopeDraft(editScopesDraft, editCmdcodeScopeDraft)
      : null;
    if (cmdcodeScopeError === "accounts_required") {
      pushToast(t("hub.keys.cmdcodeScopeAccountsRequired"), "bad");
      return;
    }
    if (cmdcodeScopeError === "plans_required") {
      pushToast(t("hub.keys.cmdcodeScopePlansRequired"), "bad");
      return;
    }
    const codebuddyScopeError = hasCodeBuddyProvider
      ? validateCodeBuddyScopeDraft(editScopesDraft, editCodebuddyScopeDraft)
      : null;
    if (codebuddyScopeError === "accounts_required") {
      pushToast(t("hub.keys.codebuddyScopeAccountsRequired"), "bad");
      return;
    }
    if (codebuddyScopeError === "plans_required") {
      pushToast(t("hub.keys.codebuddyScopePlansRequired"), "bad");
      return;
    }
    const chatgptScopeError = hasChatGPTProvider
      ? validateChatGPTScopeDraft(editScopesDraft, editChatgptScopeDraft)
      : null;
    if (chatgptScopeError === "accounts_required") {
      pushToast(t("hub.keys.chatgptScopeAccountsRequired"), "bad");
      return;
    }
    if (chatgptScopeError === "plans_required") {
      pushToast(t("hub.keys.chatgptScopePlansRequired"), "bad");
      return;
    }
    const providerScopesPayload =
      hasClaudeProvider || hasCmdCodeProvider || hasCodeBuddyProvider || hasChatGPTProvider
        ? buildMultiProviderScopesPayload(
            editScopesDraft,
            {
              ...(hasClaudeProvider ? { claude: editClaudeScopeDraft } : {}),
              ...(hasCmdCodeProvider ? { cmdcode: editCmdcodeScopeDraft } : {}),
              ...(hasCodeBuddyProvider ? { codebuddy: editCodebuddyScopeDraft } : {}),
              ...(hasChatGPTProvider ? { chatgpt: editChatgptScopeDraft } : {}),
            },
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
        const cmdcodeSummary = summarizeCmdCodeScope(r);
        const codebuddySummary = summarizeCodeBuddyScope(r);
        const chatgptSummary = summarizeChatGPTScope(r);
        const singleCmdCodeLabel =
          cmdcodeSummary?.mode === "accounts" && cmdcodeSummary.singleAccountId
            ? cmdcodeAccountNameMap.get(cmdcodeSummary.singleAccountId) ||
              cmdcodeSummary.singleAccountId
            : "";
        const singleCodeBuddyLabel =
          codebuddySummary?.mode === "accounts" && codebuddySummary.singleAccountId
            ? codebuddyAccountNameMap.get(codebuddySummary.singleAccountId) ||
              codebuddySummary.singleAccountId
            : "";
        const singleChatGPTLabel =
          chatgptSummary?.mode === "accounts" && chatgptSummary.singleAccountId
            ? chatgptAccountNameMap.get(chatgptSummary.singleAccountId) ||
              chatgptSummary.singleAccountId
            : "";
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
            {cmdcodeSummary && (
              <span title={cmdcodeSummary.title} className="inline-flex">
                <Badge tone="warn">
                  {cmdcodeSummary.mode === "accounts"
                    ? singleCmdCodeLabel
                      ? `CmdCode: ${singleCmdCodeLabel}`
                      : t("hub.keys.cmdcodeScopeBadgeAccounts", cmdcodeSummary.count)
                    : t("hub.keys.cmdcodeScopeBadgePlans", cmdcodeSummary.formattedPlans)}
                </Badge>
              </span>
            )}
            {codebuddySummary && (
              <span title={codebuddySummary.title} className="inline-flex">
                <Badge tone="warn">
                  {codebuddySummary.mode === "accounts"
                    ? singleCodeBuddyLabel
                      ? `CodeBuddy: ${singleCodeBuddyLabel}`
                      : t("hub.keys.codebuddyScopeBadgeAccounts", codebuddySummary.count)
                    : t("hub.keys.codebuddyScopeBadgePlans", codebuddySummary.formattedPlans)}
                </Badge>
              </span>
            )}
            {chatgptSummary && (
              <span title={chatgptSummary.title} className="inline-flex">
                <Badge tone="warn">
                  {chatgptSummary.mode === "accounts"
                    ? singleChatGPTLabel
                      ? `ChatGPT: ${singleChatGPTLabel}`
                      : t("hub.keys.chatgptScopeBadgeAccounts", chatgptSummary.count)
                    : t("hub.keys.chatgptScopeBadgePlans", chatgptSummary.formattedPlans)}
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
                setEditCmdcodeScopeDraft(extractCmdCodeScopeDraft(r.provider_scopes));
                setEditCodebuddyScopeDraft(extractCodeBuddyScopeDraft(r.provider_scopes));
                setEditChatgptScopeDraft(extractChatGPTScopeDraft(r.provider_scopes));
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
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("hub.keys.title")}
          </h1>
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
            <div className="space-y-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2">
              <label className="flex w-full items-center gap-2.5 rounded-[var(--r-sm)] px-2 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={scopes.includes("*")}
                  onChange={() => setScopes(toggleScopeList(scopes, "*"))}
                />
                <span className="min-w-0 flex-1">
                  {t("hub.keys.scopeAllLabel")}{" "}
                  <span className="font-mono text-[11px] font-normal text-[var(--text-3)]">(*)</span>
                </span>
              </label>

              {scopes.includes("*") && (
                <p className="px-2 pb-1 text-[11px] text-[var(--text-3)]">
                  {t("hub.keys.scopeAllActiveHint")}
                </p>
              )}

              <div className="border-t border-[var(--border-1)] pt-1 space-y-1">
                {providers.map((p) => {
                  const isWildcard = scopes.includes("*");
                  const checked = !isWildcard && scopes.includes(p.id);
                  return (
                    <label
                      key={p.id}
                      className={`flex w-full items-center gap-2.5 rounded-[var(--r-sm)] px-2 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer ${
                        isWildcard ? "opacity-65 hover:opacity-100" : ""
                      }`}
                    >
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        checked={checked}
                        onChange={() => setScopes(toggleScopeList(scopes, p.id))}
                      />
                      <span className="min-w-0 flex-1 truncate">
                        {p.name}{" "}
                        <span className="font-mono text-[11px] text-[var(--text-3)]">({p.id})</span>
                      </span>
                    </label>
                  );
                })}
              </div>
            </div>
          </div>

          {hasClaudeProvider && allowsProvider(scopes, "claude") && (
            <ClaudeScopePicker
              draft={claudeScopeDraft}
              onChange={setClaudeScopeDraft}
              accounts={claudeAccounts}
            />
          )}

          {hasCmdCodeProvider && allowsProvider(scopes, "cmdcode") && (
            <CmdCodeScopePicker
              draft={cmdcodeScopeDraft}
              onChange={setCmdcodeScopeDraft}
              accounts={cmdcodeAccounts}
            />
          )}

          {hasCodeBuddyProvider && allowsProvider(scopes, "codebuddy") && (
            <ProviderAccountScopePicker
              draft={codebuddyScopeDraft}
              onChange={setCodebuddyScopeDraft}
              accounts={codebuddyAccounts}
              labels={codebuddyScopeLabels}
              formatPlan={formatCodeBuddyPlan}
              presetPlans={["intl", "cn"]}
            />
          )}

          {hasChatGPTProvider && allowsProvider(scopes, "chatgpt") && (
            <ProviderAccountScopePicker
              draft={chatgptScopeDraft}
              onChange={setChatgptScopeDraft}
              accounts={chatgptAccounts}
              labels={chatgptScopeLabels}
              formatPlan={formatChatGPTPlan}
              presetPlans={["free", "plus", "pro", "team"]}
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
        <div className="space-y-3 max-h-[62vh] overflow-y-auto pr-1">
          <div className="space-y-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2">
            <label className="flex w-full items-center gap-2.5 rounded-[var(--r-sm)] px-2 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={editScopesDraft.includes("*")}
                onChange={() => setEditScopesDraft((prev) => toggleScopeList(prev, "*"))}
              />
              <span className="min-w-0 flex-1">
                {t("hub.keys.scopeAllLabel")}{" "}
                <span className="font-mono text-[11px] font-normal text-[var(--text-3)]">(*)</span>
              </span>
            </label>
            {editScopesDraft.includes("*") && (
              <p className="px-2 pb-1 text-[11px] text-[var(--text-3)]">
                {t("hub.keys.scopeAllActiveHint")}
              </p>
            )}
            <div className="border-t border-[var(--border-1)] pt-1 space-y-1">
              {providers.map((p) => {
                const isWildcard = editScopesDraft.includes("*");
                return (
                  <label
                    key={p.id}
                    className={`flex w-full items-center gap-2.5 rounded-[var(--r-sm)] px-2 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer ${
                      isWildcard ? "opacity-65 hover:opacity-100" : ""
                    }`}
                  >
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      checked={!isWildcard && editScopesDraft.includes(p.id)}
                      onChange={() => setEditScopesDraft((prev) => toggleScopeList(prev, p.id))}
                    />
                    <span className="min-w-0 flex-1 truncate">
                      {p.name}{" "}
                      <span className="font-mono text-[11px] text-[var(--text-3)]">({p.id})</span>
                    </span>
                  </label>
                );
              })}
            </div>
          </div>

          {hasClaudeProvider && allowsProvider(editScopesDraft, "claude") && (
            <ClaudeScopePicker
              draft={editClaudeScopeDraft}
              onChange={setEditClaudeScopeDraft}
              accounts={claudeAccounts}
            />
          )}

          {hasCmdCodeProvider && allowsProvider(editScopesDraft, "cmdcode") && (
            <CmdCodeScopePicker
              draft={editCmdcodeScopeDraft}
              onChange={setEditCmdcodeScopeDraft}
              accounts={cmdcodeAccounts}
            />
          )}

          {hasCodeBuddyProvider && allowsProvider(editScopesDraft, "codebuddy") && (
            <ProviderAccountScopePicker
              draft={editCodebuddyScopeDraft}
              onChange={setEditCodebuddyScopeDraft}
              accounts={codebuddyAccounts}
              labels={codebuddyScopeLabels}
              formatPlan={formatCodeBuddyPlan}
              presetPlans={["intl", "cn"]}
            />
          )}

          {hasChatGPTProvider && allowsProvider(editScopesDraft, "chatgpt") && (
            <ProviderAccountScopePicker
              draft={editChatgptScopeDraft}
              onChange={setEditChatgptScopeDraft}
              accounts={chatgptAccounts}
              labels={chatgptScopeLabels}
              formatPlan={formatChatGPTPlan}
              presetPlans={["free", "plus", "pro", "team"]}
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
