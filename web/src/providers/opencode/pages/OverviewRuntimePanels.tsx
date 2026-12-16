import { useEffect, useMemo, useState } from "react";
import { Check, Copy, RefreshCw, Search, Server } from "lucide-react";
import type { OpenCodeResourceSnapshot, OpenCodeUsagePeriod } from "../types";
import {
  matchesProxyPoolFilter,
  resolveProxyOperationalInfo,
  summarizeProxyPoolCounts,
  type ProxyOperationalInfo,
  type ProxyPoolFilter,
} from "../helpers";
import {
  ProxyExclusionBadge,
  ProxyPoolFilterTabs,
} from "../components/ProxyStatusBadges";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { Pagination } from "../../../components/Pagination";
import { ProxyIntelInlineBadges } from "../../../components/ProxyIntelCells";
import { useToast } from "../../../components/Toast";
import { copyText, formatNumber, formatProxyDisplay, formatTimeOnly } from "../../../lib/format";
import { proxyIntelSearchText, type ProxyIntel } from "../../../lib/proxyIntel";

const PROXY_PAGE_SIZE = 25;

export function OverviewRuntimePanels({
  resources,
  proxySearch,
  onProxySearchChange,
  proxyPage,
  onProxyPageChange,
}: {
  resources?: OpenCodeResourceSnapshot;
  proxySearch: string;
  onProxySearchChange: (next: string) => void;
  proxyPage: number;
  onProxyPageChange: (page: number) => void;
}) {
  const { t, lang, locale } = useI18n();
  const [proxyFilter, setProxyFilter] = useState<ProxyPoolFilter>("all");
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    setNowMs(Date.now());
  }, [resources]);

  useEffect(() => {
    const id = window.setInterval(() => {
      if (!document.hidden) setNowMs(Date.now());
    }, 30_000);
    return () => window.clearInterval(id);
  }, []);

  const proxyRows = useMemo(() => {
    const items: Array<{
      key: string;
      address: string;
      healthy: boolean;
      checking: boolean;
      binding: string;
      isWarp: boolean;
      intel?: ProxyIntel;
      info: ProxyOperationalInfo;
    }> = (resources?.proxies ?? []).map((p) => ({
      key: `p-${p.index}-${p.address}`,
      address: formatProxyDisplay(p.address),
      healthy: p.healthy,
      checking: Boolean(p.checking),
      binding: `Z ${p.zen_keys} · G ${p.go_keys} · A ${p.anonymous ? t("oc.common.on") : t("oc.common.off")}`,
      isWarp: false,
      intel: p.intel,
      info: resolveProxyOperationalInfo({ runtimeStatus: p, nowMs }),
    }));
    const warp = resources?.warp;
    if (warp?.enabled) {
      const warpHealthy = warp.active > 0;
      items.push({
        key: "warp",
        address: `WARP · ${warp.stack}`,
        healthy: warpHealthy,
        checking: false,
        binding: `${warp.active}/${warp.size} · ${(warp.egress ?? []).join(", ") || "—"}`,
        isWarp: true,
        info: resolveProxyOperationalInfo({
          checkState: warpHealthy ? "available" : "unavailable",
          nowMs,
        }),
      });
    }
    return items;
  }, [nowMs, resources?.proxies, resources?.warp, t]);

  const poolCounts = useMemo(
    () => summarizeProxyPoolCounts(proxyRows.map((row) => row.info)),
    [proxyRows],
  );

  const healthyProxyCount = useMemo(
    () => (resources?.proxies ?? []).filter((p) => p.healthy).length,
    [resources?.proxies],
  );
  const totalProxyCount = resources?.proxies?.length ?? 0;
  const proxyBadgeTone: BadgeTone =
    totalProxyCount === 0
      ? "neutral"
      : healthyProxyCount === totalProxyCount
        ? "ok"
        : healthyProxyCount > 0
          ? "warn"
          : "bad";

  const filteredProxies = useMemo(() => {
    const q = proxySearch.trim().toLowerCase();
    return proxyRows.filter((r) => {
      if (!matchesProxyPoolFilter(r.info, proxyFilter)) return false;
      if (q) {
        const haystack = `${r.address} ${proxyIntelSearchText(r.intel)}`.toLowerCase();
        if (!haystack.includes(q)) return false;
      }
      return true;
    });
  }, [proxyFilter, proxyRows, proxySearch]);

  const proxyTotalPages = Math.max(1, Math.ceil(filteredProxies.length / PROXY_PAGE_SIZE));
  const safeProxyPage = Math.min(proxyPage, proxyTotalPages);
  const pagedProxies = useMemo(
    () =>
      filteredProxies.slice(
        (safeProxyPage - 1) * PROXY_PAGE_SIZE,
        safeProxyPage * PROXY_PAGE_SIZE,
      ),
    [filteredProxies, safeProxyPage],
  );

  const keyRows = useMemo(() => {
    const list: Array<{
      key: string;
      id: string;
      tier: string;
      proxyLabel: string;
      bound: boolean;
      failures: number;
      cooling: boolean;
      label: string;
    }> = [];
    if (resources?.anonymous) {
      list.push({
        key: "anonymous",
        id: "anonymous",
        tier: "zen",
        proxyLabel: resources.warp?.enabled ? "WARP" : "pool",
        bound: false,
        failures: 0,
        cooling: false,
        label: t("oc.common.enabled"),
      });
    }
    for (const k of resources?.keys ?? []) {
      const proxyIdxText = k.proxy_index >= 0 ? `#${k.proxy_index}` : "direct";
      list.push({
        key: `${k.tier}-${k.id}-${k.index}`,
        id: k.id,
        tier: k.tier,
        proxyLabel: k.bound ? `${proxyIdxText} (bound)` : proxyIdxText,
        bound: Boolean(k.bound),
        failures: k.failures ?? 0,
        cooling: Boolean(k.cooldown_until),
        label: k.cooldown_until
          ? `${t("oc.common.cooling")} · ${formatTimeOnly(k.cooldown_until, locale)}`
          : t("oc.common.ready"),
      });
    }
    return list;
  }, [locale, resources?.anonymous, resources?.keys, resources?.warp?.enabled, t]);

  const activeKeyCount = useMemo(
    () =>
      (resources?.keys ?? []).filter((k) => !k.cooldown_until).length +
      (resources?.anonymous ? 1 : 0),
    [resources?.anonymous, resources?.keys],
  );

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-2 gap-2.5">
      {/* Left: Proxy Pool & WARP */}
      <div className="panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <Server className="h-3.5 w-3.5 text-[var(--text-3)]" strokeWidth={1.75} />
            <h3 className="text-xs font-semibold text-[var(--text-1)]">
              {t("oc.overview.proxiesTable")}
            </h3>
            <Badge tone={proxyBadgeTone}>
              {t("oc.overview.proxyHealthBadge", healthyProxyCount, totalProxyCount)}
            </Badge>
          </div>
          {proxyRows.length > 0 && (
            <div className="relative w-44 sm:w-52">
              <Search className="pointer-events-none absolute left-2 top-1.5 h-3 w-3 text-[var(--text-3)]" />
              <input
                type="text"
                value={proxySearch}
                onChange={(e) => {
                  onProxySearchChange(e.target.value);
                  onProxyPageChange(1);
                }}
                placeholder={t("oc.overview.searchProxy")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-6 pr-2 py-0.5 text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          )}
        </div>

        {proxyRows.length > 0 && (
          <div className="shrink-0 flex flex-wrap items-center gap-1.5">
            <ProxyPoolFilterTabs
              value={proxyFilter}
              counts={poolCounts}
              onChange={(next) => {
                setProxyFilter(next);
                onProxyPageChange(1);
              }}
            />
          </div>
        )}

        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                <th className="px-2.5 py-1.5 font-medium">{t("oc.overview.col.address")}</th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.overview.col.state")}</th>
                <th className="px-2.5 py-1.5 font-medium text-right">
                  {t("oc.overview.col.binding")}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {pagedProxies.length === 0 ? (
                <tr>
                  <td colSpan={3} className="px-2.5 py-6 text-center text-[var(--text-3)]">
                    {proxyRows.length > 0 ? t("oc.proxy.noMatch") : "—"}
                  </td>
                </tr>
              ) : (
                pagedProxies.map((row) => (
                  <tr key={row.key} className="hover:bg-[var(--surface-2)] transition-colors">
                    <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)] break-all">
                      <div>{row.address}</div>
                      {row.intel && (
                        <div className="mt-0.5">
                          <ProxyIntelInlineBadges intel={row.intel} lang={lang} />
                        </div>
                      )}
                    </td>
                    <td className="px-2.5 py-1.5 whitespace-nowrap">
                      {row.checking ? (
                        <div className="inline-flex flex-wrap items-start gap-1">
                          <Badge tone="accent">
                            <RefreshCw className="h-2.5 w-2.5 animate-spin" strokeWidth={2} />
                            <span>{t("oc.proxy.state.checking")}</span>
                          </Badge>
                          {!row.isWarp && (
                            <ProxyExclusionBadge info={row.info} locale={locale} showDetail />
                          )}
                        </div>
                      ) : row.isWarp || !row.healthy ? (
                        <div className="inline-flex flex-wrap items-start gap-1">
                          <Badge tone={row.healthy ? "ok" : "bad"}>
                            {row.healthy ? t("oc.common.healthy") : t("oc.common.unavailable")}
                          </Badge>
                          {!row.isWarp && (
                            <ProxyExclusionBadge info={row.info} locale={locale} showDetail />
                          )}
                        </div>
                      ) : row.info.exclusionKind || row.info.blocked403 ? (
                        <ProxyExclusionBadge info={row.info} locale={locale} showDetail />
                      ) : (
                        <Badge tone="ok">{t("oc.common.healthy")}</Badge>
                      )}
                    </td>
                    <td className="px-2.5 py-1.5 text-right font-mono text-[11px] text-[var(--text-2)] tabular-nums whitespace-nowrap">
                      {row.binding}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        {filteredProxies.length > PROXY_PAGE_SIZE && (
          <div className="shrink-0">
            <Pagination
              page={safeProxyPage}
              total={filteredProxies.length}
              pageSize={PROXY_PAGE_SIZE}
              onPageChange={onProxyPageChange}
              prevLabel={t("oc.common.prev")}
              nextLabel={t("oc.common.next")}
            />
          </div>
        )}
      </div>

      {/* Right: Upstream Lanes (Keys / Anonymous) */}
      <div className="panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-[var(--text-1)]">
            {t("oc.overview.keysTable")}
          </h3>
          <Badge tone={activeKeyCount > 0 ? "ok" : "warn"}>
            {t("oc.overview.keysActiveBadge", activeKeyCount)}
          </Badge>
        </div>
        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                <th className="px-2.5 py-1.5 font-medium">{t("oc.overview.col.key")}</th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.overview.col.tier")}</th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.overview.col.proxy")}</th>
                <th className="px-2.5 py-1.5 font-medium text-right">
                  {t("oc.overview.col.failures")}
                </th>
                <th className="px-2.5 py-1.5 font-medium text-right">
                  {t("oc.overview.col.cooldown")}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {keyRows.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-2.5 py-6 text-center text-[var(--text-3)]">
                    —
                  </td>
                </tr>
              ) : (
                keyRows.map((row) => (
                  <tr key={row.key} className="hover:bg-[var(--surface-2)] transition-colors">
                    <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{row.id}</td>
                    <td className="px-2.5 py-1.5 text-[var(--text-2)]">{row.tier}</td>
                    <td className="px-2.5 py-1.5 font-mono text-[11px] text-[var(--text-2)] tabular-nums whitespace-nowrap">
                      {row.proxyLabel}
                    </td>
                    <td
                      className={`px-2.5 py-1.5 text-right font-mono tabular-nums ${
                        row.failures > 0 ? "text-[var(--warn)] font-medium" : "text-[var(--text-3)]"
                      }`}
                    >
                      {formatNumber(row.failures)}
                    </td>
                    <td className="px-2.5 py-1.5 text-right whitespace-nowrap">
                      <Badge tone={row.cooling ? "warn" : "ok"}>{row.label}</Badge>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

export function OverviewUsagePanels({
  activeUsage,
  usageRightTab,
  onUsageRightTabChange,
}: {
  activeUsage?: OpenCodeUsagePeriod;
  usageRightTab: "model" | "session";
  onUsageRightTabChange: (next: "model" | "session") => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const tierEntries = useMemo(
    () =>
      Object.entries(activeUsage?.tiers ?? {}).sort(
        (a, b) => (b[1].total_tokens ?? 0) - (a[1].total_tokens ?? 0),
      ),
    [activeUsage?.tiers],
  );
  const maxTierTokens = useMemo(
    () => Math.max(1, ...tierEntries.map(([, v]) => v.total_tokens ?? 0)),
    [tierEntries],
  );

  const modelUsageEntries = useMemo(
    () =>
      Object.entries(activeUsage?.models ?? {})
        .sort((a, b) => (b[1].total_tokens ?? 0) - (a[1].total_tokens ?? 0))
        .slice(0, 50),
    [activeUsage?.models],
  );

  const sessionUsageEntries = useMemo(
    () =>
      Object.entries(activeUsage?.sessions ?? {})
        .sort((a, b) => (b[1].total_tokens ?? 0) - (a[1].total_tokens ?? 0))
        .slice(0, 50),
    [activeUsage?.sessions],
  );

  const serverKeyUsageEntries = useMemo(
    () =>
      Object.entries(activeUsage?.server_keys ?? {})
        .sort((a, b) => (b[1].total_tokens ?? 0) - (a[1].total_tokens ?? 0))
        .slice(0, 50),
    [activeUsage?.server_keys],
  );

  const handleCopySession = async (sessionId: string) => {
    const ok = await copyText(sessionId);
    if (ok) {
      setCopiedKey(sessionId);
      pushToast(t("oc.common.copied"), "ok");
      window.setTimeout(() => setCopiedKey(null), 1500);
    }
  };

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-2 gap-2.5">
      {/* Left: By Tier (natural height) + By Server Key (flex-1) */}
      <div className="flex flex-col min-h-0 gap-2.5">
        <div className="panel-surface shrink-0 flex flex-col gap-2 p-3">
          <h3 className="text-xs font-semibold text-[var(--text-1)]">
            {t("oc.overview.usage.byTier")}
          </h3>
          {tierEntries.length === 0 ? (
            <p className="text-xs text-[var(--text-3)]">{t("oc.overview.usage.emptyTiers")}</p>
          ) : (
            <div className="flex flex-col gap-2">
              {tierEntries.map(([tier, value]) => (
                <div key={tier} className="flex flex-col gap-0.5">
                  <div className="flex items-center justify-between text-xs">
                    <span className="font-medium text-[var(--text-1)]">{tier}</span>
                    <span className="font-mono tabular-nums text-[var(--text-2)]">
                      {formatNumber(value.total_tokens)}
                    </span>
                  </div>
                  <progress
                    className="usage-meter"
                    max={maxTierTokens}
                    value={value.total_tokens ?? 0}
                    aria-label={tier}
                  />
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="panel-surface flex-1 min-h-0 flex flex-col gap-2 p-3">
          <h3 className="shrink-0 text-xs font-semibold text-[var(--text-1)]">
            {t("oc.overview.usage.byServerKey")}
          </h3>
          <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
            <table className="w-full border-collapse text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 text-left font-medium">
                    {t("oc.overview.col.serverKey")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.requests")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.total")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {serverKeyUsageEntries.length === 0 ? (
                  <tr>
                    <td colSpan={3} className="px-2.5 py-5 text-center text-[var(--text-3)]">
                      {t("oc.overview.usage.emptyKeys")}
                    </td>
                  </tr>
                ) : (
                  serverKeyUsageEntries.map(([keyId, val]) => (
                    <tr key={keyId} className="hover:bg-[var(--surface-2)] transition-colors">
                      <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{keyId}</td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.requests)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-1)]">
                        {formatNumber(val.total_tokens)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      {/* Right: Switchable By Model / By Session filling full remaining height */}
      <div className="panel-surface flex flex-col min-h-0 gap-2 p-3">
        <div className="shrink-0 flex items-center justify-between gap-2">
          <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
            <button
              type="button"
              onClick={() => onUsageRightTabChange("model")}
              className={`rounded-[var(--r-sm)] px-2.5 py-0.5 text-xs font-medium transition-colors ${
                usageRightTab === "model"
                  ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t("oc.overview.usage.byModel")}
            </button>
            <button
              type="button"
              onClick={() => onUsageRightTabChange("session")}
              className={`rounded-[var(--r-sm)] px-2.5 py-0.5 text-xs font-medium transition-colors ${
                usageRightTab === "session"
                  ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t("oc.overview.usage.bySession")}
            </button>
          </div>
          <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
            {usageRightTab === "model" ? modelUsageEntries.length : sessionUsageEntries.length}
          </span>
        </div>

        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          {usageRightTab === "model" ? (
            <table className="w-full border-collapse text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 text-left font-medium">
                    {t("oc.overview.bd.model")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.input")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.output")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.cached")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.reasoning")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.total")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {modelUsageEntries.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-2.5 py-6 text-center text-[var(--text-3)]">
                      {t("oc.overview.usage.emptyModels")}
                    </td>
                  </tr>
                ) : (
                  modelUsageEntries.map(([model, val]) => (
                    <tr key={model} className="hover:bg-[var(--surface-2)] transition-colors">
                      <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">{model}</td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.input_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.output_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.cached_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.reasoning_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums font-medium text-[var(--text-1)]">
                        {formatNumber(val.total_tokens)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          ) : (
            <table className="w-full border-collapse text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2.5 py-1.5 text-left font-medium">
                    {t("oc.overview.col.session")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.input")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.output")}
                  </th>
                  <th className="px-2.5 py-1.5 text-right font-medium">
                    {t("oc.overview.col.total")}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {sessionUsageEntries.length === 0 ? (
                  <tr>
                    <td colSpan={4} className="px-2.5 py-6 text-center text-[var(--text-3)]">
                      {t("oc.overview.usage.emptySessions")}
                    </td>
                  </tr>
                ) : (
                  sessionUsageEntries.map(([sessionId, val]) => (
                    <tr key={sessionId} className="hover:bg-[var(--surface-2)] transition-colors">
                      <td className="px-2.5 py-1.5">
                        <button
                          type="button"
                          onClick={() => void handleCopySession(sessionId)}
                          className="inline-flex items-center gap-1.5 font-mono text-[var(--text-1)] hover:text-[var(--accent-text)]"
                          title={sessionId}
                        >
                          <span className="truncate max-w-[200px]">{sessionId}</span>
                          {copiedKey === sessionId ? (
                            <Check className="h-3 w-3 text-[var(--ok)] shrink-0" />
                          ) : (
                            <Copy className="h-3 w-3 text-[var(--text-3)] shrink-0" />
                          )}
                        </button>
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.input_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {formatNumber(val.output_tokens)}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums font-medium text-[var(--text-1)]">
                        {formatNumber(val.total_tokens)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </div>
  );
}
