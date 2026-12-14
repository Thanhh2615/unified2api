import { useMemo, type FormEvent } from "react";
import { Check, Copy, Play, Square } from "lucide-react";
import { useI18n } from "../../i18n";
import { formatDurationMs } from "../../lib/format";
import { SearchableSelect, type SelectOption } from "../../components/SearchableSelect";
import { Badge } from "../../components/Badge";
import { CodeBlock } from "../../components/CodeBlock";
import { MarkdownView } from "../../components/MarkdownView";
import type { PlaygroundResponse, ProviderSummary } from "../../types/hub";
import type { PlaygroundToolCall } from "../../lib/api";
import {
  isPlaygroundEndpoint,
  ThinkingPanel,
  ToolCallsPanel,
  type PlaygroundEndpoint,
} from "./PlaygroundChatPanel";

function buildCurlCommand({
  origin,
  provider,
  endpoint,
  model,
  systemPrompt,
  prompt,
  temperature,
  maxTokens,
  stream,
}: {
  origin: string;
  provider: string;
  endpoint: PlaygroundEndpoint;
  model: string;
  systemPrompt: string;
  prompt: string;
  temperature?: number;
  maxTokens: number;
  stream: boolean;
}): string {
  const prefix = provider && provider !== "auto" ? `/${provider}` : "";
  const path =
    endpoint === "responses"
      ? `${prefix}/v1/responses`
      : endpoint === "messages"
        ? `${prefix}/v1/messages`
        : `${prefix}/v1/chat/completions`;

  const body: Record<string, unknown> = { model, stream };
  if (temperature !== undefined) body["temperature"] = temperature;

  if (endpoint === "messages") {
    body["max_tokens"] = maxTokens;
    if (systemPrompt.trim()) body["system"] = systemPrompt.trim();
    body["messages"] = [{ role: "user", content: prompt.trim() || "Hello" }];
  } else if (endpoint === "responses") {
    body["max_output_tokens"] = maxTokens;
    if (systemPrompt.trim()) body["instructions"] = systemPrompt.trim();
    body["input"] = prompt.trim() || "Hello";
  } else {
    body["max_tokens"] = maxTokens;
    const msgs: Array<{ role: string; content: string }> = [];
    if (systemPrompt.trim()) msgs.push({ role: "system", content: systemPrompt.trim() });
    msgs.push({ role: "user", content: prompt.trim() || "Hello" });
    body["messages"] = msgs;
  }

  const headers =
    endpoint === "messages"
      ? `-H "x-api-key: YOUR_API_KEY" \\\n  -H "anthropic-version: 2023-06-01"`
      : `-H "Authorization: Bearer YOUR_API_KEY"`;

  const payloadJson = JSON.stringify(body, null, 2).replace(/'/g, "'\\''");
  return `curl ${origin}${path} \\\n  ${headers} \\\n  -H "Content-Type: application/json" \\\n  -d '${payloadJson}'`;
}

export function PlaygroundSinglePanel({
  gatewayOrigin,
  provider,
  onProviderChange,
  providers,
  endpoint,
  onEndpointChange,
  model,
  modelOptions,
  onModelChange,
  systemPrompt,
  onSystemPromptChange,
  prompt,
  onPromptChange,
  temperatureText,
  onTemperatureChange,
  parsedTemp,
  maxTokens,
  onMaxTokensChange,
  streamSingle,
  onStreamSingleChange,
  runningSingle,
  singleResult,
  singleStreamText,
  singleStreamReasoning,
  singleRawEvents,
  singleExtracted,
  showRaw,
  onToggleShowRaw,
  copiedId,
  onCopyValue,
  onRunSingle,
  onStopSingle,
}: {
  gatewayOrigin: string;
  provider: string;
  onProviderChange: (next: string) => void;
  providers: readonly ProviderSummary[];
  endpoint: PlaygroundEndpoint;
  onEndpointChange: (next: PlaygroundEndpoint) => void;
  model: string;
  modelOptions: SelectOption[];
  onModelChange: (next: string) => void;
  systemPrompt: string;
  onSystemPromptChange: (next: string) => void;
  prompt: string;
  onPromptChange: (next: string) => void;
  temperatureText: string;
  onTemperatureChange: (next: string) => void;
  parsedTemp: number | undefined;
  maxTokens: number;
  onMaxTokensChange: (next: number) => void;
  streamSingle: boolean;
  onStreamSingleChange: (next: boolean) => void;
  runningSingle: boolean;
  singleResult: PlaygroundResponse | null;
  singleStreamText: string;
  singleStreamReasoning: string;
  singleRawEvents: readonly unknown[];
  singleExtracted: { text: string; reasoning: string; toolCalls?: PlaygroundToolCall[] };
  showRaw: boolean;
  onToggleShowRaw: () => void;
  copiedId: string;
  onCopyValue: (key: string, value: string) => void;
  onRunSingle: (e: FormEvent) => void;
  onStopSingle: () => void;
}) {
  const { t } = useI18n();

  const singleCurl = useMemo(
    () =>
      buildCurlCommand({
        origin: gatewayOrigin,
        provider,
        endpoint,
        model: model || "YOUR_MODEL",
        systemPrompt,
        prompt,
        temperature: parsedTemp,
        maxTokens,
        stream: streamSingle,
      }),
    [endpoint, gatewayOrigin, maxTokens, model, parsedTemp, prompt, provider, streamSingle, systemPrompt],
  );

  return (
    <div className="flex-1 min-h-0 min-w-0 grid grid-cols-1 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)] gap-2.5">
      <form
        onSubmit={onRunSingle}
        className="panel-surface min-w-0 min-h-0 p-3 flex flex-col gap-2.5 lg:overflow-y-auto"
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <label className="space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.provider")}</span>
            <select
              value={provider}
              onChange={(e) => onProviderChange(e.target.value)}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
            >
              <option value="auto">{t("hub.play.providerAuto")}</option>
              {providers.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.id})
                </option>
              ))}
            </select>
          </label>

          <label className="space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.endpoint")}</span>
            <select
              value={endpoint}
              onChange={(e) => {
                if (isPlaygroundEndpoint(e.target.value)) onEndpointChange(e.target.value);
              }}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
            >
              <option value="chat">/v1/chat/completions</option>
              <option value="responses">/v1/responses</option>
              <option value="messages">/v1/messages</option>
            </select>
          </label>
        </div>

        <div className="space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.model")}</span>
          <SearchableSelect
            variant="model"
            value={model}
            options={modelOptions}
            onChange={onModelChange}
            placeholder={t("hub.play.model")}
            searchPlaceholder={t("common.search")}
            ariaLabel={t("hub.play.model")}
          />
        </div>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.system")}</span>
          <textarea
            rows={2}
            value={systemPrompt}
            onChange={(e) => onSystemPromptChange(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
          />
        </label>

        <label className="flex-1 flex flex-col gap-1 min-h-[120px]">
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.prompt")}</span>
          <textarea
            required
            rows={5}
            value={prompt}
            onChange={(e) => onPromptChange(e.target.value)}
            className="flex-1 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs resize-y"
          />
        </label>

        <div className="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-2.5 items-end">
          <label className="space-y-1 min-w-0">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.temperature")}</span>
            <input
              type="number"
              min={0}
              max={2}
              step={0.1}
              value={temperatureText}
              placeholder={t("hub.play.temperaturePlaceholder")}
              onChange={(e) => onTemperatureChange(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs tabular-nums"
            />
          </label>

          <label className="space-y-1 min-w-0">
            <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.maxTokens")}</span>
            <input
              type="number"
              min={16}
              max={32768}
              value={maxTokens}
              onChange={(e) => onMaxTokensChange(Number(e.target.value) || 1024)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs tabular-nums"
            />
          </label>

          <label className="inline-flex h-8 items-center gap-2 whitespace-nowrap px-1 text-xs text-[var(--text-1)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={streamSingle}
              onChange={(e) => onStreamSingleChange(e.target.checked)}
            />
            <span>{t("hub.play.stream")}</span>
          </label>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-[var(--border-1)]">
          <button
            type="button"
            onClick={() => onCopyValue("single-curl", singleCurl)}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {copiedId === "single-curl" ? (
              <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
            ) : (
              <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>{copiedId === "single-curl" ? t("common.copied") : t("hub.play.copyCurl")}</span>
          </button>

          <div className="flex items-center gap-2">
            {runningSingle && streamSingle && (
              <button
                type="button"
                onClick={onStopSingle}
                className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--bad)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs font-medium text-[var(--bad)]"
              >
                <Square className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("common.stop")}</span>
              </button>
            )}
            <button
              type="submit"
              disabled={runningSingle || !model}
              className="btn-primary inline-flex items-center gap-1.5 px-4 py-1.5 text-xs font-medium disabled:opacity-60"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{runningSingle ? t("hub.play.sending") : t("hub.play.send")}</span>
            </button>
          </div>
        </div>
      </form>

      <div className="panel-surface min-w-0 p-3 flex flex-col gap-2 min-h-0 overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2 min-w-0">
          <span className="text-sm font-semibold text-[var(--text-1)] truncate">{t("hub.play.response")}</span>
          <button
            type="button"
            onClick={onToggleShowRaw}
            className={`shrink-0 rounded-[var(--r-sm)] border px-2.5 py-1 text-xs font-medium transition-colors ${
              showRaw
                ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "border-[var(--border-1)] text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {showRaw ? t("hub.play.renderedView") : t("hub.play.rawJson")}
          </button>
        </div>

        {singleResult && (
          <div className="shrink-0 flex flex-wrap items-center gap-x-2 gap-y-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5 min-w-0">
            <Badge tone={singleResult.ok ? "ok" : "bad"}>
              {t("hub.play.httpStatus")}: {singleResult.http_status}
            </Badge>
            <Badge tone="accent">
              {t("hub.play.routedTo")}: {singleResult.routed_provider || "—"}
            </Badge>
            <span className="font-mono text-xs text-[var(--text-2)] tabular-nums shrink-0">
              {formatDurationMs(singleResult.duration_ms)}
            </span>
            {singleResult.request_id && (
              <span
                title={singleResult.request_id}
                className="min-w-0 max-w-[220px] truncate font-mono text-[11px] text-[var(--text-3)]"
              >
                {singleResult.request_id}
              </span>
            )}
          </div>
        )}

        {!singleResult &&
        singleStreamText === "" &&
        singleStreamReasoning === "" &&
        !(singleExtracted.toolCalls?.length) ? (
          <div className="flex-1 flex items-center justify-center py-8 text-xs text-[var(--text-3)]">
            {t("common.noData")}
          </div>
        ) : showRaw ? (
          <div className="flex-1 min-h-0 overflow-y-auto">
            <CodeBlock
              code={JSON.stringify(singleResult?.response ?? singleRawEvents, null, 2)}
              label="JSON"
            />
          </div>
        ) : (
          <div className="flex-1 min-h-0 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 overflow-y-auto">
            {singleExtracted.reasoning && (
              <ThinkingPanel
                reasoning={singleExtracted.reasoning}
                defaultOpen={runningSingle && singleExtracted.text === ""}
              />
            )}
            {(singleExtracted.toolCalls?.length ?? 0) > 0 && (
              <ToolCallsPanel toolCalls={singleExtracted.toolCalls} />
            )}
            {singleExtracted.text ? (
              <MarkdownView content={singleExtracted.text} />
            ) : !singleExtracted.reasoning && !(singleExtracted.toolCalls?.length) ? (
              <span className="text-xs text-[var(--text-3)]">{t("common.noData")}</span>
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}
