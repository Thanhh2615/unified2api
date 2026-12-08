import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  ArrowRight,
  Check,
  Copy,
  Cpu,
  GitBranch,
  KeyRound,
  Play,
  RefreshCw,
  Search,
  Server,
  X,
} from "lucide-react";
import { apiRequest, derivedGatewayOrigin } from "../../lib/api";
import {
  copyText,
  formatBytes,
  formatNumber,
  formatUptime,
  formatVersionBadge,
  shortCommit,
} from "../../lib/format";
import { useI18n } from "../../i18n";
import { MetricCard } from "../../components/MetricCard";
import { Badge, statusTone } from "../../components/Badge";
import { DataTable, type ColumnDef } from "../../components/DataTable";
import { useToast } from "../../components/Toast";
import { findProviderModule } from "../../providers/registry";
import type {
  HubOverviewResponse,
  ProviderSummary,
  UnifiedModelEntry,
  UpstreamUpdatesSnapshot,
} from "../../types/hub";

function readNumberField(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function readBoolField(summary: Record<string, unknown> | undefined, key: string): boolean {
  return Boolean(summary && summary[key] === true);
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
  const anonOn = readBoolField(provider.summary, "anonymous");
  const mirrorOn = readBoolField(provider.summary, "mirror_enabled") || Boolean(provider.mirror_enabled);

  return (
    <div className="panel-surface p-3 flex flex-col justify-between gap-2">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h3 className="text-sm font-semibold text-[var(--text-1)] truncate">{provider.name}</h3>
            <span className="font-mono text-[11px] text-[var(--text-3)]">/{provider.id}/v1</span>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-2)] tabular-nums">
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
            {anonOn && <Badge tone="ok">{t("hub.overview.anonymousOn")}</Badge>}
            {provider.has_mirror && mirrorOn && (
              <Badge tone="accent">
                {t("hub.overview.mirrorOn")} {provider.mirror_listen ? `(${provider.mirror_listen})` : ""}
              </Badge>
            )}
          </div>
        </div>
        <Badge tone={statusTone(provider.status)}>{t(`status.${provider.status}`)}</Badge>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-1)] pt-2">
        <div className="flex flex-wrap items-center gap-1 min-w-0">
          {(provider.capabilities ?? []).map((cap) => (
            <span
              key={cap}
              className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-2)]"
            >
              {cap}
            </span>
          ))}
        </div>
        {onOpen && (
          <button
            type="button"
            onClick={onOpen}
            className="inline-flex items-center gap-1 text-xs font-medium text-[var(--accent-text)] hover:underline shrink-0"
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
  updatesSnapshot,
  onOpenUpdates,
  initialOverview = null,
  onOverviewLoaded,
  livePoll = true,
}: {
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  updatesSnapshot: UpstreamUpdatesSnapshot | null;
  onOpenUpdates: () => void;
  initialOverview?: HubOverviewResponse | null;
  onOverviewLoaded?: (next: HubOverviewResponse) => void;
  livePoll?: boolean;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [data, setData] = useState<HubOverviewResponse | null>(initialOverview);
  const [models, setModels] = useState<UnifiedModelEntry[]>([]);
  const [loading, setLoading] = useState(initialOverview === null);
  const [loadingModels, setLoadingModels] = useState(true);
  const [error, setError] = useState("");
  const [modelSearch, setModelSearch] = useState("");
  const [providerFilter, setProviderFilter] = useState("all");
  const [copiedKey, setCopiedKey] = useState("");

  useEffect(() => {
    if (initialOverview && !data) {
      setData(initialOverview);
    }
  }, [data, initialOverview]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [overviewRes, modelsRes] = await Promise.all([
        apiRequest<HubOverviewResponse>("/api/hub/overview"),
        apiRequest<{ models: UnifiedModelEntry[] }>("/api/hub/models").catch(() => null),
      ]);
      setData(overviewRes);
      onOverviewLoaded?.(overviewRes);
      if (modelsRes) {
        setModels(modelsRes.models ?? []);
      }
      setError("");
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setLoading(false);
      setLoadingModels(false);
    }
  }, [onOverviewLoaded, t]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!livePoll) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) void load();
    }, 15000);
    return () => window.clearInterval(timer);
  }, [livePoll, load]);

  const effectiveUpdates = updatesSnapshot ?? data?.updates ?? null;
  const gatewayOrigin = derivedGatewayOrigin(data?.listeners.gateway_listen ?? ":8080");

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

  const filterChips = useMemo(() => {
    const ids = new Set<string>();
    for (const p of data?.providers ?? []) ids.add(p.id);
    for (const m of models) {
      if (m.provider) ids.add(m.provider);
      for (const p of m.providers) ids.add(p);
    }
    return ["all", ...Array.from(ids)];
  }, [data?.providers, models]);

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    return models.filter((m) => {
      if (providerFilter !== "all") {
        const matchesProv = m.provider === providerFilter || m.providers.includes(providerFilter);
        if (!matchesProv) return false;
      }
      if (!q) return true;
      return (
        m.id.toLowerCase().includes(q) ||
        (m.name?.toLowerCase().includes(q) ?? false) ||
        (m.owned_by?.toLowerCase().includes(q) ?? false) ||
        m.provider.toLowerCase().includes(q) ||
        m.providers.some((p) => p.toLowerCase().includes(q))
      );
    });
  }, [models, modelSearch, providerFilter]);

  const modelColumns = useMemo<ColumnDef<UnifiedModelEntry>[]>(
    () => [
      {
        key: "id",
        header: t("common.model"),
        render: (m) => (
          <div className="flex items-center gap-2 min-w-0">
            <code className="font-mono text-xs font-medium text-[var(--text-1)] truncate">{m.id}</code>
            {m.owned_by && m.owned_by !== m.provider && (
              <span className="hidden md:inline text-[11px] text-[var(--text-3)] truncate">
                {m.owned_by}
              </span>
            )}
          </div>
        ),
      },
      {
        key: "providers",
        header: t("common.provider"),
        render: (m) => {
          const list = m.providers.length > 0 ? m.providers : [m.provider];
          return (
            <div className="flex flex-wrap gap-1">
              {list.map((pid) => (
                <Badge key={pid} tone={pid === m.provider ? "accent" : "neutral"}>
                  {pid}
                </Badge>
              ))}
            </div>
          );
        },
      },
      {
        key: "actions",
        header: t("common.actions"),
        align: "right",
        render: (m) => {
          const copyId = `model-${m.id}`;
          const targetProvider = m.provider || m.providers[0] || "auto";
          return (
            <div className="inline-flex items-center justify-end gap-1.5">
              <button
                type="button"
                onClick={() => void handleCopy(copyId, m.id)}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                title={t("common.copy")}
              >
                {copiedKey === copyId ? (
                  <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                ) : (
                  <Copy className="h-3 w-3" strokeWidth={1.75} />
                )}
                <span>{copiedKey === copyId ? t("common.copied") : t("common.copy")}</span>
              </button>
              <button
                type="button"
                onClick={() =>
                  onNavigate("hub", "playground", { model: m.id, provider: targetProvider })
                }
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--accent-text)] hover:opacity-90"
              >
                <Play className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("hub.overview.testModel")}</span>
              </button>
            </div>
          );
        },
      },
    ],
    [copiedKey, handleCopy, onNavigate, t],
  );

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5 min-w-0">
          <h1 className="text-base font-semibold text-[var(--text-1)]">{t("nav.hub.overview")}</h1>
          <p className="text-xs text-[var(--text-2)] truncate">{t("app.tagline")}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className="hidden md:flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5">
            <span className="px-1 text-[11px] font-medium text-[var(--text-3)]">
              {t("hub.overview.quickEndpoints")}
            </span>
            {quickEndpoints.map((ep) => (
              <button
                key={ep.id}
                type="button"
                onClick={() => void handleCopy(`ep-${ep.id}`, ep.value)}
                title={ep.value}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] bg-[var(--surface-2)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-1)] hover:border-[var(--accent-border)] hover:bg-[var(--accent-soft)] hover:text-[var(--accent-text)] transition-colors"
              >
                <span>{ep.label}</span>
                {copiedKey === `ep-${ep.id}` ? (
                  <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                ) : (
                  <Copy className="h-3 w-3 opacity-70" strokeWidth={1.75} />
                )}
              </button>
            ))}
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
      </div>

      {error && (
        <div className="shrink-0 rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]">
          {error}
        </div>
      )}

      <div className="shrink-0 grid grid-cols-2 lg:grid-cols-4 gap-2.5">
        <MetricCard
          label={t("hub.overview.health")}
          value={data ? t(`status.${data.status}`) : "—"}
          tone={data ? (data.status === "ok" ? "ok" : "warn") : "default"}
          sub={data ? `Gateway ${data.listeners.gateway_listen}` : undefined}
          icon={<Activity className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("hub.overview.uptime")}
          value={data ? formatUptime(data.uptime_seconds) : "—"}
          sub={data ? formatVersionBadge(data.version) : undefined}
          icon={<Server className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("hub.overview.models")}
          value={data ? formatNumber(data.models_total, locale) : "—"}
          sub={data ? t("hub.overview.providersCount", data.providers.length) : undefined}
          icon={<Cpu className="h-4 w-4" strokeWidth={1.75} />}
        />
        <MetricCard
          label={t("hub.overview.keys")}
          value={data ? `${data.api_keys.enabled} / ${data.api_keys.total}` : "—"}
          sub={
            data
              ? `${t("hub.overview.totalRequests")}: ${formatNumber(data.api_keys.total_requests, locale)}`
              : undefined
          }
          icon={<KeyRound className="h-4 w-4" strokeWidth={1.75} />}
        />
      </div>

      <section className="shrink-0 grid grid-cols-1 lg:grid-cols-2 gap-2.5">
        {(data?.providers ?? []).map((p) => {
          const mod = findProviderModule(p.id);
          if (mod?.OverviewCard) {
            const CustomCard = mod.OverviewCard;
            return (
              <CustomCard
                key={p.id}
                status={p}
                onNavigate={(tab) => onNavigate(p.id, tab)}
              />
            );
          }
          return (
            <FallbackProviderCard
              key={p.id}
              provider={p}
              onOpen={mod ? () => onNavigate(p.id, mod.defaultTab) : undefined}
            />
          );
        })}
      </section>

      <section
        className={`shrink-0 panel-surface px-3 py-1.5 flex flex-wrap items-center justify-between gap-2 ${
          effectiveUpdates?.any_update ? "border-[var(--accent-border)] bg-[var(--accent-soft)]/50" : ""
        }`}
      >
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 min-w-0">
          <div className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--text-1)] shrink-0">
            <GitBranch className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.75} />
            <span>{t("hub.overview.upstreamRepos")}</span>
          </div>
          {(effectiveUpdates?.items ?? []).map((item) => {
            const embeddedShort = shortCommit(item.embedded_commit);
            const latestShort = shortCommit(item.latest_commit);
            return (
              <div
                key={`${item.provider_id}-${item.repo}`}
                className="inline-flex items-center gap-1.5 text-xs min-w-0"
              >
                <span className="font-medium text-[var(--text-1)]">{item.provider_name}</span>
                <span className="font-mono text-[11px] text-[var(--text-2)] tabular-nums">
                  {formatVersionBadge(item.embedded_version)}
                  {embeddedShort ? ` @ ${embeddedShort}` : ""}
                  {latestShort && embeddedShort && latestShort !== embeddedShort ? ` → ${latestShort}` : ""}
                </span>
                <Badge tone={item.check_failed ? "bad" : item.update_available ? "warn" : "ok"}>
                  {item.check_failed
                    ? t("updates.checkFailed")
                    : item.update_available
                      ? t("updates.hasUpdate")
                      : t("updates.upToDate")}
                </Badge>
              </div>
            );
          })}
        </div>

        <button
          type="button"
          onClick={onOpenUpdates}
          className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:border-[var(--accent-border)] shrink-0"
        >
          <RefreshCw className="h-3 w-3" strokeWidth={1.75} />
          <span>{t("nav.checkUpdate")}</span>
        </button>
      </section>

      <section className="flex-1 min-h-0 panel-surface flex flex-col overflow-hidden">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.overview.modelsExplorer")}
            </h2>
            <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--text-2)] tabular-nums">
              {formatNumber(filteredModels.length, locale)} / {formatNumber(models.length, locale)}
            </span>

            <div className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
              {filterChips.map((chip) => {
                const active = providerFilter === chip;
                const label = chip === "all" ? t("common.all") : chip;
                return (
                  <button
                    key={chip}
                    type="button"
                    onClick={() => setProviderFilter(chip)}
                    className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                      active
                        ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-xs"
                        : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    {label}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="relative w-full sm:w-64">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
              strokeWidth={1.75}
            />
            <input
              type="text"
              value={modelSearch}
              onChange={(e) => setModelSearch(e.target.value)}
              placeholder={t("hub.overview.searchModels")}
              aria-label={t("hub.overview.searchModels")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
            />
            {modelSearch && (
              <button
                type="button"
                onClick={() => setModelSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                aria-label={t("common.clear")}
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            )}
          </div>
        </div>

        <DataTable
          rows={filteredModels}
          columns={modelColumns}
          rowKey={(m) => `${m.provider}-${m.id}`}
          fillHeight
          emptyText={loadingModels ? t("common.loading") : t("common.noData")}
        />
      </section>
    </div>
  );
}
