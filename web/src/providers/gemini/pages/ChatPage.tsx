import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Code2, ExternalLink, Eye, Maximize2, Minimize2, PanelLeftClose, PanelLeftOpen, Plus, Send, SlidersHorizontal, Square, Trash2 } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { GeminiMark } from "../../../components/BrandMark";
import { MarkdownView } from "../../../components/MarkdownView";
import { SearchableSelect, type SelectOption } from "../../../components/SearchableSelect";
import { useI18n } from "../../../i18n";
import {
  extractPlaygroundSSEDelta,
  streamSSEPost,
} from "../../../lib/api";
import { listGeminiCookies, listGeminiModels } from "../api";
import { geminiCookieLabel, geminiCookieTone } from "../status";
import type { GeminiCookieAccount, GeminiModelItem } from "../types";

interface ChatTurn {
  id: string;
  role: "user" | "assistant";
  content: string;
  reasoning?: string;
  error?: boolean;
}

type MediaSegment =
  | { kind: "markdown"; text: string }
  | { kind: "image"; alt: string; src: string }
  | { kind: "audio"; label: string; src: string }
  | { kind: "video"; label: string; src: string }
  | { kind: "html"; html: string };

const MEDIA_OR_CANVAS_PATTERN =
  /!\[([^\]\n]*)\]\((data:image\/[^)\s]+|https?:\/\/[^)\s]+\.(?:png|jpe?g|webp|gif)(?:\?[^)\s]*)?)\)|\[([^\]\n]*)\]\((data:(?:audio|video)\/[^)\s]+)\)|```html\s*\n([\s\S]*?)```/gi;

export interface GeminiChatSSEAccumulator {
  text: string;
  reasoning: string;
}

export function applyGeminiChatSSEEvent(
  state: GeminiChatSSEAccumulator,
  eventName: string,
  data: unknown,
): GeminiChatSSEAccumulator & { changed: boolean; done?: boolean } {
  const delta = extractPlaygroundSSEDelta(eventName, data);
  if (delta.done) {
    return { ...state, changed: false, done: true };
  }
  if (delta.error) {
    throw new Error(delta.error);
  }
  const nextReasoning = delta.reasoning ? state.reasoning + delta.reasoning : state.reasoning;
  const nextText = delta.text ? state.text + delta.text : state.text;
  const changed = nextText !== state.text || nextReasoning !== state.reasoning;
  return { text: nextText, reasoning: nextReasoning, changed };
}

export function parseGeminiMediaSegments(raw: string): MediaSegment[] {
  const segments: MediaSegment[] = [];
  let cursor = 0;
  for (const match of raw.matchAll(MEDIA_OR_CANVAS_PATTERN)) {
    const idx = match.index ?? 0;
    if (idx > cursor) {
      const slice = raw.slice(cursor, idx).trim();
      if (slice) segments.push({ kind: "markdown", text: slice });
    }
    if (match[2]) {
      segments.push({ kind: "image", alt: match[1] || "Gemini image", src: match[2] });
    } else if (match[4]) {
      const mimeSrc = match[4];
      segments.push({
        kind: mimeSrc.startsWith("data:video/") ? "video" : "audio",
        label: match[3] || "Media",
        src: mimeSrc,
      });
    } else if (match[5] !== undefined) {
      segments.push({ kind: "html", html: match[5] });
    }
    cursor = idx + match[0].length;
  }
  if (cursor < raw.length) {
    const tail = raw.slice(cursor).trim();
    if (tail) segments.push({ kind: "markdown", text: tail });
  }
  return segments;
}

function HtmlCanvasCard({ html }: { html: string }) {
  const { t } = useI18n();
  const [showSource, setShowSource] = useState(false);

  return (
    <div className="my-2 overflow-hidden rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--bg)]">
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-1.5 text-[11px]">
        <span className="font-medium text-[var(--text-2)]">HTML Canvas</span>
        <button
          type="button"
          onClick={() => setShowSource((prev) => !prev)}
          className="inline-flex items-center gap-1 rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium text-[var(--accent-text)] hover:bg-[var(--accent-soft)]"
        >
          {showSource ? <Eye className="h-3 w-3" strokeWidth={1.75} /> : <Code2 className="h-3 w-3" strokeWidth={1.75} />}
          <span>{showSource ? t("gemini.chat.canvasPreview") : t("gemini.chat.canvasSource")}</span>
        </button>
      </div>
      {showSource ? (
        <pre className="m-0 max-h-72 overflow-auto p-3 font-mono text-[11px] text-[var(--text-1)]">
          <code>{html}</code>
        </pre>
      ) : (
        <iframe
          title="Gemini Canvas Preview"
          sandbox="allow-scripts"
          srcDoc={html}
          className="h-72 w-full border-0 bg-white"
        />
      )}
    </div>
  );
}

const FALLBACK_MODEL_IDS = ["gemini-2.5-flash", "gemini-2.5-pro", "gemini-3.0-pro", "gemini-image"];

export function ChatPage({
  embedded = false,
  railOpen = true,
  fullscreen = false,
  headerExtra,
  onToggleRail,
  onToggleFullscreen,
}: {
  embedded?: boolean;
  railOpen?: boolean;
  fullscreen?: boolean;
  headerExtra?: ReactNode;
  onToggleRail?: () => void;
  onToggleFullscreen?: () => void;
} = {}) {
  const { t } = useI18n();
  const [models, setModels] = useState<GeminiModelItem[]>([]);
  const [selectedModel, setSelectedModel] = useState("gemini-2.5-flash");
  const [systemPrompt, setSystemPrompt] = useState("");
  const [showSystemPrompt, setShowSystemPrompt] = useState(false);
  const [input, setInput] = useState("");
  const [turns, setTurns] = useState<ChatTurn[]>([]);
  const [streaming, setStreaming] = useState(false);
  const [accounts, setAccounts] = useState<GeminiCookieAccount[]>([]);

  const abortRef = useRef<AbortController | null>(null);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  const loadModels = useCallback(async () => {
    try {
      const res = await listGeminiModels();
      const items = res.data ?? [];
      setModels(items);
      const firstId = items[0]?.id;
      if (firstId && !items.some((m) => m.id === selectedModel)) {
        setSelectedModel(firstId);
      }
    } catch {
      // Keep default model fallback when model catalog fails to load.
    }
  }, [selectedModel]);

  useEffect(() => {
    void loadModels();
  }, [loadModels]);

  useEffect(() => {
    let cancelled = false;
    void listGeminiCookies()
      .then((res) => {
        if (!cancelled) setAccounts(res.items ?? []);
      })
      .catch(() => {
        // The rail keeps its empty state when the cookie list is unavailable.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [turns, streaming]);

  const sendPrompt = async (overrideText?: string) => {
    const promptText = (overrideText ?? input).trim();
    if (!promptText || streaming) return;

    if (!overrideText) setInput("");

    const userTurn: ChatTurn = {
      id: `u-${Date.now()}`,
      role: "user",
      content: promptText,
    };
    const assistantId = `a-${Date.now() + 1}`;
    const assistantTurn: ChatTurn = {
      id: assistantId,
      role: "assistant",
      content: "",
      reasoning: "",
    };

    const nextHistory = [...turns, userTurn];
    setTurns([...nextHistory, assistantTurn]);
    setStreaming(true);

    const controller = new AbortController();
    abortRef.current = controller;

    try {
      const apiMessages = nextHistory.map((m) => ({
        role: m.role,
        content: m.content,
      }));
      let accumulatedText = "";
      let accumulatedReasoning = "";

      await streamSSEPost(
        "/api/hub/playground/inference",
        {
          provider: "gemini",
          endpoint: "chat",
          model: selectedModel,
          system: systemPrompt.trim() || undefined,
          prompt: "",
          messages: apiMessages,
          stream: true,
        },
        (eventName, data) => {
          const next = applyGeminiChatSSEEvent(
            { text: accumulatedText, reasoning: accumulatedReasoning },
            eventName,
            data,
          );
          if (next.done || !next.changed) return;
          accumulatedText = next.text;
          accumulatedReasoning = next.reasoning;
          setTurns((prev) =>
            prev.map((item) =>
              item.id === assistantId
                ? { ...item, content: accumulatedText, reasoning: accumulatedReasoning }
                : item,
            ),
          );
        },
        controller.signal,
      );
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      setTurns((prev) =>
        prev.map((item) =>
          item.id === assistantId
            ? { ...item, content: item.content ? `${item.content}\n\n${msg}` : msg, error: true }
            : item,
        ),
      );
    } finally {
      abortRef.current = null;
      setStreaming(false);
    }
  };

  const modelOptions = useMemo<SelectOption[]>(() => {
    const ids = models.length > 0 ? models.map((m) => m.id) : FALLBACK_MODEL_IDS;
    return ids.map((id) => ({ value: id, label: id }));
  }, [models]);

  const enabledAccounts = accounts.filter((account) => account.status === "enabled").length;
  const healthyAccounts = accounts.filter(
    (account) => account.status === "enabled" && account.health === "ok",
  ).length;

  const stageStatusTone: "ok" | "warn" | "neutral" =
    accounts.length === 0 ? "neutral" : healthyAccounts > 0 ? "ok" : "warn";
  const stageStatusText =
    accounts.length === 0
      ? t("gemini.chat.badgeNoAccounts")
      : t("gemini.chat.badgeAccounts", healthyAccounts, accounts.length);

  const stage = (
    <section className="flex-1 min-w-0 min-h-[420px] lg:min-h-0 panel-surface flex flex-col overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5">
        <div className="flex flex-wrap items-center gap-1.5 min-w-0 flex-1">
          {embedded && onToggleRail ? (
            <button
              type="button"
              onClick={onToggleRail}
              aria-pressed={railOpen}
              aria-label={t("gemini.chat.toggleRail")}
              title={t("gemini.chat.toggleRail")}
              className={`inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[var(--r-md)] border transition-colors ${
                railOpen
                  ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {railOpen ? (
                <PanelLeftClose className="h-3.5 w-3.5" strokeWidth={1.75} />
              ) : (
                <PanelLeftOpen className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
            </button>
          ) : null}

          <div className="flex items-center gap-1.5 min-w-[180px] max-w-[320px] flex-1">
            <GeminiMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <SearchableSelect
              className="flex-1 min-w-0"
              value={selectedModel}
              options={modelOptions}
              onChange={setSelectedModel}
              placeholder={t("gemini.chat.selectModel")}
              searchPlaceholder={t("gemini.chat.searchModel")}
            />
          </div>

          <Badge tone={stageStatusTone} className="tabular-nums">
            {stageStatusText}
          </Badge>
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {headerExtra}

          <button
            type="button"
            onClick={() => setShowSystemPrompt((v) => !v)}
            aria-pressed={showSystemPrompt}
            title={t("gemini.chat.systemShort")}
            className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border px-2 text-xs font-medium transition-colors ${
              showSystemPrompt
                ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                : systemPrompt.trim() !== ""
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
            }`}
          >
            <SlidersHorizontal className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span className="hidden sm:inline">{t("gemini.chat.systemShort")}</span>
          </button>

          <button
            type="button"
            disabled={streaming || turns.length === 0}
            onClick={() => {
              abortRef.current?.abort();
              setTurns([]);
            }}
            aria-label={t("gemini.chat.clear")}
            title={t("gemini.chat.clear")}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40 transition-colors"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
          </button>

          {embedded && onToggleFullscreen ? (
            <button
              type="button"
              onClick={onToggleFullscreen}
              aria-pressed={fullscreen}
              aria-label={fullscreen ? t("gemini.chat.exitFullscreen") : t("gemini.chat.fullscreen")}
              title={fullscreen ? t("gemini.chat.exitFullscreen") : t("gemini.chat.fullscreen")}
              className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors"
            >
              {fullscreen ? (
                <Minimize2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              ) : (
                <Maximize2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              )}
            </button>
          ) : null}
        </div>
      </div>

      {showSystemPrompt && (
        <div className="shrink-0 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5">
          <div className="mx-auto w-full max-w-3xl space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("gemini.chat.systemLabel")}
              </span>
              {systemPrompt.trim() !== "" && (
                <button
                  type="button"
                  onClick={() => setSystemPrompt("")}
                  className="text-xs text-[var(--text-3)] hover:text-[var(--text-1)]"
                >
                  {t("gemini.chat.systemClear")}
                </button>
              )}
            </div>
            <textarea
              rows={2}
              value={systemPrompt}
              onChange={(e) => setSystemPrompt(e.target.value)}
              placeholder={t("gemini.chat.systemPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs text-[var(--text-1)] resize-none outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-y-auto px-4 py-4">
        {turns.length === 0 ? (
          <div className="mx-auto flex h-full w-full max-w-lg flex-col items-center justify-center gap-3 py-4 text-center">
            <div className="flex h-9 w-9 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)]">
              <GeminiMark className="h-4.5 w-4.5" strokeWidth={1.5} />
            </div>
            <div className="space-y-1">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("gemini.chat.emptyTitle")}</h2>
              <p className="text-xs text-[var(--text-3)]">{t("gemini.chat.emptySub")}</p>
            </div>
            <div className="flex flex-wrap items-center justify-center gap-1.5">
              <button
                type="button"
                disabled={streaming}
                onClick={() => void sendPrompt(t("gemini.chat.starterPingPrompt"))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 py-1 text-xs text-[var(--text-2)] hover:border-[var(--ink)] hover:bg-[var(--surface)] hover:text-[var(--text-1)] disabled:opacity-45 transition-colors"
              >
                {t("gemini.chat.starterPing")}
              </button>
              <button
                type="button"
                disabled={streaming}
                onClick={() => void sendPrompt(t("gemini.chat.starterCanvasPrompt"))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 py-1 text-xs text-[var(--text-2)] hover:border-[var(--ink)] hover:bg-[var(--surface)] hover:text-[var(--text-1)] disabled:opacity-45 transition-colors"
              >
                {t("gemini.chat.starterCanvas")}
              </button>
            </div>
          </div>
        ) : (
          <div className="mx-auto w-full max-w-3xl space-y-3.5">
            {turns.map((turn) => {
              if (turn.role === "user") {
                return (
                  <div key={turn.id} className="flex justify-end">
                    <div className="max-w-[82%] rounded-[var(--r-lg)] bg-[var(--accent-soft)] border border-[var(--accent-border)] px-3.5 py-2 text-xs text-[var(--text-1)] whitespace-pre-wrap break-words">
                      {turn.content}
                    </div>
                  </div>
                );
              }
              const segments = parseGeminiMediaSegments(turn.content);
              return (
                <div key={turn.id} className="space-y-2 max-w-[92%]">
                  {turn.reasoning && (
                    <details className="thinking-details rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2 text-xs">
                      <summary className="cursor-pointer font-medium text-[var(--text-2)] select-none">
                        {t("gemini.chat.thinkingLabel")}
                      </summary>
                      <pre className="mt-2 whitespace-pre-wrap break-words font-mono text-[11px] text-[var(--text-2)]">
                        {turn.reasoning}
                      </pre>
                    </details>
                  )}
                  <div
                    className={`rounded-[var(--r-lg)] border px-3.5 py-2.5 text-xs ${
                      turn.error
                        ? "border-[var(--bad)] bg-[var(--bad-bg)] text-[var(--bad)]"
                        : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-1)]"
                    }`}
                  >
                    {segments.length === 0 ? (
                      <span className="text-[var(--text-3)]">…</span>
                    ) : (
                      segments.map((seg, idx) => {
                        if (seg.kind === "image") {
                          return (
                            <div key={idx} className="my-2">
                              <img
                                src={seg.src}
                                alt={seg.alt}
                                className="max-h-96 rounded-[var(--r-md)] border border-[var(--border-1)] object-contain"
                              />
                            </div>
                          );
                        }
                        if (seg.kind === "audio") {
                          return (
                            <div key={idx} className="my-2 space-y-1">
                              <div className="text-[11px] text-[var(--text-2)]">{seg.label}</div>
                              <audio controls src={seg.src} className="w-full max-w-md" />
                            </div>
                          );
                        }
                        if (seg.kind === "video") {
                          return (
                            <div key={idx} className="my-2 space-y-1">
                              <div className="text-[11px] text-[var(--text-2)]">{seg.label}</div>
                              <video
                                controls
                                src={seg.src}
                                className="max-h-80 w-full max-w-lg rounded-[var(--r-md)] border border-[var(--border-1)]"
                              />
                            </div>
                          );
                        }
                        if (seg.kind === "html") {
                          return <HtmlCanvasCard key={idx} html={seg.html} />;
                        }
                        return <MarkdownView key={idx} content={seg.text} />;
                      })
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
        <div ref={bottomRef} />
      </div>

      <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5">
        <div className="mx-auto w-full max-w-3xl space-y-1.5">
          <div className="flex items-end gap-2">
            <textarea
              rows={1}
              value={input}
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey) {
                  e.preventDefault();
                  void sendPrompt();
                }
              }}
              placeholder={t("gemini.chat.placeholder")}
              className="flex-1 min-h-[38px] max-h-36 resize-y rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-2 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
            {streaming ? (
              <button
                type="button"
                onClick={() => abortRef.current?.abort()}
                className="inline-flex h-[38px] shrink-0 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 text-xs font-medium text-[var(--bad)] hover:opacity-90"
              >
                <Square className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("gemini.chat.stop")}</span>
              </button>
            ) : (
              <button
                type="button"
                disabled={!input.trim()}
                onClick={() => void sendPrompt()}
                className="btn-primary inline-flex h-[38px] shrink-0 items-center gap-1.5 rounded-[var(--r-md)] px-3.5 text-xs font-medium disabled:opacity-45"
              >
                <Send className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("gemini.chat.send")}</span>
              </button>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-3)]">
            <span className="font-mono truncate">
              {t("gemini.chat.endpointMeta", enabledAccounts, accounts.length)}
            </span>
            <a
              href="https://gemini.google.com"
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-[var(--text-2)] hover:text-[var(--text-1)]"
            >
              <ExternalLink className="h-3 w-3" strokeWidth={1.5} />
              <span>{t("gemini.chat.openPortal")}</span>
            </a>
          </div>
        </div>
      </div>
    </section>
  );

  if (!embedded) {
    return (
      <div className="flex-1 min-h-0 flex flex-col gap-3">
        <div className="shrink-0">
          <h1 className="text-base font-semibold text-[var(--text-1)]">
            {t("gemini.chat.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.chat.subtitle")}</p>
        </div>
        {stage}
      </div>
    );
  }

  return (
    <div className="flex-1 min-h-0 flex flex-col lg:flex-row gap-2.5">
      {railOpen ? (
        <aside className="w-full lg:w-[272px] shrink-0 panel-surface flex flex-col min-h-0 max-h-[320px] lg:max-h-none overflow-hidden">
          <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-2.5 py-2">
            <div className="flex min-w-0 items-center gap-1.5">
              <GeminiMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
              <h2 className="truncate text-xs font-semibold text-[var(--text-1)]">
                {t("gemini.chat.railTitle")}
              </h2>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                ({accounts.length})
              </span>
            </div>
            <a
              href="#free/keys?provider=gemini"
              className="inline-flex h-6 shrink-0 items-center rounded-[var(--r-sm)] px-1.5 text-[11px] font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors"
            >
              {t("gemini.chat.manage")}
            </a>
          </div>

          <div className="shrink-0 border-b border-[var(--border-1)] bg-[var(--surface-2)] p-2.5">
            <a
              href="#free/keys?provider=gemini"
              className="inline-flex h-7 w-full items-center justify-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
            >
              <Plus className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
              <span>{t("gemini.chat.addCookie")}</span>
            </a>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border-1)]">
            {accounts.length === 0 ? (
              <div className="p-4 text-center text-xs text-[var(--text-3)]">
                {t("gemini.chat.railEmpty")}
              </div>
            ) : (
              accounts.map((account) => (
                <div key={account.id} className="px-2.5 py-2 space-y-0.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate text-xs font-medium text-[var(--text-1)]">
                      {account.label}
                    </span>
                    <Badge tone={geminiCookieTone(account)}>
                      {geminiCookieLabel(account, t)}
                    </Badge>
                  </div>
                  <div className="flex items-center justify-between gap-2 font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                    <span>{t("gemini.chat.cookieCount", account.cookie_count)}</span>
                    <span className="truncate">
                      {account.proxy_name || t("gemini.common.direct")}
                    </span>
                  </div>
                </div>
              ))
            )}
          </div>
        </aside>
      ) : null}
      {stage}
    </div>
  );
}
