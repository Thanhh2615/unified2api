import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Copy, Radio, RefreshCw, Search } from "lucide-react";
import { opencodeApi } from "../api";
import type { OpenCodeAvailabilityItem, OpenCodeQuotasResponse } from "../types";
import { localizeAvailabilityChannel, localizeAvailabilityReason } from "../helpers";
import { OAuthPanel } from "../components/OAuthPanel";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { copyText, formatDateTime, isZeroGoTime } from "../../../lib/format";

const PROTOCOL_LABELS: Record<string, string> = {
  chat: "Chat Completions",
  responses: "Responses",
  anthropic: "Messages",
};

const WINDOW_KEYS = ["rolling", "weekly", "monthly"] as const;

export function OpenCodeQuotasPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [tab, setTab] = useState<"go" | "free">("go");

  // Go Quotas state
  const [quotas, setQuotas] = useState<OpenCodeQuotasResponse | null>(null);
  const [selectedAccountId, setSelectedAccountId] = useState("");
  const [quotasLoading, setQuotasLoading] = useState(false);
  const [quotasError, setQuotasError] = useState("");
  const [modelSearch, setModelSearch] = useState("");
  const [copiedModel, setCopiedModel] = useState<string | null>(null);

  // Free Availability state
  const [availability, setAvailability] = useState<OpenCodeAvailabilityItem[]>([]);
  const [availLoaded, setAvailLoaded] = useState(false);
  const [freeSearch, setFreeSearch] = useState("");
  const [availLoading, setAvailLoading] = useState(false);
  const [availError, setAvailError] = useState("");
  const [probing, setProbing] = useState(false);
  const [rowBusy, setRowBusy] = useState<Record<string, boolean>>({});

  const probeTimeoutRef = useRef<number | null>(null);

  const loadQuotas = useCallback(async () => {
    setQuotasLoading(true);
    setQuotasError("");
    try {
      const value = await opencodeApi.getQuotas();
      setQuotas(value);
      setSelectedAccountId((prev) => {
        if (prev && (value.accounts ?? []).some((a) => a.id === prev)) return prev;
        return value.accounts?.[0]?.id ?? "";
      });
    } catch (err) {
      setQuotasError(err instanceof Error ? err.message : String(err));
    } finally {
      setQuotasLoading(false);
    }
  }, []);

  const loadAvailability = useCallback(async () => {
    setAvailLoading(true);
    setAvailError("");
    try {
      const res = await opencodeApi.getAvailability();
      setAvailability(res.models ?? []);
      setAvailLoaded(true);
    } catch (err) {
      setAvailError(err instanceof Error ? err.message : String(err));
    } finally {
      setAvailLoading(false);
    }
  }, []);

  // Poll Go quotas every 60s when Go tab is active and page visible
  useEffect(() => {
    if (tab === "go") {
      void loadQuotas();
      const timer = window.setInterval(() => {
        if (!document.hidden) void loadQuotas();
      }, 60000);
      return () => window.clearInterval(timer);
    }
    void loadAvailability();
    return undefined;
  }, [tab, loadQuotas, loadAvailability]);

  // Cleanup delayed probe timer on unmount
  useEffect(() => {
    return () => {
      if (probeTimeoutRef.current !== null) {
        window.clearTimeout(probeTimeoutRef.current);
        probeTimeoutRef.current = null;
      }
    };
  }, []);

  const activeAccount = useMemo(
    () => (quotas?.accounts ?? []).find((a) => a.id === selectedAccountId) ?? quotas?.accounts?.[0],
    [quotas?.accounts, selectedAccountId],
  );
  const isStale = activeAccount?.status === "stale";

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    const all = quotas?.models ?? [];
    if (!q) return all;
    return all.filter((m) => m.id.toLowerCase().includes(q));
  }, [quotas?.models, modelSearch]);

  const filteredAvailability = useMemo(() => {
    const q = freeSearch.trim().toLowerCase();
    if (!q) return availability;
    return availability.filter((item) => {
      const haystack = `${item.model} ${item.channel ?? ""} ${item.reason ?? ""} ${item.auto_effort?.effort ?? ""} ${item.auto_effort?.protocol ?? ""}`.toLowerCase();
      return haystack.includes(q);
    });
  }, [availability, freeSearch]);

  const handleCopyModel = async (id: string) => {
    const ok = await copyText(id);
    if (ok) {
      setCopiedModel(id);
      pushToast(t("oc.common.copied"), "ok");
      window.setTimeout(() => setCopiedModel(null), 1500);
    }
  };

  const handleProbeNow = async () => {
    setProbing(true);
    try {
      const res = await opencodeApi.probeModels();
      setAvailability(res.models ?? []);
      setAvailLoaded(true);
      pushToast(t("oc.quotas.probeScheduled"), "info");
      if (probeTimeoutRef.current !== null) {
        window.clearTimeout(probeTimeoutRef.current);
      }
      probeTimeoutRef.current = window.setTimeout(() => {
        probeTimeoutRef.current = null;
        void loadAvailability();
      }, 20000);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setProbing(false);
    }
  };

  const handleRowAction = async (
    model: string,
    fn: () => Promise<{ models: OpenCodeAvailabilityItem[] }>,
  ) => {
    setRowBusy((prev) => ({ ...prev, [model]: true }));
    try {
      const res = await fn();
      setAvailability(res.models ?? []);
      setAvailLoaded(true);
      pushToast(t("oc.quotas.actionSuccess", model), "ok");
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setAvailError(msg);
      pushToast(msg, "bad");
    } finally {
      setRowBusy((prev) => ({ ...prev, [model]: false }));
    }
  };

  const formatProbeDate = (iso: string | undefined) => {
    if (!iso || isZeroGoTime(iso)) return t("oc.quotas.pendingProbe");
    return formatDateTime(iso, locale);
  };

  const catalogUpdatedText =
    quotas?.catalog?.updated_at && !isZeroGoTime(quotas.catalog.updated_at)
      ? formatDateTime(quotas.catalog.updated_at, locale)
      : t("oc.common.notReady");

  const statusLine = quotasError
    ? t("oc.quotas.queryFailed", quotasError)
    : !activeAccount
      ? t("oc.quotas.addKeyFirst")
      : activeAccount.error
        ? isStale
          ? t("oc.quotas.staleError", activeAccount.error)
          : t("oc.quotas.error", activeAccount.error)
        : t("oc.quotas.connected");

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      <h1 className="shrink-0 text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
        {t("oc.quotas.title")}
      </h1>
      {/* Sub-tabs & Actions */}
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
          {(["go", "free"] as const).map((key) => (
            <button
              key={key}
              type="button"
              onClick={() => setTab(key)}
              aria-pressed={tab === key}
              className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                tab === key
                  ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t(`oc.quotas.tab.${key}`)}
            </button>
          ))}
        </div>

        {tab === "go" ? (
          <div className="flex flex-wrap items-center gap-1.5">
            <select
              aria-label={t("oc.quotas.selectAccount")}
              value={selectedAccountId}
              onChange={(e) => setSelectedAccountId(e.target.value)}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              {(quotas?.accounts?.length ?? 0) === 0 ? (
                <option value="">{t("oc.quotas.noKey")}</option>
              ) : (
                (quotas?.accounts ?? []).map((acc) => (
                  <option key={acc.id} value={acc.id}>
                    {quotas?.source === "" ? acc.display : `Go Key ${acc.display}`}
                  </option>
                ))
              )}
            </select>
            <button
              type="button"
              disabled={quotasLoading}
              onClick={() => void loadQuotas()}
              className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${quotasLoading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{quotasLoading ? t("oc.common.loading") : t("oc.common.refresh")}</span>
            </button>
          </div>
        ) : (
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              disabled={probing}
              onClick={() => void handleProbeNow()}
              className="btn-primary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
            >
              <Radio className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("oc.quotas.probeNow")}</span>
            </button>
            <button
              type="button"
              disabled={availLoading}
              onClick={() => void loadAvailability()}
              className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${availLoading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{t("oc.common.refresh")}</span>
            </button>
          </div>
        )}
      </div>

      {tab === "go" ? (
        /* Go Quotas 2-Column Full-Viewport Workbench */
        <div className="flex-1 min-h-0 overflow-y-auto xl:overflow-hidden grid grid-cols-1 xl:grid-cols-[380px_1fr] 2xl:grid-cols-[396px_1fr] gap-2.5">
          {/* Left Rail: Status + Note + 3 Quota Windows + Compact OAuth Stack */}
          <div className="flex flex-col gap-2.5 min-h-0 xl:overflow-y-auto pr-0.5">
            {/* Status notice & backend quotas.note */}
            <div className="panel-subtle shrink-0 flex flex-col gap-1 px-3 py-2 text-xs">
              <div
                className={
                  quotasError || activeAccount?.error
                    ? "text-[var(--warn)] font-medium"
                    : "text-[var(--text-2)]"
                }
              >
                {statusLine}
              </div>
              {activeAccount?.fetched_at && !isZeroGoTime(activeAccount.fetched_at) && (
                <div className="text-[11px] text-[var(--text-3)] tabular-nums">
                  {t(
                    isStale ? "oc.quotas.lastSuccess" : "oc.quotas.updated",
                    formatDateTime(activeAccount.fetched_at, locale),
                  )}
                </div>
              )}
              {quotas?.note && (
                <p className="border-t border-[var(--border-1)] pt-1 text-[11px] text-[var(--text-2)]">
                  <span className="font-medium text-[var(--text-1)]">{t("oc.quotas.note")}:</span>{" "}
                  {quotas.note}
                </p>
              )}
            </div>

            {/* 3 Quota Window Cards */}
            <div className="shrink-0 flex flex-col gap-2">
              {WINDOW_KEYS.map((winKey) => {
                const win = activeAccount?.windows?.[winKey];
                const remaining = win?.remaining_percent ?? 0;
                const used = win?.used_percent ?? Math.max(0, 100 - remaining);
                const isRateLimited = win?.status === "rate-limited";
                const tone = !win
                  ? undefined
                  : isRateLimited || remaining < 20
                    ? "bad"
                    : remaining < 45
                      ? "warn"
                      : "ok";
                return (
                  <div key={winKey} className="panel-surface flex flex-col gap-1.5 p-2.5">
                    <div className="flex items-center justify-between gap-2">
                      <h3 className="text-xs font-semibold text-[var(--text-1)]">
                        {t(`oc.quotas.window.${winKey}`)}
                      </h3>
                      <div className="flex items-center gap-1.5">
                        {win ? (
                          <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                            {t("oc.quotas.used")}: {used}%
                          </span>
                        ) : (
                          <StatusTag tone="neutral">{t("oc.common.unknown")}</StatusTag>
                        )}
                        {isRateLimited && (
                          <StatusTag tone="bad">{t("oc.quotas.rateLimited")}</StatusTag>
                        )}
                      </div>
                    </div>

                    <div className="flex items-baseline justify-between gap-2">
                      <span
                        className={`text-lg font-mono tabular-nums leading-tight ${
                          !win
                            ? "font-medium text-[var(--text-3)]"
                            : tone === "bad"
                              ? "font-semibold text-[var(--bad)]"
                              : tone === "warn"
                                ? "font-semibold text-[var(--warn)]"
                                : "font-semibold text-[var(--text-1)]"
                        }`}
                      >
                        {win ? `≈ ${remaining}%` : "—"}
                      </span>
                      <span className="text-[11px] text-[var(--text-3)] tabular-nums truncate">
                        {win
                          ? isStale
                            ? t("oc.quotas.remainingHistory")
                            : t("oc.quotas.remaining")
                          : t("oc.quotas.waiting")}
                      </span>
                    </div>

                    <SegmentedMeter
                      value={win ? remaining : 0}
                      max={100}
                      segments={10}
                      tone={tone ?? "pending"}
                      size="sm"
                      ariaLabel={t(`oc.quotas.window.${winKey}`)}
                    />

                    {win && (
                      <div className="text-[11px] text-[var(--text-3)] tabular-nums">
                        {t("oc.quotas.resetsAt", formatDateTime(win.resets_at, locale))}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>

            {/* Compact OAuth Status & Actions */}
            <div className="shrink-0 flex flex-col gap-1.5">
              <h3 className="text-xs font-semibold text-[var(--text-1)]">
                {t("oc.quotas.oauthSummary")}
              </h3>
              <OAuthPanel
                active={tab === "go"}
                layout="stack"
                compact
                onConnectionChanged={loadQuotas}
              />
            </div>
          </div>

          {/* Go catalog */}
          <div className="panel-surface self-start min-w-0 flex flex-col min-h-0 p-3 gap-2">
            <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("oc.quotas.catalogTitle")}{" "}
                  {quotas && <span className="font-mono text-xs font-normal text-[var(--text-2)] tabular-nums">
                    ({filteredModels.length} / {quotas.models?.length ?? 0})
                  </span>}
                </h2>
                <p className="text-[11px] text-[var(--text-3)] tabular-nums">
                  {quotas?.catalog?.stale ? t("oc.quotas.catalogStale") : ""}
                  {t("oc.quotas.catalogUpdated", catalogUpdatedText)}
                </p>
              </div>
              <div className="relative w-full sm:w-56">
                <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
                <input
                  type="text"
                  value={modelSearch}
                  onChange={(e) => setModelSearch(e.target.value)}
                  aria-label={t("oc.quotas.catalogSearch")}
                  placeholder={t("oc.quotas.catalogSearch")}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </div>
            </div>

            <div className="max-h-[55vh] overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                  <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                    <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.model")}</th>
                    <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.protocol")}</th>
                    {WINDOW_KEYS.map((w) => (
                      <th key={w} className="px-2.5 py-1.5 text-right font-medium whitespace-nowrap">
                        {t(`oc.quotas.window.${w}`)}
                      </th>
                    ))}
                    <th className="px-2.5 py-1.5 text-right font-medium">
                      {t("oc.quotas.col.actions")}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-1)]">
                  {filteredModels.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="px-2.5 py-4 text-center text-[var(--text-2)]">
                        {quotasLoading
                          ? t("oc.common.loading")
                          : quotasError
                            ? t("status.error")
                            : (quotas?.models?.length ?? 0) > 0
                              ? t("oc.quotas.noMatch")
                              : t("oc.quotas.catalogPending")}
                      </td>
                    </tr>
                  ) : (
                    filteredModels.map((m) => (
                      <tr key={m.id} className="hover:bg-[var(--surface-2)] transition-colors">
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{m.id}</td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)] whitespace-nowrap">
                          {PROTOCOL_LABELS[m.protocol] ?? m.protocol}
                        </td>
                        {WINDOW_KEYS.map((w) => {
                          const win = activeAccount?.windows?.[w];
                          return (
                            <td
                              key={w}
                              className={`px-2.5 py-1.5 text-right font-mono tabular-nums whitespace-nowrap ${
                                win ? "text-[var(--text-2)]" : "text-[var(--text-3)]"
                              }`}
                            >
                              {win
                                ? `≈ ${win.remaining_percent}%${isStale ? t("oc.quotas.historySuffix") : ""}`
                                : "—"}
                            </td>
                          );
                        })}
                        <td className="px-2.5 py-1.5 text-right whitespace-nowrap">
                          <button
                            type="button"
                            onClick={() => void handleCopyModel(m.id)}
                            className="btn-secondary inline-flex items-center gap-1 px-2 py-0.5 text-[11px]"
                          >
                            {copiedModel === m.id ? (
                              <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                            ) : (
                              <Copy className="h-3 w-3" strokeWidth={1.75} />
                            )}
                            <span>
                              {copiedModel === m.id
                                ? t("oc.common.copied")
                                : t("oc.quotas.copyName")}
                            </span>
                          </button>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      ) : (
        /* Free Model Availability Tab (Full-Viewport 8-col Table + Search) */
        <div className="panel-surface flex-1 min-h-0 flex flex-col gap-2 p-3">
          {availError && (
            <div
              role="alert"
              className="shrink-0 rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]"
            >
              {availError}
            </div>
          )}

          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("oc.quotas.tab.free")}{" "}
              {availLoaded && <span className="font-mono text-xs font-normal text-[var(--text-2)] tabular-nums">
                ({filteredAvailability.length} / {availability.length})
              </span>}
            </h2>
            <div className="relative w-full sm:w-64">
              <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
              <input
                type="text"
                value={freeSearch}
                onChange={(e) => setFreeSearch(e.target.value)}
                aria-label={t("oc.quotas.searchFree")}
                placeholder={t("oc.quotas.searchFree")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>

          <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.model")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.status")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.reason")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.mode")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.autoEffort")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.lastProbe")}</th>
                  <th className="px-2.5 py-1.5 font-medium">{t("oc.quotas.col.nextCheck")}</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.quotas.col.actions")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {filteredAvailability.length === 0 ? (
                  <tr>
                    <td colSpan={8} className="px-2.5 py-8 text-center text-[var(--text-3)]">
                      {availLoading && !availLoaded
                        ? t("oc.common.loading")
                        : availError && !availLoaded
                          ? t("status.error")
                          : availability.length > 0
                            ? t("oc.quotas.noMatch")
                            : t("oc.quotas.noneEligible")}
                    </td>
                  </tr>
                ) : (
                  filteredAvailability.map((item) => {
                    const isBusy = Boolean(rowBusy[item.model]);
                    const channelText = localizeAvailabilityChannel(item.channel, t);
                    const reasonText = localizeAvailabilityReason(item.reason, t);
                    const detailText =
                      [channelText, reasonText].filter(Boolean).join(" / ") ||
                      t("oc.quotas.pendingProbe");
                    const effortProto = item.auto_effort?.protocol
                      ? PROTOCOL_LABELS[item.auto_effort.protocol] ?? item.auto_effort.protocol
                      : "";
                    const effortText = item.auto_effort?.effort
                      ? `${item.auto_effort.effort}${effortProto ? ` · ${effortProto}` : ""} (${formatProbeDate(item.effort_checked_at)})`
                      : t("oc.quotas.unverified");

                    return (
                      <tr key={item.model} className="hover:bg-[var(--surface-2)] transition-colors">
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{item.model}</td>
                        <td className="px-2.5 py-1.5 whitespace-nowrap">
                          <Badge tone={item.disabled ? "warn" : "ok"}>
                            {item.disabled ? t("oc.common.disabled") : t("oc.common.enabled")}
                          </Badge>
                        </td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)]">{detailText}</td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)] whitespace-nowrap">
                          {item.manual ? t("oc.quotas.mode.manual") : t("oc.quotas.mode.auto")}
                        </td>
                        <td className="px-2.5 py-1.5 text-[var(--text-2)] tabular-nums">
                          {effortText}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-2)] tabular-nums whitespace-nowrap">
                          {formatProbeDate(item.checked_at)}
                        </td>
                        <td className="px-2.5 py-1.5 font-mono text-[var(--text-2)] tabular-nums whitespace-nowrap">
                          {item.manual
                            ? t("oc.quotas.manualControl")
                            : formatProbeDate(item.next_check)}
                        </td>
                        <td className="px-2.5 py-1.5 text-right whitespace-nowrap">
                          <div className="inline-flex items-center gap-1">
                            <button
                              type="button"
                              disabled={isBusy || !item.disabled}
                              onClick={() =>
                                void handleRowAction(item.model, () =>
                                  opencodeApi.restoreModel(item.model),
                                )
                              }
                              className="btn-secondary px-2 py-0.5 text-[11px] disabled:opacity-40"
                            >
                              {t("oc.quotas.restore")}
                            </button>
                            <button
                              type="button"
                              disabled={isBusy}
                              onClick={() =>
                                void handleRowAction(item.model, () =>
                                  opencodeApi.setManualModel(item.model, !item.manual),
                                )
                              }
                              className="btn-secondary px-2 py-0.5 text-[11px] disabled:opacity-40"
                            >
                              {item.manual ? t("oc.quotas.manualOff") : t("oc.quotas.manualOn")}
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
