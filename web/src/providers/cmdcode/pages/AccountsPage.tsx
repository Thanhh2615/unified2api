import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { KeyRound, Plus, RefreshCw, Search, X } from "lucide-react";
import { cmdcodeApi } from "../api";
import {
  AccountDetailPane,
  type AccountTestBannerState,
} from "../components/AccountDetailPane";
import {
  AddAccountModal,
  EditAccountModal,
  RevealKeyModal,
} from "../components/AccountModals";
import { OAuthModal } from "../components/OAuthModal";
import {
  accountHasMoat,
  accountStatusTone,
  CMDCODE_OPEN_DETAIL_STORAGE_KEY,
  CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY,
  classifyAccountHealth,
  coerceNonNegativeNumber,
  filterAccounts,
  formatCmdCodePlan,
  formatUSD,
  quotaProgressTone,
  replaceAccountInList,
  type CmdCodeAccountFilter,
} from "../helpers";
import type { CmdCodeAccount, CmdCodeModelItem, CmdCodeRevealResult } from "../types";
import { useI18n } from "../../../i18n";
import { formatNumber } from "../../../lib/format";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { Badge } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { SegmentedMeter, type SegmentedTone } from "../../../components/SegmentedMeter";
import { useToast } from "../../../components/Toast";

const FILTER_OPTIONS: readonly CmdCodeAccountFilter[] = ["all", "ok", "issue", "disabled"];

function toSegmentedTone(tone: ReturnType<typeof quotaProgressTone>): SegmentedTone {
  return tone === "accent" ? "primary" : tone;
}

function readStoredSelectedId(): string {
  try {
    return window.localStorage.getItem(CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY) ?? "";
  } catch {
    return "";
  }
}

function consumeOpenDetailMobileFlag(): boolean {
  try {
    const val = window.localStorage.getItem(CMDCODE_OPEN_DETAIL_STORAGE_KEY);
    if (val === "1") {
      window.localStorage.removeItem(CMDCODE_OPEN_DETAIL_STORAGE_KEY);
      return true;
    }
    return false;
  } catch {
    return false;
  }
}

export function CmdCodeAccountsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();
  const [accounts, setAccounts] = useState<CmdCodeAccount[]>([]);
  const [modelCatalog, setModelCatalog] = useState<CmdCodeModelItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<CmdCodeAccountFilter>("all");
  const [selectedId, setSelectedId] = useState<string>(readStoredSelectedId);
  const [mobileDetailOpen, setMobileDetailOpen] = useState<boolean>(consumeOpenDetailMobileFlag);

  const [refreshingAll, setRefreshingAll] = useState(false);
  const [refreshingQuotaId, setRefreshingQuotaId] = useState("");
  const [testingId, setTestingId] = useState("");
  const [togglingId, setTogglingId] = useState("");
  const [testResults, setTestResults] = useState<Record<string, AccountTestBannerState>>({});
  const refreshTimerRef = useRef<number | null>(null);

  const [addOpen, setAddOpen] = useState(false);
  const [oauthOpen, setOauthOpen] = useState(false);
  const [editTarget, setEditTarget] = useState<CmdCodeAccount | null>(null);
  const [adjustFloorTarget, setAdjustFloorTarget] = useState<CmdCodeAccount | null>(null);
  const [adjustingFloor, setAdjustingFloor] = useState(false);
  const [revealPromptTarget, setRevealPromptTarget] = useState<CmdCodeAccount | null>(null);
  const [revealing, setRevealing] = useState(false);
  const [revealedKey, setRevealedKey] = useState<CmdCodeRevealResult | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<CmdCodeAccount | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      if (!silent) {
        setLoading(true);
        setLoadError("");
      }
      try {
        const res = await cmdcodeApi.listAccounts(signal);
        if (signal?.aborted) return;
        setAccounts(res.accounts ?? []);
        setLoadError("");
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        if (!silent) {
          pushToast(msg, "bad");
        }
      } finally {
        if (!signal?.aborted && !silent) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    void cmdcodeApi
      .listModels(controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setModelCatalog(res.models ?? []);
        }
      })
      .catch(() => {
        // Catalog metadata is optional; account actions continue normally if unavailable.
      });
    return () => controller.abort();
  }, [load]);

  const modelCatalogById = useMemo(() => {
    const map = new Map<string, CmdCodeModelItem>();
    for (const m of modelCatalog) {
      map.set(m.id, m);
    }
    return map;
  }, [modelCatalog]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (!document.hidden && !refreshingAll) {
        void load(undefined, true);
      }
    }, 5000);
    return () => window.clearInterval(timer);
  }, [load, refreshingAll]);

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, []);

  const counts = useMemo(() => {
    const c: Record<CmdCodeAccountFilter, number> = {
      all: accounts.length,
      ok: 0,
      issue: 0,
      disabled: 0,
    };
    for (const acc of accounts) {
      c[classifyAccountHealth(acc)] += 1;
    }
    return c;
  }, [accounts]);

  const filtered = useMemo(
    () => filterAccounts(accounts, { filter, query: search }),
    [accounts, filter, search],
  );

  const selectedAccount = useMemo(() => {
    if (filtered.length === 0) return null;
    return filtered.find((a) => a.id === selectedId) ?? filtered[0] ?? null;
  }, [filtered, selectedId]);

  useEffect(() => {
    if (selectedAccount && selectedAccount.id !== selectedId) {
      setSelectedId(selectedAccount.id);
    }
  }, [selectedAccount, selectedId]);

  useEffect(() => {
    if (!selectedId) return;
    try {
      window.localStorage.setItem(CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY, selectedId);
    } catch {
      // Ignore storage quota / private-browsing failures.
    }
  }, [selectedId]);

  const handleRefreshAllQuotas = async () => {
    setRefreshingAll(true);
    try {
      const res = await cmdcodeApi.refreshAllQuotas();
      const count = typeof res.accounts === "number" ? res.accounts : accounts.length;
      pushToast(t("cc.accounts.refreshAllStarted", formatNumber(count, locale)), "ok");
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
      refreshTimerRef.current = window.setTimeout(() => {
        void load(undefined, true);
      }, 1500);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRefreshingAll(false);
    }
  };

  const handleRefreshOneQuota = async (acc: CmdCodeAccount) => {
    setRefreshingQuotaId(acc.id);
    try {
      const updated = await cmdcodeApi.refreshAccountQuota(acc.id);
      setAccounts((prev) => replaceAccountInList(prev, acc.id, updated));
      pushToast(t("cc.accounts.action.quotaRefreshed"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRefreshingQuotaId("");
    }
  };

  const handleTest = async (acc: CmdCodeAccount) => {
    setTestingId(acc.id);
    try {
      const result = await cmdcodeApi.testAccount(acc.id);
      setTestResults((prev) => ({
        ...prev,
        [acc.id]: { result, at: new Date().toISOString() },
      }));
    } catch (err) {
      setTestResults((prev) => ({
        ...prev,
        [acc.id]: {
          result: {
            ok: false,
            latency_ms: 0,
            error: err instanceof Error ? err.message : t("status.error"),
          },
          at: new Date().toISOString(),
        },
      }));
    } finally {
      setTestingId("");
    }
  };

  const handleToggleEnabled = async (acc: CmdCodeAccount) => {
    setTogglingId(acc.id);
    try {
      const updated = await cmdcodeApi.updateAccount(acc.id, { enabled: !acc.enabled });
      setAccounts((prev) => replaceAccountInList(prev, acc.id, updated));
      pushToast(
        updated.enabled ? t("cc.accounts.modal.enabledToast") : t("cc.accounts.modal.disabledToast"),
        "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setTogglingId("");
    }
  };

  const handleAdjustFloorSubmit = async (rawValue: string) => {
    if (!adjustFloorTarget) return;
    const originalId = adjustFloorTarget.id;
    const parsed = coerceNonNegativeNumber(rawValue);
    if (!parsed.ok) {
      pushToast(t("cc.accounts.modal.pauseFloorInvalid"), "bad");
      return;
    }
    setAdjustingFloor(true);
    try {
      const updated = await cmdcodeApi.updateAccount(originalId, {
        pause_below_credits: parsed.value,
      });
      setAccounts((prev) => replaceAccountInList(prev, originalId, updated));
      setAdjustFloorTarget(null);
      pushToast(t("cc.accounts.modal.updatedToast"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setAdjustingFloor(false);
    }
  };

  const executeRevealKey = async (target: CmdCodeAccount, password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    setRevealing(true);
    try {
      const res = await cmdcodeApi.revealAccountKey(target.id, password);
      setRevealPromptTarget(null);
      setRevealedKey(res);
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setRevealPromptTarget(target);
      }
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRevealing(false);
    }
  };

  const handleRequestRevealKey = (target: CmdCodeAccount) => {
    if (revealing) return;
    if (!requireReauthForReveal) {
      void executeRevealKey(target, "");
      return;
    }
    setRevealPromptTarget(target);
  };

  const handleRevealSubmit = async (password: string) => {
    if (!revealPromptTarget) return;
    await executeRevealKey(revealPromptTarget, password);
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await cmdcodeApi.deleteAccount(deleteTarget.id);
      setAccounts((prev) => prev.filter((item) => item.id !== deleteTarget.id));
      setDeleteTarget(null);
      setMobileDetailOpen(false);
      pushToast(t("cc.accounts.modal.deletedToast"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("cc.accounts.title")}
          </h1>
          <Badge tone="neutral" className="tabular-nums">
            {t("cc.accounts.countBadge", formatNumber(accounts.length, locale))}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("cc.accounts.refreshNow")}</span>
          </button>

          <button
            type="button"
            disabled={refreshingAll || accounts.length === 0}
            onClick={() => void handleRefreshAllQuotas()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshingAll ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("cc.accounts.refreshAllQuotas")}</span>
          </button>

          <button
            type="button"
            onClick={() => setOauthOpen(true)}
            className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
          >
            <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("cc.accounts.connectOAuth")}</span>
          </button>

          <button
            type="button"
            onClick={() => setAddOpen(true)}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("cc.accounts.addAccount")}</span>
          </button>
        </div>
      </div>

      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="relative w-full sm:w-72">
          <Search
            className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
            strokeWidth={1.75}
          />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("cc.accounts.searchPlaceholder")}
            aria-label={t("cc.accounts.searchPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
              aria-label={t("cc.accounts.clearSearch")}
            >
              <X className="h-3 w-3" strokeWidth={1.75} />
            </button>
          )}
        </div>

        <div className="seg-track inline-flex flex-wrap items-center gap-0.5 rounded-[var(--r-md)] p-0.5">
          {FILTER_OPTIONS.map((opt) => (
            <button
              key={opt}
              type="button"
              onClick={() => setFilter(opt)}
              className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs tabular-nums transition-colors ${
                filter === opt ? "seg-tab-active font-semibold" : "seg-tab"
              }`}
            >
              {t(`cc.accounts.filter.${opt}`)} ({formatNumber(counts[opt], locale)})
            </button>
          ))}
        </div>
      </div>

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="break-words">{loadError}</span>
          <button
            type="button"
            onClick={() => void load()}
            className="underline font-medium hover:opacity-80 shrink-0"
          >
            {t("cc.common.retry")}
          </button>
        </div>
      )}

      {loading && accounts.length === 0 ? (
        <div className="panel-surface flex-1 flex items-center justify-center text-xs text-[var(--text-3)]">
          {t("common.loading")}
        </div>
      ) : accounts.length === 0 ? (
        <div className="panel-surface flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
          <div className="space-y-1">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("cc.accounts.emptyTitle")}</h2>
            <p className="text-xs text-[var(--text-2)] max-w-md">{t("cc.accounts.emptyDesc")}</p>
          </div>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <button
              type="button"
              onClick={() => setAddOpen(true)}
              className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
            >
              <Plus className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("cc.accounts.addAccount")}</span>
            </button>
            <button
              type="button"
              onClick={() => setOauthOpen(true)}
              className="btn-soft-blue inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
            >
              <KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("cc.accounts.connectOAuth")}</span>
            </button>
          </div>
        </div>
      ) : filtered.length === 0 ? (
        <div className="panel-surface flex-1 flex flex-col items-center justify-center gap-2.5 p-6 text-center">
          <p className="text-xs text-[var(--text-2)]">{t("cc.accounts.noMatch")}</p>
          <button
            type="button"
            onClick={() => {
              setSearch("");
              setFilter("all");
            }}
            className="btn-secondary px-3 py-1 text-xs font-medium"
          >
            {t("cc.accounts.clearFilter")}
          </button>
        </div>
      ) : (
        <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-[336px_1fr] gap-2.5">
          <div
            className={`panel-surface min-h-0 overflow-y-auto p-1.5 space-y-1 ${
              mobileDetailOpen ? "hidden lg:block" : "block"
            }`}
          >
            {filtered.map((acc) => {
              const active = selectedAccount?.id === acc.id;
              const planLabel = formatCmdCodePlan(acc.quota?.plan, "");
              const fivePct = acc.quota?.five_hour_pct;
              const weekPct = acc.quota?.weekly_pct;
              return (
                <button
                  key={acc.id}
                  type="button"
                  onClick={() => {
                    setSelectedId(acc.id);
                    setMobileDetailOpen(true);
                  }}
                  className={`w-full text-left rounded-[var(--r-md)] border p-2.5 space-y-1.5 transition-colors ${
                    active
                      ? "border-[var(--accent-border)] bg-[var(--accent-soft)]"
                      : "border-transparent hover:bg-[var(--surface-2)]"
                  } ${!acc.enabled ? "opacity-70" : ""}`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="flex min-w-0 items-center gap-1.5">
                      <span className="text-xs font-semibold text-[var(--text-1)] truncate">
                        {acc.name}
                      </span>
                      {accountHasMoat(acc) && (
                        <Badge tone="accent" className="!px-1 !py-0 !text-[10px]">
                          {t("cc.accounts.moatBadge")}
                        </Badge>
                      )}
                    </span>
                    <Badge tone={accountStatusTone(acc.status)}>
                      {t(`cc.accounts.status.${acc.status}`)}
                    </Badge>
                  </div>

                  <div className="flex items-center justify-between gap-2 text-[11px] text-[var(--text-2)] tabular-nums">
                    <span className="font-mono truncate">
                      {acc.key_masked}
                      {planLabel ? ` · ${planLabel}` : ""}
                    </span>
                    <span className="font-mono font-medium text-[var(--text-1)] shrink-0">
                      {formatUSD(acc.quota?.monthly_credits, locale)}
                    </span>
                  </div>

                  {(fivePct !== undefined && fivePct !== null) ||
                  (weekPct !== undefined && weekPct !== null) ? (
                    <div className="grid grid-cols-2 gap-2 pt-0.5">
                      {fivePct !== undefined && fivePct !== null && (
                        <div className="space-y-0.5">
                          <div className="flex items-center justify-between text-[10px] text-[var(--text-3)] tabular-nums">
                            <span>5h</span>
                            <span className="font-mono">{Math.round(fivePct)}%</span>
                          </div>
                          <SegmentedMeter
                            value={Math.min(100, Math.max(0, fivePct))}
                            max={100}
                            segments={10}
                            size="xs"
                            tone={toSegmentedTone(quotaProgressTone(fivePct))}
                          />
                        </div>
                      )}
                      {weekPct !== undefined && weekPct !== null && (
                        <div className="space-y-0.5">
                          <div className="flex items-center justify-between text-[10px] text-[var(--text-3)] tabular-nums">
                            <span>7d</span>
                            <span className="font-mono">{Math.round(weekPct)}%</span>
                          </div>
                          <SegmentedMeter
                            value={Math.min(100, Math.max(0, weekPct))}
                            max={100}
                            segments={10}
                            size="xs"
                            tone={toSegmentedTone(quotaProgressTone(weekPct))}
                          />
                        </div>
                      )}
                    </div>
                  ) : null}
                </button>
              );
            })}
          </div>

          <div className={`min-h-0 flex flex-col ${mobileDetailOpen ? "flex" : "hidden lg:flex"}`}>
            {selectedAccount && (
              <AccountDetailPane
                account={selectedAccount}
                modelCatalogById={modelCatalogById}
                testBanner={testResults[selectedAccount.id]}
                testing={testingId === selectedAccount.id}
                refreshingQuota={refreshingQuotaId === selectedAccount.id}
                toggling={togglingId === selectedAccount.id}
                onBackMobile={() => setMobileDetailOpen(false)}
                onRefreshQuota={() => void handleRefreshOneQuota(selectedAccount)}
                onTest={() => void handleTest(selectedAccount)}
                onDismissTest={() =>
                  setTestResults((prev) => {
                    const next = { ...prev };
                    delete next[selectedAccount.id];
                    return next;
                  })
                }
                onToggleEnabled={() => void handleToggleEnabled(selectedAccount)}
                onEdit={() => setEditTarget(selectedAccount)}
                onAdjustPauseFloor={() => setAdjustFloorTarget(selectedAccount)}
                onRevealKey={() => handleRequestRevealKey(selectedAccount)}
                onDelete={() => setDeleteTarget(selectedAccount)}
              />
            )}
          </div>
        </div>
      )}

      <AddAccountModal
        open={addOpen}
        onClose={() => setAddOpen(false)}
        onOpenOAuth={() => setOauthOpen(true)}
        onAdded={(created) => {
          setSelectedId(created.id);
          void load(undefined, true);
        }}
      />

      <EditAccountModal
        account={editTarget}
        onClose={() => setEditTarget(null)}
        onUpdated={(updated) => {
          const prevId = editTarget?.id ?? updated.id;
          setAccounts((prev) => replaceAccountInList(prev, prevId, updated));
          if (prevId !== updated.id) {
            setTestResults((prev) => {
              const existing = prev[prevId];
              if (!existing) return prev;
              const next = { ...prev, [updated.id]: existing };
              delete next[prevId];
              return next;
            });
          }
          setSelectedId(updated.id);
        }}
      />

      <OAuthModal
        open={oauthOpen}
        onClose={() => setOauthOpen(false)}
        onSuccess={(accountId) => {
          if (accountId) setSelectedId(accountId);
          void load(undefined, true);
        }}
      />

      <PromptModal
        open={adjustFloorTarget !== null}
        title={t("cc.accounts.credit.autoPause")}
        label={t("cc.accounts.modal.pauseFloor")}
        inputType="number"
        min={0}
        step="any"
        initialValue={adjustFloorTarget ? String(adjustFloorTarget.pause_below_credits ?? 0) : "0"}
        confirmLabel={t("common.save")}
        cancelLabel={t("common.cancel")}
        busy={adjustingFloor}
        onSubmit={(val) => void handleAdjustFloorSubmit(val)}
        onCancel={() => setAdjustFloorTarget(null)}
      />

      <PromptModal
        open={revealPromptTarget !== null}
        title={t("cc.accounts.modal.revealPromptTitle")}
        label={
          revealPromptTarget
            ? t("cc.accounts.modal.revealPromptLabel", revealPromptTarget.name)
            : ""
        }
        inputType="password"
        confirmLabel={t("cc.accounts.modal.revealConfirm")}
        cancelLabel={t("common.cancel")}
        busy={revealing}
        onSubmit={(pw) => void handleRevealSubmit(pw)}
        onCancel={() => setRevealPromptTarget(null)}
      />

      <RevealKeyModal revealed={revealedKey} onClose={() => setRevealedKey(null)} />

      <ConfirmModal
        open={deleteTarget !== null}
        title={t("cc.accounts.modal.deleteTitle")}
        message={
          deleteTarget
            ? t("cc.accounts.modal.deleteConfirm", deleteTarget.name)
            : ""
        }
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={deleting}
        onConfirm={() => void handleDeleteConfirm()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
