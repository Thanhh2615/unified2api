import { useCallback, useEffect, useMemo, useState } from "react";
import { ArrowUpRight, Play, Plus, RefreshCw, Search, Shield, Terminal } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ChatGPTMark } from "../../../components/BrandMark";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { apiRequest } from "../../../lib/api";
import { formatCompact, formatNumber, formatProxyDisplay } from "../../../lib/format";
import { FreeMirrorChatStage } from "../../_shared/freekit/FreeMirrorChatStage";
import { getFreeProviderMeta } from "../../_shared/freekit/helpers";
import type { FreeKitModelEntry } from "../../_shared/freekit/types";
import { chatgptApi } from "../api";
import { formatChatGPTPlanLabel, resolveChatGPTStatusTone } from "../helpers";
import type { ChatGPTAccount, ChatGPTModel, ChatGPTOverview, ChatGPTSettings } from "../types";

const PLAN_FILTERS = ["all", "plus", "team", "pro", "free"] as const;

export type ChatGPTMirrorSurface = "chatgpt" | "codex";

export function selectChatGPTMirrorModels(
  models: readonly ChatGPTModel[],
  surface: ChatGPTMirrorSurface = "chatgpt",
): ChatGPTModel[] {
  if (surface !== "codex") return [...models];
  const codexModels = models.filter((m) => m.id.toLowerCase().includes("codex"));
  return codexModels.length > 0 ? codexModels : [...models];
}

export function ChatGPTMirrorPage({
  embedded = false,
  surface = "chatgpt",
  railOpen: controlledRailOpen,
  fullscreen: controlledFullscreen,
  onToggleRail,
  onToggleFullscreen,
  onNavigate,
  onAccountsChanged,
}: {
  embedded?: boolean;
  surface?: ChatGPTMirrorSurface;
  railOpen?: boolean;
  fullscreen?: boolean;
  onToggleRail?: () => void;
  onToggleFullscreen?: () => void;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onAccountsChanged?: (accounts: ChatGPTAccount[]) => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [localRailOpen, setLocalRailOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 : true,
  );
  const [localFullscreen, setLocalFullscreen] = useState(false);

  const railOpen = controlledRailOpen ?? localRailOpen;
  const fullscreen = controlledFullscreen ?? localFullscreen;
  const handleToggleRail = onToggleRail ?? (() => setLocalRailOpen((v) => !v));
  const handleToggleFullscreen = onToggleFullscreen ?? (() => setLocalFullscreen((v) => !v));

  const [overview, setOverview] = useState<ChatGPTOverview | null>(null);
  const [settings, setSettings] = useState<ChatGPTSettings | null>(null);
  const [accounts, setAccounts] = useState<ChatGPTAccount[]>([]);
  const [selectedAccountId, setSelectedAccountId] = useState("");
  const [models, setModels] = useState<ChatGPTModel[]>([]);
  const [loading, setLoading] = useState(true);
  const [enablingProvider, setEnablingProvider] = useState(false);
  const [busyId, setBusyId] = useState("");
  const [search, setSearch] = useState("");
  const [planFilter, setPlanFilter] = useState<(typeof PLAN_FILTERS)[number]>("all");

  useEffect(() => {
    if (!localFullscreen || controlledFullscreen !== undefined) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setLocalFullscreen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [localFullscreen, controlledFullscreen]);

  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      const [ovRes, acctsRes, modelsRes, settingsRes] = await Promise.all([
        chatgptApi.getOverview().catch(() => null),
        chatgptApi.listAccounts(),
        chatgptApi.getModels().catch(() => null),
        chatgptApi.getSettings().catch(() => null),
      ]);
      if (ovRes) setOverview(ovRes);
      const nextAccts = acctsRes.accounts ?? [];
      setAccounts(nextAccts);
      onAccountsChanged?.(nextAccts);
      if (modelsRes) setModels(modelsRes.models ?? []);
      if (settingsRes) setSettings(settingsRes);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setLoading(false);
    }
  }, [onAccountsChanged, pushToast, t]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const activeAccountsCount = useMemo(
    () => accounts.filter((a) => a.enabled && a.status === "active").length,
    [accounts],
  );
  const usableAccountsCount = useMemo(
    () => accounts.filter((a) => a.enabled && a.status !== "error").length,
    [accounts],
  );

  const filteredPool = useMemo(() => {
    const q = search.trim().toLowerCase();
    return accounts.filter((a) => {
      if (planFilter !== "all" && a.plan.toLowerCase() !== planFilter) return false;
      if (!q) return true;
      return (
        a.email.toLowerCase().includes(q) ||
        a.name.toLowerCase().includes(q) ||
        a.plan.toLowerCase().includes(q) ||
        (a.proxy ?? "").toLowerCase().includes(q)
      );
    });
  }, [accounts, planFilter, search]);

  const isCodex = surface === "codex";

  const surfaceModels = useMemo(
    () => selectChatGPTMirrorModels(models, surface),
    [models, surface],
  );

  const freeKitModels = useMemo<FreeKitModelEntry[]>(
    () =>
      surfaceModels.map((m) => ({
        id: m.id,
        provider_id: "chatgpt",
        name: m.name || m.id,
        context_window: m.context_window,
        supports_reasoning: true,
        supports_tools: true,
        visible: m.exposed,
        exposed: m.exposed,
      })),
    [surfaceModels],
  );

  const handleTest = async (acc: ChatGPTAccount) => {
    setBusyId(acc.id);
    try {
      const res = await chatgptApi.testAccount(acc.id);
      if (res.ok) {
        pushToast(t("chatgpt.accounts.testOk", res.email || acc.email), "ok");
      } else {
        pushToast(t("chatgpt.accounts.testFail", res.error || t("common.unknown")), "bad");
      }
      await loadData();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleRefresh = async (acc: ChatGPTAccount) => {
    setBusyId(acc.id);
    try {
      const res = await chatgptApi.refreshAccount(acc.id);
      if (res.ok) {
        pushToast(t("chatgpt.accounts.refreshOk", acc.email || acc.name), "ok");
      } else {
        pushToast(t("chatgpt.accounts.refreshFail", res.error || t("common.unknown")), "bad");
      }
      await loadData();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleEnableProvider = async () => {
    setEnablingProvider(true);
    try {
      await apiRequest("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify({ provider_toggles: { chatgpt: true } }),
      });
      pushToast(t("chatgpt.overview.enabled"), "ok");
      await loadData();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setEnablingProvider(false);
    }
  };

  const jumpToAccounts = () => {
    if (onNavigate) {
      if (embedded) {
        onNavigate("free", "keys", { provider: "chatgpt" });
      } else {
        onNavigate("chatgpt", "accounts");
      }
      return;
    }
    window.location.hash = embedded ? "#free/keys?provider=chatgpt" : "#chatgpt/accounts";
  };

  const meta = useMemo(() => {
    const base = getFreeProviderMeta("chatgpt");
    if (!isCodex) return base;
    return {
      ...base,
      name: "Codex",
      shortName: "Codex",
      portalUrl: "https://chatgpt.com/codex",
    };
  }, [isCodex]);

  return (
    <div
      className={
        !embedded && fullscreen
          ? "fixed inset-0 z-50 flex flex-col lg:flex-row gap-2.5 bg-[var(--bg)] p-2.5"
          : "flex-1 min-h-0 flex flex-col lg:flex-row gap-2.5"
      }
    >
      {railOpen && (
        <aside className="panel-surface flex w-full lg:w-72 shrink-0 flex-col overflow-hidden max-h-[40vh] lg:max-h-none">
          <div className="shrink-0 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                {isCodex ? (
                  <Terminal className="h-3.5 w-3.5 shrink-0 text-[var(--text-1)]" strokeWidth={1.5} />
                ) : (
                  <ChatGPTMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-1)]" />
                )}
                <span className="text-xs font-semibold text-[var(--text-1)] truncate">
                  {isCodex ? t("chatgpt.mirror.codexRailTitle") : t("chatgpt.mirror.railTitle")}
                </span>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  ({activeAccountsCount}/{accounts.length})
                </span>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  onClick={jumpToAccounts}
                  title={t("chatgpt.mirror.manageAccounts")}
                  aria-label={t("chatgpt.mirror.manageAccounts")}
                  className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  <Plus className="h-3 w-3" strokeWidth={1.5} />
                  <span>{t("common.add")}</span>
                </button>
                <button
                  type="button"
                  disabled={loading}
                  onClick={() => void loadData()}
                  title={t("common.refresh")}
                  aria-label={t("common.refresh")}
                  className="inline-flex h-6 w-6 items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                >
                  <RefreshCw className={`h-3 w-3 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
                </button>
              </div>
            </div>

            <div className="relative">
              <Search
                className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                strokeWidth={1.5}
              />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t("chatgpt.mirror.searchPlaceholder")}
                className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="seg-track flex flex-wrap gap-1 rounded-[var(--r-md)] p-0.5">
              {PLAN_FILTERS.map((plan) => (
                <button
                  key={plan}
                  type="button"
                  onClick={() => setPlanFilter(plan)}
                  className={`rounded-[var(--r-sm)] px-1.5 py-0.5 text-[10.5px] transition-colors ${
                    planFilter === plan ? "seg-tab-active font-semibold" : "seg-tab"
                  }`}
                >
                  {plan === "all" ? t("chatgpt.accounts.filterAll") : formatChatGPTPlanLabel(plan)}
                </button>
              ))}
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-1.5 space-y-1.5">
            {filteredPool.length === 0 ? (
              <div className="py-8 text-center text-xs text-[var(--text-3)]">
                {loading ? t("common.loading") : t("chatgpt.mirror.emptyRail")}
              </div>
            ) : (
              filteredPool.map((acc) => {
                const isBusy = busyId === acc.id;
                return (
                  <div
                    key={acc.id}
                    className={`rounded-[var(--r-md)] border p-2 space-y-1.5 ${selectedAccountId === acc.id ? "border-[var(--accent)] bg-[var(--accent-soft)]" : "border-[var(--border-1)] bg-[var(--surface)]"}`}
                  >
                    <div className="flex items-start justify-between gap-1.5">
                      <button
                        type="button"
                        disabled={!acc.enabled || acc.status !== "active"}
                        aria-pressed={selectedAccountId === acc.id}
                        aria-label={t("chatgpt.mirror.selectAccount", acc.email || acc.name)}
                        onClick={() => setSelectedAccountId((current) => current === acc.id ? "" : acc.id)}
                        className="min-w-0 flex-1 rounded-[var(--r-sm)] text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--accent)]"
                      >
                        <div className="font-mono text-xs font-semibold text-[var(--text-1)] truncate" title={acc.email}>
                          {acc.email || acc.name}
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1">
                          <Badge tone="accent">{formatChatGPTPlanLabel(acc.plan)}</Badge>
                          <StatusTag tone={resolveChatGPTStatusTone(acc.status, acc.enabled)}>
                            {!acc.enabled
                              ? t("freekit.status.disabled")
                              : acc.status === "rate_limited"
                                ? t("freekit.status.cooling")
                                : acc.status === "error"
                                  ? t("freekit.status.error")
                                  : t("freekit.status.ok")}
                          </StatusTag>
                        </div>
                      </button>
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleTest(acc)}
                          title={t("chatgpt.accounts.test")}
                          aria-label={`${t("chatgpt.accounts.test")}: ${acc.email || acc.name}`}
                          className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40"
                        >
                          <Play className="h-3 w-3" strokeWidth={1.5} />
                        </button>
                        {acc.has_refresh_token && (
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleRefresh(acc)}
                            title={t("chatgpt.accounts.refresh")}
                            aria-label={`${t("chatgpt.accounts.refresh")}: ${acc.email || acc.name}`}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40"
                          >
                            <RefreshCw className={`h-3 w-3 ${isBusy ? "animate-spin" : ""}`} strokeWidth={1.5} />
                          </button>
                        )}
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-2 font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                      <span>
                        {formatNumber(acc.total_requests, locale)} req ·{" "}
                        {formatCompact(acc.prompt_tokens + acc.completion_tokens, locale)} tok
                      </span>
                      <span className="truncate max-w-[120px]">
                        {acc.proxy ? formatProxyDisplay(acc.proxy) : t("chatgpt.mirror.direct")}
                      </span>
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </aside>
      )}

      <FreeMirrorChatStage
        providerId="chatgpt"
        selectedAccountId={selectedAccountId}
        meta={meta}
        mark={isCodex ? Terminal : ChatGPTMark}
        readyCount={selectedAccountId ? Number(accounts.some((account) => account.id === selectedAccountId && account.enabled && account.status === "active")) : usableAccountsCount}
        readyBadgeText={selectedAccountId
          ? (accounts.find((account) => account.id === selectedAccountId)?.email || selectedAccountId)
          : t("chatgpt.mirror.readyBadge", activeAccountsCount, accounts.length)}
        models={freeKitModels}
        modelsLoading={loading}
        providerEnabled={overview?.enabled ?? true}
        enablingProvider={enablingProvider}
        railOpen={railOpen}
        fullscreen={fullscreen}
        extraHeaderControls={
          <>
            {selectedAccountId && (
              <button type="button" onClick={() => setSelectedAccountId("")} className="h-7 rounded-[var(--r-md)] border border-[var(--border-2)] px-2 text-xs text-[var(--text-2)]">
                {t("chatgpt.mirror.clearAccount")}
              </button>
            )}
            {settings?.thinking_effort ? (
              <Badge tone="neutral">
                {t("chatgpt.mirror.effortBadge", settings.thinking_effort)}
              </Badge>
            ) : null}
            <a
              href={meta.portalUrl}
              target="_blank"
              rel="noopener noreferrer"
              title={meta.portalUrl}
              className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
            >
              <Shield className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span className="hidden xl:inline">{isCodex ? "chatgpt.com/codex" : "chatgpt.com"}</span>
              <ArrowUpRight className="h-3 w-3" strokeWidth={1.5} />
            </a>
          </>
        }
        emptyNeedKeyTitle={t("chatgpt.mirror.emptyStageTitle")}
        emptyNeedKeySub={t("chatgpt.mirror.emptyStageSub")}
        quickAddLabel={t("chatgpt.mirror.manageAccounts")}
        onQuickAddPrimary={jumpToAccounts}
        onToggleRail={handleToggleRail}
        onToggleFullscreen={handleToggleFullscreen}
        onOpenPortal={() => window.open(meta.portalUrl, "_blank", "noopener,noreferrer")}
        onEnableProvider={handleEnableProvider}
        onOpenPlayground={(model) => {
          if (onNavigate) {
            onNavigate("hub", "playground", { provider: "chatgpt", model });
          } else {
            window.location.hash = `#hub/playground?provider=chatgpt${model ? `&model=${encodeURIComponent(model)}` : ""}`;
          }
        }}
      />
    </div>
  );
}
