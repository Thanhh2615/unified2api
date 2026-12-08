import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  Maximize2,
  Minimize2,
  PanelLeftClose,
  PanelLeftOpen,
  RefreshCw,
  Search,
  Shuffle,
} from "lucide-react";
import { claudeApi } from "../api";
import {
  extractPoolPlans,
  filterAndSortPoolAccounts,
  formatClaudePlan,
  type PoolSortMode,
} from "../helpers";
import type { ClaudeAccount, ClaudePoolLaunchResponse } from "../types";
import { useI18n } from "../../../i18n";
import { formatNumber, formatPercent, formatShortDate } from "../../../lib/format";
import { Badge, statusTone } from "../../../components/Badge";
import { SearchableSelect, type SelectOption } from "../../../components/SearchableSelect";
import { useToast } from "../../../components/Toast";

function CompactPoolMeter({
  label,
  account,
  windowKey,
  locale,
  t,
}: {
  label: string;
  account: ClaudeAccount;
  windowKey: "5h" | "7d";
  locale: string;
  t: (k: string, ...args: Array<string | number>) => string;
}) {
  const win = account.usage?.windows?.[windowKey];
  if (!win) {
    return (
      <div className="space-y-0.5">
        <div className="flex items-center justify-between text-[10px] text-[var(--text-3)]">
          <span>{label}</span>
          <span className="font-mono">—</span>
        </div>
        <progress className="usage-meter" max={1} value={0} />
      </div>
    );
  }
  const pending = Date.now() >= win.resets_at * 1000;
  const tone = pending ? "pending" : win.utilization >= 1 ? "bad" : win.utilization >= 0.8 ? "warn" : "ok";
  return (
    <div className="space-y-0.5">
      <div className="flex items-center justify-between gap-1 text-[10px] tabular-nums">
        <span className="text-[var(--text-3)]">{label}</span>
        <span className="font-mono text-[var(--text-2)] truncate">
          {formatPercent(win.utilization)} ·{" "}
          {pending ? t("claude.accounts.pendingReset") : formatShortDate(win.resets_at, locale)}
        </span>
      </div>
      <progress
        className="usage-meter"
        data-tone={tone}
        max={1}
        value={Math.min(1, Math.max(0, win.utilization))}
      />
    </div>
  );
}

export function ClaudeMirrorPage({
  initialEmail,
  initialPoolOpen,
}: {
  initialEmail?: string;
  initialPoolOpen?: boolean;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [accounts, setAccounts] = useState<ClaudeAccount[]>([]);
  const [serverCurrent, setServerCurrent] = useState("");
  const [selectedEmail, setSelectedEmail] = useState(initialEmail ?? "");
  const [poolOpen, setPoolOpen] = useState<boolean>(() => {
    if (initialPoolOpen) return true;
    return typeof window !== "undefined" ? window.innerWidth >= 1280 : true;
  });
  const [poolSearch, setPoolSearch] = useState("");
  const [poolPlan, setPoolPlan] = useState("all");
  const [poolSort, setPoolSort] = useState<PoolSortMode>("default");
  const [poolLoading, setPoolLoading] = useState(true);

  const [launch, setLaunch] = useState<ClaudePoolLaunchResponse | null>(null);
  const [mirrorOrigin, setMirrorOrigin] = useState("");
  const [fullscreen, setFullscreen] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [loading, setLoading] = useState(true);
  const [openingNewTabEmail, setOpeningNewTabEmail] = useState<string | null>(null);
  const [error, setError] = useState("");
  const launchReqIdRef = useRef(0);
  const mountedRef = useRef(false);

  const launchAccount = useCallback(
    async (email: string) => {
      const reqId = ++launchReqIdRef.current;
      setLoading(true);
      setError("");
      try {
        const res = await claudeApi.launchMirror(email);
        if (reqId !== launchReqIdRef.current) return;
        setLaunch(res);
        setMirrorOrigin(res.mirror_origin);
        if (email) {
          setServerCurrent(email);
        }
      } catch (err) {
        if (reqId !== launchReqIdRef.current) return;
        if (err instanceof DOMException && err.name === "AbortError") return;
        setLaunch(null);
        setError(err instanceof Error ? err.message : t("claude.mirror.disabled"));
      } finally {
        if (reqId === launchReqIdRef.current) {
          setLoading(false);
        }
      }
    },
    [t],
  );

  const fetchPool = useCallback(
    async (bootstrap: boolean) => {
      setPoolLoading(true);
      try {
        const res = await claudeApi.listPool();
        const list = res.accounts ?? [];
        const current = (res.current ?? "").trim();
        setAccounts(list);
        if (current) {
          setServerCurrent(current);
        }
        if (bootstrap) {
          const validCurrent = current && list.some((a) => a.email === current) ? current : "";
          const target = initialEmail || validCurrent || list[0]?.email || "";
          setSelectedEmail(target);
          mountedRef.current = true;
          if (!target && list.length === 0) {
            setLoading(false);
            setError(t("claude.mirror.noAccount"));
            return;
          }
          await launchAccount(target);
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        if (bootstrap) {
          setError(msg);
          setLoading(false);
        } else {
          pushToast(msg, "bad");
        }
      } finally {
        setPoolLoading(false);
      }
    },
    [initialEmail, launchAccount, pushToast, t],
  );

  useEffect(() => {
    void fetchPool(true);
    // Initial pool + mirror bootstrap only once on mount
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (initialPoolOpen) {
      setPoolOpen(true);
    }
  }, [initialPoolOpen]);

  useEffect(() => {
    if (!mountedRef.current) return;
    if (initialEmail && initialEmail !== selectedEmail) {
      setSelectedEmail(initialEmail);
      void launchAccount(initialEmail);
    }
  }, [initialEmail, launchAccount, selectedEmail]);

  useEffect(() => {
    if (!fullscreen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFullscreen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [fullscreen]);

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (mirrorOrigin && event.origin !== mirrorOrigin) return;
      if (
        typeof event.data === "object" &&
        event.data !== null &&
        "type" in event.data &&
        event.data.type === "unified2api:mirror-auth-needed"
      ) {
        pushToast(t("claude.mirror.authExpiredToast"), "bad");
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [mirrorOrigin, pushToast, t]);

  const plans = useMemo(() => extractPoolPlans(accounts), [accounts]);

  const filteredPool = useMemo(
    () =>
      filterAndSortPoolAccounts(accounts, {
        query: poolSearch,
        plan: poolPlan,
        sort: poolSort,
      }),
    [accounts, poolSearch, poolPlan, poolSort],
  );

  const activeEmail = selectedEmail || serverCurrent;

  const accountOptions = useMemo<SelectOption[]>(
    () =>
      accounts.map((a) => ({
        value: a.email,
        label: a.email,
        meta: formatClaudePlan(a.subscription_plan, t("claude.accounts.planUnknown")),
      })),
    [accounts, t],
  );

  const handleSelectAccount = (email: string) => {
    setSelectedEmail(email);
    void launchAccount(email);
  };

  const handleRandom = () => {
    const source = filteredPool.length > 0 ? filteredPool : accounts;
    if (source.length === 0) {
      void launchAccount("");
      return;
    }
    const candidates = source.length > 1 ? source.filter((a) => a.email !== activeEmail) : source;
    const pool = candidates.length > 0 ? candidates : source;
    const randomAcc = pool[Math.floor(Math.random() * pool.length)];
    const email = randomAcc?.email ?? "";
    setSelectedEmail(email);
    void launchAccount(email);
  };

  // CRITICAL: Mint a fresh single-use launch ticket per "Open New Tab" click
  // so we never reuse launch.direct_url which the embedded iframe already consumed.
  const handleOpenNewTab = async (email: string) => {
    const target = email || "__auto__";
    setOpeningNewTabEmail(target);
    try {
      const fresh = await claudeApi.launchMirror(email);
      window.open(fresh.direct_url, "_blank", "noopener,noreferrer");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setOpeningNewTabEmail(null);
    }
  };

  return (
    <div
      className={
        fullscreen
          ? "fixed inset-0 z-50 flex flex-col lg:flex-row bg-[var(--bg)] p-2.5 gap-2.5"
          : "lg:h-full lg:min-h-0 flex-1 flex flex-col lg:flex-row gap-2.5"
      }
    >
      {poolOpen && (
        <aside className="w-full lg:w-[304px] shrink-0 panel-surface flex flex-col min-h-0 max-h-[340px] lg:max-h-none overflow-hidden">
          <div className="shrink-0 border-b border-[var(--border-1)] p-2.5 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <h2 className="text-xs font-semibold text-[var(--text-1)] truncate">
                  {t("claude.mirror.togglePool")}
                </h2>
                <Badge tone="neutral" className="tabular-nums">
                  {formatNumber(filteredPool.length, locale)}/{formatNumber(accounts.length, locale)}
                </Badge>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  disabled={poolLoading}
                  onClick={() => void fetchPool(false)}
                  className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                  title={t("common.refresh")}
                  aria-label={t("common.refresh")}
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${poolLoading ? "animate-spin" : ""}`} strokeWidth={1.75} />
                </button>
                <button
                  type="button"
                  disabled={loading}
                  onClick={handleRandom}
                  className="rounded-[var(--r-sm)] border border-[var(--border-1)] p-1 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                  title={t("claude.pool.random")}
                  aria-label={t("claude.pool.random")}
                >
                  <Shuffle className="h-3.5 w-3.5" strokeWidth={1.75} />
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
                value={poolSearch}
                onChange={(e) => setPoolSearch(e.target.value)}
                placeholder={t("claude.mirror.searchPool")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)]"
              />
            </div>

            <div className="grid grid-cols-2 gap-1.5">
              <select
                value={poolPlan}
                onChange={(e) => setPoolPlan(e.target.value)}
                aria-label={t("claude.accounts.col.plan")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--text-1)]"
              >
                <option value="all">{t("claude.mirror.allPlans")}</option>
                {plans.map((p) => (
                  <option key={p} value={p}>
                    {formatClaudePlan(p, t("claude.accounts.planUnknown"))}
                  </option>
                ))}
              </select>

              <select
                value={poolSort}
                onChange={(e) => {
                  const val = e.target.value;
                  if (val === "default" || val === "5h" || val === "7d") {
                    setPoolSort(val);
                  }
                }}
                aria-label={t("claude.mirror.sortDefault")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-[11px] text-[var(--text-1)]"
              >
                <option value="default">{t("claude.mirror.sortDefault")}</option>
                <option value="5h">{t("claude.mirror.sort5h")}</option>
                <option value="7d">{t("claude.mirror.sort7d")}</option>
              </select>
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-2 space-y-1.5">
            {filteredPool.length === 0 ? (
              <div className="py-8 text-center text-xs text-[var(--text-3)]">
                {poolLoading ? t("common.loading") : t("claude.pool.empty")}
              </div>
            ) : (
              filteredPool.map((acc) => {
                const isActive = acc.email === activeEmail;
                const isTabBusy = openingNewTabEmail === acc.email;
                return (
                  <div
                    key={acc.email}
                    className={`rounded-[var(--r-md)] border p-2.5 transition-colors space-y-2 ${
                      isActive
                        ? "border-[var(--accent)] bg-[var(--accent-soft)]"
                        : "border-[var(--border-1)] bg-[var(--surface)] hover:border-[var(--border-2)] hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <div className="flex items-start justify-between gap-1.5">
                      <button
                        type="button"
                        onClick={() => handleSelectAccount(acc.email)}
                        className="min-w-0 flex-1 text-left"
                      >
                        <div
                          className="font-mono text-xs font-semibold text-[var(--text-1)] truncate"
                          title={acc.email}
                        >
                          {acc.email}
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1 text-[11px] text-[var(--text-3)]">
                          <span className="font-mono">
                            {formatClaudePlan(acc.subscription_plan, t("claude.accounts.planUnknown"))}
                          </span>
                          <span>·</span>
                          <Badge tone={statusTone(acc.status || "unknown")} className="px-1.5 py-0 text-[10px]">
                            {t(`claude.accounts.status.${acc.status || "unknown"}`)}
                          </Badge>
                          {isActive && (
                            <Badge tone="accent" className="px-1.5 py-0 text-[10px]">
                              {t("claude.mirror.poolCurrent")}
                            </Badge>
                          )}
                        </div>
                      </button>

                      <button
                        type="button"
                        disabled={isTabBusy}
                        onClick={(e) => {
                          e.stopPropagation();
                          void handleOpenNewTab(acc.email);
                        }}
                        className="shrink-0 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1 text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--accent-text)] disabled:opacity-50"
                        title={t("claude.pool.openNewTab")}
                        aria-label={`${t("claude.pool.openNewTab")}: ${acc.email}`}
                      >
                        <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                      </button>
                    </div>

                    <button
                      type="button"
                      onClick={() => handleSelectAccount(acc.email)}
                      className="block w-full text-left space-y-1"
                    >
                      <CompactPoolMeter label="5h" account={acc} windowKey="5h" locale={locale} t={t} />
                      <CompactPoolMeter label="7d" account={acc} windowKey="7d" locale={locale} t={t} />
                    </button>
                  </div>
                );
              })
            )}
          </div>
        </aside>
      )}

      <div className="flex-1 min-h-0 flex flex-col gap-2">
        <div className="shrink-0 panel-surface flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5">
          <div className="flex flex-wrap items-center gap-1.5 min-w-0">
            <button
              type="button"
              onClick={() => setPoolOpen((v) => !v)}
              aria-pressed={poolOpen}
              className={`inline-flex items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 py-1.5 text-xs font-medium transition-colors ${
                poolOpen
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              }`}
              title={t("claude.mirror.togglePool")}
            >
              {poolOpen ? (
                <PanelLeftClose className="h-3.5 w-3.5" strokeWidth={1.75} />
              ) : (
                <PanelLeftOpen className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>{t("claude.mirror.togglePool")}</span>
              {accounts.length > 0 && (
                <span className="font-mono text-[11px] opacity-80 tabular-nums">({accounts.length})</span>
              )}
            </button>

            <SearchableSelect
              className="w-44 xl:w-56 2xl:w-64"
              value={activeEmail}
              options={accountOptions}
              onChange={(next) => handleSelectAccount(next)}
              placeholder={t("claude.mirror.selectAccount")}
              searchPlaceholder={t("common.search")}
            />

            <button
              type="button"
              disabled={loading}
              onClick={handleRandom}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] px-2.5 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <Shuffle className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("claude.pool.random")}</span>
            </button>
          </div>

          <div className="flex items-center gap-1.5">
            <button
              type="button"
              disabled={loading}
              onClick={() => {
                setReloadNonce((n) => n + 1);
                void launchAccount(activeEmail);
              }}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] px-2.5 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
              <span>{t("common.reload")}</span>
            </button>

            <button
              type="button"
              onClick={() => setFullscreen((v) => !v)}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] px-2.5 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {fullscreen ? (
                <Minimize2 className="h-3.5 w-3.5" strokeWidth={1.75} />
              ) : (
                <Maximize2 className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>{fullscreen ? t("claude.mirror.exitFullscreen") : t("claude.mirror.fullscreen")}</span>
            </button>

            <button
              type="button"
              disabled={openingNewTabEmail !== null || Boolean(error && !launch)}
              onClick={() => void handleOpenNewTab(activeEmail)}
              className="btn-accent inline-flex items-center gap-1 px-3 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              <span>
                {openingNewTabEmail !== null ? t("claude.mirror.openingTab") : t("claude.pool.openNewTab")}
              </span>
              <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          </div>
        </div>

        {error ? (
          <div className="panel-surface flex-1 min-h-[360px] flex items-center justify-center p-8 text-center text-[13px] text-[var(--bad)]">
            {error}
          </div>
        ) : launch?.launch_url ? (
          <iframe
            key={`${launch.ticket}-${reloadNonce}`}
            title="Claude.ai Web Mirror"
            src={launch.launch_url}
            className="flex-1 min-h-[420px] lg:min-h-0 w-full rounded-[var(--r-lg)] border border-[var(--border-1)] bg-[var(--surface)]"
          />
        ) : (
          <div className="panel-surface flex-1 min-h-[360px] flex items-center justify-center p-12 text-center text-[13px] text-[var(--text-3)]">
            {t("common.loading")}
          </div>
        )}
      </div>
    </div>
  );
}
