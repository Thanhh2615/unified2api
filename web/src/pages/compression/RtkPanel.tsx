import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
} from "react";
import {
  Activity,
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Copy,
  FileCode2,
  Filter,
  Percent,
  Play,
  RefreshCw,
  Save,
  Search,
  Terminal,
  Upload,
} from "lucide-react";
import { apiRequest } from "../../lib/api";
import { copyText, formatNumber } from "../../lib/format";
import { useI18n } from "../../i18n";
import { Badge } from "../../components/Badge";
import { MetricCard } from "../../components/MetricCard";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  AnalyticsSnapshot,
  CompressionConfig,
  CompressionSettingsView,
  RtkDiscoverResult,
  RtkFilterCatalogResponse,
  RtkFilterSummary,
  RtkImportResponse,
  RtkIntensity,
  RtkLearnResult,
  RtkRawOutputRetention,
  RtkTestResponse,
} from "../../types/compression";
import type { CompressionPanelCommonProps } from "./HubCompressionPage";
import { localizeRtkFilterDescription } from "./catalogI18n";
import {
  applyEngineIntensityChange,
  applyEngineToggle,
  cloneCompressionConfig,
  findActiveComboMissingEngine,
  formatCompressionBytes,
  formatSavingsPct,
  groupRtkFiltersByCategory,
  hasCompressionSettingsUnsavedChanges,
  INTENSITY_LABEL_KEYS,
  parseNonNegativeInt,
  RTK_CATEGORY_LABEL_KEYS,
  RTK_CATEGORY_ORDER,
  RTK_INTENSITIES,
  toggleDisabledFilter,
} from "./helpers";

const SAMPLE_GIT_DIFF = `diff --git a/internal/hub/router.go b/internal/hub/router.go
index 1a2b3c4..5d6e7f8 100644
--- a/internal/hub/router.go
+++ b/internal/hub/router.go
@@ -120,7 +120,9 @@ func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
   log.Debug("incoming request")
   log.Debug("checking auth headers")
-  body := readBody(req)
+  body := readCompressedBody(req)
+  w.Header().Set("X-Unified2API-Compression", "mode=stacked")
   return proxy(body)
 }`;

const SAMPLE_NPM_TEST = `> unified2api-web@1.0.0 test
> vitest run

 RUN  v3.2.7 /workspace/web

 ✓ src/lib/__tests__/core.test.ts (29 tests) 110ms
 ✓ src/i18n/i18n.test.ts (9 tests) 88ms
 ✓ src/styles/readability.test.js (15 tests) 12ms
 × src/pages/compression/__tests__/demo.test.ts (1 failed)
   AssertionError: expected 400 to be 200

 Test Files  1 failed | 3 passed (4)
      Tests  1 failed | 53 passed (54)`;

const SAMPLE_DOCKER_BUILD = `#1 [internal] load build definition from Dockerfile
#1 transferring dockerfile: 642B done
#1 DONE 0.0s
#2 [internal] load metadata for docker.io/library/golang:1.24-alpine
#2 DONE 0.8s
#3 [builder 1/4] WORKDIR /app
#3 CACHED
#4 [builder 2/4] COPY go.mod go.sum ./
#4 CACHED
#5 [builder 3/4] RUN go mod download
#5 0.421 go: downloading github.com/pelletier/go-toml/v2 v2.2.3
#5 0.610 go: downloading github.com/glebarez/go-sqlite v1.22.0
#5 DONE 2.1s
#6 [builder 4/4] RUN go build ./cmd/unified2api
#6 DONE 4.3s
#7 exporting to image
#7 naming to docker.io/library/unified2api:latest done
#7 DONE 0.4s`;

export function RtkPanel({
  settingsView,
  combos,
  loading,
  onReloadAll,
  onSettingsUpdated,
  onNavigateTab,
}: CompressionPanelCommonProps) {
  const { t, lang, locale } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<CompressionConfig | null>(null);
  const [viewMode, setViewMode] = useState<"simple" | "advanced">("simple");
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [filters, setFilters] = useState<RtkFilterSummary[]>([]);
  const [diagnostics, setDiagnostics] = useState<string[]>([]);
  const [analytics, setAnalytics] = useState<AnalyticsSnapshot | null>(null);
  const [filterQuery, setFilterQuery] = useState("");
  const [selectedCategory, setSelectedCategory] = useState("all");
  const [saving, setSaving] = useState(false);

  // Live Tester state
  const [testCommand, setTestCommand] = useState("");
  const [testInput, setTestInput] = useState("");
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<RtkTestResponse | null>(null);

  // TOML Import state
  const [tomlContent, setTomlContent] = useState("");
  const [confirmOverwrite, setConfirmOverwrite] = useState(false);
  const [importingAction, setImportingAction] = useState<"validate" | "install" | "">("");
  const [importResult, setImportResult] = useState<RtkImportResponse | null>(null);

  // Discover & Learn state
  const [discovering, setDiscovering] = useState(false);
  const [discoverResult, setDiscoverResult] = useState<RtkDiscoverResult | null>(null);
  const [learnCommand, setLearnCommand] = useState("");
  const [learning, setLearning] = useState(false);
  const [learnResult, setLearnResult] = useState<RtkLearnResult | null>(null);

  useEffect(() => {
    if (!settingsView?.config) return;
    setDraft(cloneCompressionConfig(settingsView.config));
  }, [settingsView]);

  const loadRtkData = useCallback(async () => {
    try {
      const [catalogRes, analyticsRes] = await Promise.all([
        apiRequest<RtkFilterCatalogResponse>("/api/hub/compression/rtk/filters"),
        apiRequest<AnalyticsSnapshot>("/api/hub/compression/analytics?since=7d").catch(
          () => null,
        ),
      ]);
      setFilters(catalogRes.filters ?? []);
      setDiagnostics(catalogRes.diagnostics ?? []);
      if (analyticsRes) setAnalytics(analyticsRes);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : tRef.current("status.error"), "bad");
    }
  }, [pushToast]);

  useEffect(() => {
    void loadRtkData();
  }, [loadRtkData]);

  const handleSwitchViewMode = (next: "simple" | "advanced") => {
    setViewMode(next);
    setCatalogOpen(next === "advanced");
  };

  const hasUnsavedChanges = useMemo(
    () => hasCompressionSettingsUnsavedChanges(settingsView?.config ?? null, draft),
    [draft, settingsView?.config],
  );

  const comboMissingRtk = useMemo(
    () => findActiveComboMissingEngine(draft, combos, "rtk"),
    [combos, draft],
  );

  const disabledSet = useMemo(
    () => new Set((draft?.rtk.disabled_filters ?? []).map((id) => id.trim().toLowerCase())),
    [draft?.rtk.disabled_filters],
  );

  const activeFiltersCount = useMemo(
    () => filters.filter((f) => !disabledSet.has(f.id.trim().toLowerCase())).length,
    [disabledSet, filters],
  );

  const rtkStats = useMemo(() => {
    const row = analytics?.by_engine.find((e) => e.engine === "rtk");
    return {
      requests: row?.calls ?? 0,
      tokensSaved: row?.tokens_saved ?? 0,
      avgSavingsPct: row?.avg_savings_pct ?? 0,
    };
  }, [analytics]);

  const categoryCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const f of filters) {
      const cat = (f.category || "generic").toLowerCase();
      map.set(cat, (map.get(cat) ?? 0) + 1);
    }
    return map;
  }, [filters]);

  const groupedFilters = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    const filtered = filters.filter((f) => {
      if (selectedCategory !== "all" && (f.category || "generic").toLowerCase() !== selectedCategory) {
        return false;
      }
      if (!q) return true;
      return (
        f.id.toLowerCase().includes(q) ||
        f.name.toLowerCase().includes(q) ||
        f.description.toLowerCase().includes(q) ||
        f.category.toLowerCase().includes(q) ||
        (f.command_types ?? []).some((ct) => ct.toLowerCase().includes(q))
      );
    });
    return groupRtkFiltersByCategory(filtered);
  }, [filterQuery, filters, selectedCategory]);

  const updateDraft = (updater: (prev: CompressionConfig) => CompressionConfig) => {
    setDraft((prev) => (prev ? updater(prev) : prev));
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!draft) return;
    setSaving(true);
    try {
      const payload: CompressionConfig = {
        ...draft,
        rtk: {
          ...draft.rtk,
          max_lines_per_result: Math.max(0, Number(draft.rtk.max_lines_per_result) || 0),
          max_chars_per_result: Math.max(0, Number(draft.rtk.max_chars_per_result) || 0),
          deduplicate_threshold: Math.max(2, Number(draft.rtk.deduplicate_threshold) || 3),
          grouping_threshold: Math.max(2, Number(draft.rtk.grouping_threshold) || 3),
          raw_output_max_bytes: Math.max(0, Number(draft.rtk.raw_output_max_bytes) || 1048576),
        },
      };
      const res = await apiRequest<CompressionSettingsView>(
        "/api/hub/compression/settings",
        {
          method: "PUT",
          body: JSON.stringify(payload),
        },
      );
      onSettingsUpdated(res);
      pushToast(t("hub.compression.rtk.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSaving(false);
    }
  };

  const handleRunTest = async () => {
    if (!testInput.trim()) {
      pushToast(t("hub.compression.studio.inputRequired"), "bad");
      return;
    }
    setTesting(true);
    try {
      const res = await apiRequest<RtkTestResponse>("/api/hub/compression/rtk/test", {
        method: "POST",
        body: JSON.stringify({
          text: testInput,
          ...(testCommand.trim() ? { command: testCommand.trim() } : {}),
          ...(draft ? { config: draft.rtk } : {}),
        }),
      });
      setTestResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setTesting(false);
    }
  };

  const handleTomlFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    try {
      const content = await file.text();
      setTomlContent(content);
      setImportResult(null);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      e.target.value = "";
    }
  };

  const handleTomlImport = async (action: "validate" | "install") => {
    if (!tomlContent.trim()) {
      pushToast(t("hub.compression.rtk.tomlRequired"), "bad");
      return;
    }
    setImportingAction(action);
    try {
      const res = await apiRequest<RtkImportResponse>("/api/hub/compression/rtk/import", {
        method: "POST",
        body: JSON.stringify({
          action,
          content: tomlContent,
          overwrite: confirmOverwrite,
        }),
      });
      setImportResult(res);
      if (action === "install") {
        pushToast(t("hub.compression.rtk.importInstalled"), "ok");
        await loadRtkData();
      } else {
        pushToast(t("hub.compression.rtk.importValidated"), "ok");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setImportingAction("");
    }
  };

  const handleDiscover = async () => {
    setDiscovering(true);
    try {
      const res = await apiRequest<RtkDiscoverResult>("/api/hub/compression/rtk/discover");
      setDiscoverResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setDiscovering(false);
    }
  };

  const handleLearn = async () => {
    const cmd = learnCommand.trim();
    if (!cmd) {
      pushToast(t("hub.compression.rtk.learnCommandRequired"), "bad");
      return;
    }
    setLearning(true);
    try {
      const res = await apiRequest<RtkLearnResult>(
        `/api/hub/compression/rtk/learn?command=${encodeURIComponent(cmd)}`,
      );
      setLearnResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setLearning(false);
    }
  };

  const handleCopyText = async (value: string) => {
    const ok = await copyText(value);
    pushToast(ok ? t("common.copied") : t("common.copyFailed"), ok ? "ok" : "bad");
  };

  if (!draft) {
    return (
      <div className="panel-surface p-6 text-center text-xs text-[var(--text-3)]">
        {loading ? t("common.loading") : t("common.noData")}
      </div>
    );
  }

  const globalDisabled = !settingsView?.config.enabled;

  return (
    <div className="flex flex-col gap-2.5 pb-4">
      {globalDisabled && (
        <div className="panel-surface border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--warn-text)]">
          <div className="flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-4 w-4 shrink-0" strokeWidth={1.75} />
            <span>{t("hub.compression.globalOffWarning")}</span>
          </div>
          <button
            type="button"
            onClick={() => onNavigateTab("settings")}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium shrink-0"
          >
            <span>{t("hub.compression.openSettings")}</span>
            <ArrowUpRight className="h-3 w-3" strokeWidth={1.75} />
          </button>
        </div>
      )}

      {/* 4 KPI Tiles */}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
        <MetricCard
          compact
          tone="ok"
          label={t("hub.compression.rtk.kpiTokensSaved")}
          value={formatNumber(rtkStats.tokensSaved, locale)}
          icon={<Terminal className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          label={t("hub.compression.rtk.kpiActiveFilters")}
          value={`${activeFiltersCount}/${filters.length}`}
          icon={<Filter className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          label={t("hub.compression.rtk.kpiRequests7d")}
          value={formatNumber(rtkStats.requests, locale)}
          icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
        <MetricCard
          compact
          label={t("hub.compression.rtk.kpiAvgSavings")}
          value={formatSavingsPct(rtkStats.avgSavingsPct)}
          icon={<Percent className="h-3.5 w-3.5" strokeWidth={1.75} />}
        />
      </div>

      {/* Mode Switcher + Config Save Bar */}
      <form onSubmit={handleSave} className="flex flex-col gap-2.5">
        <section className="panel-surface p-3 flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-3">
            <div
              role="tablist"
              aria-label={t("hub.compression.rtk.configTitle")}
              className="seg-track inline-flex rounded-[var(--r-md)] p-0.5"
            >
              {(["simple", "advanced"] as const).map((mode) => {
                const selected = viewMode === mode;
                return (
                  <button
                    key={mode}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    onClick={() => handleSwitchViewMode(mode)}
                    className={`inline-flex h-7 items-center rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
                      selected ? "seg-tab-active font-semibold" : "seg-tab"
                    }`}
                  >
                    {mode === "simple"
                      ? t("hub.compression.rtk.viewSimple")
                      : t("hub.compression.rtk.viewAdvanced")}
                  </button>
                );
              })}
            </div>

            <label className="inline-flex items-center gap-2 text-xs font-medium text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.enabled}
                onChange={(e) => {
                  const checked = e.target.checked;
                  updateDraft((prev) =>
                    applyEngineToggle(prev, "rtk", checked, prev.rtk.intensity),
                  );
                }}
              />
              <span>{t("hub.compression.rtk.enabled")}</span>
            </label>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {hasUnsavedChanges && (
              <Badge tone="warn" dot={false}>
                {t("common.unsaved")}
              </Badge>
            )}
            <button
              type="button"
              disabled={loading || saving}
              onClick={() => void Promise.all([onReloadAll(), loadRtkData()])}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{t("common.refresh")}</span>
            </button>
            <button
              type="submit"
              disabled={saving}
              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
            >
              <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{saving ? t("common.saving") : t("common.save")}</span>
            </button>
          </div>
        </section>

        {comboMissingRtk && (
          <div className="rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2.5 py-1.5 text-xs text-[var(--accent-text)]">
            {t("hub.compression.rtk.activeComboNotice", comboMissingRtk.name)}
          </div>
        )}

        {/* Configuration Card */}
        <section className="panel-surface p-3 space-y-3">
          <div className="space-y-0.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.rtk.configTitle")}
            </h2>
            <p className="text-xs text-[var(--text-2)]">
              {t("hub.compression.rtk.configDesc")}
            </p>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.intensity")}
              </span>
              <select
                value={draft.rtk.intensity}
                onChange={(e) => {
                  const nextIntensity = e.target.value as RtkIntensity;
                  updateDraft((prev) =>
                    applyEngineIntensityChange(prev, "rtk", nextIntensity),
                  );
                }}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                {RTK_INTENSITIES.map((lvl) => (
                  <option key={lvl} value={lvl}>
                    {t(INTENSITY_LABEL_KEYS[lvl])}
                  </option>
                ))}
              </select>
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.maxLines")}
              </span>
              <input
                type="number"
                min={0}
                step={10}
                value={draft.rtk.max_lines_per_result}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      max_lines_per_result: parseNonNegativeInt(e.target.value, 0),
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
              <span className="block text-[11px] text-[var(--text-3)]">
                {t("hub.compression.rtk.maxLinesHint")}
              </span>
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.maxChars")}
              </span>
              <input
                type="number"
                min={0}
                step={500}
                value={draft.rtk.max_chars_per_result}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      max_chars_per_result: parseNonNegativeInt(e.target.value, 0),
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.deduplicateThreshold")}
              </span>
              <input
                type="number"
                min={2}
                max={100}
                value={draft.rtk.deduplicate_threshold}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      deduplicate_threshold: Math.max(
                        2,
                        parseNonNegativeInt(e.target.value, 3),
                      ),
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.groupingThreshold")}
              </span>
              <input
                type="number"
                min={2}
                max={100}
                value={draft.rtk.grouping_threshold}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      grouping_threshold: Math.max(
                        2,
                        parseNonNegativeInt(e.target.value, 3),
                      ),
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.rawRetention")}
              </span>
              <select
                value={draft.rtk.raw_output_retention}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      raw_output_retention: e.target.value as RtkRawOutputRetention,
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="never">{t("hub.compression.rtk.rawRetention.never")}</option>
                <option value="failures">
                  {t("hub.compression.rtk.rawRetention.failures")}
                </option>
                <option value="always">
                  {t("hub.compression.rtk.rawRetention.always")}
                </option>
              </select>
            </label>

            <label className="space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.rawMaxBytes")}
              </span>
              <input
                type="number"
                min={0}
                step={65536}
                value={draft.rtk.raw_output_max_bytes}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: {
                      ...prev.rtk,
                      raw_output_max_bytes: parseNonNegativeInt(e.target.value, 0),
                    },
                  }))
                }
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
              <span className="block font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                {formatCompressionBytes(draft.rtk.raw_output_max_bytes)}
              </span>
            </label>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2 border-t border-[var(--border-1)] pt-2.5">
            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.apply_to_tool_results}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, apply_to_tool_results: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.applyToolResults")}</span>
            </label>

            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.apply_to_code_blocks}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, apply_to_code_blocks: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.applyCodeBlocks")}</span>
            </label>

            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.apply_to_assistant_messages}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, apply_to_assistant_messages: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.applyAssistant")}</span>
            </label>

            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.enable_renderers}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, enable_renderers: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.enableRenderers")}</span>
            </label>

            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.enable_grouping}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, enable_grouping: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.enableGrouping")}</span>
            </label>

            <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={draft.rtk.custom_filters_enabled}
                onChange={(e) =>
                  updateDraft((prev) => ({
                    ...prev,
                    rtk: { ...prev.rtk, custom_filters_enabled: e.target.checked },
                  }))
                }
              />
              <span>{t("hub.compression.rtk.customFiltersEnabled")}</span>
            </label>
          </div>
        </section>
      </form>

      {/* Live RTK Filter Tester */}
      <section className="panel-surface p-3 space-y-2.5">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="space-y-0.5">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.compression.rtk.testerTitle")}
            </h2>
            <p className="text-xs text-[var(--text-2)]">
              {t("hub.compression.rtk.testerDesc")}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => {
                setTestCommand("git diff");
                setTestInput(SAMPLE_GIT_DIFF);
              }}
              className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
            >
              {t("hub.compression.rtk.sampleGitDiff")}
            </button>
            <button
              type="button"
              onClick={() => {
                setTestCommand("npm test");
                setTestInput(SAMPLE_NPM_TEST);
              }}
              className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
            >
              {t("hub.compression.rtk.sampleNpmTest")}
            </button>
            <button
              type="button"
              onClick={() => {
                setTestCommand("docker build .");
                setTestInput(SAMPLE_DOCKER_BUILD);
              }}
              className="btn-secondary inline-flex h-7 items-center px-2 text-xs"
            >
              {t("hub.compression.rtk.sampleDockerBuild")}
            </button>
          </div>
        </div>

        <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start">
          <div className="space-y-2">
            <div className="flex flex-wrap items-end gap-2">
              <label className="flex-1 min-w-[180px] space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("hub.compression.rtk.commandLabel")}
                </span>
                <input
                  type="text"
                  value={testCommand}
                  onChange={(e) => setTestCommand(e.target.value)}
                  placeholder={t("hub.compression.rtk.commandPlaceholder")}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </label>
              <button
                type="button"
                disabled={testing}
                onClick={() => void handleRunTest()}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
              >
                <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>
                  {testing
                    ? t("hub.compression.rtk.testing")
                    : t("hub.compression.rtk.runTest")}
                </span>
              </button>
            </div>

            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.inputLabel")}
              </span>
              <textarea
                rows={7}
                value={testInput}
                onChange={(e) => setTestInput(e.target.value)}
                placeholder={t("hub.compression.rtk.inputPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-2 font-mono text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>
          </div>

          <div className="panel-subtle p-2.5 space-y-2 min-w-0">
            {testResult ? (
              <>
                <div className="flex flex-wrap items-center gap-1.5">
                  <StatusTag tone="ink">
                    {t("hub.compression.rtk.detectedType")}: {testResult.detection.type}
                  </StatusTag>
                  <StatusTag tone="neutral">
                    {t("hub.compression.rtk.confidence")}:{" "}
                    {Math.round((testResult.detection.confidence || 0) * 100)}%
                  </StatusTag>
                  {testResult.filter_id && (
                    <StatusTag tone="ok">
                      {t("hub.compression.rtk.matchedFilter")}: {testResult.filter_id}
                    </StatusTag>
                  )}
                  {testResult.renderer && (
                    <StatusTag tone="neutral">
                      {t("hub.compression.rtk.renderer")}: {testResult.renderer}
                    </StatusTag>
                  )}
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 font-mono text-xs tabular-nums">
                  <span className="text-[var(--text-2)]">
                    {formatNumber(testResult.original_tokens, locale)} →{" "}
                    <strong className="text-[var(--text-1)]">
                      {formatNumber(testResult.compressed_tokens, locale)}
                    </strong>{" "}
                    {t("common.tokens")}
                  </span>
                  <StatusTag tone={testResult.tokens_saved > 0 ? "ok" : "neutral"}>
                    -{formatSavingsPct(testResult.savings_pct)}
                  </StatusTag>
                </div>

                <span className="block text-[11px] font-medium text-[var(--text-2)]">
                  {t("hub.compression.rtk.compressedOutput")}
                </span>
                <pre className="m-0 max-h-52 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)]">
                  {testResult.compressed
                    ? testResult.compressed_text
                    : testResult.compressed_text ||
                      t("hub.compression.rtk.noCompressionNeeded")}
                </pre>
              </>
            ) : (
              <div className="flex h-44 items-center justify-center text-xs text-[var(--text-3)]">
                {t("hub.compression.rtk.inputPlaceholder")}
              </div>
            )}
          </div>
        </div>
      </section>

      {/* 56-Filter Catalog Card */}
      <section className="panel-surface p-3 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => setCatalogOpen((prev) => !prev)}
            className="inline-flex items-center gap-1.5 text-left text-sm font-semibold text-[var(--text-1)]"
            aria-expanded={catalogOpen}
          >
            {catalogOpen ? (
              <ChevronDown className="h-4 w-4 text-[var(--text-3)]" strokeWidth={1.75} />
            ) : (
              <ChevronRight className="h-4 w-4 text-[var(--text-3)]" strokeWidth={1.75} />
            )}
            <span>{t("hub.compression.rtk.catalogTitle")}</span>
            <StatusTag tone="neutral">
              {activeFiltersCount}/{filters.length}
            </StatusTag>
          </button>

          <button
            type="button"
            onClick={() => setCatalogOpen((prev) => !prev)}
            className="btn-secondary inline-flex h-7 items-center px-2.5 text-xs"
          >
            {catalogOpen
              ? t("hub.compression.rtk.hideCatalog")
              : t("hub.compression.rtk.showCatalog")}
          </button>
        </div>

        <p className="text-xs text-[var(--text-2)]">
          {t("hub.compression.rtk.catalogDesc")}
        </p>

        {diagnostics.length > 0 && (
          <div className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] p-2.5 space-y-1 text-xs text-[var(--warn-text)]">
            <div className="font-semibold">{t("hub.compression.rtk.diagnosticsTitle")}</div>
            <ul className="m-0 list-disc pl-4 space-y-0.5 font-mono text-[11px]">
              {diagnostics.map((diag, idx) => (
                <li key={idx}>{diag}</li>
              ))}
            </ul>
          </div>
        )}

        {catalogOpen && (
          <div className="space-y-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[200px]">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                  strokeWidth={1.75}
                />
                <input
                  type="text"
                  value={filterQuery}
                  onChange={(e) => setFilterQuery(e.target.value)}
                  placeholder={t("hub.compression.rtk.searchFilters")}
                  aria-label={t("hub.compression.rtk.searchFilters")}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-2.5 py-1.5 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
                />
              </div>

              <div className="flex flex-wrap gap-1">
                <button
                  type="button"
                  onClick={() => setSelectedCategory("all")}
                  className={`inline-flex h-7 items-center rounded-[var(--r-sm)] px-2 text-xs font-medium tabular-nums ${
                    selectedCategory === "all" ? "btn-soft-blue" : "btn-secondary"
                  }`}
                >
                  {t("hub.compression.rtk.allCategories")} ({filters.length})
                </button>
                {RTK_CATEGORY_ORDER.map((cat) => {
                  const count = categoryCounts.get(cat) ?? 0;
                  if (count === 0) return null;
                  const catKey = RTK_CATEGORY_LABEL_KEYS[cat];
                  return (
                    <button
                      key={cat}
                      type="button"
                      onClick={() => setSelectedCategory(cat)}
                      className={`inline-flex h-7 items-center rounded-[var(--r-sm)] px-2 text-xs tabular-nums ${
                        selectedCategory === cat ? "btn-soft-blue font-semibold" : "btn-secondary"
                      }`}
                    >
                      {catKey ? t(catKey) : cat} ({count})
                    </button>
                  );
                })}
              </div>
            </div>

            {groupedFilters.length === 0 ? (
              <div className="rounded-[var(--r-md)] border border-dashed border-[var(--border-2)] p-4 text-center text-xs text-[var(--text-3)]">
                {t("hub.compression.rtk.noMatchingFilters")}
              </div>
            ) : (
              <div className="max-h-[420px] overflow-y-auto space-y-3 pr-1">
                {groupedFilters.map((group) => {
                  const groupCatKey = RTK_CATEGORY_LABEL_KEYS[group.category];
                  return (
                  <div key={group.category} className="space-y-1.5">
                    <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-1">
                      <span className="text-xs font-semibold text-[var(--text-1)]">
                        {groupCatKey ? t(groupCatKey) : group.category}
                      </span>
                      <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                        {group.filters.length}
                      </span>
                    </div>
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-1.5">
                      {group.filters.map((item) => {
                        const isDisabled = disabledSet.has(item.id.trim().toLowerCase());
                        return (
                          <label
                            key={item.id}
                            className="panel-subtle flex items-start gap-2 px-2.5 py-2 cursor-pointer"
                          >
                            <input
                              type="checkbox"
                              className="u-checkbox mt-0.5 shrink-0"
                              checked={!isDisabled}
                              onChange={() =>
                                updateDraft((prev) => ({
                                  ...prev,
                                  rtk: {
                                    ...prev.rtk,
                                    disabled_filters: toggleDisabledFilter(
                                      prev.rtk.disabled_filters,
                                      item.id,
                                    ),
                                  },
                                }))
                              }
                            />
                            <span className="min-w-0 flex-1">
                              <span className="flex flex-wrap items-center gap-1.5">
                                <span className="text-xs font-medium text-[var(--text-1)]">
                                  {item.name}
                                </span>
                                <code className="font-mono text-[10.5px] text-[var(--text-3)]">
                                  {item.id}
                                </code>
                                <StatusTag
                                  tone={item.source === "builtin" ? "neutral" : "ink"}
                                >
                                  {item.source === "builtin"
                                    ? t("hub.compression.rtk.sourceBuiltin")
                                    : t("hub.compression.rtk.sourceCustom")}
                                </StatusTag>
                                <span className="font-mono text-[10px] text-[var(--text-3)] tabular-nums">
                                  {t("hub.compression.rtk.priorityLabel", item.priority)}
                                </span>
                              </span>
                              {item.description && (
                                <span className="mt-0.5 block text-[11px] leading-snug text-[var(--text-3)]">
                                  {localizeRtkFilterDescription(
                                    item.id,
                                    item.description,
                                    lang,
                                  )}
                                </span>
                              )}
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </section>

      {/* Advanced Cards: TOML Import + Learn & Discover */}
      {viewMode === "advanced" && (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5 items-start">
          {/* RTK TOML v1 Import Card */}
          <section className="panel-surface p-3 space-y-2.5 min-w-0">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="space-y-0.5">
                <h2 className="text-sm font-semibold text-[var(--text-1)]">
                  {t("hub.compression.rtk.importTitle")}
                </h2>
                <p className="text-xs text-[var(--text-2)]">
                  {t("hub.compression.rtk.importDesc")}
                </p>
              </div>
              <label className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium cursor-pointer shrink-0">
                <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("hub.compression.rtk.chooseFile")}</span>
                <input
                  type="file"
                  accept=".toml,.txt"
                  onChange={(e) => void handleTomlFileChange(e)}
                  className="sr-only"
                />
              </label>
            </div>

            <textarea
              rows={7}
              value={tomlContent}
              onChange={(e) => setTomlContent(e.target.value)}
              placeholder={t("hub.compression.rtk.tomlPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-2 font-mono text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]"
            />

            <div className="flex flex-wrap items-center justify-between gap-2">
              <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={confirmOverwrite}
                  onChange={(e) => setConfirmOverwrite(e.target.checked)}
                />
                <span>{t("hub.compression.rtk.confirmOverwrite")}</span>
              </label>

              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={importingAction !== ""}
                  onClick={() => void handleTomlImport("validate")}
                  className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
                >
                  <FileCode2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>
                    {importingAction === "validate"
                      ? t("hub.compression.rtk.validating")
                      : t("hub.compression.rtk.validateBtn")}
                  </span>
                </button>
                <button
                  type="button"
                  disabled={importingAction !== ""}
                  onClick={() => void handleTomlImport("install")}
                  className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-60"
                >
                  <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>
                    {importingAction === "install"
                      ? t("hub.compression.rtk.installing")
                      : t("hub.compression.rtk.installBtn")}
                  </span>
                </button>
              </div>
            </div>

            {importResult && (
              <div className="panel-subtle p-2.5 space-y-2 text-xs">
                <div className="flex flex-wrap items-center gap-1.5">
                  <StatusTag tone={importResult.validation.passed ? "ok" : "bad"}>
                    {importResult.validation.passed
                      ? t("hub.compression.rtk.testPassed")
                      : t("hub.compression.rtk.testFailed")}
                  </StatusTag>
                  <StatusTag tone="neutral">
                    {t(
                      "hub.compression.rtk.filtersFound",
                      importResult.validation.filter_ids.length,
                    )}
                  </StatusTag>
                  {importResult.installed_path && (
                    <StatusTag tone="ink">
                      {t("hub.compression.rtk.installedPath", importResult.installed_path)}
                    </StatusTag>
                  )}
                  {importResult.backup_created && (
                    <StatusTag tone="neutral">
                      {t("hub.compression.rtk.backupCreated")}
                    </StatusTag>
                  )}
                </div>

                {(importResult.validation.outcomes ?? []).length > 0 && (
                  <div className="space-y-1">
                    <div className="text-[11px] font-medium text-[var(--text-2)]">
                      {t("hub.compression.rtk.inlineTests")}
                    </div>
                    <div className="space-y-1 max-h-36 overflow-y-auto">
                      {(importResult.validation.outcomes ?? []).map((oc, idx) => (
                        <div
                          key={`${oc.filter_id}-${oc.test_name}-${idx}`}
                          className="flex items-center justify-between gap-2 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 font-mono text-[11px]"
                        >
                          <span className="truncate text-[var(--text-1)]">
                            {oc.filter_id} · {oc.test_name}
                          </span>
                          <StatusTag tone={oc.passed ? "ok" : "bad"}>
                            {oc.passed
                              ? t("hub.compression.rtk.testPassed")
                              : t("hub.compression.rtk.testFailed")}
                          </StatusTag>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {(importResult.validation.filters_without_tests ?? []).length > 0 && (
                  <p className="text-[11px] text-[var(--warn-text)]">
                    {t(
                      "hub.compression.rtk.filtersWithoutTests",
                      (importResult.validation.filters_without_tests ?? []).join(", "),
                    )}
                  </p>
                )}

                {(importResult.validation.warnings ?? []).length > 0 && (
                  <div className="space-y-0.5 text-[11px] text-[var(--warn-text)]">
                    <div className="font-medium">{t("hub.compression.rtk.warningsTitle")}</div>
                    {(importResult.validation.warnings ?? []).map((w, idx) => (
                      <div key={idx}>{w}</div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </section>

          {/* Learn & Discover Card */}
          <section className="panel-surface p-3 space-y-3 min-w-0">
            <div className="space-y-0.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.compression.rtk.learnDiscoverTitle")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">
                {t("hub.compression.rtk.learnDiscoverDesc")}
              </p>
            </div>

            {/* Discover */}
            <div className="space-y-2">
              <button
                type="button"
                disabled={discovering}
                onClick={() => void handleDiscover()}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
              >
                <Search className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>
                  {discovering
                    ? t("hub.compression.rtk.discovering")
                    : t("hub.compression.rtk.discoverBtn")}
                </span>
              </button>

              {discoverResult && (
                <div className="panel-subtle p-2.5 space-y-2">
                  <div className="font-mono text-[11px] text-[var(--text-2)] tabular-nums">
                    {t(
                      "hub.compression.rtk.discoverSummary",
                      discoverResult.sample_count,
                      discoverResult.candidates.length,
                    )}
                  </div>
                  {discoverResult.candidates.length === 0 ? (
                    <p className="text-xs text-[var(--text-3)]">
                      {t("hub.compression.rtk.discoverEmpty")}
                    </p>
                  ) : (
                    <div className="max-h-44 overflow-y-auto space-y-1.5 pr-1">
                      {discoverResult.candidates.map((cand, idx) => (
                        <div
                          key={idx}
                          className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2 space-y-1"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <StatusTag tone="ink">
                              {t("hub.compression.rtk.hitsLabel", cand.hits)}
                            </StatusTag>
                            <button
                              type="button"
                              onClick={() => void handleCopyText(cand.pattern)}
                              className="btn-secondary inline-flex h-6 items-center gap-1 px-1.5 text-[10.5px]"
                            >
                              <Copy className="h-3 w-3" strokeWidth={1.75} />
                              <span>{t("common.copy")}</span>
                            </button>
                          </div>
                          <div className="font-mono text-[11px] text-[var(--text-1)] break-all">
                            {cand.pattern}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>

            {/* Learn */}
            <div className="space-y-2 border-t border-[var(--border-1)] pt-2.5">
              <div className="flex items-center gap-1.5">
                <input
                  type="text"
                  value={learnCommand}
                  onChange={(e) => setLearnCommand(e.target.value)}
                  placeholder={t("hub.compression.rtk.learnCommandPlaceholder")}
                  aria-label={t("hub.compression.rtk.learnCommandPlaceholder")}
                  className="flex-1 min-w-0 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
                <button
                  type="button"
                  disabled={learning}
                  onClick={() => void handleLearn()}
                  className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium shrink-0 disabled:opacity-60"
                >
                  <FileCode2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>
                    {learning
                      ? t("hub.compression.rtk.learning")
                      : t("hub.compression.rtk.learnBtn")}
                  </span>
                </button>
              </div>

              {learnResult && (
                <div className="panel-subtle p-2.5 space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <StatusTag tone="neutral">
                      {t("hub.compression.rtk.learnSamples", learnResult.sample_count)}
                    </StatusTag>
                    <button
                      type="button"
                      onClick={() =>
                        void handleCopyText(JSON.stringify(learnResult.filter, null, 2))
                      }
                      className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs"
                    >
                      <Copy className="h-3 w-3" strokeWidth={1.75} />
                      <span>{t("hub.compression.rtk.copyJson")}</span>
                    </button>
                  </div>
                  <pre className="m-0 max-h-48 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--text-1)]">
                    {JSON.stringify(learnResult.filter, null, 2)}
                  </pre>
                </div>
              )}
            </div>
          </section>
        </div>
      )}
    </div>
  );
}
