import { useCallback, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Boxes,
  Check,
  Copy,
  KeyRound,
  RefreshCw,
  Server,
} from "lucide-react";
import { resolveGatewayOrigin } from "../../lib/api";
import {
  copyText,
  formatBytes,
  formatNumber,
  formatUptime,
  formatVersionBadge,
} from "../../lib/format";
import { isFreeMirrorProviderId } from "../../lib/routing";
import { useI18n } from "../../i18n";
import { MetricCard } from "../../components/MetricCard";
import { Badge, statusTone } from "../../components/Badge";
import { StatusBar } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import { findProviderModule } from "../../providers/registry";
import { normalizeFreeProviderTab } from "../../providers/_shared/freekit/helpers";
import type { HubOverviewResponse, ProviderSummary } from "../../types/hub";
import { deriveHubAttentionItems, type HubAttentionItem } from "./overviewHelpers";

function readNumberField(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function readBoolField(summary: Record<string, unknown> | undefined, key: string): boolean {
  return Boolean(summary && summary[key] === true);
}

function readProviderPoolRatio(p: ProviderSummary): { active: number; total: number } {
  const s = p.summary;
  const active =
    readNumberField(s, "accounts_healthy") ??
    readNumberField(s, "accounts_active") ??
    readNumberField(s, "keys_active") ??
    readNumberField(s, "keys_enabled") ??
    readNumberField(s, "proxies_healthy") ??
    (p.status === "ok" ? 1 : 0);
  const total =
    readNumberField(s, "accounts_total") ??
    readNumberField(s, "keys_total") ??
    readNumberField(s, "proxies_total") ??
    (p.enabled ? 1 : 0);
  return { active: Math.max(0, active), total: Math.max(active, total) };
}

function FallbackProviderCard({
  provider,
  onOpen,
}: {
  provider: ProviderSummary;
  onOpen?: () => void;
}) {
  const { t } = useI18n();
  const proxiesHealthy = readNumberField(provider.summary, "proxies_healthy");
  const proxiesTotal = readNumberField(provider.summary, "proxies_total");
  const accountsActive = readNumberField(provider.summary, "accounts_active");
  const accountsTotal = readNumberField(provider.summary, "accounts_total");
  const keysActive = readNumberField(provider.summary, "keys_active");
  const keysTotal = readNumberField(provider.summary, "keys_total");
  const anonOn = readBoolField(provider.summary, "anonymous");
  const mirrorOn = readBoolField(provider.summary, "mirror_enabled") || Boolean(provider.mirror_enabled);
  const tone = statusTone(provider.status);

  return (
    <div className="panel-surface p-3 flex flex-col justify-between gap-2.5">
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <StatusBar
            tone={tone === "ok" || tone === "warn" || tone === "bad" ? tone : "neutral"}
            size="md"
          />
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <h3 className="text-[13px] font-semibold text-[var(--text-1)] truncate">{provider.name}</h3>
              <span className="font-mono text-[10.5px] text-[var(--text-3)]">/{provider.id}/v1</span>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-[var(--text-2)] tabular-nums">
              <span>
                {t("common.model")}: <strong className="text-[var(--text-1)]">{provider.models_count}</strong>
              </span>
              <span>
                {t("hub.overview.maxBody")}:{" "}
                <strong className="text-[var(--text-1)]">{formatBytes(provider.max_body_bytes)}</strong>
              </span>
              {proxiesHealthy !== null && proxiesTotal !== null && (
                <span>{t("hub.overview.proxiesSummary", proxiesHealthy, proxiesTotal)}</span>
              )}
              {accountsActive !== null && accountsTotal !== null && (
                <span>{t("hub.overview.accountsSummary", accountsActive, accountsTotal)}</span>
              )}
              {keysActive !== null && keysTotal !== null && (
                <span>
                  {t("hub.overview.metricKeys")}: <strong className="text-[var(--text-1)]">{keysActive}/{keysTotal}</strong>
                </span>
              )}
              {anonOn && <Badge tone="ok">{t("hub.overview.anonymousOn")}</Badge>}
              {provider.has_mirror && mirrorOn && (
                <Badge tone="ink">
                  {t("hub.overview.mirrorOn")} {provider.mirror_listen ? `(${provider.mirror_listen})` : ""}
                </Badge>
              )}
            </div>
          </div>
        </div>
        <Badge tone={tone} className="font-mono">
          {t(`status.${provider.status}`)}
        </Badge>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-1)] pt-2">
        <div className="flex flex-wrap items-center gap-1 min-w-0">
          {(provider.capabilities ?? []).slice(0, 3).map((cap) => (
            <span
              key={cap}
              className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-2)]"
            >
              {cap}
            </span>
          ))}
        </div>
        {onOpen && (
          <button
            type="button"
            onClick={onOpen}
            className="inline-flex items-center gap-1 text-xs font-medium text-[var(--text-1)] hover:underline shrink-0"
          >
            <span>{t("hub.overview.openProvider")}</span>
            <ArrowRight className="h-3.5 w-3.5" strokeWidth={1.75} />
          </button>
        )}
      </div>
    </div>
  );
}

export function HubOverviewPage({
  onNavigate,
  data,
  loading,
  error,
  onRefresh,
}: {
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  data: HubOverviewResponse | null;
  loading: boolean;
  error: string;
  onRefresh: () => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [copiedKey, setCopiedKey] = useState("");

  const activeTunnelUrl = data?.listeners.active_tunnel_url?.trim() ?? "";
  const publicGatewayUrl = data?.listeners.public_gateway_url?.trim() ?? "";
  const isPublicOrigin = activeTunnelUrl !== "" || publicGatewayUrl !== "";
  const gatewayOrigin = resolveGatewayOrigin(
    data?.listeners.gateway_listen ?? ":8080",
    publicGatewayUrl,
    activeTunnelUrl,
  );

  const quickEndpoints = useMemo(
    () => [
      { id: "v1", label: "Unified /v1", value: `${gatewayOrigin}/v1` },
      { id: "anthropic", label: "Anthropic", value: gatewayOrigin },
      { id: "healthz", label: "/healthz", value: `${gatewayOrigin}/healthz` },
    ],
    [gatewayOrigin],
  );

  const handleCopy = useCallback(
    async (key: string, text: string) => {
      const ok = await copyText(text);
      if (ok) {
        setCopiedKey(key);
        pushToast(t("common.copied"), "ok");
        window.setTimeout(() => setCopiedKey((prev) => (prev === key ? "" : prev)), 1500);
      } else {
        pushToast(t("common.copyFailed"), "bad");
      }
    },
    [pushToast, t],
  );

  const rollup = useMemo(() => {
    const providers = data?.providers ?? [];
    let healthySlots = 0;
    let totalSlots = 0;
    let healthyProviders = 0;
    let enabledProviders = 0;
    let mirrorsTotal = 0;
    let mirrorsActive = 0;
    for (const p of providers) {
      if (p.status === "ok") healthyProviders += 1;
      if (p.enabled) enabledProviders += 1;
      if (p.has_mirror) {
        mirrorsTotal += 1;
        if (readBoolField(p.summary, "mirror_enabled") || Boolean(p.mirror_enabled)) {
          mirrorsActive += 1;
        }
      }
      const ratio = readProviderPoolRatio(p);
      healthySlots += ratio.active;
      totalSlots += ratio.total;
    }
    const pct = totalSlots > 0 ? Math.round((healthySlots / totalSlots) * 100) : 0;
    return {
      healthySlots,
      totalSlots,
      healthyProviders,
      enabledProviders,
      providersCount: providers.length,
      mirrorsTotal,
      mirrorsActive,
      pct,
    };
  }, [data?.providers]);

  const handleProviderNavigate = useCallback(
    (providerId: string, rawTab: string) => {
      if (isFreeMirrorProviderId(providerId)) {
        const mapped = normalizeFreeProviderTab(
          providerId,
          rawTab === "chat" ? "mirror" : rawTab,
        );
        onNavigate(
          "free",
          mapped.tab,
          mapped.tab === "overview" ? undefined : { provider: providerId },
        );
        return;
      }
      onNavigate(providerId, rawTab);
    },
    [onNavigate],
  );

  const keysEnabled = data?.api_keys.enabled ?? 0;
  const keysTotal = data?.api_keys.total ?? 0;
  const keysPct = keysTotal > 0 ? Math.round((keysEnabled / keysTotal) * 100) : 0;

  const attentionItems = useMemo(
    () => (data ? deriveHubAttentionItems(data.providers) : []),
    [data],
  );
  const visibleAttention = attentionItems.slice(0, 3);
  const hiddenAttentionCount = Math.max(0, attentionItems.length - visibleAttention.length);
  const disabledProvidersCount = Math.max(0, rollup.providersCount - rollup.enabledProviders);

  const formatAttentionReason = (item: HubAttentionItem): string => {
    if (item.count !== undefined) {
      return t(`hub.overview.attention.${item.reasonKey}`, formatNumber(item.count, locale));
    }
    return t(`hub.overview.attention.${item.reasonKey}`);
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2 overflow-y-auto lg:overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2.5">
        <div className="min-w-0">
          <h1 className="text-[20px] tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            <span className="font-normal">Hub </span>
            <span className="font-semibold">{t("nav.hub.overview")}</span>
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)] truncate">
            {t("app.tagline")}
            {data ? ` · ${formatUptime(data.uptime_seconds)} · ${formatVersionBadge(data.version)}` : ""}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className="hidden md:flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-1">
            <span className="px-1.5 text-[11px] font-medium text-[var(--text-3)]">
              {t("hub.overview.quickEndpoints")}
            </span>
            {isPublicOrigin && (
              <Badge tone="ok" className="text-[10px] py-0 font-mono">
                <span title={gatewayOrigin}>
                  {activeTunnelUrl !== "" ? t("hub.publish.tunnelBadge") : t("hub.publish.publicBadge")}
                </span>
              </Badge>
            )}
            {quickEndpoints.map((ep) => (
              <button
                key={ep.id}
                type="button"
                onClick={() => void handleCopy(`ep-${ep.id}`, ep.value)}
                title={ep.value}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-1)] hover:border-[var(--border-2)] transition-colors"
              >
                <span>{ep.label}</span>
                {copiedKey === `ep-${ep.id}` ? (
                  <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                ) : (
                  <Copy className="h-3 w-3 opacity-65" strokeWidth={1.75} />
                )}
              </button>
            ))}
          </div>

          <button
            type="button"
            onClick={onRefresh}
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          {error}
        </div>
      )}

      {/* Even 4-column operational telemetry strip */}
      <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-2.5">
        <MetricCard
          compact
          tint="slate"
          label={t("hub.overview.health")}
          value={data ? formatNumber(rollup.healthySlots, locale) : "—"}
          sub={
            data
              ? `/ ${formatNumber(rollup.totalSlots, locale)} · ${rollup.healthyProviders}/${rollup.providersCount} ${t("common.provider").toLowerCase()}`
              : undefined
          }
          callout={data ? `${rollup.pct}% ${t(`status.${data.status}`)}` : undefined}
          icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.healthySlots,
                  max: Math.max(1, rollup.totalSlots),
                  segments: 10,
                  tone: data.status === "ok" ? "primary" : "warn",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="sage"
          label={t("hub.overview.keys")}
          value={data ? formatNumber(keysEnabled, locale) : "—"}
          sub={
            data
              ? `/ ${formatNumber(keysTotal, locale)} · ${formatNumber(data.api_keys.total_requests, locale)} ${t("hub.overview.totalRequests").toLowerCase()}`
              : undefined
          }
          callout={data ? `${keysPct}%` : undefined}
          icon={<KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: keysEnabled,
                  max: Math.max(1, keysTotal),
                  segments: 10,
                  tone: "secondary",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="default"
          label={t("hub.overview.models")}
          value={data ? formatNumber(data.models_total, locale) : "—"}
          sub={
            data
              ? t("hub.overview.enabledProviders", rollup.enabledProviders, rollup.providersCount)
              : undefined
          }
          callout={t("nav.hub.playground")}
          onCalloutClick={() => onNavigate("hub", "playground")}
          icon={<Boxes className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.enabledProviders,
                  max: Math.max(1, rollup.providersCount),
                  segments: 8,
                  tone: "primary",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="default"
          label={t("hub.overview.runtime")}
          value={data ? formatUptime(data.uptime_seconds) : "—"}
          sub={
            data
              ? `${data.listeners.gateway_listen} · ${t("hub.overview.mirrorsActive", rollup.mirrorsActive, rollup.mirrorsTotal)}`
              : undefined
          }
          callout={data ? `${rollup.mirrorsActive}/${rollup.mirrorsTotal} MIR` : undefined}
          onCalloutClick={() => onNavigate("free", "mirror")}
          icon={<Server className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.mirrorsActive,
                  max: Math.max(1, rollup.mirrorsTotal),
                  segments: Math.max(2, rollup.mirrorsTotal),
                  tone: rollup.mirrorsActive > 0 ? "ok" : "pending",
                }
              : undefined
          }
        />
      </div>

      {/* Balanced 4x2 provider telemetry grid sized cleanly without stretching cards */}
      <section className="flex-1 min-h-0 grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-2 items-stretch content-start lg:overflow-y-auto pr-0.5">
        {(data?.providers ?? []).map((p) => {
          const mod = findProviderModule(p.id);
          if (mod?.OverviewCard) {
            const CustomCard = mod.OverviewCard;
            return (
              <CustomCard
                key={p.id}
                status={p}
                onNavigate={(tab) => handleProviderNavigate(p.id, tab)}
              />
            );
          }
          return (
            <FallbackProviderCard
              key={p.id}
              provider={p}
              onOpen={mod ? () => handleProviderNavigate(p.id, mod.defaultTab) : undefined}
            />
          );
        })}
      </section>

      {/* Actionable operational attention strip (never reports "all clear" while loading/errored) */}
      <section
        aria-label={t("hub.overview.attentionTitle")}
        className="shrink-0 panel-surface px-3 py-1.5 flex flex-wrap items-center justify-between gap-2"
      >
        {!data && !error ? (
          <div className="flex items-center gap-2 text-xs text-[var(--text-3)]">
            <StatusBar tone="neutral" size="xs" />
            <span className="font-semibold text-[var(--text-2)]">{t("hub.overview.attentionTitle")}</span>
            <span>{t("hub.overview.attentionLoading")}</span>
          </div>
        ) : !data && error ? (
          <div className="flex items-center gap-2 text-xs text-[var(--bad)]">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="font-semibold">{t("hub.overview.attentionTitle")}</span>
            <span>{t("hub.overview.attentionLoadError")}</span>
          </div>
        ) : visibleAttention.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 w-full">
            <div className="flex flex-wrap items-center gap-2 text-xs min-w-0">
              <StatusBar tone="ok" size="xs" />
              <span className="font-semibold text-[var(--text-1)]">{t("hub.overview.attentionTitle")}</span>
              <span className="text-[var(--text-2)]">{t("hub.overview.attentionAllClear")}</span>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                {t(
                  "hub.overview.attentionDisabledSummary",
                  formatNumber(rollup.enabledProviders, locale),
                  formatNumber(disabledProvidersCount, locale),
                )}
              </span>
            </div>
            {error && (
              <span className="inline-flex items-center gap-1 text-[11px] text-[var(--warn)]">
                <AlertTriangle className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.overview.attentionStaleError")}</span>
              </span>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2 w-full">
            <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
              <div className="inline-flex items-center gap-1.5 shrink-0">
                <StatusBar
                  tone={visibleAttention.some((i) => i.severity === "bad") ? "bad" : "warn"}
                  size="xs"
                />
                <span className="text-xs font-semibold text-[var(--text-1)]">
                  {t("hub.overview.attentionTitle")}
                </span>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  ({formatNumber(attentionItems.length, locale)})
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                {visibleAttention.map((item) => (
                  <button
                    key={`${item.providerId}-${item.reasonKey}`}
                    type="button"
                    onClick={() => onNavigate(item.target.section, item.target.tab, item.target.query)}
                    className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-1 text-xs hover:border-[var(--border-2)] transition-colors"
                  >
                    <StatusBar tone={item.severity} size="xs" />
                    <span className="font-medium text-[var(--text-1)]">{item.providerName}</span>
                    <span className="text-[var(--text-2)]">{formatAttentionReason(item)}</span>
                    <ArrowRight className="h-3 w-3 text-[var(--text-3)]" strokeWidth={1.75} />
                  </button>
                ))}
                {hiddenAttentionCount > 0 && (
                  <Badge tone="neutral" className="font-mono tabular-nums">
                    {t("hub.overview.attentionMore", formatNumber(hiddenAttentionCount, locale))}
                  </Badge>
                )}
              </div>
            </div>

            {error && (
              <span className="inline-flex items-center gap-1 text-[11px] text-[var(--warn)] shrink-0">
                <AlertTriangle className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.overview.attentionStaleError")}</span>
              </span>
            )}
          </div>
        )}
      </section>
    </div>
  );
}
