import { useCallback, useEffect, useMemo, useState } from "react";
import { ArrowUpRight, Play, Plus, RefreshCw, Search } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { CodeBuddyMark } from "../../../components/BrandMark";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { apiRequest } from "../../../lib/api";
import { formatNumber, formatProxyDisplay } from "../../../lib/format";
import { FreeMirrorChatStage } from "../../_shared/freekit/FreeMirrorChatStage";
import { getFreeProviderMeta } from "../../_shared/freekit/helpers";
import type { FreeKitModelEntry } from "../../_shared/freekit/types";
import { codebuddyApi } from "../api";
import { resolveCodeBuddyStatusTone, summarizeCodeBuddyQuota } from "../helpers";
import type { CodeBuddyAccount, CodeBuddyModelItem, CodeBuddyOverview } from "../types";

const REGION_FILTERS = ["all", "intl", "cn"] as const;

export function CodeBuddyMirrorPage({
  embedded = false,
  railOpen: controlledRailOpen,
  fullscreen: controlledFullscreen,
  onToggleRail,
  onToggleFullscreen,
  onNavigate,
  onAccountsChanged,
}: {
  embedded?: boolean;
  railOpen?: boolean;
  fullscreen?: boolean;
  onToggleRail?: () => void;
  onToggleFullscreen?: () => void;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onAccountsChanged?: (accounts: CodeBuddyAccount[]) => void;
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

  const [overview, setOverview] = useState<CodeBuddyOverview | null>(null);
  const [accounts, setAccounts] = useState<CodeBuddyAccount[]>([]);
  const [selectedAccountId, setSelectedAccountId] = useState("");
  const [models, setModels] = useState<CodeBuddyModelItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [enablingProvider, setEnablingProvider] = useState(false);
  const [busyId, setBusyId] = useState("");
  const [search, setSearch] = useState("");
  const [regionFilter, setRegionFilter] = useState<(typeof REGION_FILTERS)[number]>("all");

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
      const [ovRes, acctsRes, modelsRes] = await Promise.all([
        codebuddyApi.getOverview().catch(() => null),
        codebuddyApi.listAccounts(),
        codebuddyApi.listModels().catch(() => null),
      ]);
      if (ovRes) setOverview(ovRes);
      const nextAccts = acctsRes.accounts ?? [];
      setAccounts(nextAccts);
      onAccountsChanged?.(nextAccts);
      if (modelsRes) setModels(modelsRes.models ?? []);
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
    () => accounts.filter((a) => a.enabled && a.status !== "auth_error").length,
    [accounts],
  );

  const filteredPool = useMemo(() => {
    const q = search.trim().toLowerCase();
    return accounts.filter((a) => {
      if (regionFilter !== "all" && a.region !== regionFilter) return false;
      if (!q) return true;
      return (
        a.name.toLowerCase().includes(q) ||
        (a.email ?? "").toLowerCase().includes(q) ||
        a.region.toLowerCase().includes(q) ||
        (a.proxy ?? "").toLowerCase().includes(q)
      );
    });
  }, [accounts, regionFilter, search]);

  const freeKitModels = useMemo<FreeKitModelEntry[]>(
    () =>
      models.map((m) => ({
        id: m.id,
        provider_id: "codebuddy",
        name: m.name || m.id,
        context_window: m.context_window,
        max_output: m.max_output_tokens,
        supports_reasoning: m.supports_reasoning,
        supports_tools: m.supports_tools,
        free: m.is_free,
        visible: m.exposed,
        exposed: m.exposed,
      })),
    [models],
  );

  const handleTest = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      const res = await codebuddyApi.testAccount(acc.id);
      if (res.ok) {
        pushToast(t("codebuddy.accounts.testOk", res.models ?? 0), "ok");
      } else {
        pushToast(t("codebuddy.accounts.testFail", res.error || t("common.unknown")), "bad");
      }
      await loadData();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyId("");
    }
  };

  const handleRefreshQuota = async (acc: CodeBuddyAccount) => {
    setBusyId(acc.id);
    try {
      await codebuddyApi.refreshAccountQuota(acc.id);
      pushToast(t("codebuddy.mirror.quotaRefreshed", acc.name), "ok");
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
        body: JSON.stringify({ provider_toggles: { codebuddy: true } }),
      });
      pushToast(t("common.enabled"), "ok");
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
        onNavigate("free", "keys", { provider: "codebuddy" });
      } else {
        onNavigate("codebuddy", "accounts");
      }
      return;
    }
    window.location.hash = embedded ? "#free/keys?provider=codebuddy" : "#codebuddy/accounts";
  };

  const meta = getFreeProviderMeta("codebuddy");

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
                <CodeBuddyMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-1)]" />
                <span className="text-xs font-semibold text-[var(--text-1)] truncate">
                  {t("codebuddy.mirror.railTitle")}
                </span>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  ({activeAccountsCount}/{accounts.length})
                </span>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  onClick={jumpToAccounts}
                  title={t("codebuddy.mirror.manageAccounts")}
                  aria-label={t("codebuddy.mirror.manageAccounts")}
                  className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  <Plus className="h-3 w-3" strokeWidth={1.75} />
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
                  <RefreshCw className={`h-3 w-3 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
                </button>
              </div>
            </div>

            <div className="relative">
              <Search
                className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                strokeWidth={1.75}
              />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t("codebuddy.mirror.searchPlaceholder")}
                className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-7 pr-2 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
              />
            </div>

            <div className="flex flex-wrap gap-1">
              {REGION_FILTERS.map((reg) => (
                <button
                  key={reg}
                  type="button"
                  onClick={() => setRegionFilter(reg)}
                  className={`rounded-[var(--r-sm)] border px-2 py-0.5 text-[10.5px] font-medium transition-colors ${
                    regionFilter === reg
                      ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                      : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {reg === "all"
                    ? t("codebuddy.mirror.regionAll")
                    : reg === "intl"
                      ? t("codebuddy.mirror.regionIntl")
                      : t("codebuddy.mirror.regionCn")}
                </button>
              ))}
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-1.5 space-y-1.5">
            {filteredPool.length === 0 ? (
              <div className="py-8 text-center text-xs text-[var(--text-3)]">
                {loading ? t("common.loading") : t("codebuddy.mirror.emptyRail")}
              </div>
            ) : (
              filteredPool.map((acc) => {
                const isBusy = busyId === acc.id;
                const usedPct = summarizeCodeBuddyQuota(acc.quota).pct;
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
                        aria-label={t("codebuddy.mirror.selectAccount", acc.name)}
                        onClick={() => setSelectedAccountId((current) => current === acc.id ? "" : acc.id)}
                        className="min-w-0 flex-1 rounded-[var(--r-sm)] text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--accent)]"
                      >
                        <div className="font-mono text-xs font-semibold text-[var(--text-1)] truncate" title={acc.name}>
                          {acc.name}
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1">
                          <Badge tone={acc.region === "cn" ? "warn" : "accent"}>
                            {acc.region.toUpperCase()}
                          </Badge>
                          <Badge tone="neutral">
                            {acc.auth_kind === "api_key"
                              ? t("codebuddy.accounts.auth.api_key")
                              : t("codebuddy.accounts.auth.oauth")}
                          </Badge>
                          <StatusTag tone={resolveCodeBuddyStatusTone(acc.status, acc.enabled)}>
                            {t(`codebuddy.accounts.status.${acc.status}`)}
                          </StatusTag>
                        </div>
                      </button>
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleTest(acc)}
                          title={t("codebuddy.accounts.actionTest")}
                          aria-label={`${t("codebuddy.accounts.actionTest")}: ${acc.name}`}
                          className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40"
                        >
                          <Play className="h-3 w-3" strokeWidth={1.75} />
                        </button>
                        {acc.auth_kind === "oauth" && (
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleRefreshQuota(acc)}
                            title={t("codebuddy.accounts.actionQuota")}
                            aria-label={`${t("codebuddy.accounts.actionQuota")}: ${acc.name}`}
                            className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40"
                          >
                            <RefreshCw className={`h-3 w-3 ${isBusy ? "animate-spin" : ""}`} strokeWidth={1.75} />
                          </button>
                        )}
                      </div>
                    </div>

                    {usedPct !== null && acc.quota && (
                      <div className="space-y-1">
                        <div className="flex items-center justify-between text-[10px] text-[var(--text-3)] tabular-nums">
                          <span>{t("codebuddy.mirror.quotaLabel")}</span>
                          <span className="font-mono">
                            {formatNumber(acc.quota.remaining ?? 0, locale)} /{" "}
                            {formatNumber(acc.quota.total ?? 0, locale)}
                          </span>
                        </div>
                        <SegmentedMeter
                          value={usedPct}
                          max={100}
                          segments={10}
                          tone={usedPct >= 90 ? "bad" : usedPct >= 75 ? "warn" : "primary"}
                          size="xs"
                          ariaLabel={t("codebuddy.mirror.quotaLabel")}
                        />
                      </div>
                    )}

                    <div className="flex items-center justify-between gap-2 font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                      <span>{formatNumber(acc.total_requests, locale)} req</span>
                      <span className="truncate max-w-[130px]">
                        {acc.proxy ? formatProxyDisplay(acc.proxy) : t("codebuddy.accounts.proxyDirect")}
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
        providerId="codebuddy"
        selectedAccountId={selectedAccountId}
        meta={meta}
        mark={CodeBuddyMark}
        readyCount={selectedAccountId ? Number(accounts.some((account) => account.id === selectedAccountId && account.enabled && account.status === "active")) : usableAccountsCount}
        readyBadgeText={selectedAccountId
          ? (accounts.find((account) => account.id === selectedAccountId)?.name || selectedAccountId)
          : t("codebuddy.mirror.readyBadge", activeAccountsCount, accounts.length)}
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
              {t("codebuddy.mirror.clearAccount")}
            </button>
          )}
          <a
            href={meta.portalUrl}
            target="_blank"
            rel="noopener noreferrer"
            title={meta.portalUrl}
            className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
          >
            <span className="hidden xl:inline">codebuddy.ai</span>
            <ArrowUpRight className="h-3 w-3" strokeWidth={1.5} />
          </a>
          </>
        }
        emptyNeedKeyTitle={t("codebuddy.mirror.emptyStageTitle")}
        emptyNeedKeySub={t("codebuddy.mirror.emptyStageSub")}
        quickAddLabel={t("codebuddy.mirror.manageAccounts")}
        onQuickAddPrimary={jumpToAccounts}
        onToggleRail={handleToggleRail}
        onToggleFullscreen={handleToggleFullscreen}
        onOpenPortal={() => window.open(meta.portalUrl, "_blank", "noopener,noreferrer")}
        onEnableProvider={handleEnableProvider}
        onOpenPlayground={(model) => {
          if (onNavigate) {
            onNavigate("hub", "playground", { provider: "codebuddy", model });
          } else {
            window.location.hash = `#hub/playground?provider=codebuddy${model ? `&model=${encodeURIComponent(model)}` : ""}`;
          }
        }}
      />
    </div>
  );
}
