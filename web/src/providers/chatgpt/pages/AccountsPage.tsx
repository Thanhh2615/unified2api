import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Activity,
  Brain,
  Check,
  Copy,
  Eye,
  ExternalLink,
  KeyRound,
  Link2,
  Power,
  RefreshCw,
  Search,
  Trash2,
  Upload,
} from "lucide-react";
import { chatgptApi } from "../api";
import type {
  ChatGPTAccount,
  ChatGPTImportSource,
  ChatGPTMemoryResponse,
  ChatGPTOAuthStart,
} from "../types";
import {
  filterChatGPTAccounts,
  formatChatGPTPlanLabel,
  isAccountCooling,
  resolveChatGPTStatusTone,
  runChatGPTBatchAction,
  type ChatGPTAccountStatusFilter,
  type ChatGPTBatchFailure,
} from "../helpers";
import { hubPoolApi } from "../../_shared/freekit/api";
import type { SharedProxyProfile } from "../../_shared/freekit/types";
import { useI18n } from "../../../i18n";
import {
  copyText,
  formatCompact,
  formatDateTime,
  formatNumber,
  formatProxyDisplay,
  isMaskedProxyUrl,
  findUniqueProxyMatch,
} from "../../../lib/format";
import { formatProxyIntelCompact } from "../../../lib/proxyIntel";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { Badge } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function ChatGPTAccountsPage() {
  const { t, lang, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();

  const [accounts, setAccounts] = useState<ChatGPTAccount[]>([]);
  const [sources, setSources] = useState<ChatGPTImportSource[]>([]);
  const [sharedProxies, setSharedProxies] = useState<SharedProxyProfile[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);

  // Filters
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<ChatGPTAccountStatusFilter>("all");
  const [planFilter, setPlanFilter] = useState("all");

  // Inspector draft
  const [draftName, setDraftName] = useState("");
  const [draftProxy, setDraftProxy] = useState("");
  const [selectedPoolProxyId, setSelectedPoolProxyId] = useState("");
  const [savingMeta, setSavingMeta] = useState(false);

  // Modals: OAuth / Import / Sources / Reveal / Deletes
  const [oauthOpen, setOauthOpen] = useState(false);
  const [oauthEmail, setOauthEmail] = useState("");
  const [oauthSession, setOauthSession] = useState<ChatGPTOAuthStart | null>(null);
  const [oauthCallback, setOauthCallback] = useState("");
  const [oauthBusy, setOauthBusy] = useState(false);

  const [importOpen, setImportOpen] = useState(false);
  const [importPayload, setImportPayload] = useState("");
  const [importing, setImporting] = useState(false);

  const [sourcesOpen, setSourcesOpen] = useState(false);
  const [sourceKind, setSourceKind] = useState<"cpa" | "sub2api">("cpa");
  const [sourceName, setSourceName] = useState("");
  const [sourceBaseURL, setSourceBaseURL] = useState("");
  const [sourceSecret, setSourceSecret] = useState("");
  const [sourceEmail, setSourceEmail] = useState("");
  const [sourcePassword, setSourcePassword] = useState("");
  const [sourceGroupID, setSourceGroupID] = useState("");
  const [savingSource, setSavingSource] = useState(false);
  const [syncingSourceId, setSyncingSourceId] = useState<string | null>(null);

  const [deleteAccountTarget, setDeleteAccountTarget] = useState<ChatGPTAccount | null>(null);
  const [deleteSourceTarget, setDeleteSourceTarget] = useState<ChatGPTImportSource | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [revealPromptOpen, setRevealPromptOpen] = useState(false);
  const [revealing, setRevealing] = useState(false);
  const [revealedSecret, setRevealedSecret] = useState<{
    label: string;
    accessToken?: string;
    refreshToken?: string;
  } | null>(null);
  const [copiedToken, setCopiedToken] = useState(false);
  const [memoryState, setMemoryState] = useState<ChatGPTMemoryResponse | null>(null);
  const [memoryLoading, setMemoryLoading] = useState(false);
  const [memoryError, setMemoryError] = useState<string | null>(null);
  const [memoryBusy, setMemoryBusy] = useState(false);
  const [clearMemoryTarget, setClearMemoryTarget] = useState<ChatGPTAccount | null>(null);
  const [clearingMemory, setClearingMemory] = useState(false);
  const [clearingCooldownId, setClearingCooldownId] = useState<string | null>(null);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [batchKind, setBatchKind] = useState<"memory_on" | "memory_off" | "clear" | null>(null);
  const [batchProgress, setBatchProgress] = useState<{ done: number; total: number } | null>(null);
  const [batchFailures, setBatchFailures] = useState<{
    kind: "memory_on" | "memory_off" | "clear";
    items: ChatGPTBatchFailure[];
  } | null>(null);
  const [batchClearConfirmOpen, setBatchClearConfirmOpen] = useState(false);
  const memoryRequestSeq = useRef(0);
  const loadingRef = useRef(false);
  const reloadQueuedRef = useRef(false);

  const load = useCallback(async () => {
    if (loadingRef.current) {
      reloadQueuedRef.current = true;
      return;
    }
    loadingRef.current = true;
    try {
      const [acctRes, srcRes, proxyRes] = await Promise.all([
        chatgptApi.listAccounts(),
        chatgptApi.listSources(),
        hubPoolApi.getProxies().catch(() => [] as SharedProxyProfile[]),
      ]);
      const list = acctRes.accounts ?? [];
      setAccounts(list);
      setSources(srcRes.sources ?? []);
      setSharedProxies(proxyRes);
      setSelectedIds((prev) => prev.filter((id) => list.some((a) => a.id === id)));
      setSelectedId((prev) => {
        if (prev && list.some((a) => a.id === prev)) return prev;
        return list[0]?.id ?? null;
      });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      loadingRef.current = false;
      setLoading(false);
      if (reloadQueuedRef.current) {
        reloadQueuedRef.current = false;
        void load();
      }
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const onVisible = () => {
      if (document.visibilityState === "visible") {
        void load();
      }
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [load]);

  const availablePlans = useMemo(() => {
    const set = new Set<string>();
    for (const a of accounts) {
      if (a.plan) set.add(a.plan.toLowerCase());
    }
    return Array.from(set).sort();
  }, [accounts]);

  const filtered = useMemo(
    () => filterChatGPTAccounts(accounts, { search, statusFilter, planFilter }),
    [accounts, search, statusFilter, planFilter],
  );

  const selectedAccount = useMemo(
    () => accounts.find((a) => a.id === selectedId) ?? filtered[0] ?? null,
    [accounts, filtered, selectedId],
  );

  const loadMemory = useCallback(async (accountId: string) => {
    const seq = ++memoryRequestSeq.current;
    setMemoryLoading(true);
    setMemoryError(null);
    try {
      const res = await chatgptApi.getAccountMemory(accountId);
      if (seq !== memoryRequestSeq.current) return;
      setMemoryState(res);
    } catch (err) {
      if (seq !== memoryRequestSeq.current) return;
      setMemoryState(null);
      setMemoryError(err instanceof Error ? err.message : String(err));
    } finally {
      if (seq === memoryRequestSeq.current) setMemoryLoading(false);
      await load();
    }
  }, [load]);

  // Never auto-query upstream /memory on mount or row selection: a 401 + definitive
  // refresh failure could otherwise trigger account invalidation/removal on mere viewing.
  useEffect(() => {
    memoryRequestSeq.current += 1;
    setMemoryState(null);
    setMemoryError(null);
    setMemoryLoading(false);
  }, [selectedAccount?.id]);

  useEffect(() => {
    if (!selectedAccount) return;
    setDraftName(selectedAccount.name);
    setDraftProxy(selectedAccount.proxy ?? "");
    setSelectedPoolProxyId(findUniqueProxyMatch(selectedAccount.proxy ?? "", sharedProxies)?.id ?? "");
  }, [selectedAccount, sharedProxies]);

  const activeCount = useMemo(
    () => accounts.filter((a) => a.enabled && a.status.toLowerCase() === "active").length,
    [accounts],
  );

  const handleSaveMeta = async (e: FormEvent) => {
    e.preventDefault();
    if (!selectedAccount) return;
    setSavingMeta(true);
    try {
      const currentProxy = selectedAccount.proxy ?? "";
      if (!selectedPoolProxyId && draftProxy.trim() !== currentProxy.trim() && isMaskedProxyUrl(draftProxy)) {
        throw new Error("A masked proxy cannot be saved as credentials");
      }
      const currentId = findUniqueProxyMatch(currentProxy, sharedProxies)?.id ?? "";
      await chatgptApi.patchAccount(selectedAccount.id, {
        name: draftName.trim(),
        ...(!selectedPoolProxyId && draftProxy.trim() !== currentProxy.trim() && !isMaskedProxyUrl(draftProxy)
          ? { proxy: draftProxy.trim() }
          : {}),
      });
      if (selectedPoolProxyId && selectedPoolProxyId !== currentId) {
        const result = await hubPoolApi.assignProxies({
          mode: "single",
          target_proxy_id: selectedPoolProxyId,
          targets: [{ provider_id: "chatgpt", account_id: selectedAccount.id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      }
      pushToast(t("chatgpt.accounts.metaSaved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSavingMeta(false);
      await load();
    }
  };

  const handleToggleEnabled = async (acc: ChatGPTAccount) => {
    setBusyId(acc.id);
    try {
      await chatgptApi.patchAccount(acc.id, { enabled: !acc.enabled });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
      await load();
    }
  };

  const handleClearCooldown = async (acc: ChatGPTAccount) => {
    setClearingCooldownId(acc.id);
    try {
      await chatgptApi.clearAccountCooldown(acc.id);
      pushToast(
        t("chatgpt.accounts.clearCooldownDone", acc.email || acc.name || acc.id),
        "ok",
      );
    } catch (err) {
      pushToast(
        t("chatgpt.accounts.clearCooldownFail", err instanceof Error ? err.message : String(err)),
        "bad",
      );
    } finally {
      setClearingCooldownId(null);
      await load();
    }
  };

  const handleTest = async (acc: ChatGPTAccount) => {
    setBusyId(acc.id);
    try {
      const res = await chatgptApi.testAccount(acc.id);
      pushToast(
        res.ok
          ? t("chatgpt.accounts.testOk", res.email || acc.email)
          : t("chatgpt.accounts.testFail", res.error || t("status.error")),
        res.ok ? "ok" : "bad",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
      await load();
    }
  };

  const handleRefresh = async (acc: ChatGPTAccount) => {
    setBusyId(acc.id);
    try {
      const res = await chatgptApi.refreshAccount(acc.id);
      pushToast(
        res.ok
          ? t("chatgpt.accounts.refreshOk", res.account?.email || acc.email || acc.name || acc.id)
          : t("chatgpt.accounts.refreshFail", res.error || t("status.error")),
        res.ok ? "ok" : "bad",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
      await load();
    }
  };

  const handleToggleMemory = async () => {
    if (!selectedAccount || !memoryState || memoryBusy) return;
    const target = selectedAccount;
    const seq = ++memoryRequestSeq.current;
    setMemoryBusy(true);
    try {
      const res = await chatgptApi.setAccountMemory(target.id, !memoryState.memory_enabled);
      if (seq === memoryRequestSeq.current) {
        setMemoryState(res);
      }
      const label = target.email || target.name || target.id;
      pushToast(
        t(
          res.memory_enabled
            ? "chatgpt.accounts.memoryEnabledToast"
            : "chatgpt.accounts.memoryDisabledToast",
          label,
        ),
        "ok",
      );
    } catch (err) {
      const reason = err instanceof Error ? err.message : String(err);
      pushToast(t("chatgpt.accounts.memoryUpdateFail", reason), "bad");
    } finally {
      setMemoryBusy(false);
      await load();
    }
  };

  const handleConfirmClearConversations = async () => {
    if (!clearMemoryTarget) return;
    const target = clearMemoryTarget;
    setClearingMemory(true);
    try {
      await chatgptApi.clearAccountConversations(target.id);
      setClearMemoryTarget(null);
      pushToast(
        t("chatgpt.accounts.clearConversationsDone", target.email || target.name || target.id),
        "ok",
      );
    } catch (err) {
      const reason = err instanceof Error ? err.message : String(err);
      pushToast(t("chatgpt.accounts.clearConversationsFail", reason), "bad");
    } finally {
      setClearingMemory(false);
      await load();
    }
  };

  const runBatch = async (
    kind: "memory_on" | "memory_off" | "clear",
    ids: readonly string[],
  ) => {
    if (ids.length === 0 || batchKind !== null) return;
    setBatchKind(kind);
    setBatchProgress({ done: 0, total: ids.length });
    setBatchFailures(null);
    try {
      const result = await runChatGPTBatchAction(
        ids,
        async (id) => {
          if (kind === "memory_on") {
            await chatgptApi.setAccountMemory(id, true);
          } else if (kind === "memory_off") {
            await chatgptApi.setAccountMemory(id, false);
          } else {
            await chatgptApi.clearAccountConversations(id);
          }
        },
        (done, total) => setBatchProgress({ done, total }),
      );
      if (result.failed.length > 0) {
        setBatchFailures({ kind, items: result.failed });
      }
      pushToast(
        t("chatgpt.accounts.batchSummary", result.succeeded.length, result.failed.length),
        result.failed.length > 0 ? "bad" : "ok",
      );
    } finally {
      setBatchKind(null);
      setBatchProgress(null);
      await load();
    }
  };

  const toggleRowSelection = (id: string) => {
    setSelectedIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
  };

  const allFilteredSelected =
    filtered.length > 0 && filtered.every((acc) => selectedIds.includes(acc.id));

  const toggleSelectAllFiltered = () => {
    if (allFilteredSelected) {
      const filteredSet = new Set(filtered.map((a) => a.id));
      setSelectedIds((prev) => prev.filter((id) => !filteredSet.has(id)));
    } else {
      const merged = new Set([...selectedIds, ...filtered.map((a) => a.id)]);
      setSelectedIds(Array.from(merged));
    }
  };

  const handleRefreshAll = async () => {
    setRefreshingAll(true);
    try {
      const res = await chatgptApi.refreshAllAccounts(false);
      pushToast(
        t("chatgpt.accounts.refreshAllResult", res.checked, res.refreshed, res.failed),
        res.failed > 0 ? "bad" : "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRefreshingAll(false);
      await load();
    }
  };

  const handleConfirmDeleteAccount = async () => {
    if (!deleteAccountTarget) return;
    setDeleting(true);
    try {
      await chatgptApi.deleteAccount(deleteAccountTarget.id);
      setDeleteAccountTarget(null);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeleting(false);
      await load();
    }
  };

  const executeRevealSecret = async (account: ChatGPTAccount, password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    if (!usedBypass && !password.trim()) return;
    setRevealing(true);
    try {
      const res = await chatgptApi.revealAccountSecret(account.id, password);
      setRevealPromptOpen(false);
      setRevealedSecret({
        label: account.email || account.name || account.id,
        accessToken: res.access_token,
        refreshToken: res.refresh_token,
      });
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setRevealPromptOpen(true);
      }
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRevealing(false);
    }
  };

  const handleRequestReveal = () => {
    if (!selectedAccount || revealing) return;
    if (!requireReauthForReveal) {
      void executeRevealSecret(selectedAccount, "");
      return;
    }
    setRevealPromptOpen(true);
  };

  const handleRevealSubmit = async (password: string) => {
    if (!selectedAccount) return;
    await executeRevealSecret(selectedAccount, password);
  };

  const handleStartOAuth = async () => {
    setOauthBusy(true);
    try {
      const session = await chatgptApi.startOAuth(oauthEmail.trim());
      setOauthSession(session);
      window.open(session.authorize_url, "_blank", "noopener,noreferrer");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setOauthBusy(false);
    }
  };

  const handleCompleteOAuth = async () => {
    if (!oauthSession || !oauthCallback.trim()) return;
    setOauthBusy(true);
    try {
      await chatgptApi.completeOAuth(oauthSession.session_id, oauthCallback.trim());
      setOauthSession(null);
      setOauthCallback("");
      setOauthEmail("");
      setOauthOpen(false);
      pushToast(t("chatgpt.accounts.refreshOk"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setOauthBusy(false);
      await load();
    }
  };

  const handleCancelOAuth = async () => {
    if (oauthSession) {
      await chatgptApi.cancelOAuth(oauthSession.session_id).catch(() => undefined);
    }
    setOauthSession(null);
    setOauthCallback("");
    setOauthOpen(false);
  };

  const handleImport = async (e: FormEvent) => {
    e.preventDefault();
    if (!importPayload.trim()) return;
    setImporting(true);
    try {
      const res = await chatgptApi.importAccounts(importPayload);
      pushToast(
        t("chatgpt.accounts.importSuccess", res.added, res.updated, res.failed),
        res.failed > 0 && res.added === 0 ? "bad" : "ok",
      );
      setImportPayload("");
      setImportOpen(false);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setImporting(false);
    }
  };

  const handleSaveSource = async (e: FormEvent) => {
    e.preventDefault();
    if (!sourceBaseURL.trim()) return;
    setSavingSource(true);
    try {
      await chatgptApi.saveSource({
        kind: sourceKind,
        name: sourceName.trim() || sourceBaseURL.trim(),
        base_url: sourceBaseURL.trim(),
        ...(sourceKind === "cpa"
          ? { secret_key: sourceSecret.trim() }
          : {
              api_key: sourceSecret.trim() || undefined,
              email: sourceEmail.trim() || undefined,
              password: sourcePassword.trim() || undefined,
              group_id: sourceGroupID.trim() || undefined,
            }),
      });
      setSourceName("");
      setSourceBaseURL("");
      setSourceSecret("");
      setSourceEmail("");
      setSourcePassword("");
      setSourceGroupID("");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSavingSource(false);
    }
  };

  const handleSyncSource = async (id: string) => {
    setSyncingSourceId(id);
    try {
      const res = await chatgptApi.syncSource(id);
      if (res.ok) {
        pushToast(
          t("chatgpt.sources.syncOk", res.result.added, res.result.updated, res.result.failed),
          "ok",
        );
      } else {
        pushToast(t("chatgpt.sources.syncFail", res.error || t("status.error")), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSyncingSourceId(null);
    }
  };

  const handleConfirmDeleteSource = async () => {
    if (!deleteSourceTarget) return;
    setDeleting(true);
    try {
      await chatgptApi.deleteSource(deleteSourceTarget.id);
      setDeleteSourceTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("chatgpt.accounts.title")}
            </h1>
            <StatusTag tone={activeCount > 0 ? "ok" : "neutral"}>
              {formatNumber(activeCount, locale)}/{formatNumber(accounts.length, locale)}
            </StatusTag>
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("chatgpt.accounts.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={refreshingAll}
            onClick={() => void handleRefreshAll()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshingAll ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("chatgpt.accounts.refreshAll")}</span>
          </button>
          <button
            type="button"
            onClick={() => setSourcesOpen(true)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <Link2 className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("chatgpt.sources.manageBtn", sources.length)}</span>
          </button>
          <button
            type="button"
            onClick={() => setImportOpen(true)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("chatgpt.accounts.addManual")}</span>
          </button>
          <button
            type="button"
            onClick={() => setOauthOpen(true)}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
          >
            <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("chatgpt.accounts.oauthTitle")}</span>
          </button>
        </div>
      </header>

      <div className="panel-surface shrink-0 flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
          <div className="relative w-full sm:w-64">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-3)]" strokeWidth={1.75} />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("chatgpt.accounts.searchPlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-3 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
          </div>

          <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
            {(
              [
                { id: "all", label: t("chatgpt.accounts.filterAll") },
                { id: "active", label: t("chatgpt.accounts.filterActive") },
                { id: "cooling", label: t("chatgpt.accounts.filterCooling") },
                { id: "disabled", label: t("chatgpt.accounts.filterDisabled") },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => setStatusFilter(item.id)}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  statusFilter === item.id
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {item.label}
              </button>
            ))}
          </div>

          {availablePlans.length > 0 && (
            <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
              <button
                type="button"
                onClick={() => setPlanFilter("all")}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  planFilter === "all"
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {t("chatgpt.accounts.filterAll")}
              </button>
              {availablePlans.map((plan) => (
                <button
                  key={plan}
                  type="button"
                  onClick={() => setPlanFilter(plan)}
                  className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                    planFilter === plan
                      ? "seg-tab-active font-semibold"
                      : "font-medium"
                  }`}
                >
                  {formatChatGPTPlanLabel(plan)}
                </button>
              ))}
            </div>
          )}
        </div>

        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
          {t("chatgpt.accounts.listCount", filtered.length, accounts.length)}
        </span>
      </div>

      {(selectedIds.length > 0 || batchProgress || batchFailures) && (
        <div className="shrink-0 panel-surface px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            {selectedIds.length > 0 && (
              <span className="font-semibold text-[var(--text-1)] tabular-nums">
                {t("chatgpt.accounts.batchSelected", selectedIds.length)}
              </span>
            )}
            {batchProgress && (
              <span className="text-[var(--text-2)] tabular-nums">
                {t("chatgpt.accounts.batchProgress", batchProgress.done, batchProgress.total)}
              </span>
            )}
            {batchFailures && batchFailures.items.length > 0 && (
              <button
                type="button"
                disabled={batchKind !== null}
                onClick={() =>
                  void runBatch(
                    batchFailures.kind,
                    batchFailures.items.map((item) => item.id),
                  )
                }
                className="btn-danger inline-flex h-7 items-center gap-1 px-2.5 text-[11px] font-medium disabled:opacity-50"
              >
                <RefreshCw className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("chatgpt.accounts.batchRetryFailed", batchFailures.items.length)}</span>
              </button>
            )}
          </div>
          {selectedIds.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                disabled={batchKind !== null}
                onClick={() => void runBatch("memory_on", selectedIds)}
                className="btn-secondary h-7 px-2.5 text-[11px] font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.batchEnableMemory")}
              </button>
              <button
                type="button"
                disabled={batchKind !== null}
                onClick={() => void runBatch("memory_off", selectedIds)}
                className="btn-secondary h-7 px-2.5 text-[11px] font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.batchDisableMemory")}
              </button>
              <button
                type="button"
                disabled={batchKind !== null}
                onClick={() => setBatchClearConfirmOpen(true)}
                className="btn-danger h-7 px-2.5 text-[11px] font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.batchClearConversations")}
              </button>
              <button
                type="button"
                disabled={batchKind !== null}
                onClick={() => setSelectedIds([])}
                className="btn-secondary h-7 px-2 text-[11px] font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.batchClearSel")}
              </button>
            </div>
          )}
        </div>
      )}

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[minmax(0,1fr)_390px] gap-2.5 overflow-hidden">
        <section className="panel-surface flex flex-col min-h-0 overflow-hidden">
          {loading && accounts.length === 0 ? (
            <div className="flex-1 flex items-center justify-center p-8 text-xs text-[var(--text-3)]">
              {t("common.loading")}
            </div>
          ) : filtered.length === 0 ? (
            <div className="flex-1 flex flex-col items-center justify-center p-8 text-center">
              <p className="text-sm font-semibold text-[var(--text-1)]">{t("chatgpt.accounts.empty")}</p>
              <p className="mt-1 max-w-sm text-xs text-[var(--text-2)]">{t("chatgpt.accounts.emptySub")}</p>
              {accounts.length === 0 && (
                <button
                  type="button"
                  onClick={() => setOauthOpen(true)}
                  className="btn-primary mt-4 inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                >
                  <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("chatgpt.accounts.oauthTitle")}</span>
                </button>
              )}
            </div>
          ) : (
            <div className="flex-1 min-h-0 overflow-auto">
              <table className="w-full text-left border-collapse text-xs">
                <thead className="sticky top-0 z-10 bg-[var(--surface-2)] border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                  <tr>
                    <th className="w-8 pl-3 pr-1 py-2">
                      <input
                        type="checkbox"
                        className="u-checkbox"
                        aria-label={t("chatgpt.accounts.selectAll")}
                        checked={allFilteredSelected}
                        onChange={toggleSelectAllFiltered}
                      />
                    </th>
                    <th className="px-3 py-2">{t("chatgpt.accounts.colEmail")}</th>
                    <th className="px-3 py-2">{t("chatgpt.accounts.colPlan")}</th>
                    <th className="px-3 py-2">{t("chatgpt.accounts.colStatus")}</th>
                    <th className="px-3 py-2">Proxy</th>
                    <th className="px-3.5 py-2 text-right">{t("chatgpt.accounts.colUsage")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {filtered.map((acc) => {
                    const isSelected = selectedAccount?.id === acc.id;
                    const checked = selectedIds.includes(acc.id);
                    const cooling = isAccountCooling(acc);
                    const tone = cooling
                      ? "warn"
                      : resolveChatGPTStatusTone(acc.status, acc.enabled);
                    return (
                      <tr
                        key={acc.id}
                        onClick={() => setSelectedId(acc.id)}
                        className={`cursor-pointer transition-colors ${
                          isSelected
                            ? "bg-[var(--accent-soft)]/55"
                            : "hover:bg-[var(--surface-2)]/60"
                        }`}
                      >
                        <td
                          className="w-8 pl-3 pr-1 py-2.5"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            className="u-checkbox"
                            aria-label={t("chatgpt.accounts.selectRow", acc.email || acc.name || acc.id)}
                            checked={checked}
                            onChange={() => toggleRowSelection(acc.id)}
                          />
                        </td>
                        <td className="px-3 py-2.5 max-w-[230px]">
                          <div className="flex items-center gap-2 min-w-0">
                            <StatusBar tone={tone} size="md" />
                            <div className="min-w-0">
                              <div className="truncate font-medium text-[var(--text-1)]">
                                {acc.email || acc.name || acc.id}
                              </div>
                              <div className="truncate font-mono text-[11px] text-[var(--text-3)]">
                                {acc.name && acc.name !== acc.email ? `${acc.name} · ` : ""}
                                {acc.token_masked}
                              </div>
                            </div>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 whitespace-nowrap">
                          <Badge tone="accent">{formatChatGPTPlanLabel(acc.plan)}</Badge>
                        </td>
                        <td className="px-3 py-2.5 whitespace-nowrap">
                          <div className="flex flex-wrap items-center gap-1">
                            <StatusTag tone={tone}>
                              {acc.enabled ? acc.status : t("common.disabled")}
                            </StatusTag>
                            {cooling && (
                              <span
                                title={
                                  acc.cooldown_reason ||
                                  (acc.cooldown_until
                                    ? t(
                                        "chatgpt.accounts.cooldownUntil",
                                        formatDateTime(acc.cooldown_until, locale),
                                      )
                                    : undefined)
                                }
                              >
                                <Badge tone="warn">{t("chatgpt.accounts.cooldownBadge")}</Badge>
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="px-3 py-2.5 max-w-[140px]">
                          <span className="block truncate font-mono text-[11px] text-[var(--text-3)]">
                            {acc.proxy ? formatProxyDisplay(acc.proxy) : "direct"}
                          </span>
                        </td>
                        <td className="px-3.5 py-2.5 text-right font-mono tabular-nums">
                          <div className="text-[var(--text-1)]">
                            {formatNumber(acc.total_requests, locale)} req
                          </div>
                          <div className="text-[10.5px] text-[var(--text-3)]">
                            {formatCompact(acc.prompt_tokens + acc.completion_tokens, locale)} tok
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <aside className="panel-surface flex flex-col min-h-0 overflow-hidden">
          {!selectedAccount ? (
            <div className="flex-1 flex items-center justify-center p-6 text-center text-xs text-[var(--text-3)]">
              {t("chatgpt.accounts.selectHint")}
            </div>
          ) : (
            (() => {
              const selectedCooling = isAccountCooling(selectedAccount);
              const tone = selectedCooling
                ? "warn"
                : resolveChatGPTStatusTone(selectedAccount.status, selectedAccount.enabled);
              const isBusy =
                busyId === selectedAccount.id || clearingCooldownId === selectedAccount.id;
              return (
                <>
                  <div className="shrink-0 border-b border-[var(--border-1)] px-4 py-3 flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <StatusBar tone={tone} size="md" />
                        <h2 className="truncate text-sm font-semibold text-[var(--text-1)]">
                          {selectedAccount.email || selectedAccount.name || selectedAccount.id}
                        </h2>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5">
                        <StatusTag tone={tone}>
                          {selectedAccount.enabled ? selectedAccount.status : t("common.disabled")}
                        </StatusTag>
                        <Badge tone="accent">{formatChatGPTPlanLabel(selectedAccount.plan)}</Badge>
                        {selectedCooling && (
                          <span
                            title={selectedAccount.cooldown_reason || undefined}
                          >
                            <Badge tone="warn">
                              {selectedAccount.cooldown_until
                                ? t(
                                    "chatgpt.accounts.cooldownUntil",
                                    formatDateTime(selectedAccount.cooldown_until, locale),
                                  )
                                : t("chatgpt.accounts.cooldownBadge")}
                            </Badge>
                          </span>
                        )}
                        {selectedCooling && (
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleClearCooldown(selectedAccount)}
                            className="btn-secondary inline-flex h-5 items-center px-2 text-[10.5px] font-medium disabled:opacity-50"
                          >
                            {t("chatgpt.accounts.clearCooldown")}
                          </button>
                        )}
                      </div>
                    </div>

                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => void handleToggleEnabled(selectedAccount)}
                      className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                    >
                      <Power className="h-3.5 w-3.5" strokeWidth={1.75} />
                      <span>
                        {selectedAccount.enabled ? t("chatgpt.accounts.disable") : t("chatgpt.accounts.enable")}
                      </span>
                    </button>
                  </div>

                  <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-4">
                    <form onSubmit={handleSaveMeta} className="space-y-2.5">
                      <label className="block space-y-1">
                        <span className="text-[11px] font-medium text-[var(--text-2)]">
                          {t("chatgpt.accounts.fieldName")}
                        </span>
                        <input
                          type="text"
                          value={draftName}
                          onChange={(e) => setDraftName(e.target.value)}
                          className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                        />
                      </label>

                      <div className="space-y-1.5">
                        <span className="block text-[11px] font-medium text-[var(--text-2)]">
                          {t("chatgpt.accounts.fieldProxy")}
                        </span>
                        {sharedProxies.length > 0 && (
                          <select
                            value={selectedPoolProxyId}
                            onChange={(e) => {
                              setSelectedPoolProxyId(e.target.value);
                              if (!e.target.value) setDraftProxy("");
                            }}
                            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                          >
                            <option value="">{t("chatgpt.accounts.proxySharedHint")}</option>
                            {sharedProxies
                              .filter((px) => !px.trashed || selectedPoolProxyId === px.id)
                              .map((px) => {
                                const meta = formatProxyIntelCompact(px, lang);
                                const trashTag = px.trashed ? (lang === "en" ? " [Trash]" : " [Thùng rác]") : "";
                                return (
                                  <option key={px.id} value={px.id}>
                                    {px.name} ({formatProxyDisplay(px.masked_url ?? px.url)})
                                    {meta ? ` · ${meta}` : ""}
                                    {trashTag}
                                  </option>
                                );
                              })}
                          </select>
                        )}
                        <input
                          type="text"
                          value={selectedPoolProxyId ? "" : draftProxy}
                          disabled={Boolean(selectedPoolProxyId)}
                          onChange={(e) => setDraftProxy(e.target.value)}
                          placeholder={t("chatgpt.accounts.proxyPoolDefault")}
                          className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                        />
                      </div>

                      <div className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)]/60 px-2.5 py-2">
                        <span className="truncate font-mono text-[11px] text-[var(--text-2)]">
                          {selectedAccount.token_masked}
                        </span>
                        <button
                          type="button"
                          disabled={revealing}
                          onClick={handleRequestReveal}
                          className="btn-secondary inline-flex h-6 shrink-0 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                        >
                          <Eye className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("chatgpt.accounts.revealSecret")}</span>
                        </button>
                      </div>

                      <button
                        type="submit"
                        disabled={savingMeta}
                        className="btn-primary h-8 w-full text-xs font-medium disabled:opacity-60"
                      >
                        {savingMeta ? t("common.saving") : t("chatgpt.accounts.saveMeta")}
                      </button>
                    </form>

                    <div className="panel-subtle p-3 space-y-1.5 text-xs">
                      <div className="font-semibold text-[var(--text-1)]">
                        {t("chatgpt.accounts.usageSection")}
                      </div>
                      <div className="grid grid-cols-2 gap-2 font-mono text-[11px] tabular-nums">
                        <div>
                          <span className="text-[var(--text-3)]">Requests: </span>
                          <span className="text-[var(--text-1)]">
                            {formatNumber(selectedAccount.total_requests, locale)}
                          </span>
                        </div>
                        <div>
                          <span className="text-[var(--text-3)]">Tokens: </span>
                          <span className="text-[var(--text-1)]">
                            {formatCompact(selectedAccount.prompt_tokens + selectedAccount.completion_tokens, locale)}
                          </span>
                        </div>
                        {selectedAccount.last_used_at && (
                          <div className="col-span-2 text-[var(--text-3)]">
                            Last used: {formatDateTime(selectedAccount.last_used_at, locale)}
                          </div>
                        )}
                        {selectedAccount.expires_at ? (
                          <div className="col-span-2 text-[var(--text-3)]">
                            Expires: {formatDateTime(selectedAccount.expires_at, locale)}
                          </div>
                        ) : null}
                      </div>
                    </div>

                    <div className="panel-subtle p-3 space-y-2.5 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 font-semibold text-[var(--text-1)]">
                          <Brain className="h-3.5 w-3.5" strokeWidth={1.75} />
                          <span>{t("chatgpt.accounts.memorySection")}</span>
                        </div>
                        <button
                          type="button"
                          disabled={memoryLoading || memoryBusy || isBusy}
                          onClick={() => void loadMemory(selectedAccount.id)}
                          title={t("chatgpt.accounts.memoryQuery")}
                          aria-label={t("chatgpt.accounts.memoryQuery")}
                          className="btn-secondary inline-flex h-6 w-6 items-center justify-center p-0 disabled:opacity-50"
                        >
                          <RefreshCw
                            className={`h-3 w-3 ${memoryLoading ? "animate-spin" : ""}`}
                            strokeWidth={1.75}
                          />
                        </button>
                      </div>
                      <p className="text-[11px] leading-relaxed text-[var(--text-3)]">
                        {t("chatgpt.accounts.memoryDesc")}
                      </p>
                      {memoryLoading ? (
                        <div className="flex items-center gap-2 text-[11px] text-[var(--text-3)]">
                          <RefreshCw className="h-3 w-3 animate-spin" strokeWidth={1.75} />
                          <span>{t("chatgpt.accounts.memoryLoading")}</span>
                        </div>
                      ) : memoryError ? (
                        <div className="text-[11px] text-[var(--bad)] break-all">
                          {t("chatgpt.accounts.memoryLoadFailed", memoryError)}
                        </div>
                      ) : memoryState ? (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge tone={memoryState.memory_enabled ? "ok" : "neutral"}>
                            {t(
                              memoryState.memory_enabled
                                ? "chatgpt.accounts.memoryEnabled"
                                : "chatgpt.accounts.memoryDisabled",
                            )}
                          </Badge>
                          {memoryState.memory_opted_out && (
                            <span className="text-[11px] text-[var(--text-3)]">
                              {t("chatgpt.accounts.memoryOptedOut")}
                            </span>
                          )}
                        </div>
                      ) : (
                        <div className="text-[11px] text-[var(--text-3)]">
                          {t("chatgpt.accounts.memoryQueryHint")}
                        </div>
                      )}
                      <div className="flex flex-wrap gap-1.5">
                        <button
                          type="button"
                          disabled={memoryLoading || memoryBusy || isBusy}
                          onClick={() => void loadMemory(selectedAccount.id)}
                          className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-[11px] font-medium disabled:opacity-50"
                        >
                          <RefreshCw
                            className={`h-3 w-3 ${memoryLoading ? "animate-spin" : ""}`}
                            strokeWidth={1.75}
                          />
                          <span>{t("chatgpt.accounts.memoryCheckBtn")}</span>
                        </button>
                        {memoryState && (
                          <button
                            type="button"
                            disabled={memoryBusy || memoryLoading || isBusy}
                            onClick={() => void handleToggleMemory()}
                            className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-[11px] font-medium disabled:opacity-50"
                          >
                            <Power className="h-3 w-3" strokeWidth={1.75} />
                            <span>
                              {t(
                                memoryState.memory_enabled
                                  ? "chatgpt.accounts.memoryDisable"
                                  : "chatgpt.accounts.memoryEnable",
                              )}
                            </span>
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={memoryBusy || isBusy}
                          onClick={() => setClearMemoryTarget(selectedAccount)}
                          className="btn-danger inline-flex h-7 items-center gap-1 px-2.5 text-[11px] font-medium disabled:opacity-50"
                        >
                          <Trash2 className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("chatgpt.accounts.clearConversations")}</span>
                        </button>
                      </div>
                    </div>

                    {selectedAccount.last_error && (
                      <div className="panel-tint-rose p-2.5 text-xs text-[var(--bad)]">
                        <div className="font-semibold">{t("chatgpt.accounts.lastError")}</div>
                        <div className="mt-0.5 font-mono text-[11px] break-all">{selectedAccount.last_error}</div>
                      </div>
                    )}
                  </div>

                  <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5 flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void handleTest(selectedAccount)}
                        className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                      >
                        <Activity className="h-3.5 w-3.5" strokeWidth={1.5} />
                        <span>{t("chatgpt.accounts.test")}</span>
                      </button>
                      {selectedAccount.has_refresh_token && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleRefresh(selectedAccount)}
                          className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                        >
                          <RefreshCw className={`h-3.5 w-3.5 ${isBusy ? "animate-spin" : ""}`} strokeWidth={1.5} />
                          <span>{t("chatgpt.accounts.refresh")}</span>
                        </button>
                      )}
                    </div>

                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => setDeleteAccountTarget(selectedAccount)}
                      className="btn-danger inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                    >
                      <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                      <span>{t("chatgpt.accounts.delete")}</span>
                    </button>
                  </div>
                </>
              );
            })()
          )}
        </aside>
      </div>

      <Modal
        open={oauthOpen}
        title={t("chatgpt.accounts.oauthTitle")}
        subtitle={t("chatgpt.accounts.oauthDesc")}
        onClose={() => void handleCancelOAuth()}
      >
        <div className="space-y-3 text-xs">
          <div className="flex flex-wrap gap-2">
            <input
              type="text"
              value={oauthEmail}
              onChange={(e) => setOauthEmail(e.target.value)}
              placeholder={t("chatgpt.accounts.oauthEmailPlaceholder")}
              className="h-8 min-w-[220px] flex-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-3 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
            <button
              type="button"
              disabled={oauthBusy}
              onClick={() => void handleStartOAuth()}
              className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {t("chatgpt.accounts.oauthStart")}
            </button>
          </div>

          {oauthSession && (
            <div className="panel-subtle p-3 space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <a
                  href={oauthSession.authorize_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium text-[var(--accent-text)] hover:underline"
                >
                  <span>{t("chatgpt.accounts.oauthOpen")}</span>
                  <ExternalLink className="h-3 w-3" strokeWidth={1.75} />
                </a>
                <button
                  type="button"
                  onClick={() => void handleCancelOAuth()}
                  className="text-xs text-[var(--text-3)] hover:text-[var(--text-1)]"
                >
                  {t("chatgpt.accounts.oauthCancel")}
                </button>
              </div>
              <textarea
                rows={3}
                value={oauthCallback}
                onChange={(e) => setOauthCallback(e.target.value)}
                placeholder={t("chatgpt.accounts.oauthCallbackPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <button
                type="button"
                disabled={oauthBusy || !oauthCallback.trim()}
                onClick={() => void handleCompleteOAuth()}
                className="btn-primary h-8 px-3 text-xs font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.oauthComplete")}
              </button>
            </div>
          )}
        </div>
      </Modal>

      <Modal
        open={importOpen}
        title={t("chatgpt.accounts.importTitle")}
        onClose={() => setImportOpen(false)}
      >
        <form onSubmit={handleImport} className="space-y-3">
          <textarea
            rows={7}
            value={importPayload}
            onChange={(e) => setImportPayload(e.target.value)}
            placeholder={t("chatgpt.accounts.importPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
          />
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setImportOpen(false)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("common.cancel")}
            </button>
            <button
              type="submit"
              disabled={importing || !importPayload.trim()}
              className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {importing ? t("common.saving") : t("chatgpt.accounts.importBtn")}
            </button>
          </div>
        </form>
      </Modal>

      <Modal
        open={sourcesOpen}
        title={t("chatgpt.sources.title")}
        maxWidth="max-w-2xl"
        onClose={() => setSourcesOpen(false)}
      >
        <div className="space-y-4">
          <form onSubmit={handleSaveSource} className="panel-subtle p-3 space-y-2.5">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <select
                value={sourceKind}
                onChange={(e) => setSourceKind(e.target.value === "sub2api" ? "sub2api" : "cpa")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="cpa">CPA</option>
                <option value="sub2api">Sub2API</option>
              </select>
              <input
                type="text"
                value={sourceName}
                onChange={(e) => setSourceName(e.target.value)}
                placeholder={t("chatgpt.sources.name")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <input
                type="url"
                value={sourceBaseURL}
                onChange={(e) => setSourceBaseURL(e.target.value)}
                placeholder={t("chatgpt.sources.baseUrl")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <input
                type="password"
                value={sourceSecret}
                onChange={(e) => setSourceSecret(e.target.value)}
                placeholder={sourceKind === "cpa" ? t("chatgpt.sources.secretKey") : t("chatgpt.sources.apiKey")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              {sourceKind === "sub2api" && (
                <>
                  <input
                    type="text"
                    value={sourceEmail}
                    onChange={(e) => setSourceEmail(e.target.value)}
                    placeholder={t("chatgpt.sources.email")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                  <input
                    type="password"
                    value={sourcePassword}
                    onChange={(e) => setSourcePassword(e.target.value)}
                    placeholder={t("chatgpt.sources.password")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                  <input
                    type="text"
                    value={sourceGroupID}
                    onChange={(e) => setSourceGroupID(e.target.value)}
                    placeholder={t("chatgpt.sources.groupId")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                </>
              )}
              <button
                type="submit"
                disabled={savingSource || !sourceBaseURL.trim()}
                className="btn-primary h-8 px-3 text-xs font-medium disabled:opacity-50"
              >
                {t("chatgpt.sources.save")}
              </button>
            </div>
          </form>

          {sources.length === 0 ? (
            <div className="py-6 text-center text-xs text-[var(--text-3)]">{t("chatgpt.sources.empty")}</div>
          ) : (
            <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)]">
              {sources.map((src) => (
                <div key={src.id} className="flex flex-wrap items-center justify-between gap-2 p-3 text-xs">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <Badge tone="accent">{src.kind === "cpa" ? "CPA" : "Sub2API"}</Badge>
                      <span className="font-medium text-[var(--text-1)] truncate">{src.name}</span>
                    </div>
                    <div className="mt-1 font-mono text-[11px] text-[var(--text-3)] truncate">
                      {src.base_url}
                      {src.last_sync_at ? ` · ${formatDateTime(src.last_sync_at, locale)}` : ""}
                    </div>
                    {src.last_sync_error && (
                      <div className="mt-1 text-[11px] text-[var(--bad)] break-all">{src.last_sync_error}</div>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <button
                      type="button"
                      disabled={syncingSourceId === src.id}
                      onClick={() => void handleSyncSource(src.id)}
                      className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-50"
                    >
                      <RefreshCw
                        className={`h-3 w-3 ${syncingSourceId === src.id ? "animate-spin" : ""}`}
                        strokeWidth={1.75}
                      />
                      <span>{t("chatgpt.sources.sync")}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => setDeleteSourceTarget(src)}
                      className="btn-danger inline-flex h-7 items-center px-2"
                      aria-label={t("chatgpt.accounts.delete")}
                    >
                      <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </Modal>

      <PromptModal
        open={revealPromptOpen}
        title={t("chatgpt.accounts.revealTitle")}
        label={t(
          "chatgpt.accounts.revealPrompt",
          selectedAccount?.email || selectedAccount?.name || selectedAccount?.id || "",
        )}
        inputType="password"
        confirmLabel={t("chatgpt.accounts.revealSecret")}
        cancelLabel={t("common.cancel")}
        busy={revealing}
        onSubmit={(pw) => void handleRevealSubmit(pw)}
        onCancel={() => setRevealPromptOpen(false)}
      />

      <Modal
        open={Boolean(revealedSecret)}
        title={t("chatgpt.accounts.revealDoneTitle")}
        subtitle={revealedSecret?.label}
        onClose={() => setRevealedSecret(null)}
      >
        {revealedSecret && (
          <div className="space-y-3 text-xs">
            {revealedSecret.accessToken && (
              <div className="space-y-1">
                <div className="font-medium text-[var(--text-2)]">Access Token</div>
                <div className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-2.5 font-mono text-[11px] break-all">
                  {revealedSecret.accessToken}
                </div>
              </div>
            )}
            {revealedSecret.refreshToken && (
              <div className="space-y-1">
                <div className="font-medium text-[var(--text-2)]">Refresh Token</div>
                <div className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-2.5 font-mono text-[11px] break-all">
                  {revealedSecret.refreshToken}
                </div>
              </div>
            )}
            <div className="flex justify-end">
              <button
                type="button"
                onClick={async () => {
                  await copyText(revealedSecret.accessToken || revealedSecret.refreshToken || "");
                  setCopiedToken(true);
                  window.setTimeout(() => setCopiedToken(false), 1500);
                }}
                className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
              >
                {copiedToken ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                <span>{copiedToken ? t("common.copied") : t("common.copy")}</span>
              </button>
            </div>
          </div>
        )}
      </Modal>

      <ConfirmModal
        open={batchClearConfirmOpen}
        danger
        busy={batchKind === "clear"}
        title={t("chatgpt.accounts.batchClearTitle")}
        message={t("chatgpt.accounts.batchClearConfirm", selectedIds.length)}
        confirmLabel={t("chatgpt.accounts.batchClearConversations")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => {
          setBatchClearConfirmOpen(false);
          void runBatch("clear", selectedIds);
        }}
        onCancel={() => setBatchClearConfirmOpen(false)}
      />

      <ConfirmModal
        open={Boolean(clearMemoryTarget)}
        danger
        busy={clearingMemory}
        title={t("chatgpt.accounts.clearConversationsTitle")}
        message={t(
          "chatgpt.accounts.clearConversationsConfirm",
          clearMemoryTarget?.email || clearMemoryTarget?.name || clearMemoryTarget?.id || "",
        )}
        confirmLabel={t("chatgpt.accounts.clearConversations")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => void handleConfirmClearConversations()}
        onCancel={() => setClearMemoryTarget(null)}
      />

      <ConfirmModal
        open={Boolean(deleteAccountTarget)}
        danger
        busy={deleting}
        title={t("chatgpt.accounts.deleteTitle")}
        message={t(
          "chatgpt.accounts.confirmDelete",
          deleteAccountTarget?.email || deleteAccountTarget?.name || deleteAccountTarget?.id || "",
        )}
        confirmLabel={t("chatgpt.accounts.delete")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => void handleConfirmDeleteAccount()}
        onCancel={() => setDeleteAccountTarget(null)}
      />

      <ConfirmModal
        open={Boolean(deleteSourceTarget)}
        danger
        busy={deleting}
        title={t("chatgpt.sources.deleteTitle")}
        message={t(
          "chatgpt.sources.confirmDelete",
          deleteSourceTarget?.name || deleteSourceTarget?.base_url || "",
        )}
        confirmLabel={t("chatgpt.accounts.delete")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => void handleConfirmDeleteSource()}
        onCancel={() => setDeleteSourceTarget(null)}
      />
    </div>
  );
}
