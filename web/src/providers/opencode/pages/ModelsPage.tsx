import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Copy, Play, Radio, RefreshCw, Search, X } from "lucide-react";
import { opencodeApi } from "../api";
import type {
  OpenCodeAvailabilityItem,
  OpenCodeCatalogSnapshot,
  OpenCodeConfigView,
  OpenCodeMetadataSnapshot,
  OpenCodeRouteDiagnostic,
} from "../types";
import { localizeAvailabilityChannel, localizeAvailabilityReason } from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";
import { copyText, formatDateTime, formatNumber, isZeroGoTime } from "../../../lib/format";

type ChannelFilter = "all" | "free" | "zen" | "go";
type ProtocolFilter = "all" | "chat" | "responses" | "anthropic";

const PROTOCOL_LABELS: Record<string, string> = {
  chat: "OpenAI Chat",
  responses: "Responses",
  anthropic: "Anthropic",
};

const PROTOCOL_FILTERS: readonly ProtocolFilter[] = ["all", "chat", "responses", "anthropic"];
const CHANNEL_FILTERS: readonly ChannelFilter[] = ["all", "free", "zen", "go"];

function isFreeEligible(m: OpenCodeRouteDiagnostic, avail?: OpenCodeAvailabilityItem): boolean {
  return Boolean(m.anonymous || m.anonymous_eligibility?.allowed || avail);
}

export function OpenCodeModelsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [routes, setRoutes] = useState<OpenCodeRouteDiagnostic[]>([]);
  const [catalog, setCatalog] = useState<OpenCodeCatalogSnapshot | null>(null);
  const [metadata, setMetadata] = useState<OpenCodeMetadataSnapshot | null>(null);
  const [availability, setAvailability] = useState<OpenCodeAvailabilityItem[]>([]);
  const [config, setConfig] = useState<OpenCodeConfigView | null>(null);

  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [probing, setProbing] = useState(false);
  const [rowBusy, setRowBusy] = useState<Record<string, boolean>>({});

  const [search, setSearch] = useState("");
  const [channelFilter, setChannelFilter] = useState<ChannelFilter>("all");
  const [protocolFilter, setProtocolFilter] = useState<ProtocolFilter>("all");
  const [copiedId, setCopiedId] = useState("");

  const probeTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (probeTimerRef.current !== null) {
        window.clearTimeout(probeTimerRef.current);
      }
    };
  }, []);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError("");
    try {
      const [debugRes, availRes, cfgRes] = await Promise.allSettled([
        opencodeApi.getDebugModels(signal),
        opencodeApi.getAvailability(signal),
        opencodeApi.getConfig(signal),
      ]);
      if (signal?.aborted) return;

      if (debugRes.status === "fulfilled") {
        setRoutes(debugRes.value.models ?? []);
        setCatalog(debugRes.value.catalog ?? null);
        setMetadata(debugRes.value.metadata ?? null);
      } else {
        throw debugRes.reason instanceof Error ? debugRes.reason : new Error(String(debugRes.reason));
      }

      if (availRes.status === "fulfilled") {
        setAvailability(availRes.value.models ?? []);
      }
      if (cfgRes.status === "fulfilled") {
        setConfig(cfgRes.value);
      }
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg);
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const availMap = useMemo(() => {
    const map = new Map<string, OpenCodeAvailabilityItem>();
    for (const item of availability) {
      map.set(item.model, item);
    }
    return map;
  }, [availability]);

  const handleProbeNow = async () => {
    setProbing(true);
    try {
      const res = await opencodeApi.probeModels();
      setAvailability(res.models ?? []);
      pushToast(t("oc.quotas.probeScheduled"), "ok");
      if (probeTimerRef.current !== null) window.clearTimeout(probeTimerRef.current);
      probeTimerRef.current = window.setTimeout(() => {
        void load();
        probeTimerRef.current = null;
      }, 1500);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg);
      pushToast(msg, "bad");
    } finally {
      setProbing(false);
    }
  };

  const runRowAction = async (model: string, fn: () => Promise<{ models: OpenCodeAvailabilityItem[] }>) => {
    setRowBusy((prev) => ({ ...prev, [model]: true }));
    try {
      const res = await fn();
      setAvailability(res.models ?? []);
      pushToast(t("oc.quotas.actionSuccess", model), "ok");
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      pushToast(msg, "bad");
    } finally {
      setRowBusy((prev) => ({ ...prev, [model]: false }));
    }
  };

  const handleCopyId = async (id: string) => {
    const ok = await copyText(id);
    if (ok) {
      setCopiedId(id);
      pushToast(`${t("oc.common.copied")}: ${id}`, "ok");
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? "" : prev)), 1400);
    }
  };

  const mergedRows = useMemo(() => {
    const byModel = new Map<string, OpenCodeRouteDiagnostic>();
    for (const r of routes) {
      byModel.set(r.model, r);
    }
    const list: OpenCodeRouteDiagnostic[] = [...routes];
    for (const avail of availability) {
      if (!byModel.has(avail.model)) {
        list.push({
          model: avail.model,
          native_protocol: "chat",
          protocol_source: "availability",
          available_zen: false,
          available_go: false,
          anonymous: true,
          anonymous_eligibility: {
            allowed: true,
            source: avail.channel ?? "anonymous",
            known: true,
            deprecated: false,
          },
        });
      }
    }
    return list.sort((a, b) => a.model.localeCompare(b.model));
  }, [availability, routes]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return mergedRows.filter((m) => {
      const avail = availMap.get(m.model);
      if (channelFilter === "free" && !isFreeEligible(m, avail)) return false;
      if (channelFilter === "zen" && !m.available_zen) return false;
      if (channelFilter === "go" && !m.available_go) return false;
      if (protocolFilter !== "all" && m.native_protocol !== protocolFilter) return false;
      if (!q) return true;
      return (
        m.model.toLowerCase().includes(q) ||
        (m.native_protocol ?? "").toLowerCase().includes(q) ||
        (avail?.channel ?? "").toLowerCase().includes(q) ||
        (avail?.reason ?? "").toLowerCase().includes(q)
      );
    });
  }, [availMap, channelFilter, mergedRows, protocolFilter, search]);

  const isFiltered = Boolean(search.trim() || channelFilter !== "all" || protocolFilter !== "all");
  const updatedText =
    catalog?.updated_at && !isZeroGoTime(catalog.updated_at)
      ? formatDateTime(catalog.updated_at, locale)
      : metadata?.updated_at && !isZeroGoTime(metadata.updated_at)
        ? formatDateTime(metadata.updated_at, locale)
        : t("oc.common.notReady");

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("oc.modelsPage.title")}
            </h1>
            <Badge tone="neutral" className="font-mono tabular-nums">
              {t(
                "oc.modelsPage.ratioBadge",
                formatNumber(filtered.length, locale),
                formatNumber(mergedRows.length, locale),
              )}
            </Badge>
            {config?.models.free_only && <Badge tone="ok">{t("oc.modelsPage.freeOnlyBadge")}</Badge>}
            {config?.models.active_probes && (
              <Badge tone="accent">{t("oc.modelsPage.probesBadge")}</Badge>
            )}
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">
            {t("oc.modelsPage.subtitle")}
            {catalog ? ` · ${t("oc.modelsPage.statsStrip", formatNumber(catalog.zen, locale), formatNumber(catalog.go, locale), formatNumber(catalog.exposed, locale))}` : ""}
            {` · ${updatedText}`}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={probing || loading}
            onClick={() => void handleProbeNow()}
            className="btn-primary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Radio className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.quotas.probeNow")}</span>
          </button>
          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{loading ? t("oc.common.loading") : t("oc.common.refresh")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          {error}
        </div>
      )}

      <div className="shrink-0 panel-surface p-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
          <div className="relative w-full sm:w-64">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
              strokeWidth={1.75}
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("oc.modelsPage.searchPlaceholder")}
              aria-label={t("oc.modelsPage.searchPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] pl-8 pr-7 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-3)] hover:text-[var(--text-1)]"
                aria-label={t("oc.modelsPage.clearSearch")}
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            )}
          </div>

          <div className="inline-flex items-center gap-0.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
            {CHANNEL_FILTERS.map((ch) => (
              <button
                key={ch}
                type="button"
                onClick={() => setChannelFilter(ch)}
                className={`rounded-[var(--r-sm)] px-2 py-0.5 text-xs font-medium transition-colors ${
                  channelFilter === ch
                    ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-xs"
                    : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {t(`oc.modelsPage.channel.${ch}`)}
              </button>
            ))}
          </div>
        </div>

        <div className="inline-flex items-center gap-0.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
          {PROTOCOL_FILTERS.map((proto) => (
            <button
              key={proto}
              type="button"
              onClick={() => setProtocolFilter(proto)}
              className={`rounded-[var(--r-sm)] px-2 py-0.5 text-xs font-medium transition-colors ${
                protocolFilter === proto
                  ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-xs"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {proto === "all" ? t("oc.modelsPage.proto.all") : PROTOCOL_LABELS[proto]}
            </button>
          ))}
        </div>
      </div>

      <div className="panel-surface flex-1 min-h-0 overflow-auto">
        <table className="w-full border-collapse text-left text-xs">
          <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
            <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
              <th className="px-3 py-2 font-medium">{t("oc.modelsPage.col.model")}</th>
              <th className="px-3 py-2 font-medium">{t("oc.modelsPage.col.protocol")}</th>
              <th className="px-3 py-2 font-medium">{t("oc.modelsPage.col.channels")}</th>
              <th className="px-3 py-2 font-medium">{t("oc.modelsPage.col.freeState")}</th>
              <th className="px-3 py-2 text-right font-medium">{t("oc.modelsPage.col.actions")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-1)]">
            {loading && mergedRows.length === 0 ? (
              <tr>
                <td colSpan={5} className="px-3 py-10 text-center text-[var(--text-3)]">
                  {t("oc.common.loading")}
                </td>
              </tr>
            ) : filtered.length === 0 ? (
              <tr>
                <td colSpan={5} className="px-3 py-10 text-center text-[var(--text-3)]">
                  <div className="flex flex-col items-center gap-2">
                    <span>
                      {mergedRows.length === 0
                        ? t("oc.modelsPage.empty")
                        : t("oc.modelsPage.noMatch")}
                    </span>
                    {isFiltered && (
                      <button
                        type="button"
                        onClick={() => {
                          setSearch("");
                          setChannelFilter("all");
                          setProtocolFilter("all");
                        }}
                        className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                      >
                        {t("oc.modelsPage.resetFilters")}
                      </button>
                    )}
                  </div>
                </td>
              </tr>
            ) : (
              filtered.map((m) => {
                const avail = availMap.get(m.model);
                const freeOk = isFreeEligible(m, avail);
                const busy = Boolean(rowBusy[m.model]);
                return (
                  <tr key={m.model} className="hover:bg-[var(--surface-2)]/70 transition-colors">
                    <td className="px-3 py-2 align-middle">
                      <div className="flex items-center gap-1.5 min-w-0">
                        <span className="font-mono font-medium text-[var(--text-1)] break-all">
                          {m.model}
                        </span>
                        <button
                          type="button"
                          onClick={() => void handleCopyId(m.model)}
                          title={t("oc.quotas.copyName")}
                          aria-label={`${t("oc.quotas.copyName")}: ${m.model}`}
                          className="shrink-0 rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
                        >
                          {copiedId === m.model ? (
                            <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                          ) : (
                            <Copy className="h-3 w-3" strokeWidth={1.75} />
                          )}
                        </button>
                      </div>
                      {m.route_error && (
                        <div className="mt-0.5 text-[11px] text-[var(--warn)]">{m.route_error}</div>
                      )}
                    </td>

                    <td className="px-3 py-2 align-middle whitespace-nowrap">
                      <div className="flex flex-wrap items-center gap-1">
                        <Badge tone="neutral">
                          {PROTOCOL_LABELS[m.native_protocol] ?? m.native_protocol}
                        </Badge>
                        {m.protocol_source && m.protocol_source !== "catalog" && (
                          <span className="font-mono text-[10.5px] text-[var(--text-3)]">
                            {m.protocol_source}
                          </span>
                        )}
                      </div>
                    </td>

                    <td className="px-3 py-2 align-middle">
                      <div className="flex flex-wrap items-center gap-1">
                        {freeOk && <Badge tone="ok">{t("oc.quotas.channel.anonymous")}</Badge>}
                        {m.available_zen && <Badge tone="accent">{t("oc.quotas.channel.zen")}</Badge>}
                        {m.available_go && <Badge tone="neutral">{t("oc.quotas.channel.go")}</Badge>}
                        {!freeOk && !m.available_zen && !m.available_go && (
                          <span className="text-[11px] text-[var(--text-3)]">
                            {t("oc.modelsPage.paidOnly")}
                          </span>
                        )}
                      </div>
                    </td>

                    <td className="px-3 py-2 align-middle">
                      {avail ? (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge tone={avail.disabled ? "warn" : "ok"}>
                            {avail.disabled ? t("oc.common.cooling") : t("oc.common.ready")}
                          </Badge>
                          {avail.manual && (
                            <Badge tone="neutral">{t("oc.quotas.mode.manual")}</Badge>
                          )}
                          {avail.auto_effort?.effort && (
                            <Badge tone="accent" className="font-mono">
                              {avail.auto_effort.effort}
                            </Badge>
                          )}
                          {avail.reason && (
                            <span className="text-[11px] text-[var(--text-2)]">
                              {avail.channel ? `${localizeAvailabilityChannel(avail.channel, t)} · ` : ""}
                              {localizeAvailabilityReason(avail.reason, t)}
                            </span>
                          )}
                          {avail.next_check && !isZeroGoTime(avail.next_check) && (
                            <span className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                              {t("oc.modelsPage.nextCheck", formatDateTime(avail.next_check, locale))}
                            </span>
                          )}
                        </div>
                      ) : (
                        <span className="text-[11px] text-[var(--text-3)]">
                          {freeOk ? t("oc.modelsPage.freeEligible") : t("oc.modelsPage.freeBlocked")}
                        </span>
                      )}
                    </td>

                    <td className="px-3 py-2 align-middle text-right whitespace-nowrap">
                      <div className="inline-flex items-center gap-1">
                        {avail && avail.disabled && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              void runRowAction(m.model, () => opencodeApi.restoreModel(m.model))
                            }
                            className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                          >
                            {t("oc.quotas.restore")}
                          </button>
                        )}
                        {avail && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              void runRowAction(m.model, () =>
                                opencodeApi.setManualModel(m.model, !avail.manual),
                              )
                            }
                            className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)] disabled:opacity-50"
                          >
                            {avail.manual ? t("oc.quotas.manualOff") : t("oc.quotas.manualOn")}
                          </button>
                        )}
                        <a
                          href={`#hub/playground?provider=opencode&model=${encodeURIComponent(m.model)}`}
                          className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--accent-text)] hover:opacity-90"
                        >
                          <Play className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("oc.modelsPage.testPlayground")}</span>
                        </a>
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
  );
}
