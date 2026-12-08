import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type FormEvent,
} from "react";
import { RefreshCw } from "lucide-react";
import { opencodeApi } from "../api";
import type {
  OpenCodeDebugInferenceResult,
  OpenCodeDebugModelsResponse,
  OpenCodeMonitorResponse,
} from "../types";
import { buildPlaygroundTemplate } from "../helpers";
import { opencodeLogStore } from "../logStore";
import { useI18n } from "../../../i18n";
import type { SelectOption } from "../../../components/SearchableSelect";
import { useToast } from "../../../components/Toast";
import {
  DiagnosticsPlaygroundTab,
  DiagnosticsRouteTab,
  type ProtocolId,
  type RouteFilterMode,
} from "./DiagnosticsInteractiveTabs";
import { DiagnosticsLedgerTab, DiagnosticsLogsTab } from "./DiagnosticsObservabilityTabs";

type DiagTab = "playground" | "ledger" | "logs" | "route";

export function OpenCodeDiagnosticsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [tab, setTab] = useState<DiagTab>("playground");
  const [livePoll, setLivePoll] = useState(true);
  const [debugData, setDebugData] = useState<OpenCodeDebugModelsResponse | null>(null);
  const [monitorData, setMonitorData] = useState<OpenCodeMonitorResponse | null>(null);
  const [loading, setLoading] = useState(false);

  const [protocol, setProtocol] = useState<ProtocolId>("chat");
  const [selectedModel, setSelectedModel] = useState("");
  const [selectedKey, setSelectedKey] = useState("auto");
  const [selectedRelay, setSelectedRelay] = useState("auto");
  const [bodyText, setBodyText] = useState("");
  const [running, setRunning] = useState(false);
  const [runStatus, setRunStatus] = useState<{
    text: string;
    tone: "neutral" | "ok" | "bad";
  } | null>(null);
  const [lastResult, setLastResult] = useState<OpenCodeDebugInferenceResult | null>(null);

  const [reqPage, setReqPage] = useState(1);
  const [reqPageSize, setReqPageSize] = useState(100);
  const [attPage, setAttPage] = useState(1);
  const [attPageSize, setAttPageSize] = useState(100);
  const [selectedRequestId, setSelectedRequestId] = useState<string | null>(null);

  const logSnap = useSyncExternalStore(
    opencodeLogStore.subscribe,
    opencodeLogStore.getSnapshot,
  );
  const [logLevel, setLogLevel] = useState("");
  const [logComponent, setLogComponent] = useState("");
  const [logSearch, setLogSearch] = useState("");
  const seenGapCountRef = useRef(logSnap.gapCount);

  const [routeSearch, setRouteSearch] = useState("");
  const [routeFilter, setRouteFilter] = useState<RouteFilterMode>("all");

  const samplePrompt =
    locale === "vi-VN"
      ? "Hãy tóm tắt khả năng của model này trong một câu."
      : "Describe this model's capability in one sentence.";

  const resetTemplate = useCallback(
    (nextProto: ProtocolId = protocol, nextModel: string = selectedModel) => {
      const tpl = buildPlaygroundTemplate(nextProto, nextModel || "YOUR_MODEL", samplePrompt);
      setBodyText(JSON.stringify(tpl, null, 2));
    },
    [protocol, samplePrompt, selectedModel],
  );

  const loadData = useCallback(
    async (options?: { signal?: AbortSignal; silent?: boolean }) => {
      const signal = options?.signal;
      if (!options?.silent) setLoading(true);
      try {
        const [dbg, mon] = await Promise.all([
          opencodeApi.getDebugModels(signal),
          opencodeApi.getMonitor(signal),
        ]);
        if (signal?.aborted) return;
        setDebugData(dbg);
        setMonitorData(mon);
        if (dbg.last_inference) {
          const cached = dbg.last_inference;
          setLastResult((prev) => prev ?? cached);
          setRunStatus((prev) =>
            prev ?? {
              text: cached.ok
                ? t("oc.diag.play.stateOk", cached.http_status)
                : t("oc.diag.play.stateFailed", cached.http_status),
              tone: cached.ok ? "ok" : "bad",
            },
          );
        }
        setSelectedModel((prev) => {
          if (prev && (dbg.models ?? []).some((m) => m.model === prev)) return prev;
          return dbg.models?.[0]?.model ?? "";
        });
      } catch (err) {
        if (!signal?.aborted && !options?.silent) {
          pushToast(err instanceof Error ? err.message : String(err), "bad");
        }
      } finally {
        if (!signal?.aborted && !options?.silent) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void loadData({ signal: controller.signal });
    return () => controller.abort();
  }, [loadData]);

  useEffect(() => {
    if (!livePoll) return undefined;
    if (tab !== "ledger" && tab !== "route") return undefined;
    const id = window.setInterval(() => {
      if (!document.hidden) void loadData({ silent: true });
    }, 3000);
    return () => window.clearInterval(id);
  }, [livePoll, loadData, tab]);

  useEffect(() => {
    opencodeLogStore.ensureConnected();
  }, []);

  useEffect(() => {
    if (logSnap.gapCount > seenGapCountRef.current) {
      seenGapCountRef.current = logSnap.gapCount;
      pushToast(t("oc.diag.logs.gapNotice"), "bad");
    }
  }, [logSnap.gapCount, pushToast, t]);

  useEffect(() => {
    if (!bodyText.trim() && selectedModel) {
      resetTemplate(protocol, selectedModel);
    }
  }, [bodyText, protocol, resetTemplate, selectedModel]);

  const modelOptions: SelectOption[] = useMemo(
    () =>
      (debugData?.models ?? []).map((m) => ({
        value: m.model,
        label: m.model,
        meta: m.native_protocol,
      })),
    [debugData?.models],
  );

  const handleModelChange = (nextModel: string) => {
    setSelectedModel(nextModel);
    try {
      const parsed = JSON.parse(bodyText) as Record<string, unknown>;
      parsed.model = nextModel;
      setBodyText(JSON.stringify(parsed, null, 2));
    } catch {
      resetTemplate(protocol, nextModel);
    }
  };

  const handleProtocolChange = (nextProto: ProtocolId) => {
    setProtocol(nextProto);
    resetTemplate(nextProto, selectedModel);
  };

  const handleRunTest = async (e: FormEvent) => {
    e.preventDefault();
    let requestBody: Record<string, unknown>;
    try {
      requestBody = JSON.parse(bodyText) as Record<string, unknown>;
    } catch (err) {
      pushToast(
        t("oc.diag.play.invalidJson", err instanceof Error ? err.message : String(err)),
        "bad",
      );
      return;
    }

    const keyPayload =
      selectedKey === "auto"
        ? { mode: "auto" }
        : {
            mode: "selected",
            tier: selectedKey.split(":")[0],
            id: selectedKey.split(":").slice(1).join(":"),
          };

    const relayNames = debugData?.relays ?? [];
    const relayPayload =
      selectedRelay === "auto"
        ? undefined
        : { index: Number(selectedRelay), name: relayNames[Number(selectedRelay)] };

    setRunning(true);
    setRunStatus({
      text:
        keyPayload.mode === "selected"
          ? t("oc.diag.play.testingKey")
          : t("oc.diag.play.running"),
      tone: "neutral",
    });

    try {
      const result = await opencodeApi.runDebugInference({
        protocol,
        key: keyPayload,
        ...(relayPayload ? { relay: relayPayload } : {}),
        request: requestBody,
      });
      setLastResult(result);
      setRunStatus({
        text: result.ok
          ? t("oc.diag.play.stateOk", result.http_status)
          : t("oc.diag.play.stateFailed", result.http_status),
        tone: result.ok ? "ok" : "bad",
      });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
      setRunStatus({ text: t("oc.diag.play.callFailed"), tone: "bad" });
    } finally {
      setRunning(false);
    }
  };

  const metadata = debugData?.metadata ?? monitorData?.resources?.metadata;

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      {/* Sub-tabs (MUST remain first .inline-flex in main) + 3s Live Poll + Refresh */}
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex flex-wrap rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
          {(["playground", "ledger", "logs", "route"] as const).map((key) => (
            <button
              key={key}
              type="button"
              onClick={() => setTab(key)}
              className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                tab === key
                  ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t(`oc.diag.tab.${key}`)}
            </button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div
            className="inline-flex rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5"
            role="group"
            aria-label={t("nav.livePoll")}
          >
            <button
              type="button"
              onClick={() => setLivePoll(true)}
              className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                livePoll
                  ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t("oc.common.live3s")}
            </button>
            <button
              type="button"
              onClick={() => setLivePoll(false)}
              className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium transition-colors ${
                !livePoll
                  ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t("oc.common.paused")}
            </button>
          </div>

          <button
            type="button"
            disabled={loading}
            onClick={() => void loadData()}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              strokeWidth={1.75}
            />
            <span>{t("oc.common.refresh")}</span>
          </button>
        </div>
      </div>

      {tab === "playground" && (
        <DiagnosticsPlaygroundTab
          protocol={protocol}
          onProtocolChange={handleProtocolChange}
          selectedModel={selectedModel}
          modelOptions={modelOptions}
          onModelChange={handleModelChange}
          selectedKey={selectedKey}
          onSelectedKeyChange={setSelectedKey}
          selectedRelay={selectedRelay}
          onSelectedRelayChange={setSelectedRelay}
          debugData={debugData}
          bodyText={bodyText}
          onBodyTextChange={setBodyText}
          onResetTemplate={() => resetTemplate()}
          running={running}
          runStatus={runStatus}
          lastResult={lastResult}
          onRunTest={(e) => void handleRunTest(e)}
        />
      )}

      {tab === "ledger" && (
        <DiagnosticsLedgerTab
          requests={monitorData?.upstream?.requests ?? []}
          attempts={monitorData?.upstream?.recent ?? []}
          reqPage={reqPage}
          reqPageSize={reqPageSize}
          attPage={attPage}
          attPageSize={attPageSize}
          selectedRequestId={selectedRequestId}
          onReqPageChange={setReqPage}
          onReqPageSizeChange={(size) => {
            setReqPageSize(size);
            setReqPage(1);
          }}
          onAttPageChange={setAttPage}
          onAttPageSizeChange={(size) => {
            setAttPageSize(size);
            setAttPage(1);
          }}
          onSelectRequest={(requestId) => {
            setSelectedRequestId(requestId);
            setAttPage(1);
          }}
        />
      )}

      {tab === "logs" && (
        <DiagnosticsLogsTab
          logSnap={logSnap}
          logLevel={logLevel}
          logComponent={logComponent}
          logSearch={logSearch}
          onLogLevelChange={setLogLevel}
          onLogComponentChange={setLogComponent}
          onLogSearchChange={setLogSearch}
        />
      )}

      {tab === "route" && (
        <DiagnosticsRouteTab
          debugData={debugData}
          metadata={metadata}
          routeFilter={routeFilter}
          onRouteFilterChange={setRouteFilter}
          routeSearch={routeSearch}
          onRouteSearchChange={setRouteSearch}
        />
      )}
    </div>
  );
}
