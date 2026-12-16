import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowUpDown,
  BarChart3,
  ChevronDown,
  ChevronRight,
  Clock,
  Copy,
  FileText,
  Layers,
  Minimize2,
  Percent,
  Play,
  RefreshCw,
  Shield,
  Trash2,
} from "lucide-react";
import { apiRequest } from "../../lib/api";
import { copyText, formatCompact, formatDateTime, formatDurationMs, formatNumber } from "../../lib/format";
import { useI18n } from "../../i18n";
import { HatchedBarChart, type HatchedBarColumn } from "../../components/Charts";
import { ConfirmModal } from "../../components/ConfirmModal";
import { Drawer } from "../../components/Drawer";
import { MetricCard } from "../../components/MetricCard";
import { SegmentedMeter } from "../../components/SegmentedMeter";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  AnalyticsSnapshot,
  CompareRequest,
  CompareResponse,
  CompareRow,
  CompressionEngineId,
  CompressionLogsResponse,
  CompressionProtocol,
  EventLogRow,
  PreviewRequest,
  PreviewResponse,
  RawOutputPointer,
} from "../../types/compression";
import type { CompressionPanelCommonProps } from "./HubCompressionPage";
import { localizeCompressionReason } from "./catalogI18n";
import {
  BUILTIN_COMBO_NAME_KEYS,
  cloneCompressionConfig,
  COMPRESSION_MODE_LABEL_KEYS,
  ENGINE_LABEL_KEYS,
  FALLBACK_ENGINES,
  formatCompressionBytes,
  formatSavingsPct,
  OUTPUT_STYLE_LABEL_KEYS,
  PLAN_SOURCE_LABEL_KEYS,
  PRESERVED_BLOCK_KIND_KEYS,
  summarizeDiffSegments,
} from "./helpers";

type AnalyticsWindow = "24h" | "7d" | "30d" | "all";
type CompareSortKey = "tokens_saved" | "savings_pct" | "duration_ms" | "label";

const SAMPLE_TOOL_LOG_JSON = JSON.stringify(
  {
    model: "claude-sonnet-4-6",
    messages: [
      {
        role: "user",
        content: "Please run the test suite and check why the compression middleware test failed.",
      },
      {
        role: "assistant",
        content: "Running npm test in web/ now.",
      },
      {
        role: "tool",
        tool_call_id: "call_test_1",
        content: [
          "$ npm test",
          "> unified2api-web@1.0.0 test",
          "> vitest run",
          " ✓ src/lib/__tests__/core.test.ts (29 tests) 128ms",
          " ✓ src/i18n/i18n.test.ts (9 tests) 142ms",
          " ✓ src/styles/readability.test.js (15 tests) 14ms",
          " ✓ src/pages/hub/__tests__/ApiKeysPage.test.tsx (1 test) 29ms",
          " ✓ src/pages/hub/__tests__/ApiKeysCopy.test.tsx (4 tests) 216ms",
          " × src/pages/compression/__tests__/demo.test.ts (1 failed)",
          "   AssertionError: expected 400 to be 200 at line 42",
          " Test Files  1 failed | 5 passed (6)",
          "      Tests  1 failed | 58 passed (59)",
        ].join("\n"),
      },
    ],
  },
  null,
  2,
);

const SAMPLE_VI_PROMPT = [
  "Xin chào bạn, mình đang muốn nhờ bạn kiểm tra giúp mình thật kỹ xem tại sao hàm xử lý nén ngữ cảnh trong tệp `internal/compression/pipeline.go` lại không kích hoạt khi gửi yêu cầu qua endpoint https://api.example.com/v1/chat/completions nhé.",
  "Thực sự thì mình đã kiểm tra đi kiểm tra lại cấu hình rất nhiều lần rồi nhưng mà vẫn chưa rõ nguyên nhân gốc rễ nằm ở đâu.",
  "",
  "```go",
  "plan := ResolvePlan(cfg, req, estimatedTokens, reg, lookupCombo)",
  "if plan.Mode == ModeOff {",
  "    return outcome",
  "}",
  "```",
  "",
  "Bạn vui lòng giúp mình xem xét cẩn thận và giải thích ngắn gọn bước sửa tối thiểu để khắc phục lỗi này giúp mình với nhé, cảm ơn bạn rất nhiều.",
].join("\n");

const SAMPLE_JSON_ARRAY = JSON.stringify(
  {
    model: "gpt-4o",
    messages: [
      { role: "user", content: "Summarize the failing accounts from this snapshot." },
      {
        role: "tool",
        tool_call_id: "call_rows_1",
        content: JSON.stringify(
          Array.from({ length: 12 }, (_, i) => ({
            id: `acct-${String(i + 1).padStart(2, "0")}`,
            provider: i % 2 === 0 ? "claude" : "gemini",
            region: i % 3 === 0 ? "us-east" : "ap-southeast",
            status: i === 7 ? "error" : "ok",
            requests_24h: 120 + i * 15,
            quota_pct: 15 + i * 6,
          })),
        ),
      },
    ],
  },
  null,
  2,
);

function parseStudioInput(
  rawInput: string,
): { body?: unknown; text?: string } {
  const trimmed = rawInput.trim();
  if (trimmed.startsWith("{")) {
    try {
      const parsed: unknown = JSON.parse(trimmed);
      if (
        typeof parsed === "object" &&
        parsed !== null &&
        !Array.isArray(parsed) &&
        ("messages" in parsed || "input" in parsed)
      ) {
        return { body: parsed };
      }
    } catch {
      // Fall back to plain text payload when input is not valid JSON.
    }
  }
  return { text: rawInput };
}

function formatHourShort(iso: string): string {
  if (!iso) return "";
  const tIdx = iso.indexOf("T");
  if (tIdx >= 0 && iso.length >= tIdx + 6) {
    return iso.slice(tIdx + 1, tIdx + 6);
  }
  return iso.slice(-5);
}

async function fetchPlainTextRawOutput(pointerId: string): Promise<string> {
  const res = await fetch(
    `/api/hub/compression/rtk/raw-output/${encodeURIComponent(pointerId)}`,
    { credentials: "same-origin" },
  );
  const bodyText = await res.text();
  if (!res.ok) {
    let msg = bodyText || `HTTP ${res.status}`;
    try {
      const parsed: unknown = JSON.parse(bodyText);
      if (
        typeof parsed === "object" &&
        parsed !== null &&
        "error" in parsed &&
        typeof (parsed as { error?: { message?: unknown } }).error?.message === "string"
      ) {
        msg = String((parsed as { error: { message: string } }).error.message);
      }
    } catch {
      // Keep raw error text.
    }
    throw new Error(msg);
  }
  return bodyText;
}

export function CompressionStudioPanel({
  settingsView,
  combos,
}: CompressionPanelCommonProps) {
  const { t, lang, locale } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const { pushToast } = useToast();

  const [innerTab, setInnerTab] = useState<"studio" | "analytics">("studio");

  // Studio state
  const [protocol, setProtocol] = useState<CompressionProtocol>("openai_chat");
  const [targetSelection, setTargetSelection] = useState("");
  const [riskGateEnabled, setRiskGateEnabled] = useState<boolean>(
    settingsView?.config.guardrails.risk_gate.enabled ?? true,
  );
  const [fidelityGateEnabled, setFidelityGateEnabled] = useState<boolean>(
    settingsView?.config.guardrails.fidelity_gate.enabled ?? true,
  );
  const [studioInput, setStudioInput] = useState(SAMPLE_TOOL_LOG_JSON);
  const [previewing, setPreviewing] = useState(false);
  const [previewResult, setPreviewResult] = useState<PreviewResponse | null>(null);
  const [preservedOpen, setPreservedOpen] = useState(true);
  const [comparing, setComparing] = useState(false);
  const [compareResult, setCompareResult] = useState<CompareResponse | null>(null);
  const [compareSortKey, setCompareSortKey] = useState<CompareSortKey>("tokens_saved");
  const [compareSortDir, setCompareSortDir] = useState<"asc" | "desc">("desc");

  // Analytics & Logs state
  const [since, setSince] = useState<AnalyticsWindow>("24h");
  const [analyticsLoading, setAnalyticsLoading] = useState(false);
  const [analytics, setAnalytics] = useState<AnalyticsSnapshot | null>(null);
  const [logs, setLogs] = useState<EventLogRow[]>([]);
  const [clearConfirmOpen, setClearConfirmOpen] = useState(false);
  const [clearingLogs, setClearingLogs] = useState(false);

  // Raw Output Drawer state
  const rawDrawerReqRef = useRef(0);
  const [activePointer, setActivePointer] = useState<RawOutputPointer | null>(null);
  const [rawLoading, setRawLoading] = useState(false);
  const [rawContent, setRawContent] = useState("");
  const [rawError, setRawError] = useState("");

  useEffect(() => {
    if (!settingsView?.config) return;
    setRiskGateEnabled(settingsView.config.guardrails.risk_gate.enabled);
    setFidelityGateEnabled(settingsView.config.guardrails.fidelity_gate.enabled);
  }, [settingsView?.config]);

  const engines = useMemo(
    () => (settingsView?.engines?.length ? settingsView.engines : FALLBACK_ENGINES),
    [settingsView?.engines],
  );
  const engineLabelMap = useMemo(
    () =>
      new Map(
        engines.map((e) => [
          e.id,
          ENGINE_LABEL_KEYS[e.id] ? t(ENGINE_LABEL_KEYS[e.id]) : e.label,
        ]),
      ),
    [engines, t],
  );
  const localizedMode = (mode: string) => {
    const k = COMPRESSION_MODE_LABEL_KEYS[mode as keyof typeof COMPRESSION_MODE_LABEL_KEYS];
    return k ? t(k) : mode;
  };
  const localizedSource = (source: string) => {
    const k = PLAN_SOURCE_LABEL_KEYS[source];
    return k ? t(k) : source;
  };
  const localizedComboName = (id: string, fallback: string, isBuiltin?: boolean) => {
    const k = isBuiltin ? BUILTIN_COMBO_NAME_KEYS[id] : undefined;
    return k ? t(k) : fallback;
  };

  const loadAnalyticsAndLogs = useCallback(
    async (windowRange: AnalyticsWindow) => {
      setAnalyticsLoading(true);
      try {
        const [snapRes, logsRes] = await Promise.all([
          apiRequest<AnalyticsSnapshot>(
            `/api/hub/compression/analytics?since=${encodeURIComponent(windowRange)}`,
          ),
          apiRequest<CompressionLogsResponse>("/api/hub/compression/logs?limit=100"),
        ]);
        setAnalytics(snapRes);
        setLogs(logsRes.logs ?? []);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        pushToast(err instanceof Error ? err.message : tRef.current("status.error"), "bad");
      } finally {
        setAnalyticsLoading(false);
      }
    },
    [pushToast],
  );

  useEffect(() => {
    if (innerTab === "analytics") {
      void loadAnalyticsAndLogs(since);
    }
  }, [innerTab, loadAnalyticsAndLogs, since]);

  const buildStudioMergedConfig = () => {
    if (!settingsView?.config) return undefined;
    const cloned = cloneCompressionConfig(settingsView.config);
    cloned.enabled = true;
    cloned.guardrails.risk_gate.enabled = riskGateEnabled;
    cloned.guardrails.fidelity_gate.enabled = fidelityGateEnabled;
    return cloned;
  };

  const handleRunPreview = async () => {
    if (!studioInput.trim()) {
      pushToast(t("hub.compression.studio.inputRequired"), "bad");
      return;
    }
    setPreviewing(true);
    try {
      const payloadPart = parseStudioInput(studioInput);
      const req: PreviewRequest = {
        protocol,
        ...payloadPart,
        ...(buildStudioMergedConfig() ? { config: buildStudioMergedConfig() } : {}),
      };
      if (targetSelection.startsWith("combo:")) {
        req.combo_id = targetSelection.slice(6);
      } else if (targetSelection.startsWith("engine:")) {
        const engId = targetSelection.slice(7) as CompressionEngineId;
        req.pipeline = [{ engine: engId }];
      }
      const res = await apiRequest<PreviewResponse>("/api/hub/compression/preview", {
        method: "POST",
        body: JSON.stringify(req),
      });
      setPreviewResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setPreviewing(false);
    }
  };

  const handleRunCompare = async () => {
    if (!studioInput.trim()) {
      pushToast(t("hub.compression.studio.inputRequired"), "bad");
      return;
    }
    setComparing(true);
    try {
      const payloadPart = parseStudioInput(studioInput);
      const req: CompareRequest = {
        protocol,
        ...payloadPart,
        ...(buildStudioMergedConfig() ? { config: buildStudioMergedConfig() } : {}),
      };
      const res = await apiRequest<CompareResponse>("/api/hub/compression/compare", {
        method: "POST",
        body: JSON.stringify(req),
      });
      setCompareResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setComparing(false);
    }
  };

  const handleToggleSort = (key: CompareSortKey) => {
    if (compareSortKey === key) {
      setCompareSortDir((prev) => (prev === "desc" ? "asc" : "desc"));
    } else {
      setCompareSortKey(key);
      setCompareSortDir(key === "label" || key === "duration_ms" ? "asc" : "desc");
    }
  };

  const sortedCompareRows = useMemo<CompareRow[]>(() => {
    const rows = [...(compareResult?.rows ?? [])];
    const dir = compareSortDir === "asc" ? 1 : -1;
    rows.sort((a, b) => {
      if (compareSortKey === "label") {
        return a.label.localeCompare(b.label) * dir;
      }
      return (a[compareSortKey] - b[compareSortKey]) * dir;
    });
    return rows;
  }, [compareResult?.rows, compareSortDir, compareSortKey]);

  const diffSummary = useMemo(
    () => summarizeDiffSegments(previewResult?.diff.segments ?? []),
    [previewResult?.diff.segments],
  );

  const hourlyColumns = useMemo<HatchedBarColumn[]>(() => {
    const series = (analytics?.hourly_series ?? []).slice(-24);
    if (series.length === 0) return [];
    let peakVal = -1;
    let peakIdx = -1;
    series.forEach((pt, idx) => {
      if (pt.tokens_saved > peakVal) {
        peakVal = pt.tokens_saved;
        peakIdx = idx;
      }
    });
    return series.map((pt, idx) => ({
      key: `${pt.hour_bucket_ms}-${idx}`,
      label: formatHourShort(pt.hour_iso),
      primary: pt.tokens_saved,
      primaryTag: pt.tokens_saved > 0 ? formatCompact(pt.tokens_saved, locale) : undefined,
      hint: `${pt.hour_iso} · ${formatNumber(pt.tokens_saved, locale)} ${t("common.tokens")} (${formatSavingsPct(pt.avg_savings_pct)}) · ${formatNumber(pt.compressed_count, locale)}/${formatNumber(pt.requests, locale)}`,
      highlight: idx === peakIdx && peakVal > 0,
    }));
  }, [analytics?.hourly_series, locale, t]);

  const maxEngineSaved = useMemo(
    () => Math.max(1, ...(analytics?.by_engine ?? []).map((r) => r.tokens_saved)),
    [analytics?.by_engine],
  );
  const maxProviderSaved = useMemo(
    () => Math.max(1, ...(analytics?.by_provider ?? []).map((r) => r.tokens_saved)),
    [analytics?.by_provider],
  );

  const handleClearLogsConfirm = async () => {
    setClearingLogs(true);
    try {
      await apiRequest<{ cleared: boolean }>("/api/hub/compression/logs", {
        method: "DELETE",
      });
      setClearConfirmOpen(false);
      pushToast(t("hub.compression.analytics.logsCleared"), "ok");
      await loadAnalyticsAndLogs(since);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setClearingLogs(false);
    }
  };

  const handleOpenRawDrawer = async (pointer: RawOutputPointer) => {
    const reqId = ++rawDrawerReqRef.current;
    setActivePointer(pointer);
    setRawContent("");
    setRawError("");
    setRawLoading(true);
    try {
      const plain = await fetchPlainTextRawOutput(pointer.id);
      if (rawDrawerReqRef.current !== reqId) return;
      setRawContent(plain);
    } catch (err) {
      if (rawDrawerReqRef.current !== reqId) return;
      setRawError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      if (rawDrawerReqRef.current === reqId) {
        setRawLoading(false);
      }
    }
  };

  const handleCopyRaw = async () => {
    if (!rawContent) return;
    const ok = await copyText(rawContent);
    pushToast(ok ? t("common.copied") : t("common.copyFailed"), ok ? "ok" : "bad");
  };

  return (
    <div className="flex flex-col gap-2.5 pb-4">
      {/* Inner Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div
          role="tablist"
          aria-label={t("hub.compression.tab.studio")}
          className="seg-track inline-flex rounded-[var(--r-md)] p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={innerTab === "studio"}
            onClick={() => setInnerTab("studio")}
            className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
              innerTab === "studio" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.compression.studio.tabStudio")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={innerTab === "analytics"}
            onClick={() => setInnerTab("analytics")}
            className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
              innerTab === "analytics" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <BarChart3 className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.compression.studio.tabAnalytics")}</span>
          </button>
        </div>

        {innerTab === "analytics" && (
          <div className="flex flex-wrap items-center gap-2">
            <div className="seg-track inline-flex rounded-[var(--r-md)] p-0.5">
              {(
                [
                  ["24h", "hub.compression.analytics.range24h"],
                  ["7d", "hub.compression.analytics.range7d"],
                  ["30d", "hub.compression.analytics.range30d"],
                  ["all", "hub.compression.analytics.rangeAll"],
                ] as const
              ).map(([val, key]) => (
                <button
                  key={val}
                  type="button"
                  onClick={() => setSince(val)}
                  className={`h-7 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
                    since === val ? "seg-tab-active font-semibold" : "seg-tab"
                  }`}
                >
                  {t(key)}
                </button>
              ))}
            </div>

            <button
              type="button"
              disabled={analyticsLoading}
              onClick={() => void loadAnalyticsAndLogs(since)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${analyticsLoading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{t("common.refresh")}</span>
            </button>

            <button
              type="button"
              onClick={() => setClearConfirmOpen(true)}
              className="btn-danger inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.compression.analytics.clearLogs")}</span>
            </button>
          </div>
        )}
      </div>

      {/* STUDIO VIEW */}
      {innerTab === "studio" && (
        <div className="flex flex-col gap-2.5">
          {/* Controls + Editor */}
          <section className="panel-surface p-3 space-y-2.5">
            <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-[1fr_1.2fr_auto] gap-2.5 items-end">
              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.studio.protocol")}
                </span>
                <select
                  value={protocol}
                  onChange={(e) => setProtocol(e.target.value as CompressionProtocol)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="openai_chat">
                    {t("hub.compression.studio.protocol.openai_chat")}
                  </option>
                  <option value="anthropic_messages">
                    {t("hub.compression.studio.protocol.anthropic_messages")}
                  </option>
                  <option value="openai_responses">
                    {t("hub.compression.studio.protocol.openai_responses")}
                  </option>
                </select>
              </label>

              <label className="space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.studio.target")}
                </span>
                <select
                  value={targetSelection}
                  onChange={(e) => setTargetSelection(e.target.value)}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="">{t("hub.compression.studio.targetDefault")}</option>
                  {combos.length > 0 && (
                    <optgroup label={t("hub.compression.studio.targetComboGroup")}>
                      {combos.map((c) => (
                        <option key={c.id} value={`combo:${c.id}`}>
                          {localizedComboName(c.id, c.name, c.is_builtin)}
                        </option>
                      ))}
                    </optgroup>
                  )}
                  <optgroup label={t("hub.compression.studio.targetEngineGroup")}>
                    {engines.map((eng) => (
                      <option key={eng.id} value={`engine:${eng.id}`}>
                        {engineLabelMap.get(eng.id) ?? eng.label}
                      </option>
                    ))}
                  </optgroup>
                </select>
              </label>

              <div className="flex flex-wrap items-center gap-3 pb-1">
                <label className="inline-flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={riskGateEnabled}
                    onChange={(e) => setRiskGateEnabled(e.target.checked)}
                  />
                  <span>{t("hub.compression.settings.riskGate")}</span>
                </label>
                <label className="inline-flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    checked={fidelityGateEnabled}
                    onChange={(e) => setFidelityGateEnabled(e.target.checked)}
                  />
                  <span>{t("hub.compression.settings.fidelityGate")}</span>
                </label>
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => {
                    setProtocol("openai_chat");
                    setStudioInput(SAMPLE_TOOL_LOG_JSON);
                  }}
                  className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
                >
                  {t("hub.compression.studio.sampleToolLog")}
                </button>
                <button
                  type="button"
                  onClick={() => setStudioInput(SAMPLE_VI_PROMPT)}
                  className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
                >
                  {t("hub.compression.studio.sampleViPrompt")}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setProtocol("openai_chat");
                    setStudioInput(SAMPLE_JSON_ARRAY);
                  }}
                  className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
                >
                  {t("hub.compression.studio.sampleJsonArray")}
                </button>
              </div>

              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={previewing || comparing}
                  onClick={() => void handleRunCompare()}
                  className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
                >
                  <Layers className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>
                    {comparing
                      ? t("hub.compression.studio.comparing")
                      : t("hub.compression.studio.compareBtn")}
                  </span>
                </button>
                <button
                  type="button"
                  disabled={previewing || comparing}
                  onClick={() => void handleRunPreview()}
                  className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
                >
                  <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>
                    {previewing
                      ? t("hub.compression.studio.previewing")
                      : t("hub.compression.studio.previewBtn")}
                  </span>
                </button>
              </div>
            </div>

            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.studio.inputLabel")}
              </span>
              <textarea
                rows={7}
                value={studioInput}
                onChange={(e) => setStudioInput(e.target.value)}
                placeholder={t("hub.compression.studio.inputPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-2 font-mono text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>
          </section>

          {/* Preview Results */}
          {previewResult && (
            <div className="flex flex-col gap-2.5">
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
                <MetricCard
                  compact
                  label={t("hub.compression.studio.kpiOrigComp")}
                  value={`${formatNumber(previewResult.original_tokens, locale)} → ${formatNumber(previewResult.compressed_tokens, locale)}`}
                  icon={<Minimize2 className="h-3.5 w-3.5" strokeWidth={1.75} />}
                />
                <MetricCard
                  compact
                  tone={previewResult.tokens_saved > 0 ? "ok" : "default"}
                  label={t("hub.compression.studio.kpiSavings")}
                  value={formatSavingsPct(previewResult.savings_pct)}
                  sub={`-${formatNumber(previewResult.tokens_saved, locale)} ${t("common.tokens")}`}
                  icon={<Percent className="h-3.5 w-3.5" strokeWidth={1.75} />}
                />
                <MetricCard
                  compact
                  label={t("hub.compression.studio.kpiDuration")}
                  value={formatDurationMs(previewResult.duration_ms)}
                  icon={<Clock className="h-3.5 w-3.5" strokeWidth={1.75} />}
                />
                <MetricCard
                  compact
                  label={t("hub.compression.studio.kpiPreserved")}
                  value={formatNumber(previewResult.preserved_block_count, locale)}
                  icon={<Shield className="h-3.5 w-3.5" strokeWidth={1.75} />}
                />
              </div>

              {/* Guardrail & Output Style Tags */}
              <div className="panel-surface px-3 py-2 flex flex-wrap items-center gap-1.5">
                <StatusTag tone="ink">
                  {localizedMode(previewResult.mode)} · {localizedSource(previewResult.source)}
                </StatusTag>
                <StatusTag tone={previewResult.risk_masked_count > 0 ? "warn" : "ok"}>
                  {t("hub.compression.studio.riskMasked", previewResult.risk_masked_count)}
                </StatusTag>
                <StatusTag
                  tone={previewResult.fidelity_rejected_count > 0 ? "warn" : "ok"}
                >
                  {t(
                    "hub.compression.studio.fidelityRejected",
                    previewResult.fidelity_rejected_count,
                  )}
                </StatusTag>
                {previewResult.fallback_applied && (
                  <StatusTag tone="bad">
                    {t("hub.compression.studio.fallbackApplied")}
                  </StatusTag>
                )}
                {(previewResult.output_styles_applied ?? []).length > 0 && (
                  <StatusTag tone="ink">
                    {t(
                      "hub.compression.studio.outputStylesApplied",
                      (previewResult.output_styles_applied ?? [])
                        .map((id) => {
                          const k = OUTPUT_STYLE_LABEL_KEYS[id];
                          return k ? t(k) : id;
                        })
                        .join(", "),
                    )}
                  </StatusTag>
                )}
                {previewResult.output_style_bypass && (
                  <StatusTag tone="neutral">
                    {t(
                      "hub.compression.studio.outputStyleBypass",
                      localizeCompressionReason(previewResult.output_style_bypass, lang),
                    )}
                  </StatusTag>
                )}
              </div>

              {/* Preserved Blocks List */}
              {previewResult.preserved_blocks && previewResult.preserved_blocks.length > 0 && (
                <section className="panel-surface p-3 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <button
                      type="button"
                      onClick={() => setPreservedOpen((prev) => !prev)}
                      aria-expanded={preservedOpen}
                      className="inline-flex items-center gap-1.5 text-left text-xs font-semibold text-[var(--text-1)]"
                    >
                      {preservedOpen ? (
                        <ChevronDown
                          className="h-3.5 w-3.5 text-[var(--text-3)]"
                          strokeWidth={1.75}
                        />
                      ) : (
                        <ChevronRight
                          className="h-3.5 w-3.5 text-[var(--text-3)]"
                          strokeWidth={1.75}
                        />
                      )}
                      <span>{t("hub.compression.studio.preservedListTitle")}</span>
                      <StatusTag tone="neutral">
                        {formatNumber(previewResult.preserved_blocks.length, locale)}
                      </StatusTag>
                    </button>
                    <button
                      type="button"
                      onClick={() => setPreservedOpen((prev) => !prev)}
                      className="btn-secondary inline-flex h-6 items-center px-2 text-[11px]"
                    >
                      {preservedOpen
                        ? t("hub.compression.studio.preservedHide")
                        : t("hub.compression.studio.preservedShow")}
                    </button>
                  </div>

                  {preservedOpen && (
                    <div className="max-h-48 overflow-y-auto space-y-1.5 pr-1">
                      {previewResult.preserved_blocks.map((block, idx) => (
                        <div
                          key={`${block.kind}-${idx}`}
                          className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5"
                        >
                          <span className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums shrink-0 pt-0.5">
                            #{idx + 1}
                          </span>
                          <StatusTag tone="ink" className="shrink-0">
                            {(() => {
                              const k = PRESERVED_BLOCK_KIND_KEYS[block.kind];
                              return k ? t(k) : block.kind || "block";
                            })()}
                          </StatusTag>
                          <code className="min-w-0 flex-1 font-mono text-[11px] leading-snug text-[var(--text-1)] tabular-nums break-all whitespace-pre-wrap">
                            {block.preview}
                          </code>
                        </div>
                      ))}
                    </div>
                  )}
                </section>
              )}

              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5 items-start">
                {/* Per-engine Token Waterfall */}
                <section className="panel-surface p-3 space-y-2.5 min-w-0">
                  <h2 className="text-sm font-semibold text-[var(--text-1)]">
                    {t("hub.compression.studio.waterfallTitle")}
                  </h2>
                  {previewResult.engine_breakdown.length === 0 ? (
                    <p className="text-xs text-[var(--text-3)]">
                      {t("hub.compression.studio.waterfallEmpty")}
                    </p>
                  ) : (
                    <div className="space-y-2">
                      {previewResult.engine_breakdown.map((step, idx) => {
                        const saved = Math.max(
                          0,
                          step.original_tokens - step.compressed_tokens,
                        );
                        return (
                          <div
                            key={`${step.engine}-${idx}`}
                            className="panel-subtle p-2.5 space-y-1.5"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <div className="flex items-center gap-1.5">
                                <span className="text-xs font-semibold text-[var(--text-1)]">
                                  {engineLabelMap.get(step.engine) ?? step.engine}
                                </span>
                                <code className="font-mono text-[10.5px] text-[var(--text-3)]">
                                  {step.engine}
                                </code>
                                {step.rejected && (
                                  <StatusTag tone="warn">
                                    {t(
                                      "hub.compression.studio.stepRejected",
                                      localizeCompressionReason(
                                        step.reject_reason || "fidelity",
                                        lang,
                                      ),
                                    )}
                                  </StatusTag>
                                )}
                              </div>
                              <div className="flex items-center gap-2 font-mono text-[11px] tabular-nums">
                                <span className="text-[var(--text-2)]">
                                  {formatNumber(step.original_tokens, locale)} →{" "}
                                  {formatNumber(step.compressed_tokens, locale)}
                                </span>
                                <StatusTag tone={saved > 0 ? "ok" : "neutral"}>
                                  -{formatSavingsPct(step.savings_percent)}
                                </StatusTag>
                                <span className="text-[var(--text-3)]">
                                  {formatDurationMs(step.duration_ms)}
                                </span>
                              </div>
                            </div>
                            <SegmentedMeter
                              value={saved}
                              max={Math.max(1, previewResult.original_tokens)}
                              segments={12}
                              tone={step.rejected ? "warn" : saved > 0 ? "ok" : "secondary"}
                              size="xs"
                              ariaLabel={step.engine}
                            />
                          </div>
                        );
                      })}
                    </div>
                  )}
                </section>

                {/* Inline Token Diff */}
                <section className="panel-surface p-3 space-y-2.5 min-w-0">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h2 className="text-sm font-semibold text-[var(--text-1)]">
                      {t("hub.compression.studio.diffTitle")}
                    </h2>
                    <div className="flex flex-wrap items-center gap-1">
                      <StatusTag tone="ok">
                        {t("hub.compression.studio.diffAdded", diffSummary.added)}
                      </StatusTag>
                      <StatusTag tone="bad">
                        {t("hub.compression.studio.diffRemoved", diffSummary.removed)}
                      </StatusTag>
                      <StatusTag tone="neutral">
                        {t(
                          "hub.compression.studio.diffUnchanged",
                          diffSummary.unchanged,
                        )}
                      </StatusTag>
                    </div>
                  </div>

                  {previewResult.diff.truncated && (
                    <div className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-xs text-[var(--warn-text)]">
                      {previewResult.diff.warning ||
                        t("hub.compression.studio.diffTruncated")}
                    </div>
                  )}

                  <pre className="m-0 max-h-80 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 font-mono text-[11.5px] leading-relaxed text-[var(--text-1)]">
                    {previewResult.diff.segments.length > 0
                      ? previewResult.diff.segments.map((seg, idx) => {
                          if (seg.type === "removed") {
                            return (
                              <span
                                key={idx}
                                className="rounded-[var(--r-cell)] bg-[var(--bad-bg)] text-[var(--bad-text)] line-through"
                              >
                                {seg.text}
                              </span>
                            );
                          }
                          if (seg.type === "added") {
                            return (
                              <span
                                key={idx}
                                className="rounded-[var(--r-cell)] bg-[var(--ok-bg)] text-[var(--ok-text)]"
                              >
                                {seg.text}
                              </span>
                            );
                          }
                          return <span key={idx}>{seg.text}</span>;
                        })
                      : previewResult.compressed_text}
                  </pre>
                </section>
              </div>
            </div>
          )}

          {/* Compare Table */}
          <section className="panel-surface p-3 space-y-2.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.studio.compareTitle")}
            </h2>
            {sortedCompareRows.length === 0 ? (
              <p className="text-xs text-[var(--text-3)]">
                {t("hub.compression.studio.compareEmpty")}
              </p>
            ) : (
              <div className="overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
                <table className="w-full border-collapse text-left text-xs">
                  <thead className="bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                    <tr className="border-b border-[var(--border-1)]">
                      <th className="px-2.5 py-2">{t("hub.compression.studio.compareKind")}</th>
                      <th className="px-2.5 py-2">
                        <button
                          type="button"
                          onClick={() => handleToggleSort("label")}
                          className="inline-flex items-center gap-1 hover:text-[var(--text-1)]"
                        >
                          <span>{t("hub.compression.studio.compareCandidate")}</span>
                          <ArrowUpDown className="h-3 w-3" strokeWidth={1.75} />
                        </button>
                      </th>
                      <th className="px-2.5 py-2 text-right">
                        {t("hub.compression.studio.compareTokens")}
                      </th>
                      <th className="px-2.5 py-2 text-right">
                        <button
                          type="button"
                          onClick={() => handleToggleSort("savings_pct")}
                          className="inline-flex items-center gap-1 hover:text-[var(--text-1)]"
                        >
                          <span>{t("hub.compression.studio.compareSaved")}</span>
                          <ArrowUpDown className="h-3 w-3" strokeWidth={1.75} />
                        </button>
                      </th>
                      <th className="px-2.5 py-2 text-right">
                        <button
                          type="button"
                          onClick={() => handleToggleSort("duration_ms")}
                          className="inline-flex items-center gap-1 hover:text-[var(--text-1)]"
                        >
                          <span>{t("hub.compression.studio.compareDuration")}</span>
                          <ArrowUpDown className="h-3 w-3" strokeWidth={1.75} />
                        </button>
                      </th>
                      <th className="px-2.5 py-2 text-right">
                        {t("hub.compression.studio.compareFidelity")}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-1)]">
                    {sortedCompareRows.map((row) => (
                      <tr
                        key={`${row.kind}-${row.id}`}
                        className="hover:bg-[var(--surface-2)]/60 transition-colors"
                      >
                        <td className="px-2.5 py-2">
                          <StatusTag tone={row.kind === "combo" ? "ink" : "neutral"}>
                            {row.kind === "combo"
                              ? t("hub.compression.studio.kindCombo")
                              : t("hub.compression.studio.kindEngine")}
                          </StatusTag>
                        </td>
                        <td className="px-2.5 py-2">
                          <span className="font-medium text-[var(--text-1)]">
                            {row.kind === "combo"
                              ? localizedComboName(row.id, row.label, row.id in BUILTIN_COMBO_NAME_KEYS)
                              : (engineLabelMap.get(row.id as CompressionEngineId) ?? row.label)}
                          </span>{" "}
                          <code className="font-mono text-[10.5px] text-[var(--text-3)]">
                            {row.id}
                          </code>
                          {row.error && (
                            <div className="text-[11px] text-[var(--bad-text)]">{row.error}</div>
                          )}
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                          {formatNumber(row.original_tokens, locale)} →{" "}
                          <strong className="text-[var(--text-1)]">
                            {formatNumber(row.compressed_tokens, locale)}
                          </strong>
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums">
                          <StatusTag tone={row.tokens_saved > 0 ? "ok" : "neutral"}>
                            -{formatNumber(row.tokens_saved, locale)} (
                            {formatSavingsPct(row.savings_pct)})
                          </StatusTag>
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                          {formatDurationMs(row.duration_ms)}
                        </td>
                        <td className="px-2.5 py-2 text-right">
                          <div className="inline-flex items-center gap-1">
                            <StatusTag tone={row.lossy ? "warn" : "ok"}>
                              {row.lossy
                                ? t("hub.compression.settings.lossy")
                                : t("hub.compression.settings.lossless")}
                            </StatusTag>
                            {row.fallback_applied && (
                              <StatusTag tone="bad">
                                {t("hub.compression.analytics.fallback")}
                              </StatusTag>
                            )}
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>
      )}

      {/* ANALYTICS & LOGS VIEW */}
      {innerTab === "analytics" && (
        <div className="flex flex-col gap-2.5">
          {/* 6 KPI MetricCard tiles */}
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-6 gap-2.5">
            <MetricCard
              compact
              label={t("hub.compression.analytics.kpiAttempts")}
              value={formatNumber(analytics?.total_attempts ?? 0, locale)}
              icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
            <MetricCard
              compact
              label={t("hub.compression.analytics.kpiCompressed")}
              value={formatNumber(analytics?.compressed_requests ?? 0, locale)}
              icon={<Minimize2 className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
            <MetricCard
              compact
              tone="ok"
              label={t("hub.compression.analytics.kpiTokensSaved")}
              value={formatCompact(analytics?.tokens_saved ?? 0, locale)}
              sub={formatNumber(analytics?.tokens_saved ?? 0, locale)}
              icon={<BarChart3 className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
            <MetricCard
              compact
              label={t("hub.compression.analytics.kpiAvgSavings")}
              value={formatSavingsPct(analytics?.avg_savings_pct ?? 0)}
              icon={<Percent className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
            <MetricCard
              compact
              label={t("hub.compression.analytics.kpiAvgDuration")}
              value={formatDurationMs(analytics?.avg_duration_ms ?? 0)}
              icon={<Clock className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
            <MetricCard
              compact
              tone={(analytics?.validation_fallbacks ?? 0) > 0 ? "warn" : "default"}
              label={t("hub.compression.analytics.kpiFallbacks")}
              value={formatNumber(analytics?.validation_fallbacks ?? 0, locale)}
              icon={<AlertTriangle className="h-3.5 w-3.5" strokeWidth={1.75} />}
            />
          </div>

          {/* Hourly HatchedBarChart */}
          <section className="panel-surface p-3 space-y-2.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.analytics.hourlyTitle")}
            </h2>
            <HatchedBarChart
              columns={hourlyColumns}
              primaryLabel={t("hub.compression.analytics.hourlyPrimary")}
              emptyText={t("hub.compression.analytics.hourlyEmpty")}
              heightClass="h-[168px]"
            />
          </section>

          {/* By-Engine & By-Provider Breakdown */}
          <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5 items-start">
            <section className="panel-surface p-3 space-y-2.5 min-w-0">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.analytics.byEngineTitle")}
              </h2>
              {(analytics?.by_engine ?? []).length === 0 ? (
                <p className="text-xs text-[var(--text-3)]">{t("common.noData")}</p>
              ) : (
                <div className="overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead className="bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                      <tr className="border-b border-[var(--border-1)]">
                        <th className="px-2.5 py-2">{t("hub.compression.settings.colEngine")}</th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colCalls")}
                        </th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colSaved")}
                        </th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colAvgPct")}
                        </th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colAvgMs")}
                        </th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-1)]">
                      {(analytics?.by_engine ?? []).map((row) => (
                        <tr key={row.engine}>
                          <td className="px-2.5 py-2">
                            <div className="space-y-1">
                              <div className="flex items-center gap-1.5">
                                <span className="font-medium text-[var(--text-1)]">
                                  {engineLabelMap.get(row.engine) ?? row.engine}
                                </span>
                                {row.rejected_count > 0 && (
                                  <StatusTag tone="warn">
                                    {t("hub.compression.analytics.colRejected")}:{" "}
                                    {row.rejected_count}
                                  </StatusTag>
                                )}
                              </div>
                              <SegmentedMeter
                                value={row.tokens_saved}
                                max={maxEngineSaved}
                                segments={8}
                                tone="ok"
                                size="xs"
                                ariaLabel={row.engine}
                              />
                            </div>
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                            {formatNumber(row.calls, locale)}
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-1)]">
                            {formatNumber(row.tokens_saved, locale)}
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--ok-text)]">
                            {formatSavingsPct(row.avg_savings_pct)}
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-3)]">
                            {formatDurationMs(row.avg_duration_ms)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>

            <section className="panel-surface p-3 space-y-2.5 min-w-0">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.analytics.byProviderTitle")}
              </h2>
              {(analytics?.by_provider ?? []).length === 0 ? (
                <p className="text-xs text-[var(--text-3)]">{t("common.noData")}</p>
              ) : (
                <div className="overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead className="bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                      <tr className="border-b border-[var(--border-1)]">
                        <th className="px-2.5 py-2">{t("common.provider")}</th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colRequests")}
                        </th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colSaved")}
                        </th>
                        <th className="px-2.5 py-2 text-right">
                          {t("hub.compression.analytics.colAvgPct")}
                        </th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-1)]">
                      {(analytics?.by_provider ?? []).map((row) => (
                        <tr key={row.provider || "unknown"}>
                          <td className="px-2.5 py-2">
                            <div className="space-y-1">
                              <span className="font-mono font-medium text-[var(--text-1)]">
                                {row.provider || "—"}
                              </span>
                              <SegmentedMeter
                                value={row.tokens_saved}
                                max={maxProviderSaved}
                                segments={8}
                                tone="primary"
                                size="xs"
                                ariaLabel={row.provider || "provider"}
                              />
                            </div>
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)]">
                            {formatNumber(row.compressed_count, locale)} /{" "}
                            {formatNumber(row.requests, locale)}
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-1)]">
                            {formatNumber(row.tokens_saved, locale)}
                          </td>
                          <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--ok-text)]">
                            {formatSavingsPct(row.avg_savings_pct)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          </div>

          {/* Recent Compression Logs Table */}
          <section className="panel-surface p-3 space-y-2.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.analytics.logsTitle")}
            </h2>
            {logs.length === 0 ? (
              <p className="text-xs text-[var(--text-3)]">
                {analyticsLoading ? t("common.loading") : t("common.noData")}
              </p>
            ) : (
              <div className="overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)]">
                <table className="w-full border-collapse text-left text-xs">
                  <thead className="bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-2)]">
                    <tr className="border-b border-[var(--border-1)]">
                      <th className="px-2.5 py-2">{t("hub.compression.analytics.colTime")}</th>
                      <th className="px-2.5 py-2">{t("hub.compression.analytics.colTarget")}</th>
                      <th className="px-2.5 py-2">{t("hub.compression.analytics.colMode")}</th>
                      <th className="px-2.5 py-2 text-right">
                        {t("hub.compression.analytics.colTokens")}
                      </th>
                      <th className="px-2.5 py-2 text-right">
                        {t("hub.compression.analytics.colSavedPct")}
                      </th>
                      <th className="px-2.5 py-2 text-right">{t("common.duration")}</th>
                      <th className="px-2.5 py-2 text-right">
                        {t("hub.compression.analytics.colStatus")}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-1)]">
                    {logs.map((row) => (
                      <tr
                        key={row.id}
                        className="hover:bg-[var(--surface-2)]/60 transition-colors"
                      >
                        <td className="px-2.5 py-2 font-mono text-[11px] text-[var(--text-3)] tabular-nums whitespace-nowrap">
                          {formatDateTime(new Date(row.timestamp_ms).toISOString(), locale)}
                        </td>
                        <td className="px-2.5 py-2">
                          <div className="font-mono text-[11.5px] text-[var(--text-1)]">
                            {row.provider || "—"}
                          </div>
                          <div className="font-mono text-[10.5px] text-[var(--text-3)] truncate max-w-[220px]">
                            {row.model || "—"}
                          </div>
                        </td>
                        <td className="px-2.5 py-2">
                          <div className="flex flex-wrap items-center gap-1">
                            <StatusTag tone="neutral">{localizedMode(row.mode)}</StatusTag>
                            {row.source && (
                              <span className="text-[10.5px] text-[var(--text-3)]">
                                {localizedSource(row.source)}
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {formatNumber(row.original_tokens, locale)} →{" "}
                          <strong className="text-[var(--text-1)]">
                            {formatNumber(row.compressed_tokens, locale)}
                          </strong>
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                          <StatusTag tone={row.tokens_saved > 0 ? "ok" : "neutral"}>
                            -{formatSavingsPct(row.savings_pct)}
                          </StatusTag>
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono tabular-nums text-[var(--text-3)] whitespace-nowrap">
                          {formatDurationMs(row.duration_ms)}
                        </td>
                        <td className="px-2.5 py-2 text-right whitespace-nowrap">
                          <div className="inline-flex flex-wrap items-center justify-end gap-1">
                            {row.fallback_applied ? (
                              <StatusTag tone="bad">
                                {t("hub.compression.analytics.fallback")}
                              </StatusTag>
                            ) : row.skip_reason ? (
                              <StatusTag tone="neutral">
                                {t("hub.compression.analytics.skipped")}:{" "}
                                {localizeCompressionReason(row.skip_reason, lang)}
                              </StatusTag>
                            ) : (
                              <StatusTag tone="ok">
                                {t("hub.compression.analytics.ok")}
                              </StatusTag>
                            )}
                            {(row.raw_output_pointers ?? []).map((ptr) => (
                              <button
                                key={ptr.id}
                                type="button"
                                onClick={() => void handleOpenRawDrawer(ptr)}
                                className="btn-secondary inline-flex h-6 items-center gap-1 px-1.5 text-[11px]"
                              >
                                <FileText className="h-3 w-3" strokeWidth={1.75} />
                                <span>{t("hub.compression.analytics.viewRaw")}</span>
                              </button>
                            ))}
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>
      )}

      <ConfirmModal
        open={clearConfirmOpen}
        title={t("hub.compression.analytics.clearLogsTitle")}
        message={t("hub.compression.analytics.clearLogsConfirm")}
        confirmLabel={t("hub.compression.analytics.clearLogs")}
        cancelLabel={t("common.cancel")}
        danger
        busy={clearingLogs}
        onConfirm={() => void handleClearLogsConfirm()}
        onCancel={() => setClearConfirmOpen(false)}
      />

      <Drawer
        open={activePointer !== null}
        title={t("hub.compression.analytics.rawDrawerTitle")}
        subtitle={
          activePointer
            ? `${activePointer.command || activePointer.id} · ${formatCompressionBytes(activePointer.bytes)}`
            : undefined
        }
        onClose={() => {
          rawDrawerReqRef.current += 1;
          setActivePointer(null);
          setRawLoading(false);
        }}
      >
        {activePointer && (
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                <StatusTag tone={activePointer.redacted ? "ok" : "warn"}>
                  {activePointer.redacted
                    ? t("hub.compression.analytics.rawRedacted")
                    : t("hub.compression.analytics.rawUnredacted")}
                </StatusTag>
                <StatusTag tone="neutral">
                  {formatCompressionBytes(activePointer.bytes)}
                </StatusTag>
                {activePointer.sha256 && (
                  <StatusTag tone="neutral">
                    {t("hub.compression.analytics.rawSha", activePointer.sha256.slice(0, 12))}
                  </StatusTag>
                )}
              </div>
              <button
                type="button"
                disabled={!rawContent}
                onClick={() => void handleCopyRaw()}
                className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs disabled:opacity-50"
              >
                <Copy className="h-3 w-3" strokeWidth={1.75} />
                <span>{t("common.copy")}</span>
              </button>
            </div>

            {rawLoading ? (
              <div className="p-6 text-center text-xs text-[var(--text-3)]">
                {t("hub.compression.analytics.rawLoading")}
              </div>
            ) : rawError ? (
              <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] p-3 text-xs text-[var(--bad-text)]">
                {rawError}
              </div>
            ) : (
              <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 font-mono text-[11.5px] leading-relaxed text-[var(--text-1)]">
                {rawContent}
              </pre>
            )}
          </div>
        )}
      </Drawer>
    </div>
  );
}
