import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import {
  ArrowUpRight,
  Check,
  Copy,
  Loader2,
  Maximize2,
  Minimize2,
  PanelLeftClose,
  PanelLeftOpen,
  Plug,
  Power,
  RotateCcw,
  ScanSearch,
  Send,
  Shield,
  SlidersHorizontal,
  Square,
  Terminal,
  Trash2,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { MarkdownView } from "../../../components/MarkdownView";
import { SearchableSelect, type SelectOption } from "../../../components/SearchableSelect";
import { useToast } from "../../../components/Toast";
import { extractPlaygroundSSEDelta, streamSSEPost } from "../../../lib/api";
import { copyText, formatDurationMs, formatNumber } from "../../../lib/format";
import { ThinkingPanel } from "../../../pages/hub/PlaygroundChatPanel";
import { useFreeKitI18n } from "./i18n";
import {
  appendMirrorChatDelta,
  buildMirrorChatApiMessages,
  isMirrorModelVisible,
  loadMirrorChatStore,
  markMirrorChatError,
  pickDefaultMirrorModel,
  saveMirrorChatStore,
  sliceMessagesForRetry,
  type ApiChatMirrorProviderId,
  type MirrorChatMessage,
  type MirrorChatStore,
} from "./mirrorChat";
import type {
  FreeKitKeyView,
  FreeKitModelEntry,
  FreeKitProviderMeta,
  MarkComponent,
} from "./types";

const DEFAULT_MAX_TOKENS = 2048;

export interface FreeMirrorChatStageProps {
  providerId: ApiChatMirrorProviderId;
  selectedAccountId?: string;
  meta: FreeKitProviderMeta;
  mark: MarkComponent;
  keys?: readonly FreeKitKeyView[];
  readyCount?: number;
  readyBadgeText?: string;
  models: readonly FreeKitModelEntry[];
  modelsLoading: boolean;
  providerEnabled: boolean;
  enablingProvider: boolean;
  bridgePaired?: boolean;
  railOpen: boolean;
  fullscreen: boolean;
  extraHeaderControls?: React.ReactNode;
  emptyNeedKeyTitle?: string;
  emptyNeedKeySub?: string;
  quickAddLabel?: string;
  onQuickAddPrimary?: () => void;
  onToggleRail: () => void;
  onToggleFullscreen: () => void;
  onOpenPortal: () => void;
  onOpenOAuth?: () => void;
  onOpenBridge?: (tab: "extension" | "scan") => void;
  onEnableProvider: () => Promise<void>;
  onOpenPlayground: (model?: string) => void;
}

export function FreeMirrorChatStage({
  providerId,
  selectedAccountId,
  meta,
  mark: ActiveMark,
  keys = [],
  readyCount,
  readyBadgeText,
  models,
  modelsLoading,
  providerEnabled,
  enablingProvider,
  bridgePaired = false,
  railOpen,
  fullscreen,
  extraHeaderControls,
  emptyNeedKeyTitle,
  emptyNeedKeySub,
  quickAddLabel,
  onQuickAddPrimary,
  onToggleRail,
  onToggleFullscreen,
  onOpenPortal,
  onOpenOAuth,
  onOpenBridge,
  onEnableProvider,
  onOpenPlayground,
}: FreeMirrorChatStageProps) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [chatStore, setChatStore] = useState<MirrorChatStore>(() => loadMirrorChatStore());
  const [selectedModels, setSelectedModels] = useState<Partial<Record<ApiChatMirrorProviderId, string>>>({});
  const [systemPrompts, setSystemPrompts] = useState<Partial<Record<ApiChatMirrorProviderId, string>>>({});
  const [showSystemPrompt, setShowSystemPrompt] = useState(false);
  const [draft, setDraft] = useState("");
  const [streaming, setStreaming] = useState(false);
  const [copiedId, setCopiedId] = useState("");

  const abortRef = useRef<AbortController | null>(null);
  const copyTimerRef = useRef<number | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);

  const history = useMemo(() => chatStore[providerId] ?? [], [chatStore, providerId]);
  const systemPrompt = systemPrompts[providerId] ?? "";
  const activeModel = useMemo(
    () => pickDefaultMirrorModel(models, selectedModels[providerId] ?? ""),
    [models, providerId, selectedModels],
  );

  const enabledKeysCount = useMemo(
    () => (readyCount !== undefined ? readyCount : keys.filter((k) => k.enabled).length),
    [keys, readyCount],
  );
  const hasUsableKey = enabledKeysCount > 0;
  const canSend = hasUsableKey && providerEnabled && activeModel !== "" && !streaming;

  const modelOptions = useMemo<SelectOption[]>(() => {
    const visibleFirst = [...models].sort(
      (a, b) => Number(isMirrorModelVisible(b)) - Number(isMirrorModelVisible(a)),
    );
    return visibleFirst.map((m) => ({
      value: m.id,
      label: m.id,
      meta: m.free ? t("freekit.models.capFree") : undefined,
    }));
  }, [models, t]);

  const starterPrompts = useMemo(
    () => [
      { id: "hello", label: t("freekit.mirror.chat.starterHello"), text: t("freekit.mirror.chat.starterHelloPrompt") },
      { id: "code", label: t("freekit.mirror.chat.starterCode"), text: t("freekit.mirror.chat.starterCodePrompt") },
      { id: "reason", label: t("freekit.mirror.chat.starterReason"), text: t("freekit.mirror.chat.starterReasonPrompt") },
    ],
    [t],
  );

  useEffect(() => {
    saveMirrorChatStore(chatStore);
  }, [chatStore]);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
      setStreaming(false);
    };
  }, [providerId]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, []);

  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [history]);

  const updateProviderHistory = useCallback(
    (pid: ApiChatMirrorProviderId, updater: (prev: MirrorChatMessage[]) => MirrorChatMessage[]) => {
      setChatStore((prev) => ({
        ...prev,
        [pid]: updater(prev[pid] ?? []),
      }));
    },
    [],
  );

  const handleCopy = async (id: string, value: string) => {
    const ok = await copyText(value);
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopiedId(id);
    pushToast(t("common.copied"), "ok");
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      setCopiedId((prev) => (prev === id ? "" : prev));
      copyTimerRef.current = null;
    }, 1500);
  };

  const executeTurn = useCallback(
    async (conversation: MirrorChatMessage[]) => {
      if (!activeModel || !hasUsableKey || !providerEnabled || streaming || conversation.length === 0) {
        return;
      }
      const targetPid = providerId;
      const targetModel = activeModel;
      const assistantId = `a-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
      const assistantTurn: MirrorChatMessage = {
        id: assistantId,
        role: "assistant",
        text: "",
        reasoning: "",
        meta: { model: targetModel },
      };

      updateProviderHistory(targetPid, () => [...conversation, assistantTurn]);
      setStreaming(true);

      const controller = new AbortController();
      abortRef.current = controller;
      const started = performance.now();
      let routedProvider = "";
      let requestId = "";

      try {
        await streamSSEPost(
          "/api/hub/playground/inference",
          {
            provider: targetPid,
            account_id: selectedAccountId || undefined,
            endpoint: "chat",
            model: targetModel,
            system: systemPrompt.trim() || undefined,
            prompt: "",
            messages: buildMirrorChatApiMessages(conversation),
            max_tokens: DEFAULT_MAX_TOKENS,
            stream: true,
          },
          (eventName, data) => {
            const parsed = extractPlaygroundSSEDelta(eventName, data);
            if (parsed.requestId && !requestId) requestId = parsed.requestId;
            if (parsed.error) {
              throw new Error(parsed.error);
            }
            if (parsed.text || parsed.reasoning) {
              updateProviderHistory(targetPid, (prev) =>
                appendMirrorChatDelta(prev, assistantId, parsed.text ?? "", parsed.reasoning ?? ""),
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

        const durationMs = Math.round(performance.now() - started);
        updateProviderHistory(targetPid, (prev) =>
          prev.map((m) =>
            m.id === assistantId
              ? {
                  ...m,
                  meta: {
                    ...m.meta,
                    provider: routedProvider || targetPid,
                    model: targetModel,
                    durationMs,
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
        updateProviderHistory(targetPid, (prev) => markMirrorChatError(prev, assistantId, message));
      } finally {
        if (abortRef.current === controller) {
          abortRef.current = null;
        }
        setStreaming(false);
      }
    },
    [activeModel, hasUsableKey, providerEnabled, providerId, selectedAccountId, streaming, systemPrompt, t, updateProviderHistory],
  );

  const handleSend = useCallback(
    (overrideText?: string) => {
      const text = (overrideText ?? draft).trim();
      if (!text || !canSend) return;
      const userMsg: MirrorChatMessage = {
        id: `u-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
        role: "user",
        text,
      };
      if (overrideText === undefined) {
        setDraft("");
      }
      void executeTurn([...history, userMsg]);
    },
    [canSend, draft, executeTurn, history],
  );

  const handleRetry = (index: number) => {
    if (!canSend) return;
    const sliced = sliceMessagesForRetry(history, index);
    if (sliced.length === 0) return;
    void executeTurn(sliced);
  };

  const handleComposerKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      handleSend();
    }
  };

  const statusTone = !hasUsableKey || !providerEnabled ? "neutral" : "ok";
  const statusText = !hasUsableKey
    ? (readyBadgeText ?? t("freekit.mirror.chat.noKeysBadge"))
    : !providerEnabled
      ? t("freekit.status.disabled")
      : (readyBadgeText ?? t("freekit.mirror.chat.readyBadge", formatNumber(enabledKeysCount, locale)));

  const composerPlaceholder = !hasUsableKey
    ? t("freekit.mirror.chat.placeholderNoKey", meta.name)
    : !providerEnabled
      ? t("freekit.mirror.chat.placeholderDisabled", meta.name)
      : t("freekit.mirror.chat.placeholder", meta.name);

  return (
    <section className="flex-1 min-w-0 min-h-[420px] lg:min-h-0 panel-surface flex flex-col overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5">
        <div className="flex flex-wrap items-center gap-1.5 min-w-0 flex-1">
          <button
            type="button"
            onClick={onToggleRail}
            aria-pressed={railOpen}
            aria-label={t("freekit.mirror.toggleRail")}
            title={t("freekit.mirror.toggleRail")}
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

          <div className="flex items-center gap-1.5 min-w-[180px] max-w-[340px] flex-1">
            <ActiveMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <SearchableSelect
              className="flex-1 min-w-0"
              value={activeModel}
              options={modelOptions}
              onChange={(next) => setSelectedModels((prev) => ({ ...prev, [providerId]: next }))}
              placeholder={modelsLoading ? t("common.loading") : t("freekit.mirror.chat.selectModel")}
              searchPlaceholder={t("common.search")}
            />
          </div>

          <Badge tone={statusTone} className="tabular-nums">
            {statusText}
          </Badge>
          {extraHeaderControls}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            onClick={() => setShowSystemPrompt((v) => !v)}
            aria-pressed={showSystemPrompt}
            title={t("freekit.mirror.chat.systemPrompt")}
            className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border px-2 text-xs font-medium transition-colors ${
              showSystemPrompt
                ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                : systemPrompt.trim() !== ""
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
            }`}
          >
            <SlidersHorizontal className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span className="hidden sm:inline">{t("freekit.mirror.chat.systemShort")}</span>
          </button>

          <button
            type="button"
            disabled={streaming || history.length === 0}
            onClick={() => updateProviderHistory(providerId, () => [])}
            title={t("common.clear")}
            aria-label={t("common.clear")}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] disabled:opacity-40 transition-colors"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
          </button>

          <button
            type="button"
            onClick={onToggleFullscreen}
            aria-pressed={fullscreen}
            title={fullscreen ? t("freekit.mirror.exitFullscreen") : t("freekit.mirror.fullscreen")}
            aria-label={fullscreen ? t("freekit.mirror.exitFullscreen") : t("freekit.mirror.fullscreen")}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors"
          >
            {fullscreen ? (
              <Minimize2 className="h-3.5 w-3.5" strokeWidth={1.5} />
            ) : (
              <Maximize2 className="h-3.5 w-3.5" strokeWidth={1.5} />
            )}
          </button>
        </div>
      </div>

      {showSystemPrompt && (
        <div className="shrink-0 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5">
          <div className="mx-auto w-full max-w-3xl space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("freekit.mirror.chat.systemPrompt")}
              </span>
              {systemPrompt.trim() !== "" && (
                <button
                  type="button"
                  onClick={() => setSystemPrompts((prev) => ({ ...prev, [providerId]: "" }))}
                  className="text-xs text-[var(--text-3)] hover:text-[var(--text-1)]"
                >
                  {t("common.clear")}
                </button>
              )}
            </div>
            <textarea
              rows={2}
              value={systemPrompt}
              onChange={(e) => setSystemPrompts((prev) => ({ ...prev, [providerId]: e.target.value }))}
              placeholder={t("freekit.mirror.chat.systemPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs text-[var(--text-1)] resize-none"
            />
          </div>
        </div>
      )}

      {hasUsableKey && !providerEnabled && (
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--warn-bg)] px-3 py-1.5 text-xs">
          <div className="flex items-center gap-2 min-w-0 text-[var(--warn)]">
            <Power className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="truncate">{t("freekit.mirror.chat.providerDisabledBanner", meta.name)}</span>
          </div>
          <button
            type="button"
            disabled={enablingProvider}
            onClick={() => void onEnableProvider()}
            className="btn-primary inline-flex h-7 shrink-0 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <Power className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.mirror.chat.enableProvider", meta.name)}</span>
          </button>
        </div>
      )}

      <div ref={scrollRef} className="flex-1 min-h-0 overflow-y-auto px-4 py-4">
        {history.length === 0 ? (
          <div className="mx-auto flex h-full w-full max-w-lg flex-col items-center justify-center gap-3 py-4 text-center">
            <div className="flex h-9 w-9 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)]">
              <ActiveMark className="h-4.5 w-4.5" strokeWidth={1.5} />
            </div>

            {!hasUsableKey ? (
              <>
                <div className="space-y-1">
                  <h2 className="text-sm font-semibold text-[var(--text-1)]">
                    {emptyNeedKeyTitle ?? t("freekit.mirror.chat.emptyNeedKeyTitle", meta.name)}
                  </h2>
                  <p className="text-xs text-[var(--text-2)] leading-relaxed">
                    {emptyNeedKeySub ?? t("freekit.mirror.chat.emptyNeedKeySub")}
                  </p>
                </div>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {onQuickAddPrimary ? (
                    <button
                      type="button"
                      onClick={onQuickAddPrimary}
                      className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                    >
                      <Shield className="h-3.5 w-3.5" strokeWidth={1.5} />
                      <span>{quickAddLabel ?? t("freekit.keys.addManual")}</span>
                    </button>
                  ) : meta.supportsOAuthPKCE && onOpenOAuth ? (
                    <button
                      type="button"
                      onClick={onOpenOAuth}
                      className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                    >
                      <Shield className="h-3.5 w-3.5" strokeWidth={1.5} />
                      <span>{t("freekit.keys.oauthBtn")}</span>
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={onOpenPortal}
                      className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                    >
                      <span>{t("freekit.mirror.openPortalPrimary", meta.shortName)}</span>
                      <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.5} />
                    </button>
                  )}

                  {onOpenBridge ? (
                    <button
                      type="button"
                      onClick={() => onOpenBridge(bridgePaired ? "scan" : "extension")}
                      className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
                    >
                      {bridgePaired ? (
                        <ScanSearch className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                      ) : (
                        <Plug className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                      )}
                      <span>
                        {bridgePaired ? t("freekit.bridge.scanBtn") : t("freekit.bridge.tabExtension")}
                      </span>
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={onOpenPortal}
                      className="inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
                    >
                      <span>{t("freekit.mirror.openPortalPrimary", meta.shortName)}</span>
                      <ArrowUpRight className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                    </button>
                  )}
                </div>
              </>
            ) : (
              <>
                <div className="space-y-1">
                  <h2 className="text-sm font-semibold text-[var(--text-1)]">
                    {t("freekit.mirror.chat.emptyTitle", meta.name)}
                  </h2>
                  <p className="text-xs text-[var(--text-3)]">
                    {activeModel
                      ? t("freekit.mirror.chat.emptyModelSub", activeModel, meta.rateLimitSummary)
                      : t("freekit.mirror.chat.emptyNoModelSub")}
                  </p>
                </div>
                <div className="flex flex-wrap items-center justify-center gap-1.5">
                  {starterPrompts.map((chip) => (
                    <button
                      key={chip.id}
                      type="button"
                      disabled={!canSend}
                      onClick={() => handleSend(chip.text)}
                      className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 py-1 text-xs text-[var(--text-2)] hover:border-[var(--ink)] hover:bg-[var(--surface)] hover:text-[var(--text-1)] disabled:opacity-45 transition-colors"
                    >
                      {chip.label}
                    </button>
                  ))}
                </div>
              </>
            )}
          </div>
        ) : (
          <div className="mx-auto w-full max-w-3xl space-y-3.5">
            {history.map((msg, idx) => {
              const isStreamingThis = streaming && idx === history.length - 1 && msg.role === "assistant";
              const canRetry =
                canSend && (msg.role === "user" || (idx > 0 && history[idx - 1]?.role === "user"));
              const copyKey = `mirror-chat-${msg.id}`;

              return (
                <div
                  key={msg.id}
                  className={`flex flex-col gap-1 ${msg.role === "user" ? "items-end" : "items-start"}`}
                >
                  <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--text-3)]">
                    <span className="font-medium text-[var(--text-2)]">
                      {msg.role === "user" ? t("hub.play.you") : meta.name}
                    </span>
                    {msg.meta?.model && (
                      <span className="font-mono text-[11px] text-[var(--text-3)]">{msg.meta.model}</span>
                    )}
                    {msg.meta?.durationMs !== undefined && (
                      <span className="font-mono text-[11px] tabular-nums">
                        {formatDurationMs(msg.meta.durationMs)}
                      </span>
                    )}
                    {msg.text && (
                      <button
                        type="button"
                        onClick={() => void handleCopy(copyKey, msg.text)}
                        className="inline-flex items-center rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        title={t("freekit.common.copy")}
                        aria-label={t("freekit.common.copy")}
                      >
                        {copiedId === copyKey ? (
                          <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.5} />
                        ) : (
                          <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
                        )}
                      </button>
                    )}
                    {canRetry && (
                      <button
                        type="button"
                        onClick={() => handleRetry(idx)}
                        className="inline-flex items-center rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        title={t("freekit.common.retry")}
                        aria-label={t("freekit.common.retry")}
                      >
                        <RotateCcw className="h-3.5 w-3.5" strokeWidth={1.5} />
                      </button>
                    )}
                  </div>

                  <div
                    className={`max-w-[88%] rounded-[var(--r-lg)] border px-3.5 py-2.5 ${
                      msg.role === "user"
                        ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--text-1)]"
                        : msg.meta?.isError
                          ? "border-[var(--bad)]/40 bg-[var(--bad-bg)] text-[var(--bad)]"
                          : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-1)]"
                    }`}
                  >
                    {msg.role === "assistant" && msg.reasoning && (
                      <ThinkingPanel
                        reasoning={msg.reasoning}
                        defaultOpen={isStreamingThis && !msg.text}
                      />
                    )}
                    {msg.text ? (
                      msg.role === "assistant" ? (
                        <MarkdownView content={msg.text} />
                      ) : (
                        <p className="text-[13px] leading-relaxed whitespace-pre-wrap break-words">
                          {msg.text}
                        </p>
                      )
                    ) : isStreamingThis ? (
                      <span className="inline-flex items-center gap-2 text-xs text-[var(--text-3)]">
                        <Loader2 className="h-3.5 w-3.5 animate-spin" strokeWidth={1.5} />
                        <span>{t("freekit.mirror.chat.streaming")}</span>
                      </span>
                    ) : null}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-2.5">
        <div className="mx-auto w-full max-w-3xl space-y-1.5">
          <div className="flex items-end gap-2">
            <textarea
              rows={1}
              value={draft}
              disabled={!hasUsableKey || !providerEnabled}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={handleComposerKeyDown}
              placeholder={composerPlaceholder}
              aria-label={composerPlaceholder}
              className="flex-1 min-h-[38px] max-h-36 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-2 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] resize-y disabled:opacity-50"
            />
            {streaming ? (
              <button
                type="button"
                onClick={() => abortRef.current?.abort()}
                className="inline-flex h-[38px] shrink-0 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 text-xs font-medium text-[var(--bad)] hover:opacity-90"
              >
                <Square className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.mirror.chat.stop")}</span>
              </button>
            ) : (
              <button
                type="button"
                disabled={!canSend || draft.trim() === ""}
                onClick={() => handleSend()}
                className="btn-primary inline-flex h-[38px] shrink-0 items-center gap-1.5 px-3.5 text-xs font-medium disabled:opacity-45"
              >
                <Send className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.mirror.chat.send")}</span>
              </button>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-3)]">
            <span className="font-mono truncate">
              {meta.endpoint} · {meta.rateLimitSummary}
            </span>
            <button
              type="button"
              onClick={() => onOpenPlayground(activeModel || undefined)}
              className="inline-flex items-center gap-1 text-[var(--text-2)] hover:text-[var(--text-1)]"
            >
              <Terminal className="h-3 w-3" strokeWidth={1.5} />
              <span>{t("freekit.mirror.openPlayground")}</span>
            </button>
          </div>
        </div>
      </div>
    </section>
  );
}
