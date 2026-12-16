import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ClipboardEvent,
  type FormEvent,
  type KeyboardEvent,
} from "react";
import { MessageSquare, Terminal } from "lucide-react";
import {
  apiRequest,
  extractPlaygroundResponse,
  extractPlaygroundSSEDelta,
  fetchGatewayPublishContext,
  mergePlaygroundToolCalls,
  resolveGatewayOrigin,
  sanitizePlaygroundReasoning,
  streamSSEPost,
  type GatewayPublishContext,
  type PlaygroundToolCall,
} from "../../lib/api";
import { copyText } from "../../lib/format";
import { useI18n } from "../../i18n";
import type { SelectOption } from "../../components/SearchableSelect";
import { useToast } from "../../components/Toast";
import type { PlaygroundResponse, ProviderSummary, UnifiedModelEntry } from "../../types/hub";
import {
  PlaygroundChatPanel,
  type ChatImageAttachment,
  type ChatTurnMessage,
  type PlaygroundEndpoint,
} from "./PlaygroundChatPanel";
import { PlaygroundSinglePanel } from "./PlaygroundSinglePanel";

type PlaygroundMode = "chat" | "single";

const MAX_ATTACHMENTS_BYTES = 10 * 1024 * 1024;

function readFileAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : "");
    reader.onerror = () => reject(reader.error ?? new Error("Failed to read file"));
    reader.readAsDataURL(file);
  });
}

export function resolvePlaygroundModelForProvider(
  models: readonly UnifiedModelEntry[],
  nextProvider: string,
  currentModel: string,
): string {
  const filtered =
    nextProvider === "auto"
      ? models
      : models.filter((m) => m.providers.includes(nextProvider) || m.provider === nextProvider);
  if (currentModel && filtered.some((m) => m.id === currentModel)) {
    return currentModel;
  }
  return filtered[0]?.id ?? "";
}

export function buildPlaygroundModelOptions(
  models: readonly UnifiedModelEntry[],
  provider: string,
  currentModel: string,
): SelectOption[] {
  const isSpecific = provider !== "auto";
  const filtered = isSpecific
    ? models.filter((m) => m.providers.includes(provider) || m.provider === provider)
    : models;
  const list: SelectOption[] = filtered.map((m) => ({
    value: m.id,
    label: m.id,
    group: isSpecific ? provider : m.provider,
    meta: !isSpecific && m.providers.length > 1 ? m.providers.join("+") : undefined,
  }));
  if (!isSpecific && currentModel && !list.some((o) => o.value === currentModel)) {
    list.unshift({ value: currentModel, label: currentModel });
  }
  return list;
}

export function HubPlaygroundPage({
  queryModel,
  queryProvider,
}: {
  queryModel?: string;
  queryProvider?: string;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [mode, setMode] = useState<PlaygroundMode>("chat");
  const [models, setModels] = useState<UnifiedModelEntry[]>([]);
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [publishContext, setPublishContext] = useState<GatewayPublishContext>({ gatewayListen: ":8080" });
  const [provider, setProvider] = useState(queryProvider || "auto");
  const providerRef = useRef(provider);
  providerRef.current = provider;
  const [enablingProvider, setEnablingProvider] = useState(false);
  const [endpoint, setEndpoint] = useState<PlaygroundEndpoint>("chat");
  const [model, setModel] = useState(queryModel || "");
  const [systemPrompt, setSystemPrompt] = useState("");
  const [temperatureText, setTemperatureText] = useState("");
  const [maxTokens, setMaxTokens] = useState(1024);

  const [chatHistory, setChatHistory] = useState<ChatTurnMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [attachments, setAttachments] = useState<ChatImageAttachment[]>([]);
  const [chatStreaming, setChatStreaming] = useState(false);
  const [showChatRaw, setShowChatRaw] = useState(false);
  const [copiedId, setCopiedId] = useState("");
  const chatAbortRef = useRef<AbortController | null>(null);
  const chatScrollRef = useRef<HTMLDivElement | null>(null);
  const modelsAbortRef = useRef<AbortController | null>(null);
  const modelsReqSeqRef = useRef(0);
  const initialQueryHandledRef = useRef(false);

  const [prompt, setPrompt] = useState("");
  const [streamSingle, setStreamSingle] = useState(false);
  const [runningSingle, setRunningSingle] = useState(false);
  const [singleResult, setSingleResult] = useState<PlaygroundResponse | null>(null);
  const [singleStreamText, setSingleStreamText] = useState("");
  const [singleStreamReasoning, setSingleStreamReasoning] = useState("");
  const [singleStreamTools, setSingleStreamTools] = useState<PlaygroundToolCall[]>([]);
  const [singleRawEvents, setSingleRawEvents] = useState<unknown[]>([]);
  const [showRaw, setShowRaw] = useState(false);
  const singleAbortRef = useRef<AbortController | null>(null);

  const loadModelsForProvider = useCallback(
    async (targetProvider: string, preferredModel?: string) => {
      modelsAbortRef.current?.abort();
      const controller = new AbortController();
      modelsAbortRef.current = controller;
      const reqSeq = ++modelsReqSeqRef.current;

      const endpointUrl =
        targetProvider && targetProvider !== "auto"
          ? `/api/hub/models?provider=${encodeURIComponent(targetProvider)}`
          : "/api/hub/models";
      try {
        const mRes = await apiRequest<{ models: UnifiedModelEntry[] }>(endpointUrl, {
          signal: controller.signal,
        });
        if (controller.signal.aborted || reqSeq !== modelsReqSeqRef.current) return;
        const loadedModels = mRes.models ?? [];
        setModels(loadedModels);
        setModel((prev) => {
          const candidate = preferredModel !== undefined ? preferredModel : prev;
          return resolvePlaygroundModelForProvider(loadedModels, targetProvider, candidate);
        });
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        if (reqSeq !== modelsReqSeqRef.current) return;
        pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
      }
    },
    [pushToast, t],
  );

  const load = useCallback(async (preferredProvider?: string, preferredModel?: string) => {
    const activeProvider = preferredProvider ?? providerRef.current;
    const modelsUrl =
      activeProvider && activeProvider !== "auto"
        ? `/api/hub/models?provider=${encodeURIComponent(activeProvider)}`
        : "/api/hub/models";
    modelsAbortRef.current?.abort();
    const controller = new AbortController();
    modelsAbortRef.current = controller;
    const reqSeq = ++modelsReqSeqRef.current;
    try {
      const [mRes, pRes, publishRes] = await Promise.all([
        apiRequest<{ models: UnifiedModelEntry[] }>(modelsUrl, { signal: controller.signal }),
        apiRequest<{ providers: ProviderSummary[] }>("/api/hub/providers", { signal: controller.signal }),
        fetchGatewayPublishContext(),
      ]);
      if (controller.signal.aborted || reqSeq !== modelsReqSeqRef.current) return;
      const loadedModels = mRes.models ?? [];
      setModels(loadedModels);
      setProviders(pRes.providers ?? []);
      setPublishContext(publishRes);
      setModel((prev) => {
        const candidate = preferredModel !== undefined ? preferredModel : prev;
        return resolvePlaygroundModelForProvider(loadedModels, activeProvider, candidate);
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (reqSeq !== modelsReqSeqRef.current) return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    }
  }, [pushToast, t]);

  useEffect(() => {
    if (!initialQueryHandledRef.current) {
      initialQueryHandledRef.current = true;
      return;
    }
    const nextProvider = queryProvider || "auto";
    if (queryProvider) {
      setProvider(nextProvider);
      providerRef.current = nextProvider;
    }
    if (queryModel) {
      setModel(queryModel);
    }
    if (queryProvider) {
      void loadModelsForProvider(nextProvider, queryModel || "");
    }
  }, [loadModelsForProvider, queryModel, queryProvider]);

  const handleProviderChange = useCallback(
    (nextProvider: string) => {
      setProvider(nextProvider);
      providerRef.current = nextProvider;
      setModels([]);
      setModel("");
      void loadModelsForProvider(nextProvider, "");
    },
    [loadModelsForProvider],
  );

  const selectedProviderDisabled = useMemo(() => {
    if (provider === "auto") return false;
    const found = providers.find((p) => p.id === provider);
    return Boolean(found && !found.enabled);
  }, [provider, providers]);

  const handleEnableSelectedProvider = useCallback(async () => {
    if (provider === "auto" || enablingProvider) return;
    setEnablingProvider(true);
    try {
      await apiRequest("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify({ provider_toggles: { [provider]: true } }),
      });
      await load(provider);
      pushToast(`${provider}: ${t("hub.play.providerEnabled")}`, "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setEnablingProvider(false);
    }
  }, [enablingProvider, load, provider, pushToast, t]);

  useEffect(() => {
    void load();
    return () => {
      modelsAbortRef.current?.abort();
      chatAbortRef.current?.abort();
      singleAbortRef.current?.abort();
    };
  }, [load]);

  useEffect(() => {
    if (chatScrollRef.current) {
      chatScrollRef.current.scrollTop = chatScrollRef.current.scrollHeight;
    }
  }, [chatHistory]);

  const parsedTemp = useMemo(() => {
    if (temperatureText.trim() === "") return undefined;
    const num = Number(temperatureText);
    return Number.isFinite(num) ? num : undefined;
  }, [temperatureText]);

  const gatewayOrigin = useMemo(
    () =>
      resolveGatewayOrigin(
        publishContext.gatewayListen,
        publishContext.publicGatewayUrl,
        publishContext.activeTunnelUrl,
      ),
    [publishContext],
  );

  const modelOptions = useMemo<SelectOption[]>(
    () => buildPlaygroundModelOptions(models, provider, model),
    [model, models, provider],
  );

  const handleCopyValue = async (key: string, value: string) => {
    const ok = await copyText(value);
    if (ok) {
      setCopiedId(key);
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopiedId((prev) => (prev === key ? "" : prev)), 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const addImageFiles = async (files: File[]) => {
    if (files.length === 0) return;
    let totalBytes = attachments.reduce((sum, item) => sum + item.size, 0);
    const nextItems: ChatImageAttachment[] = [];

    for (const file of files) {
      if (!file.type.startsWith("image/")) continue;
      if (totalBytes + file.size > MAX_ATTACHMENTS_BYTES) {
        pushToast(t("hub.play.imageTooLarge"), "bad");
        break;
      }
      const url = await readFileAsDataUrl(file);
      if (!url) continue;
      totalBytes += file.size;
      nextItems.push({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        name: file.name || "image.png",
        url,
        size: file.size,
      });
    }

    if (nextItems.length > 0) {
      setAttachments((prev) => [...prev, ...nextItems]);
    }
  };

  const handleFileInput = (e: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    void addImageFiles(files);
    e.target.value = "";
  };

  const handleChatPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    const items = Array.from(e.clipboardData?.items ?? []);
    const imageFiles = items
      .filter((item) => item.kind === "file" && item.type.startsWith("image/"))
      .map((item) => item.getAsFile())
      .filter((f): f is File => f !== null);
    if (imageFiles.length === 0) return;
    e.preventDefault();
    void addImageFiles(imageFiles);
  };

  const executeChatHistory = async (conversationUpToUser: ChatTurnMessage[]) => {
    if (!model || chatStreaming || conversationUpToUser.length === 0) return;

    const assistantId = `a-${Date.now() + 1}`;
    const assistantMsg: ChatTurnMessage = {
      id: assistantId,
      role: "assistant",
      text: "",
      reasoning: "",
      images: [],
      rawEvents: [],
    };

    setChatHistory([...conversationUpToUser, assistantMsg]);
    setChatStreaming(true);

    const apiMessages = conversationUpToUser.map((m) => {
      if (m.role === "user" && m.images.length > 0) {
        const parts: Array<Record<string, unknown>> = [];
        if (m.text !== "") {
          parts.push({ type: "text", text: m.text });
        }
        for (const img of m.images) {
          parts.push({ type: "image_url", image_url: { url: img.url } });
        }
        return { role: m.role, content: parts };
      }
      return { role: m.role, content: m.text };
    });

    const controller = new AbortController();
    chatAbortRef.current = controller;
    const started = performance.now();
    let routedProvider = "";
    let requestId = "";
    const collectedEvents: unknown[] = [];

    try {
      await streamSSEPost(
        "/api/hub/playground/inference",
        {
          provider,
          endpoint,
          model,
          system: systemPrompt.trim() || undefined,
          prompt: "",
          messages: apiMessages,
          temperature: parsedTemp,
          max_tokens: maxTokens,
          stream: true,
        },
        (eventName, data) => {
          collectedEvents.push({ event: eventName, data });
          const parsed = extractPlaygroundSSEDelta(eventName, data);
          if (parsed.requestId && !requestId) requestId = parsed.requestId;
          if (parsed.error) {
            throw new Error(parsed.error);
          }
          if (parsed.text || parsed.reasoning || parsed.toolCalls) {
            setChatHistory((prev) =>
              prev.map((m) =>
                m.id === assistantId
                  ? {
                      ...m,
                      text: parsed.text ? m.text + parsed.text : m.text,
                      reasoning: parsed.reasoning
                        ? sanitizePlaygroundReasoning((m.reasoning ?? "") + parsed.reasoning)
                        : m.reasoning,
                      toolCalls: parsed.toolCalls
                        ? mergePlaygroundToolCalls(m.toolCalls, parsed.toolCalls)
                        : m.toolCalls,
                      rawEvents: [...collectedEvents],
                    }
                  : m,
              ),
            );
          }
        },
        controller.signal,
        {
          onHeaders: (headers) => {
            routedProvider = headers.get("X-Unified2API-Provider") ?? "";
            requestId = headers.get("X-Request-Id") ?? "";
          },
        },
      );

      const elapsed = Math.round(performance.now() - started);
      setChatHistory((prev) =>
        prev.map((m) =>
          m.id === assistantId
            ? {
                ...m,
                rawEvents: [...collectedEvents],
                meta: {
                  provider: routedProvider || undefined,
                  durationMs: elapsed,
                  requestId: requestId || undefined,
                },
              }
            : m,
        ),
      );
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        return;
      }
      const message = err instanceof Error ? err.message : t("status.error");
      setChatHistory((prev) =>
        prev.map((m) =>
          m.id === assistantId
            ? {
                ...m,
                text: m.text ? `${m.text}\n\n**Error:** ${message}` : message,
                rawEvents: [...collectedEvents],
                meta: { ...m.meta, isError: true },
              }
            : m,
        ),
      );
    } finally {
      chatAbortRef.current = null;
      setChatStreaming(false);
    }
  };

  const sendChatTurn = async () => {
    const text = chatInput.trim();
    if (!model || chatStreaming || (text === "" && attachments.length === 0)) return;

    const userMsg: ChatTurnMessage = {
      id: `u-${Date.now()}`,
      role: "user",
      text,
      images: attachments,
    };

    const nextHistory = [...chatHistory, userMsg];
    setChatInput("");
    setAttachments([]);
    await executeChatHistory(nextHistory);
  };

  const retryTurnAtIndex = async (index: number) => {
    if (chatStreaming) return;
    const msg = chatHistory[index];
    if (!msg) return;
    const cutoff = msg.role === "user" ? index + 1 : index;
    const slice = chatHistory.slice(0, cutoff);
    if (slice.length === 0 || slice[slice.length - 1]?.role !== "user") return;
    await executeChatHistory(slice);
  };

  const handleChatKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      void sendChatTurn();
    }
  };

  const handleRunSingle = async (e: FormEvent) => {
    e.preventDefault();
    if (!model || !prompt.trim()) return;

    setRunningSingle(true);
    setSingleStreamText("");
    setSingleStreamReasoning("");
    setSingleStreamTools([]);
    setSingleRawEvents([]);

    if (streamSingle) {
      const controller = new AbortController();
      singleAbortRef.current = controller;
      const started = performance.now();
      let routedProvider = "";
      let requestId = "";
      let accumulatedText = "";
      let accumulatedReasoning = "";
      let accumulatedTools: PlaygroundToolCall[] = [];
      const events: unknown[] = [];

      try {
        await streamSSEPost(
          "/api/hub/playground/inference",
          {
            provider,
            endpoint,
            model,
            system: systemPrompt.trim() || undefined,
            prompt: prompt.trim(),
            temperature: parsedTemp,
            max_tokens: maxTokens,
            stream: true,
          },
          (eventName, data) => {
            events.push({ event: eventName, data });
            setSingleRawEvents([...events]);
            const parsed = extractPlaygroundSSEDelta(eventName, data);
            if (parsed.requestId && !requestId) requestId = parsed.requestId;
            if (parsed.error) throw new Error(parsed.error);
            if (parsed.reasoning) {
              accumulatedReasoning = sanitizePlaygroundReasoning(accumulatedReasoning + parsed.reasoning);
              setSingleStreamReasoning(accumulatedReasoning);
            }
            if (parsed.toolCalls) {
              accumulatedTools = mergePlaygroundToolCalls(accumulatedTools, parsed.toolCalls) ?? [];
              setSingleStreamTools(accumulatedTools);
            }
            if (parsed.text) {
              accumulatedText += parsed.text;
              setSingleStreamText(accumulatedText);
            }
          },
          controller.signal,
          {
            onHeaders: (headers) => {
              routedProvider = headers.get("X-Unified2API-Provider") ?? "";
              requestId = headers.get("X-Request-Id") ?? "";
            },
          },
        );
        setSingleResult({
          ok: true,
          http_status: 200,
          duration_ms: Math.round(performance.now() - started),
          routed_provider: routedProvider,
          request_id: requestId || undefined,
          response: events,
        });
      } catch (err) {
        if (!(err instanceof DOMException && err.name === "AbortError")) {
          pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
        }
      } finally {
        singleAbortRef.current = null;
        setRunningSingle(false);
      }
      return;
    }

    try {
      const res = await apiRequest<PlaygroundResponse>("/api/hub/playground/inference", {
        method: "POST",
        body: JSON.stringify({
          provider,
          endpoint,
          model,
          system: systemPrompt.trim() || undefined,
          prompt: prompt.trim(),
          temperature: parsedTemp,
          max_tokens: maxTokens,
          stream: false,
        }),
      });
      setSingleResult(res);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRunningSingle(false);
    }
  };

  const singleExtracted = useMemo(() => {
    if (
      (streamSingle || singleRawEvents.length > 0) &&
      (singleStreamText !== "" || singleStreamReasoning !== "" || singleStreamTools.length > 0)
    ) {
      return {
        text: singleStreamText,
        reasoning: singleStreamReasoning,
        toolCalls: singleStreamTools.length > 0 ? singleStreamTools : undefined,
      };
    }
    if (!singleResult) return { text: "", reasoning: "" };
    const extracted = extractPlaygroundResponse(singleResult.response);
    const mergedTools = mergePlaygroundToolCalls(singleResult.tool_calls, extracted.toolCalls);
    return {
      text: extracted.text,
      reasoning: extracted.reasoning,
      ...(mergedTools ? { toolCalls: mergedTools } : {}),
    };
  }, [singleRawEvents.length, singleResult, singleStreamReasoning, singleStreamText, singleStreamTools, streamSingle]);

  return (
    <div className="flex-1 min-h-0 min-w-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 min-w-0">
        <div className="min-w-0 flex-1 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("hub.play.title")}
          </h1>
          <p className="text-xs text-[var(--text-2)] truncate">{t("hub.play.subtitle")}</p>
        </div>

        <div className="seg-track shrink-0 inline-flex items-center gap-1 rounded-[var(--r-md)] p-0.5">
          <button
            type="button"
            onClick={() => setMode("chat")}
            className={`inline-flex items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 py-1 text-xs transition-colors ${
              mode === "chat" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <MessageSquare className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.play.modeChat")}</span>
          </button>
          <button
            type="button"
            onClick={() => setMode("single")}
            className={`inline-flex items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 py-1 text-xs transition-colors ${
              mode === "single" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <Terminal className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.play.modeSingle")}</span>
          </button>
        </div>
      </div>

      {mode === "chat" ? (
        <PlaygroundChatPanel
          provider={provider}
          onProviderChange={handleProviderChange}
          providers={providers}
          selectedProviderDisabled={selectedProviderDisabled}
          enablingProvider={enablingProvider}
          onEnableProvider={() => void handleEnableSelectedProvider()}
          endpoint={endpoint}
          onEndpointChange={setEndpoint}
          model={model}
          modelOptions={modelOptions}
          onModelChange={setModel}
          systemPrompt={systemPrompt}
          onSystemPromptChange={setSystemPrompt}
          temperatureText={temperatureText}
          onTemperatureChange={setTemperatureText}
          maxTokens={maxTokens}
          onMaxTokensChange={setMaxTokens}
          chatHistory={chatHistory}
          chatInput={chatInput}
          onChatInputChange={setChatInput}
          attachments={attachments}
          onRemoveAttachment={(id) => setAttachments((prev) => prev.filter((item) => item.id !== id))}
          onClearChat={() => {
            setChatHistory([]);
            setAttachments([]);
          }}
          chatStreaming={chatStreaming}
          showChatRaw={showChatRaw}
          onToggleShowChatRaw={() => setShowChatRaw((v) => !v)}
          copiedId={copiedId}
          onCopyValue={(k, val) => void handleCopyValue(k, val)}
          onRetryTurn={(idx) => void retryTurnAtIndex(idx)}
          onChatKeyDown={handleChatKeyDown}
          onChatPaste={handleChatPaste}
          onFileInput={handleFileInput}
          onSendChatTurn={() => void sendChatTurn()}
          onStopChat={() => chatAbortRef.current?.abort()}
          chatScrollRef={chatScrollRef}
        />
      ) : (
        <PlaygroundSinglePanel
          gatewayOrigin={gatewayOrigin}
          provider={provider}
          onProviderChange={handleProviderChange}
          providers={providers}
          selectedProviderDisabled={selectedProviderDisabled}
          enablingProvider={enablingProvider}
          onEnableProvider={() => void handleEnableSelectedProvider()}
          endpoint={endpoint}
          onEndpointChange={setEndpoint}
          model={model}
          modelOptions={modelOptions}
          onModelChange={setModel}
          systemPrompt={systemPrompt}
          onSystemPromptChange={setSystemPrompt}
          prompt={prompt}
          onPromptChange={setPrompt}
          temperatureText={temperatureText}
          onTemperatureChange={setTemperatureText}
          parsedTemp={parsedTemp}
          maxTokens={maxTokens}
          onMaxTokensChange={setMaxTokens}
          streamSingle={streamSingle}
          onStreamSingleChange={setStreamSingle}
          runningSingle={runningSingle}
          singleResult={singleResult}
          singleStreamText={singleStreamText}
          singleStreamReasoning={singleStreamReasoning}
          singleRawEvents={singleRawEvents}
          singleExtracted={singleExtracted}
          showRaw={showRaw}
          onToggleShowRaw={() => setShowRaw((v) => !v)}
          copiedId={copiedId}
          onCopyValue={(k, val) => void handleCopyValue(k, val)}
          onRunSingle={(e) => void handleRunSingle(e)}
          onStopSingle={() => singleAbortRef.current?.abort()}
        />
      )}
    </div>
  );
}
