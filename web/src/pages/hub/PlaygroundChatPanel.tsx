import type { ChangeEvent, ClipboardEvent, KeyboardEvent, RefObject } from "react";
import {
  Brain,
  Check,
  ChevronRight,
  Copy,
  ImagePlus,
  Play,
  RotateCcw,
  Square,
  Trash2,
  Wrench,
  X,
} from "lucide-react";
import { useI18n } from "../../i18n";
import { sanitizePlaygroundReasoning, type PlaygroundToolCall } from "../../lib/api";
import { formatBytes, formatDurationMs } from "../../lib/format";
import { SearchableSelect, type SelectOption } from "../../components/SearchableSelect";
import { Badge } from "../../components/Badge";
import { CodeBlock } from "../../components/CodeBlock";
import { MarkdownView } from "../../components/MarkdownView";
import type { ProviderSummary } from "../../types/hub";

export type PlaygroundEndpoint = "chat" | "responses" | "messages";

export interface ChatImageAttachment {
  id: string;
  name: string;
  url: string;
  size: number;
}

export interface ChatTurnMessage {
  id: string;
  role: "user" | "assistant";
  text: string;
  reasoning?: string;
  toolCalls?: PlaygroundToolCall[];
  images: ChatImageAttachment[];
  rawEvents?: unknown[];
  meta?: {
    provider?: string;
    durationMs?: number;
    requestId?: string;
    isError?: boolean;
  };
}

const QUICK_PROMPTS = [
  { id: "ping", label: "Health Ping", text: "Reply with OK and your exact model identifier." },
  {
    id: "reason",
    label: "Logic Check",
    text: "Solve step by step: If 3 servers handle 120 req/s in 4s, how many requests do 5 servers handle in 10s?",
  },
  { id: "json", label: "JSON Output", text: 'Return strictly valid JSON: {"status":"ok","items":["a","b"]}' },
] as const;

export function isPlaygroundEndpoint(value: string): value is PlaygroundEndpoint {
  return value === "chat" || value === "responses" || value === "messages";
}

export function ThinkingPanel({
  reasoning,
  defaultOpen = false,
}: {
  reasoning: string;
  defaultOpen?: boolean;
}) {
  const { t } = useI18n();
  const cleanReasoning = sanitizePlaygroundReasoning(reasoning);
  if (!cleanReasoning.trim()) return null;

  return (
    <details
      open={defaultOpen || undefined}
      className="thinking-details group mb-2 rounded-[var(--r-md)] border border-[var(--warn)]/35 bg-[var(--warn-bg)]/60 overflow-hidden"
    >
      <summary className="flex cursor-pointer items-center justify-between gap-2 px-2.5 py-1.5 text-[11px] font-medium text-[var(--warn)] select-none">
        <span className="inline-flex items-center gap-1.5">
          <ChevronRight
            className="h-3 w-3 transition-transform duration-150 group-open:rotate-90"
            strokeWidth={1.75}
          />
          <Brain className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>{t("hub.play.thinking")}</span>
        </span>
        <span className="font-mono text-[10px] opacity-80 tabular-nums">
          {t("hub.play.thinkingCount", cleanReasoning.length)}
        </span>
      </summary>
      <div className="border-t border-[var(--warn)]/25 px-3 py-2 text-xs text-[var(--text-2)] whitespace-pre-wrap break-words font-mono leading-relaxed">
        {cleanReasoning}
      </div>
    </details>
  );
}

export function ToolCallsPanel({ toolCalls }: { toolCalls?: PlaygroundToolCall[] }) {
  const { t } = useI18n();
  if (!toolCalls || toolCalls.length === 0) return null;

  return (
    <div className="mb-2 space-y-1">
      {toolCalls.map((tc, i) => {
        const tone = tc.status === "ok" ? "ok" : tc.status === "error" ? "warn" : "neutral";
        const statusLabel =
          tc.status === "ok"
            ? t("hub.play.toolOk")
            : tc.status === "error"
              ? t("hub.play.toolUnavailable")
              : t("hub.play.toolPending");
        return (
          <div
            key={tc.id || `${tc.name}-${i}`}
            className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 py-1.5 text-[11px]"
          >
            <div className="flex min-w-0 items-center gap-1.5">
              <Wrench className="h-3 w-3 shrink-0 text-[var(--text-3)]" strokeWidth={1.75} />
              <span className="font-mono font-medium text-[var(--text-1)]">{tc.name || "tool"}</span>
              {tc.arguments && (
                <span className="truncate font-mono text-[10.5px] text-[var(--text-3)] max-w-[260px]" title={tc.arguments}>
                  {tc.arguments}
                </span>
              )}
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              {tc.summary && (
                <span className="text-[10.5px] text-[var(--text-2)]">{tc.summary}</span>
              )}
              <Badge tone={tone} className="!text-[10px]">
                {statusLabel}
              </Badge>
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function PlaygroundChatPanel({
  provider,
  onProviderChange,
  providers,
  selectedProviderDisabled,
  enablingProvider,
  onEnableProvider,
  endpoint,
  onEndpointChange,
  model,
  modelOptions,
  onModelChange,
  systemPrompt,
  onSystemPromptChange,
  temperatureText,
  onTemperatureChange,
  maxTokens,
  onMaxTokensChange,
  chatHistory,
  chatInput,
  onChatInputChange,
  attachments,
  onRemoveAttachment,
  onClearChat,
  chatStreaming,
  showChatRaw,
  onToggleShowChatRaw,
  copiedId,
  onCopyValue,
  onRetryTurn,
  onChatKeyDown,
  onChatPaste,
  onFileInput,
  onSendChatTurn,
  onStopChat,
  chatScrollRef,
}: {
  provider: string;
  onProviderChange: (next: string) => void;
  providers: readonly ProviderSummary[];
  selectedProviderDisabled?: boolean;
  enablingProvider?: boolean;
  onEnableProvider?: () => void;
  endpoint: PlaygroundEndpoint;
  onEndpointChange: (next: PlaygroundEndpoint) => void;
  model: string;
  modelOptions: SelectOption[];
  onModelChange: (next: string) => void;
  systemPrompt: string;
  onSystemPromptChange: (next: string) => void;
  temperatureText: string;
  onTemperatureChange: (next: string) => void;
  maxTokens: number;
  onMaxTokensChange: (next: number) => void;
  chatHistory: readonly ChatTurnMessage[];
  chatInput: string;
  onChatInputChange: (next: string) => void;
  attachments: readonly ChatImageAttachment[];
  onRemoveAttachment: (id: string) => void;
  onClearChat: () => void;
  chatStreaming: boolean;
  showChatRaw: boolean;
  onToggleShowChatRaw: () => void;
  copiedId: string;
  onCopyValue: (key: string, value: string) => void;
  onRetryTurn: (index: number) => void;
  onChatKeyDown: (e: KeyboardEvent<HTMLTextAreaElement>) => void;
  onChatPaste: (e: ClipboardEvent<HTMLTextAreaElement>) => void;
  onFileInput: (e: ChangeEvent<HTMLInputElement>) => void;
  onSendChatTurn: () => void;
  onStopChat: () => void;
  chatScrollRef: RefObject<HTMLDivElement | null>;
}) {
  const { t } = useI18n();

  return (
    <div className="flex-1 min-h-0 min-w-0 grid grid-cols-1 lg:grid-cols-[288px_minmax(0,1fr)] gap-2.5">
      <aside className="panel-surface min-w-0 p-3 flex flex-col gap-2.5 lg:overflow-y-auto">
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.provider")}</span>
          <select
            value={provider}
            onChange={(e) => onProviderChange(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          >
            <option value="auto">{t("hub.play.providerAuto")}</option>
            {providers.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.id}){!p.enabled ? ` · ${t("status.disabled")}` : ""}
              </option>
            ))}
          </select>
        </label>

        {selectedProviderDisabled && onEnableProvider && (
          <div
            role="status"
            className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--warn)]/40 bg-[var(--warn-bg)] px-2.5 py-2 text-[11px] text-[var(--warn)]"
          >
            <span className="min-w-0">{t("hub.play.providerDisabledHint")}</span>
            <button
              type="button"
              disabled={enablingProvider}
              onClick={onEnableProvider}
              className="btn-secondary shrink-0 px-2 py-1 text-[11px] font-medium disabled:opacity-50"
            >
              {t("hub.play.enableProvider")}
            </button>
          </div>
        )}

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
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.endpoint")}</span>
          <select
            value={endpoint}
            onChange={(e) => {
              if (isPlaygroundEndpoint(e.target.value)) onEndpointChange(e.target.value);
            }}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          >
            <option value="chat">/v1/chat/completions</option>
            <option value="messages">/v1/messages</option>
            <option value="responses">/v1/responses</option>
          </select>
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">{t("hub.play.system")}</span>
          <textarea
            rows={3}
            value={systemPrompt}
            onChange={(e) => onSystemPromptChange(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.play.temperature")}
            </span>
            <input
              type="number"
              min={0}
              max={2}
              step={0.1}
              value={temperatureText}
              placeholder={t("hub.play.temperaturePlaceholder")}
              onChange={(e) => onTemperatureChange(e.target.value)}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
            />
          </label>

          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.play.maxTokens")}
            </span>
            <input
              type="number"
              min={16}
              max={32768}
              value={maxTokens}
              onChange={(e) => onMaxTokensChange(Number(e.target.value) || 1024)}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        </div>

        <div className="space-y-1.5 border-t border-[var(--border-1)] pt-2">
          <span className="block text-[11px] font-medium text-[var(--text-3)]">
            {t("hub.play.presets")}
          </span>
          <div className="flex flex-wrap gap-1.5">
            {QUICK_PROMPTS.map((preset) => (
              <button
                key={preset.id}
                type="button"
                onClick={() => onChatInputChange(preset.text)}
                className="btn-link-tile px-2 py-1 text-[11px] font-medium"
              >
                {preset.label}
              </button>
            ))}
          </div>
        </div>
      </aside>

      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
          <div className="flex items-center gap-2 min-w-0">
            <span className="font-mono text-xs font-semibold text-[var(--text-1)] truncate">
              {model || t("hub.play.model")}
            </span>
            <Badge tone="neutral">{endpoint}</Badge>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              onClick={onToggleShowChatRaw}
              className={`px-2.5 py-1 text-xs font-medium ${
                showChatRaw ? "btn-soft-blue" : "btn-secondary"
              }`}
            >
              {showChatRaw ? t("hub.play.renderedView") : t("hub.play.rawJson")}
            </button>
            <button
              type="button"
              disabled={chatStreaming || (chatHistory.length === 0 && attachments.length === 0)}
              onClick={onClearChat}
              className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-xs disabled:opacity-45"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("common.clear")}</span>
            </button>
          </div>
        </div>

        <div ref={chatScrollRef} className="flex-1 min-h-0 overflow-y-auto p-3 space-y-3">
          {chatHistory.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center gap-2.5 py-8 text-xs text-[var(--text-3)]">
              <span>{t("hub.play.chatEmpty")}</span>
              <div className="flex flex-wrap justify-center gap-1.5">
                {QUICK_PROMPTS.map((preset) => (
                  <button
                    key={preset.id}
                    type="button"
                    onClick={() => onChatInputChange(preset.text)}
                    className="btn-secondary px-2.5 py-1 text-xs"
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
            </div>
          ) : (
            chatHistory.map((msg, idx) => {
              const isStreamingThis = chatStreaming && idx === chatHistory.length - 1 && msg.role === "assistant";
              const canRetry = !chatStreaming && (msg.role === "user" || (idx > 0 && chatHistory[idx - 1]?.role === "user"));
              const copyKey = `chat-${msg.id}`;
              return (
                <div
                  key={msg.id}
                  className={`flex flex-col gap-1 ${
                    msg.role === "user" ? "items-end" : "items-start"
                  }`}
                >
                  <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--text-3)]">
                    <span className="font-medium text-[var(--text-2)]">
                      {msg.role === "user" ? t("hub.play.you") : t("hub.play.assistant")}
                    </span>
                    {msg.meta?.provider && <Badge tone="accent">{msg.meta.provider}</Badge>}
                    {msg.meta?.durationMs !== undefined && (
                      <span className="font-mono tabular-nums">
                        {formatDurationMs(msg.meta.durationMs)}
                      </span>
                    )}
                    {msg.text && (
                      <button
                        type="button"
                        onClick={() => onCopyValue(copyKey, msg.text)}
                        className="inline-flex items-center gap-0.5 rounded-[var(--r-sm)] px-1.5 py-0.5 text-[11px] text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        title={t("hub.play.copyMessage")}
                        aria-label={t("hub.play.copyMessage")}
                      >
                        {copiedId === copyKey ? (
                          <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                        ) : (
                          <Copy className="h-3 w-3" strokeWidth={1.75} />
                        )}
                      </button>
                    )}
                    {canRetry && (
                      <button
                        type="button"
                        onClick={() => onRetryTurn(idx)}
                        className="inline-flex items-center gap-0.5 rounded-[var(--r-sm)] px-1.5 py-0.5 text-[11px] text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        title={t("hub.play.retryTurn")}
                        aria-label={t("hub.play.retryTurn")}
                      >
                        <RotateCcw className="h-3 w-3" strokeWidth={1.75} />
                      </button>
                    )}
                  </div>

                  <div
                    className={`max-w-[88%] rounded-[var(--r-lg)] border px-3.5 py-2.5 ${
                      msg.role === "user"
                        ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--text-1)]"
                        : msg.meta?.isError
                          ? "border-[var(--bad)] bg-[var(--bad-bg)] text-[var(--bad)]"
                          : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-1)]"
                    }`}
                  >
                    {msg.images.length > 0 && (
                      <div className="mb-2 flex flex-wrap gap-2">
                        {msg.images.map((img) => (
                          <img
                            key={img.id}
                            src={img.url}
                            alt={img.name}
                            className="max-h-40 rounded-[var(--r-md)] border border-[var(--border-1)] object-contain"
                          />
                        ))}
                      </div>
                    )}

                    {msg.role === "assistant" && msg.reasoning && (
                      <ThinkingPanel
                        reasoning={msg.reasoning}
                        defaultOpen={isStreamingThis && !msg.text}
                      />
                    )}

                    {msg.role === "assistant" && (msg.toolCalls?.length ?? 0) > 0 && (
                      <ToolCallsPanel toolCalls={msg.toolCalls} />
                    )}

                    {showChatRaw && msg.role === "assistant" && (msg.rawEvents?.length ?? 0) > 0 ? (
                      <CodeBlock code={JSON.stringify(msg.rawEvents, null, 2)} label="SSE JSON" />
                    ) : msg.text ? (
                      <MarkdownView content={msg.text} />
                    ) : !msg.reasoning && !(msg.toolCalls?.length) ? (
                      <span className="text-xs text-[var(--text-3)]">{t("common.loading")}</span>
                    ) : null}
                  </div>
                </div>
              );
            })
          )}
        </div>

        <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 space-y-2">
          {attachments.length > 0 && (
            <div className="flex flex-wrap gap-2">
              {attachments.map((att) => (
                <div
                  key={att.id}
                  className="inline-flex items-center gap-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs"
                >
                  <img
                    src={att.url}
                    alt={att.name}
                    className="h-8 w-8 rounded-[var(--r-sm)] object-cover"
                  />
                  <div className="max-w-36 truncate">
                    <div className="truncate font-medium text-[var(--text-1)]">{att.name}</div>
                    <div className="text-[11px] text-[var(--text-3)] tabular-nums">
                      {formatBytes(att.size)}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => onRemoveAttachment(att.id)}
                    className="rounded p-0.5 text-[var(--text-3)] hover:text-[var(--bad)]"
                    aria-label="Remove attachment"
                  >
                    <X className="h-3.5 w-3.5" strokeWidth={1.75} />
                  </button>
                </div>
              ))}
            </div>
          )}

          <textarea
            rows={2}
            value={chatInput}
            onChange={(e) => onChatInputChange(e.target.value)}
            onKeyDown={onChatKeyDown}
            onPaste={onChatPaste}
            placeholder={t("hub.play.chatPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />

          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium cursor-pointer">
              <ImagePlus className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.play.attachImage")}</span>
              <input
                type="file"
                accept="image/*"
                multiple
                onChange={onFileInput}
                className="sr-only"
              />
            </label>

            <div className="flex items-center gap-2">
              {chatStreaming && (
                <button
                  type="button"
                  onClick={onStopChat}
                  className="btn-danger inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
                >
                  <Square className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{t("common.stop")}</span>
                </button>
              )}
              <button
                type="button"
                disabled={chatStreaming || !model || (chatInput.trim() === "" && attachments.length === 0)}
                onClick={onSendChatTurn}
                className="btn-primary inline-flex items-center gap-1.5 px-4 py-1.5 text-xs font-medium disabled:opacity-50"
              >
                <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{chatStreaming ? t("hub.play.sending") : t("hub.play.send")}</span>
              </button>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}
