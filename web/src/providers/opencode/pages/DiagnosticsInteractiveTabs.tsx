import { useMemo, useState, type FormEvent } from "react";
import { Check, Copy, Play, RotateCcw, Search } from "lucide-react";
import type {
  OpenCodeDebugInferenceResult,
  OpenCodeDebugModelsResponse,
  OpenCodeMetadataSnapshot,
} from "../types";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { SearchableSelect, type SelectOption } from "../../../components/SearchableSelect";
import { useToast } from "../../../components/Toast";
import {
  copyText,
  formatDateTime,
  formatNumber,
  formatProxyDisplay,
  formatTimeOnly,
  isZeroGoTime,
} from "../../../lib/format";

export type ProtocolId = "chat" | "responses" | "anthropic";
export type RouteFilterMode = "all" | "allowed" | "denied";

const KEY_TEST_KEYS = new Set([
  "usable",
  "rejected",
  "rate_limited",
  "upstream_error",
  "transport_error",
  "unavailable",
  "request_error",
]);

export function DiagnosticsPlaygroundTab({
  protocol,
  onProtocolChange,
  selectedModel,
  modelOptions,
  onModelChange,
  selectedKey,
  onSelectedKeyChange,
  selectedRelay,
  onSelectedRelayChange,
  debugData,
  bodyText,
  onBodyTextChange,
  onResetTemplate,
  running,
  runStatus,
  lastResult,
  onRunTest,
}: {
  protocol: ProtocolId;
  onProtocolChange: (next: ProtocolId) => void;
  selectedModel: string;
  modelOptions: SelectOption[];
  onModelChange: (next: string) => void;
  selectedKey: string;
  onSelectedKeyChange: (next: string) => void;
  selectedRelay: string;
  onSelectedRelayChange: (next: string) => void;
  debugData: OpenCodeDebugModelsResponse | null;
  bodyText: string;
  onBodyTextChange: (next: string) => void;
  onResetTemplate: () => void;
  running: boolean;
  runStatus: { text: string; tone: "neutral" | "ok" | "bad" } | null;
  lastResult: OpenCodeDebugInferenceResult | null;
  onRunTest: (e: FormEvent) => void;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const [copiedResp, setCopiedResp] = useState(false);

  const formattedResponse = useMemo(
    () => (lastResult ? JSON.stringify(lastResult.response, null, 2) : ""),
    [lastResult],
  );

  const handleCopyResponse = async () => {
    if (!formattedResponse) return;
    const ok = await copyText(formattedResponse);
    if (ok) {
      setCopiedResp(true);
      pushToast(t("oc.common.copied"), "ok");
      window.setTimeout(() => setCopiedResp(false), 1500);
    }
  };

  const diagnosticFacts = useMemo(() => {
    if (!lastResult) return [];
    const route = lastResult.route;
    const elig = route?.anonymous_eligibility;
    const selected = lastResult.selected_key;
    const routeLabel = route?.tier
      ? `${route.tier} / ${route.anonymous ? "anonymous" : route.key_id || "key"}`
      : t("oc.diag.play.fact.notRouted");
    const keyVerdict =
      lastResult.key_test && KEY_TEST_KEYS.has(lastResult.key_test)
        ? t(`oc.diag.play.keyTest.${lastResult.key_test}`)
        : lastResult.key_test || t("oc.diag.play.fact.keyVerdictNone");

    const facts: Array<{ label: string; value: string; tone?: BadgeTone }> = [
      {
        label: t("oc.diag.play.fact.httpStatus"),
        value: String(lastResult.http_status),
        tone: lastResult.ok ? "ok" : "bad",
      },
      {
        label: t("oc.diag.play.fact.duration"),
        value: `${formatNumber(lastResult.duration_ms)} ms`,
      },
      {
        label: t("oc.diag.play.fact.requestId"),
        value: lastResult.request_id || "—",
      },
      {
        label: t("oc.diag.play.fact.mode"),
        value: selected
          ? t("oc.diag.play.fact.modeSelected", selected.tier.toUpperCase())
          : t("oc.diag.play.fact.modeAuto"),
      },
      {
        label: t("oc.diag.play.fact.testedKey"),
        value: selected ? `${selected.display} · ${selected.id}` : "—",
      },
      {
        label: t("oc.diag.play.fact.keyVerdict"),
        value: keyVerdict,
        tone:
          lastResult.key_test === "usable"
            ? "ok"
            : lastResult.key_test
              ? "bad"
              : "neutral",
      },
      {
        label: t("oc.diag.play.fact.testedRelay"),
        value: lastResult.relay_test ? formatProxyDisplay(lastResult.relay_test) : "—",
      },
      {
        label: t("oc.diag.play.fact.actualRoute"),
        value: routeLabel,
      },
      {
        label: t("oc.diag.play.fact.nativeProtocol"),
        value: route?.native_protocol || "—",
      },
      {
        label: t("oc.diag.play.fact.anonVerdict"),
        value: `${elig?.allowed ? t("oc.common.allowed") : t("oc.common.denied")} · ${elig?.source || "—"}`,
        tone: elig?.allowed ? "ok" : "warn",
      },
    ];
    return facts;
  }, [lastResult, t]);

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-2 gap-2.5">
      <form
        onSubmit={onRunTest}
        className="panel-surface flex flex-col min-h-0 gap-2 p-3"
      >
        <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="flex flex-col gap-1">
            <label className="text-xs font-medium text-[var(--text-2)]">
              {t("oc.diag.play.protocol")}
            </label>
            <select
              value={protocol}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "chat" || v === "responses" || v === "anthropic") {
                  onProtocolChange(v);
                }
              }}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="chat">Chat Completions (/v1/chat/completions)</option>
              <option value="responses">Responses (/v1/responses)</option>
              <option value="anthropic">Anthropic Messages (/v1/messages)</option>
            </select>
          </div>

          <div className="flex flex-col gap-1">
            <label className="text-xs font-medium text-[var(--text-2)]">
              {t("oc.diag.play.model")}
            </label>
            <SearchableSelect
              value={selectedModel}
              options={modelOptions}
              onChange={onModelChange}
              placeholder={t("oc.diag.play.model")}
              searchPlaceholder={t("oc.common.search")}
            />
          </div>
        </div>

        <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="flex flex-col gap-1">
            <label className="text-xs font-medium text-[var(--text-2)]">
              {t("oc.diag.play.key")}
            </label>
            <select
              value={selectedKey}
              onChange={(e) => onSelectedKeyChange(e.target.value)}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="auto">{t("oc.diag.play.keyAuto")}</option>
              {(["zen", "go"] as const).map((tier) => {
                const items = debugData?.keys?.[tier] ?? [];
                if (items.length === 0) return null;
                return (
                  <optgroup key={tier} label={tier === "zen" ? "Zen Keys" : "Go Keys"}>
                    {items.map((item) => {
                      const cooling = item.cooldown_until
                        ? ` · ${t(
                            "oc.diag.play.keyCooling",
                            formatTimeOnly(item.cooldown_until, locale),
                          )}`
                        : "";
                      return (
                        <option key={`${tier}:${item.id}`} value={`${tier}:${item.id}`}>
                          {`${tier.toUpperCase()} · ${item.display} · ${item.id}${cooling}`}
                        </option>
                      );
                    })}
                  </optgroup>
                );
              })}
            </select>
            <span className="text-[11px] leading-snug text-[var(--text-3)]">
              {t("oc.diag.play.keyPinHint")}
            </span>
          </div>

          <div className="flex flex-col gap-1">
            <label className="text-xs font-medium text-[var(--text-2)]">
              {t("oc.diag.play.relay")}
            </label>
            <select
              value={selectedRelay}
              onChange={(e) => onSelectedRelayChange(e.target.value)}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="auto">{t("oc.diag.play.relayAuto")}</option>
              {(debugData?.relays ?? []).map((name, idx) => (
                <option key={`${idx}-${name}`} value={String(idx)}>
                  {`${idx} · ${formatProxyDisplay(name)}`}
                </option>
              ))}
            </select>
            <span className="text-[11px] leading-snug text-[var(--text-3)]">
              {t("oc.diag.play.relayPinHint")}
            </span>
          </div>
        </div>

        <div className="flex-1 min-h-0 flex flex-col gap-1">
          <div className="shrink-0 flex items-center justify-between">
            <label className="text-xs font-medium text-[var(--text-2)]">
              {t("oc.diag.play.bodyLabel")}
            </label>
            <button
              type="button"
              onClick={onResetTemplate}
              className="btn-secondary inline-flex items-center gap-1 px-2 py-0.5 text-xs"
            >
              <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
              <span>{t("oc.diag.play.reset")}</span>
            </button>
          </div>
          <textarea
            value={bodyText}
            onChange={(e) => onBodyTextChange(e.target.value)}
            className="flex-1 min-h-[140px] w-full resize-none rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </div>

        <div className="shrink-0 flex items-center justify-between gap-2 pt-1">
          <span
            className={`text-xs font-medium ${
              runStatus?.tone === "ok"
                ? "text-[var(--ok)]"
                : runStatus?.tone === "bad"
                  ? "text-[var(--bad)]"
                  : "text-[var(--text-2)]"
            }`}
          >
            {runStatus?.text ?? ""}
          </span>
          <button
            type="submit"
            disabled={running}
            className="btn-primary inline-flex items-center gap-1.5 px-4 py-1.5 text-xs font-medium disabled:opacity-50"
          >
            <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{running ? t("oc.common.loading") : t("oc.diag.play.run")}</span>
          </button>
        </div>
      </form>

      {/* Diagnostic Facts & Raw Response */}
      <div className="panel-surface flex flex-col min-h-0 gap-2 p-3">
        {!lastResult ? (
          <div className="flex flex-1 items-center justify-center py-8 text-xs text-[var(--text-3)]">
            {t("oc.diag.play.noResult")}
          </div>
        ) : (
          <>
            <div className="shrink-0 grid grid-cols-2 sm:grid-cols-5 gap-1.5">
              {diagnosticFacts.map((fact) => (
                <div
                  key={fact.label}
                  className="panel-subtle flex flex-col gap-0.5 px-2 py-1"
                >
                  <span className="text-[10px] text-[var(--text-3)] truncate">
                    {fact.label}
                  </span>
                  <span
                    className={`font-mono text-[11px] tabular-nums break-all ${
                      fact.tone === "ok"
                        ? "text-[var(--ok)] font-semibold"
                        : fact.tone === "bad"
                          ? "text-[var(--bad)] font-semibold"
                          : fact.tone === "warn"
                            ? "text-[var(--warn)] font-semibold"
                            : "text-[var(--text-1)]"
                    }`}
                  >
                    {fact.value}
                  </span>
                </div>
              ))}
            </div>

            <div className="panel-subtle flex-1 min-h-0 flex flex-col overflow-hidden">
              <div className="shrink-0 flex items-center justify-between border-b border-[var(--border-1)] px-2.5 py-1">
                <span className="text-xs font-medium text-[var(--text-2)]">JSON</span>
                <button
                  type="button"
                  onClick={() => void handleCopyResponse()}
                  className="inline-flex items-center gap-1 rounded-[var(--r-sm)] px-2 py-0.5 text-xs text-[var(--text-1)] hover:bg-[var(--bg-subtle)] transition-colors"
                >
                  {copiedResp ? (
                    <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
                  ) : (
                    <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
                  )}
                  <span>
                    {copiedResp ? t("oc.common.copied") : t("oc.diag.play.copyResponse")}
                  </span>
                </button>
              </div>
              <pre className="m-0 flex-1 min-h-0 overflow-auto p-2.5 font-mono text-xs leading-relaxed text-[var(--text-1)]">
                <code>{formattedResponse}</code>
              </pre>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

export function DiagnosticsRouteTab({
  debugData,
  metadata,
  routeFilter,
  onRouteFilterChange,
  routeSearch,
  onRouteSearchChange,
}: {
  debugData: OpenCodeDebugModelsResponse | null;
  metadata?: OpenCodeMetadataSnapshot;
  routeFilter: RouteFilterMode;
  onRouteFilterChange: (next: RouteFilterMode) => void;
  routeSearch: string;
  onRouteSearchChange: (next: string) => void;
}) {
  const { t, locale } = useI18n();

  const filteredRouteModels = useMemo(() => {
    const q = routeSearch.trim().toLowerCase();
    const list = debugData?.models ?? [];
    return list.filter((m) => {
      if (routeFilter === "allowed" && !m.anonymous_eligibility?.allowed) return false;
      if (routeFilter === "denied" && m.anonymous_eligibility?.allowed) return false;
      if (q && !m.model.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [debugData?.models, routeFilter, routeSearch]);

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      {/* 1-Row 6-Fact Metadata */}
      <div className="panel-surface shrink-0 flex flex-col gap-1.5 px-3 py-2">
        <h3 className="text-xs font-semibold text-[var(--text-1)]">
          {t("oc.diag.route.metadataTitle")}
        </h3>
        <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-2">
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.ready")}
            </span>
            <span
              className={
                metadata?.ready
                  ? "text-xs font-semibold text-[var(--ok)]"
                  : "text-xs font-semibold text-[var(--warn)]"
              }
            >
              {metadata?.ready ? t("oc.common.yes") : t("oc.common.no")}
            </span>
          </div>
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.modelCount")}
            </span>
            <span className="font-mono text-xs tabular-nums text-[var(--text-1)]">
              {formatNumber(metadata?.models ?? 0)}
            </span>
          </div>
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.updatedAt")}
            </span>
            <span className="font-mono text-[11px] tabular-nums text-[var(--text-1)] truncate">
              {metadata?.updated_at && !isZeroGoTime(metadata.updated_at)
                ? formatDateTime(metadata.updated_at, locale)
                : t("oc.diag.route.notUpdated")}
            </span>
          </div>
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.stale")}
            </span>
            <span
              className={
                metadata?.stale
                  ? "text-xs font-semibold text-[var(--warn)]"
                  : "text-xs font-semibold text-[var(--ok)]"
              }
            >
              {metadata?.stale ? t("oc.common.yes") : t("oc.common.no")}
            </span>
          </div>
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.nextRefresh")}
            </span>
            <span className="font-mono text-[11px] tabular-nums text-[var(--text-1)] truncate">
              {metadata?.next_refresh && !isZeroGoTime(metadata.next_refresh)
                ? formatDateTime(metadata.next_refresh, locale)
                : "—"}
            </span>
          </div>
          <div className="panel-subtle flex flex-col gap-0.5 px-2.5 py-1.5">
            <span className="text-[11px] text-[var(--text-3)]">
              {t("oc.diag.route.lastError")}
            </span>
            <span
              className={
                metadata?.last_error
                  ? "text-xs font-medium text-[var(--bad)] truncate"
                  : "text-xs text-[var(--ok)]"
              }
              title={metadata?.last_error || undefined}
            >
              {metadata?.last_error || t("oc.common.none")}
            </span>
          </div>
        </div>
      </div>

      {/* Full-Viewport Searchable & Filterable Model Eligibility Matrix */}
      <div className="panel-surface flex-1 min-h-0 flex flex-col gap-2 p-3">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="text-xs font-semibold text-[var(--text-1)]">
              {t("oc.diag.route.matrixTitle")}{" "}
              <span className="font-mono text-[11px] font-normal text-[var(--text-3)] tabular-nums">
                ({filteredRouteModels.length} / {debugData?.models?.length ?? 0})
              </span>
            </h3>

            {/* Filter Chips: All / Free Allowed / Denied */}
            <div className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-0.5">
              {(
                [
                  { id: "all" as const, label: t("oc.common.filterAll") },
                  { id: "allowed" as const, label: t("oc.diag.route.filterAllowed") },
                  { id: "denied" as const, label: t("oc.diag.route.filterDenied") },
                ] as const
              ).map((chip) => (
                <button
                  key={chip.id}
                  type="button"
                  onClick={() => onRouteFilterChange(chip.id)}
                  className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                    routeFilter === chip.id
                      ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-2xs"
                      : "text-[var(--text-2)] hover:text-[var(--text-1)]"
                  }`}
                >
                  {chip.label}
                </button>
              ))}
            </div>
          </div>

          <div className="relative w-full sm:w-56">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-[var(--text-3)]" />
            <input
              type="text"
              value={routeSearch}
              onChange={(e) => onRouteSearchChange(e.target.value)}
              placeholder={t("oc.diag.route.search")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-7 pr-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.route.col.model")}</th>
                <th className="px-2.5 py-1.5 font-medium">
                  {t("oc.diag.route.col.protocol")}
                </th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.route.col.plan")}</th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.route.col.anon")}</th>
                <th className="px-2.5 py-1.5 font-medium">{t("oc.diag.route.col.source")}</th>
                <th className="px-2.5 py-1.5 text-right font-medium">
                  {t("oc.diag.route.col.cost")}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {filteredRouteModels.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-2.5 py-8 text-center text-[var(--text-3)]">
                    {t("oc.diag.route.noMatch")}
                  </td>
                </tr>
              ) : (
                filteredRouteModels.map((item) => {
                  const elig = item.anonymous_eligibility;
                  const plan = [
                    ...(item.anonymous ? ["anonymous"] : []),
                    ...(item.key_tiers ?? []),
                  ];
                  return (
                    <tr key={item.model} className="hover:bg-[var(--surface-2)] transition-colors">
                      <td className="px-2.5 py-1.5 font-mono text-[var(--text-1)]">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span>{item.model}</span>
                          {item.available_go && <Badge tone="accent">Go</Badge>}
                          {item.available_zen && <Badge tone="neutral">Zen</Badge>}
                          {elig?.deprecated && (
                            <Badge tone="bad">{t("oc.diag.route.deprecated")}</Badge>
                          )}
                        </div>
                      </td>
                      <td className="px-2.5 py-1.5 text-[var(--text-2)] whitespace-nowrap">
                        {`${item.native_protocol} · ${item.protocol_source}`}
                      </td>
                      <td
                        className={`px-2.5 py-1.5 font-mono ${
                          item.route_error ? "text-[var(--bad)]" : "text-[var(--text-2)]"
                        }`}
                      >
                        {item.route_error || (plan.length > 0 ? plan.join(" → ") : "—")}
                      </td>
                      <td className="px-2.5 py-1.5 whitespace-nowrap">
                        <Badge tone={elig?.allowed ? "ok" : "warn"}>
                          {elig?.allowed ? t("oc.common.allowed") : t("oc.common.denied")}
                        </Badge>
                      </td>
                      <td className="px-2.5 py-1.5 text-[var(--text-2)]">
                        {elig?.source || "—"}
                      </td>
                      <td className="px-2.5 py-1.5 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                        {`${elig?.input_cost == null ? "?" : elig.input_cost} / ${
                          elig?.output_cost == null ? "?" : elig.output_cost
                        }`}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
