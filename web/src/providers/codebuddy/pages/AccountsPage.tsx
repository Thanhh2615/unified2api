import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Activity,
  Award,
  Check,
  Copy,
  Eye,
  KeyRound,
  LifeBuoy,
  Plus,
  Power,
  RefreshCw,
  Search,
  Trash2,
  Upload,
} from "lucide-react";
import { codebuddyApi } from "../api";
import { CodeBuddyAccountModals } from "../components/CodeBuddyAccountModals";
import { CodeBuddyAppealModal } from "../components/CodeBuddyAppealModal";
import type {
  CodeBuddyAccount,
  CodeBuddyRegion,
} from "../types";
import {
  filterCodeBuddyAccounts,
  formatCodeBuddyProxyOption,
  formatCodeBuddyRegionLabel,
  isCodeBuddyRestrictedAccount,
  resolveCodeBuddyStatusTone,
  summarizeCodeBuddyQuota,
  type CodeBuddyAccountStatusFilter,
  type CodeBuddyRegionFilter,
} from "../helpers";
import { useI18n } from "../../../i18n";
import { hubPoolApi } from "../../_shared/freekit/api";
import type { SharedProxyProfile } from "../../_shared/freekit/types";
import { copyText, formatCompact, formatDateTime, formatNumber, isMaskedProxyUrl, findUniqueProxyMatch } from "../../../lib/format";
import { formatIPv6CompatibilityWarning } from "../../../lib/proxyIntel";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { Badge } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusBar, StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export function CodeBuddyAccountsPage() {
  const { t, lang, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();

  const [accounts, setAccounts] = useState<CodeBuddyAccount[]>([]);
  const [sharedProxies, setSharedProxies] = useState<SharedProxyProfile[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);

  // Filters
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<CodeBuddyAccountStatusFilter>("all");
  const [regionFilter, setRegionFilter] = useState<CodeBuddyRegionFilter>("all");

  // Inspector editable fields
  const [draftName, setDraftName] = useState("");
  const [draftRegion, setDraftRegion] = useState<CodeBuddyRegion>("intl");
  const [draftProxy, setDraftProxy] = useState("");
  const [selectedPoolProxyId, setSelectedPoolProxyId] = useState("");
  const [savingMeta, setSavingMeta] = useState(false);

  // Modals: OAuth / Add / Import / Delete / Reveal
  const [oauthOpen, setOauthOpen] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<CodeBuddyAccount | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [revealPromptOpen, setRevealPromptOpen] = useState(false);
  const [revealing, setRevealing] = useState(false);
  const [revealedSecret, setRevealedSecret] = useState<{ label: string; secret: string; kind: string } | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  const [appealTarget, setAppealTarget] = useState<CodeBuddyAccount | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [acctRes, proxies] = await Promise.all([
        codebuddyApi.listAccounts(),
        hubPoolApi.getProxies().catch(() => [] as SharedProxyProfile[]),
      ]);
      const list = acctRes.accounts ?? [];
      setAccounts(list);
      setSharedProxies(proxies);
      setSelectedId((prev) => {
        if (prev && list.some((a) => a.id === prev)) return prev;
        return list[0]?.id ?? null;
      });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  const filtered = useMemo(
    () => filterCodeBuddyAccounts(accounts, { search, statusFilter, regionFilter }),
    [accounts, search, statusFilter, regionFilter],
  );

  const selectedAccount = useMemo(
    () => accounts.find((a) => a.id === selectedId) ?? filtered[0] ?? null,
    [accounts, filtered, selectedId],
  );

  useEffect(() => {
    if (!selectedAccount) return;
    setDraftName(selectedAccount.name);
    setDraftRegion(selectedAccount.region);
    setDraftProxy(selectedAccount.proxy ?? "");
    setSelectedPoolProxyId(findUniqueProxyMatch(selectedAccount.proxy ?? "", sharedProxies)?.id ?? "");
  }, [selectedAccount, sharedProxies]);

  const handleCloseOAuth = useCallback(() => setOauthOpen(false), []);
  const handleCloseAdd = useCallback(() => setAddOpen(false), []);
  const handleCloseImport = useCallback(() => setImportOpen(false), []);
  const handleModalsChanged = useCallback(
    async (createdAccountId?: string) => {
      await load();
      if (createdAccountId) {
        setSelectedId(createdAccountId);
      }
    },
    [load],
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
      if (selectedPoolProxyId && selectedPoolProxyId !== currentId) {
        const result = await hubPoolApi.assignProxies({
          mode: "single",
          target_proxy_id: selectedPoolProxyId,
          targets: [{ provider_id: "codebuddy", account_id: selectedAccount.id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      }
      await codebuddyApi.updateAccount(selectedAccount.id, {
        name: draftName.trim() || selectedAccount.name,
        region: draftRegion,
        ...(!selectedPoolProxyId && draftProxy.trim() !== currentProxy.trim() && !isMaskedProxyUrl(draftProxy)
          ? { proxy: draftProxy.trim() }
          : {}),
      });
      pushToast(t("codebuddy.accounts.metaSaved"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSavingMeta(false);
    }
  };

  const handleToggleEnabled = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      await codebuddyApi.updateAccount(acc.id, { enabled: !acc.enabled });
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleTest = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      const res = await codebuddyApi.testAccount(acc.id);
      if (res.ok) {
        pushToast(t("codebuddy.accounts.testOk", res.models ?? 0), "ok");
      } else {
        pushToast(t("codebuddy.accounts.testFail", res.error || t("status.error")), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleRefreshToken = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      await codebuddyApi.refreshAccountToken(acc.id);
      pushToast(t("codebuddy.accounts.refreshTokenOk", acc.name || acc.id), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleRefreshQuota = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      await codebuddyApi.refreshAccountQuota(acc.id);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleCheckin = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      await codebuddyApi.checkinAccount(acc.id);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await codebuddyApi.deleteAccount(deleteTarget.id);
      setDeleteTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeleting(false);
    }
  };

  const executeRevealSecret = async (account: CodeBuddyAccount, password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    if (!usedBypass && !password.trim()) return;
    setRevealing(true);
    try {
      const res = await codebuddyApi.revealAccountSecret(account.id, password);
      const secret = res.api_key || res.access_token || res.refresh_token || "";
      setRevealPromptOpen(false);
      setRevealedSecret({
        label: account.name || account.email || account.id,
        secret,
        kind: account.auth_kind,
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

  const handleCopySecret = async () => {
    if (!revealedSecret) return;
    const ok = await copyText(revealedSecret.secret);
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopiedSecret(true);
    window.setTimeout(() => setCopiedSecret(false), 1500);
  };

  const handleOpenAppeal = (acc: CodeBuddyAccount) => {
    setAppealTarget(acc);
  };

  const handleCheckinAll = async () => {
    setBusyId("__all__");
    try {
      await codebuddyApi.checkinAll();
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleRefreshAllQuotas = async () => {
    setBusyId("__all__");
    try {
      await codebuddyApi.refreshAllQuotas();
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const activeCount = useMemo(
    () => accounts.filter((a) => a.enabled && a.status === "active").length,
    [accounts],
  );

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <header className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("codebuddy.accounts.title")}
            </h1>
            <StatusTag tone={activeCount > 0 ? "ok" : "neutral"}>
              {formatNumber(activeCount, locale)}/{formatNumber(accounts.length, locale)}
            </StatusTag>
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("codebuddy.accounts.subtitle")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
          <button
            type="button"
            disabled={busyId !== null}
            onClick={() => void handleCheckinAll()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <Award className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.accounts.checkinAll")}</span>
          </button>
          <button
            type="button"
            disabled={busyId !== null}
            onClick={() => void handleRefreshAllQuotas()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${busyId === "__all__" ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("codebuddy.accounts.refreshAllQuotas")}</span>
          </button>
          <button
            type="button"
            onClick={() => setImportOpen(true)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.accounts.importButton")}</span>
          </button>
          <button
            type="button"
            onClick={() => setAddOpen(true)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.accounts.addManual")}</span>
          </button>
          <button
            type="button"
            onClick={() => setOauthOpen(true)}
            className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
          >
            <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("codebuddy.accounts.oauthTitle")}</span>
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
              placeholder={t("codebuddy.accounts.searchPlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-3 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
          </div>

          <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
            {(
              [
                { id: "all", label: t("codebuddy.accounts.filterAll") },
                { id: "active", label: t("codebuddy.accounts.filterActive") },
                { id: "cooling", label: t("codebuddy.accounts.filterCooling") },
                { id: "disabled", label: t("codebuddy.accounts.filterDisabled") },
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

          <div className="seg-track inline-flex items-center gap-0.5 p-0.5">
            {(["all", "intl", "cn"] as const).map((reg) => (
              <button
                key={reg}
                type="button"
                onClick={() => setRegionFilter(reg)}
                className={`seg-tab px-2.5 py-1 text-xs transition-colors ${
                  regionFilter === reg
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {reg === "all" ? t("codebuddy.accounts.filterAll") : formatCodeBuddyRegionLabel(reg)}
              </button>
            ))}
          </div>
        </div>

        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
          {t("codebuddy.accounts.listCount", filtered.length, accounts.length)}
        </span>
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[minmax(0,1fr)_390px] gap-2.5 overflow-hidden">
        <section className="panel-surface flex flex-col min-h-0 overflow-hidden">
          {filtered.length === 0 ? (
            <div className="flex-1 flex flex-col items-center justify-center p-8 text-center">
              <p className="text-sm font-semibold text-[var(--text-1)]">{t("common.noData")}</p>
              <p className="mt-1 max-w-sm text-xs text-[var(--text-2)]">{t("codebuddy.accounts.emptySub")}</p>
              {accounts.length === 0 && (
                <button
                  type="button"
                  onClick={() => setOauthOpen(true)}
                  className="btn-primary mt-4 inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                >
                  <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("codebuddy.accounts.oauthTitle")}</span>
                </button>
              )}
            </div>
          ) : (
            <div className="flex-1 min-h-0 overflow-auto">
              <table className="w-full text-left border-collapse text-xs">
                <thead className="sticky top-0 z-10 bg-[var(--surface-2)] border-b border-[var(--border-1)] text-[11px] font-medium text-[var(--text-3)]">
                  <tr>
                    <th className="px-3.5 py-2">{t("codebuddy.accounts.colAccount")}</th>
                    <th className="px-3 py-2">{t("codebuddy.accounts.colRegion")}</th>
                    <th className="px-3 py-2">{t("codebuddy.accounts.colStatus")}</th>
                    <th className="px-3 py-2 w-36">{t("codebuddy.accounts.colQuota")}</th>
                    <th className="px-3.5 py-2 text-right">{t("codebuddy.accounts.colRequests")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {filtered.map((acc) => {
                    const isSelected = selectedAccount?.id === acc.id;
                    const quota = summarizeCodeBuddyQuota(acc.quota);
                    const tone = resolveCodeBuddyStatusTone(acc.status, acc.enabled);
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
                        <td className="px-3.5 py-2.5 max-w-[240px]">
                          <div className="flex items-center gap-2 min-w-0">
                            <StatusBar tone={tone} size="md" />
                            <div className="min-w-0">
                              <div className="truncate font-medium text-[var(--text-1)]">
                                {acc.name || acc.email || acc.id}
                              </div>
                              <div className="truncate font-mono text-[11px] text-[var(--text-3)]">
                                {acc.email || acc.credential_masked}
                              </div>
                            </div>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 whitespace-nowrap">
                          <div className="flex items-center gap-1">
                            <Badge tone="neutral">{formatCodeBuddyRegionLabel(acc.region)}</Badge>
                            <Badge tone={acc.auth_kind === "oauth" ? "accent" : "neutral"}>
                              {t(`codebuddy.accounts.auth.${acc.auth_kind}`)}
                            </Badge>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 whitespace-nowrap">
                          <StatusTag tone={tone}>{t(`codebuddy.accounts.status.${acc.status}`)}</StatusTag>
                        </td>
                        <td className="px-3 py-2.5">
                          {quota.hasData ? (
                            <div className="space-y-1">
                              <SegmentedMeter
                                value={quota.pct}
                                max={100}
                                segments={6}
                                tone={quota.meterTone}
                                size="xs"
                              />
                              <div className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                                {quota.total > 0
                                  ? `${formatNumber(quota.remaining, locale)}/${formatNumber(quota.total, locale)}`
                                  : `${quota.pct}%`}
                              </div>
                            </div>
                          ) : (
                            <span className="font-mono text-[11px] text-[var(--text-3)]">—</span>
                          )}
                        </td>
                        <td className="px-3.5 py-2.5 text-right font-mono tabular-nums text-[var(--text-1)]">
                          <div>{formatNumber(acc.total_requests, locale)}</div>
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
              {t("codebuddy.accounts.selectHint")}
            </div>
          ) : (
            (() => {
              const quota = summarizeCodeBuddyQuota(selectedAccount.quota);
              const tone = resolveCodeBuddyStatusTone(selectedAccount.status, selectedAccount.enabled);
              const isBusy = busyId === selectedAccount.id;
              return (
                <>
                  <div className="shrink-0 border-b border-[var(--border-1)] px-4 py-3 flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <StatusBar tone={tone} size="md" />
                        <h2 className="truncate text-sm font-semibold text-[var(--text-1)]">
                          {selectedAccount.name || selectedAccount.email || selectedAccount.id}
                        </h2>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5">
                        <StatusTag tone={tone}>
                          {t(`codebuddy.accounts.status.${selectedAccount.status}`)}
                        </StatusTag>
                        <Badge tone="neutral">
                          {t(`codebuddy.accounts.auth.${selectedAccount.auth_kind}`)}
                        </Badge>
                        {selectedAccount.quota?.plan && (
                          <Badge tone="accent">{selectedAccount.quota.plan}</Badge>
                        )}
                      </div>
                    </div>

                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => void handleToggleEnabled(selectedAccount)}
                      className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                      title={t("codebuddy.accounts.actionToggle")}
                    >
                      <Power className="h-3.5 w-3.5" strokeWidth={1.75} />
                      <span>{selectedAccount.enabled ? t("common.enabled") : t("common.disabled")}</span>
                    </button>
                  </div>

                  <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-4">
                    <div className="panel-subtle p-3 space-y-2.5">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold text-[var(--text-1)]">
                          {t("codebuddy.accounts.quotaSection")}
                        </span>
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleRefreshQuota(selectedAccount)}
                            className="btn-secondary inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                          >
                            <RefreshCw className={`h-3 w-3 ${isBusy ? "animate-spin" : ""}`} strokeWidth={1.75} />
                            <span>{t("codebuddy.accounts.actionQuota")}</span>
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleCheckin(selectedAccount)}
                            className="btn-secondary inline-flex h-6 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                          >
                            <Award className="h-3 w-3" strokeWidth={1.75} />
                            <span>{t("codebuddy.accounts.actionCheckin")}</span>
                          </button>
                        </div>
                      </div>

                      {quota.hasData ? (
                        <div className="space-y-1.5">
                          <SegmentedMeter
                            value={quota.pct}
                            max={100}
                            segments={10}
                            tone={quota.meterTone}
                            size="sm"
                          />
                          <div className="flex items-center justify-between text-[11px] font-mono tabular-nums text-[var(--text-2)]">
                            <span>
                              {t("codebuddy.accounts.quotaUsed")}: {formatNumber(quota.used, locale)} ({quota.pct}%)
                            </span>
                            <span>
                              {t("codebuddy.accounts.quotaRemaining")}: {formatNumber(quota.remaining, locale)}
                              {quota.total > 0 ? `/${formatNumber(quota.total, locale)}` : ""}
                            </span>
                          </div>
                        </div>
                      ) : (
                        <p className="text-xs text-[var(--text-3)]">{t("codebuddy.accounts.quotaNone")}</p>
                      )}

                      {selectedAccount.checkin && (
                        <div className="flex items-center justify-between border-t border-[var(--border-1)] pt-2 text-[11px]">
                          <span className="text-[var(--text-3)]">{t("codebuddy.accounts.checkinState")}</span>
                          <span className="font-mono text-[var(--text-1)]">
                            {selectedAccount.checkin.state || "—"}
                            {selectedAccount.checkin.date ? ` · ${selectedAccount.checkin.date}` : ""}
                          </span>
                        </div>
                      )}
                    </div>

                    <form onSubmit={handleSaveMeta} className="space-y-2.5">
                      <div className="text-xs font-semibold text-[var(--text-1)]">
                        {t("codebuddy.accounts.credentialsSection")}
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                        <label className="block space-y-1">
                          <span className="text-[11px] font-medium text-[var(--text-2)]">
                            {t("codebuddy.accounts.fieldName")}
                          </span>
                          <input
                            type="text"
                            value={draftName}
                            onChange={(e) => setDraftName(e.target.value)}
                            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                          />
                        </label>
                        <label className="block space-y-1">
                          <span className="text-[11px] font-medium text-[var(--text-2)]">
                            {t("codebuddy.accounts.fieldRegion")}
                          </span>
                          <select
                            value={draftRegion}
                            onChange={(e) => setDraftRegion(e.target.value === "cn" ? "cn" : "intl")}
                            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                          >
                            <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
                            <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
                          </select>
                        </label>
                      </div>

                      <div className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)]/60 px-2.5 py-2">
                        <span className="truncate font-mono text-[11px] text-[var(--text-2)]">
                          {selectedAccount.credential_masked}
                        </span>
                        <button
                          type="button"
                          disabled={revealing}
                          onClick={handleRequestReveal}
                          className="btn-secondary inline-flex h-6 shrink-0 items-center gap-1 px-2 text-[11px] font-medium disabled:opacity-50"
                        >
                          <Eye className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("codebuddy.accounts.revealSecret")}</span>
                        </button>
                      </div>

                      <div className="space-y-1.5">
                        <label htmlFor="codebuddy-account-proxy" className="block text-[11px] font-medium text-[var(--text-2)]">
                          {t("codebuddy.accounts.fieldProxy")}
                        </label>
                        {sharedProxies.length > 0 && (
                          <select
                            aria-label={t("codebuddy.accounts.proxySharedHint")}
                            value={selectedPoolProxyId}
                            onChange={(e) => {
                              setSelectedPoolProxyId(e.target.value);
                              if (!e.target.value) setDraftProxy("");
                            }}
                            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                          >
                            <option value="">{t("codebuddy.accounts.proxyPoolDefault")}</option>
                            {sharedProxies
                              .filter((proxy) => !proxy.trashed || selectedPoolProxyId === proxy.id)
                              .map((proxy) => (
                                <option key={proxy.id} value={proxy.id}>
                                  {formatCodeBuddyProxyOption(proxy, lang)}
                                  {proxy.trashed ? (lang === "en" ? " [Trash]" : " [Thùng rác]") : ""}
                                </option>
                              ))}
                          </select>
                        )}
                        {(() => {
                          const picked = sharedProxies.find((p) => p.id === selectedPoolProxyId);
                          if (!picked || (picked.ip_version ?? "").toLowerCase() !== "ipv6") return null;
                          return (
                            <div className="rounded-[var(--r-sm)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-[11px] text-[var(--warn)]">
                              {formatIPv6CompatibilityWarning(lang)}
                            </div>
                          );
                        })()}
                        <input
                          id="codebuddy-account-proxy"
                          type="text"
                          value={selectedPoolProxyId ? "" : draftProxy}
                          disabled={Boolean(selectedPoolProxyId)}
                          onChange={(e) => setDraftProxy(e.target.value)}
                          placeholder={t("codebuddy.accounts.proxyPoolDefault")}
                          className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                        />
                      </div>

                      <button
                        type="submit"
                        disabled={savingMeta}
                        className="btn-primary h-8 w-full text-xs font-medium disabled:opacity-60"
                      >
                        {savingMeta ? t("common.saving") : t("codebuddy.accounts.saveMeta")}
                      </button>
                    </form>

                    <div className="panel-subtle p-3 space-y-1.5 text-xs">
                      <div className="font-semibold text-[var(--text-1)]">
                        {t("codebuddy.accounts.usageSection")}
                      </div>
                      <div className="grid grid-cols-2 gap-2 font-mono text-[11px] tabular-nums">
                        <div>
                          <span className="text-[var(--text-3)]">Requests: </span>
                          <span className="text-[var(--text-1)]">{formatNumber(selectedAccount.total_requests, locale)}</span>
                        </div>
                        <div>
                          <span className="text-[var(--text-3)]">Tokens: </span>
                          <span className="text-[var(--text-1)]">
                            {formatCompact(selectedAccount.prompt_tokens + selectedAccount.completion_tokens, locale)}
                          </span>
                        </div>
                        {selectedAccount.expires_at ? (
                          <div className="col-span-2 text-[var(--text-3)]">
                            Expires: {formatDateTime(selectedAccount.expires_at, locale)}
                          </div>
                        ) : null}
                      </div>
                    </div>

                    {selectedAccount.last_error && (
                      <div className="panel-tint-rose p-2.5 text-xs text-[var(--bad)] space-y-2">
                        <div className="flex items-center justify-between gap-2">
                          <div className="font-semibold">{t("codebuddy.accounts.lastError")}</div>
                          {isCodeBuddyRestrictedAccount(selectedAccount) && (
                            <button
                              type="button"
                              onClick={() => handleOpenAppeal(selectedAccount)}
                              className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--bad)]/40 bg-[var(--surface)] px-2 text-[11px] font-semibold text-[var(--bad)] hover:bg-[var(--bad)]/10 transition-colors"
                            >
                              <LifeBuoy className="h-3 w-3" strokeWidth={1.75} />
                              <span>{t("codebuddy.accounts.actionAppeal")}</span>
                            </button>
                          )}
                        </div>
                        <div className="font-mono text-[11px] break-all">{selectedAccount.last_error}</div>
                      </div>
                    )}
                  </div>

                  <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void handleTest(selectedAccount)}
                        className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                      >
                        <Activity className="h-3.5 w-3.5" strokeWidth={1.5} />
                        <span>{t("codebuddy.accounts.actionTest")}</span>
                      </button>
                      {selectedAccount.has_refresh_token && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleRefreshToken(selectedAccount)}
                          className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                        >
                          <RefreshCw className={`h-3.5 w-3.5 ${isBusy ? "animate-spin" : ""}`} strokeWidth={1.5} />
                          <span>{t("codebuddy.accounts.actionRefresh")}</span>
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => handleOpenAppeal(selectedAccount)}
                        className={`inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50 ${
                          isCodeBuddyRestrictedAccount(selectedAccount)
                            ? "btn-danger"
                            : "btn-secondary"
                        }`}
                      >
                        <LifeBuoy className="h-3.5 w-3.5" strokeWidth={1.5} />
                        <span>{t("codebuddy.accounts.actionAppeal")}</span>
                      </button>
                    </div>

                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => setDeleteTarget(selectedAccount)}
                      className="btn-danger inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                    >
                      <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                      <span>{t("codebuddy.accounts.actionDelete")}</span>
                    </button>
                  </div>
                </>
              );
            })()
          )}
        </aside>
      </div>

      <CodeBuddyAccountModals
        oauthOpen={oauthOpen}
        onCloseOAuth={handleCloseOAuth}
        addOpen={addOpen}
        onCloseAdd={handleCloseAdd}
        importOpen={importOpen}
        onCloseImport={handleCloseImport}
        onChanged={handleModalsChanged}
      />

      <PromptModal
        open={revealPromptOpen}
        title={t("codebuddy.accounts.revealTitle")}
        label={t(
          "codebuddy.accounts.revealPrompt",
          selectedAccount?.name || selectedAccount?.email || selectedAccount?.id || "",
        )}
        inputType="password"
        confirmLabel={t("codebuddy.accounts.revealSecret")}
        cancelLabel={t("common.cancel")}
        busy={revealing}
        onSubmit={(pw) => void handleRevealSubmit(pw)}
        onCancel={() => setRevealPromptOpen(false)}
      />

      <Modal
        open={Boolean(revealedSecret)}
        title={t("codebuddy.accounts.revealDoneTitle")}
        subtitle={revealedSecret?.label}
        onClose={() => setRevealedSecret(null)}
      >
        {revealedSecret && (
          <div className="space-y-3">
            <div className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-3 font-mono text-xs text-[var(--text-1)] break-all">
              {revealedSecret.secret}
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => void handleCopySecret()}
                className="btn-primary h-8 px-3 text-xs font-medium inline-flex items-center gap-1.5"
              >
                {copiedSecret ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                <span>{copiedSecret ? t("common.copied") : t("common.copy")}</span>
              </button>
            </div>
          </div>
        )}
      </Modal>

      <CodeBuddyAppealModal
        account={appealTarget}
        onClose={() => setAppealTarget(null)}
      />

      <ConfirmModal
        open={Boolean(deleteTarget)}
        danger
        busy={deleting}
        title={t("codebuddy.accounts.deleteTitle")}
        message={t(
          "codebuddy.accounts.confirmDelete",
          deleteTarget?.name || deleteTarget?.email || deleteTarget?.id || "",
        )}
        confirmLabel={t("codebuddy.accounts.actionDelete")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => void handleConfirmDelete()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
