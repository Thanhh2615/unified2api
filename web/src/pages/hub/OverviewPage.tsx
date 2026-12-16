import {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Boxes,
  GripVertical,
  KeyRound,
  RefreshCw,
  Server,
} from "lucide-react";
import { resolveGatewayOrigin } from "../../lib/api";
import {
  formatBytes,
  formatNumber,
  formatUptime,
  formatVersionBadge,
} from "../../lib/format";
import { isFreeMirrorProviderId } from "../../lib/routing";
import { moveGroupOrder, normalizeGroupOrder } from "../../lib/sidebarGroups";
import { useI18n } from "../../i18n";
import { MetricCard } from "../../components/MetricCard";
import { Badge, statusTone } from "../../components/Badge";
import { HubQuickEndpointsBar } from "../../components/HubQuickEndpointsBar";
import { StatusBar } from "../../components/StatusIndicator";
import {
  OverviewCardDragContext,
  getOverviewCardSurfaceClass,
} from "../../components/ProviderOverviewCard";
import { findProviderModule } from "../../providers/registry";
import { normalizeFreeProviderTab } from "../../providers/_shared/freekit/helpers";
import type { HubOverviewResponse, ProviderSummary } from "../../types/hub";
import {
  computeGridSlotOffsets,
  computeGridTargetIndex,
  deriveHubAttentionItems,
  isProviderLive,
  persistOverviewProviderOrder,
  readOverviewProviderOrder,
  type GridCardRect,
  type GridDragOffset,
  type HubAttentionItem,
} from "./overviewHelpers";

const CARD_DRAG_THRESHOLD_PX = 4;

interface ActiveGridDragView {
  readonly sourceId: string;
  readonly sourceIndex: number;
  readonly targetIndex: number;
  readonly offsetX: number;
  readonly offsetY: number;
  readonly offsets: readonly GridDragOffset[];
  readonly targetGuide: {
    readonly left: number;
    readonly top: number;
    readonly width: number;
    readonly height: number;
  } | null;
}

interface GridSettleView {
  readonly id: string;
  readonly offsetX: number;
  readonly offsetY: number;
  readonly animate: boolean;
}

function readNumberField(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function readBoolField(summary: Record<string, unknown> | undefined, key: string): boolean {
  return Boolean(summary && summary[key] === true);
}

function readProviderPoolRatio(p: ProviderSummary): { active: number; total: number } {
  const s = p.summary;
  const active =
    readNumberField(s, "accounts_healthy") ??
    readNumberField(s, "accounts_active") ??
    readNumberField(s, "keys_active") ??
    readNumberField(s, "keys_enabled") ??
    readNumberField(s, "proxies_healthy") ??
    (p.status === "ok" ? 1 : 0);
  const total =
    readNumberField(s, "accounts_total") ??
    readNumberField(s, "keys_total") ??
    readNumberField(s, "proxies_total") ??
    (p.enabled ? 1 : 0);
  return { active: Math.max(0, active), total: Math.max(active, total) };
}

function FallbackProviderCard({
  provider,
  onOpen,
}: {
  provider: ProviderSummary;
  onOpen?: () => void;
}) {
  const { t } = useI18n();
  const dragCtx = useContext(OverviewCardDragContext);
  const proxiesHealthy = readNumberField(provider.summary, "proxies_healthy");
  const proxiesTotal = readNumberField(provider.summary, "proxies_total");
  const accountsActive = readNumberField(provider.summary, "accounts_active");
  const accountsTotal = readNumberField(provider.summary, "accounts_total");
  const keysActive = readNumberField(provider.summary, "keys_active");
  const keysTotal = readNumberField(provider.summary, "keys_total");
  const anonOn = readBoolField(provider.summary, "anonymous");
  const mirrorOn = readBoolField(provider.summary, "mirror_enabled") || Boolean(provider.mirror_enabled);
  const tone = statusTone(provider.status);
  const live = isProviderLive(provider);

  return (
    <article
      className={`${getOverviewCardSurfaceClass(live, Boolean(dragCtx?.isDragging))} p-3 flex h-full flex-col justify-between gap-2.5 transition-[border-color,box-shadow,opacity,background-color]`}
    >
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <StatusBar
            tone={tone === "ok" || tone === "warn" || tone === "bad" ? tone : "neutral"}
            size="md"
          />
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <h3 className="text-[13px] font-semibold text-[var(--text-1)] truncate">{provider.name}</h3>
              <span className="font-mono text-[10.5px] text-[var(--text-3)]">/{provider.id}/v1</span>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-[var(--text-2)] tabular-nums">
              <span>
                {t("common.model")}: <strong className="text-[var(--text-1)]">{provider.models_count}</strong>
              </span>
              <span>
                {t("hub.overview.maxBody")}:{" "}
                <strong className="text-[var(--text-1)]">{formatBytes(provider.max_body_bytes)}</strong>
              </span>
              {proxiesHealthy !== null && proxiesTotal !== null && (
                <span>{t("hub.overview.proxiesSummary", proxiesHealthy, proxiesTotal)}</span>
              )}
              {accountsActive !== null && accountsTotal !== null && (
                <span>{t("hub.overview.accountsSummary", accountsActive, accountsTotal)}</span>
              )}
              {keysActive !== null && keysTotal !== null && (
                <span>
                  {t("hub.overview.metricKeys")}: <strong className="text-[var(--text-1)]">{keysActive}/{keysTotal}</strong>
                </span>
              )}
              {anonOn && <Badge tone="ok">{t("hub.overview.anonymousOn")}</Badge>}
              {provider.has_mirror && mirrorOn && (
                <Badge tone="accent">
                  {t("hub.overview.mirrorOn")} {provider.mirror_listen ? `(${provider.mirror_listen})` : ""}
                </Badge>
              )}
            </div>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Badge tone={tone} className="font-mono">
            {t(`status.${provider.status}`)}
          </Badge>
          {dragCtx?.enabled && (
            <button
              type="button"
              data-provider-drag-handle={provider.id}
              onPointerDown={dragCtx.onPointerDown}
              onKeyDown={dragCtx.onKeyDown}
              aria-label={t("hub.overview.reorderCard", provider.name)}
              title={t("hub.overview.reorderCardHint")}
              className="inline-flex h-5 w-5 shrink-0 touch-none items-center justify-center rounded-[var(--r-sm)] text-[var(--text-3)] transition-colors hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] cursor-grab active:cursor-grabbing"
            >
              <GripVertical className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-1)] pt-2">
        <div className="flex flex-wrap items-center gap-1 min-w-0">
          {(provider.capabilities ?? []).slice(0, 3).map((cap) => (
            <span
              key={cap}
              className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-2)]"
            >
              {cap}
            </span>
          ))}
        </div>
        {onOpen && (
          <button
            type="button"
            onClick={onOpen}
            className="inline-flex items-center gap-1 text-xs font-medium text-[var(--text-1)] hover:underline shrink-0"
          >
            <span>{t("hub.overview.openProvider")}</span>
            <ArrowRight className="h-3.5 w-3.5" strokeWidth={1.75} />
          </button>
        )}
      </div>
    </article>
  );
}

export function HubOverviewPage({
  onNavigate,
  data,
  loading,
  error,
  onRefresh,
}: {
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  data: HubOverviewResponse | null;
  loading: boolean;
  error: string;
  onRefresh: () => void;
}) {
  const { t, locale } = useI18n();
  const [providerOrder, setProviderOrder] = useState<string[]>(readOverviewProviderOrder);
  const [dragView, setDragView] = useState<ActiveGridDragView | null>(null);
  const [settleView, setSettleView] = useState<GridSettleView | null>(null);

  const gridRef = useRef<HTMLElement | null>(null);
  const cardElsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const cleanupDragRef = useRef<(() => void) | null>(null);
  const settleFrameRef = useRef<number | null>(null);
  const settleTimerRef = useRef<number | null>(null);

  const activeTunnelUrl = data?.listeners.active_tunnel_url?.trim() ?? "";
  const publicGatewayUrl = data?.listeners.public_gateway_url?.trim() ?? "";
  const isPublicOrigin = activeTunnelUrl !== "" || publicGatewayUrl !== "";
  const gatewayOrigin = resolveGatewayOrigin(
    data?.listeners.gateway_listen ?? ":8080",
    publicGatewayUrl,
    activeTunnelUrl,
  );

  const rollup = useMemo(() => {
    const providers = data?.providers ?? [];
    let healthySlots = 0;
    let totalSlots = 0;
    let healthyProviders = 0;
    let enabledProviders = 0;
    let mirrorsTotal = 0;
    let mirrorsActive = 0;
    for (const p of providers) {
      if (p.status === "ok") healthyProviders += 1;
      if (p.enabled) enabledProviders += 1;
      if (p.has_mirror) {
        mirrorsTotal += 1;
        if (readBoolField(p.summary, "mirror_enabled") || Boolean(p.mirror_enabled)) {
          mirrorsActive += 1;
        }
      }
      const ratio = readProviderPoolRatio(p);
      healthySlots += ratio.active;
      totalSlots += ratio.total;
    }
    const pct = totalSlots > 0 ? Math.round((healthySlots / totalSlots) * 100) : 0;
    return {
      healthySlots,
      totalSlots,
      healthyProviders,
      enabledProviders,
      providersCount: providers.length,
      mirrorsTotal,
      mirrorsActive,
      pct,
    };
  }, [data?.providers]);

  const orderedProviders = useMemo(() => {
    const providers = data?.providers ?? [];
    if (providers.length <= 1) return providers;
    const availableIds = providers.map((p) => p.id);
    const normalized = normalizeGroupOrder(providerOrder, availableIds);
    const byId = new Map(providers.map((p) => [p.id, p]));
    return normalized.flatMap((id) => {
      const item = byId.get(id);
      return item ? [item] : [];
    });
  }, [data?.providers, providerOrder]);

  const orderedProviderIds = useMemo(
    () => orderedProviders.map((p) => p.id),
    [orderedProviders],
  );

  const clearSettleTimers = useCallback(() => {
    if (settleFrameRef.current !== null) {
      window.cancelAnimationFrame(settleFrameRef.current);
      settleFrameRef.current = null;
    }
    if (settleTimerRef.current !== null) {
      window.clearTimeout(settleTimerRef.current);
      settleTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    return () => {
      cleanupDragRef.current?.();
      clearSettleTimers();
    };
  }, [clearSettleTimers]);

  const startSettleAnimation = useCallback(
    (id: string, offsetX: number, offsetY: number) => {
      clearSettleTimers();
      const reducedMotion =
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (reducedMotion || (Math.abs(offsetX) <= 0.5 && Math.abs(offsetY) <= 0.5)) {
        setSettleView(null);
        return;
      }

      setSettleView({ id, offsetX, offsetY, animate: false });
      settleFrameRef.current = window.requestAnimationFrame(() => {
        settleFrameRef.current = window.requestAnimationFrame(() => {
          settleFrameRef.current = null;
          setSettleView({ id, offsetX: 0, offsetY: 0, animate: true });
          settleTimerRef.current = window.setTimeout(() => {
            settleTimerRef.current = null;
            setSettleView(null);
          }, 180);
        });
      });
    },
    [clearSettleTimers],
  );

  const handleReorderProvider = useCallback(
    (sourceId: string, targetId: string) => {
      setProviderOrder((prev) => {
        const next = moveGroupOrder(prev, orderedProviderIds, sourceId, targetId);
        persistOverviewProviderOrder(next);
        return next;
      });
    },
    [orderedProviderIds],
  );

  const moveProviderByOffset = useCallback(
    (providerId: string, offset: -1 | 1) => {
      const index = orderedProviderIds.indexOf(providerId);
      const targetId = orderedProviderIds[index + offset];
      if (!targetId) return;
      handleReorderProvider(providerId, targetId);
      window.requestAnimationFrame(() => {
        const cardEl = cardElsRef.current.get(providerId);
        const handleBtn = cardEl?.querySelector<HTMLButtonElement>(
          `[data-provider-drag-handle="${providerId}"]`,
        );
        handleBtn?.focus();
      });
    },
    [handleReorderProvider, orderedProviderIds],
  );

  const handleCardGripPointerDown = useCallback(
    (event: ReactPointerEvent<HTMLButtonElement>, providerId: string) => {
      if (event.button !== 0 || orderedProviderIds.length <= 1) return;
      cleanupDragRef.current?.();
      clearSettleTimers();
      setSettleView(null);

      const startX = event.clientX;
      const startY = event.clientY;
      const pointerId = event.pointerId;
      const prevCursor = document.body.style.cursor;
      const prevUserSelect = document.body.style.userSelect;

      let session: {
        sourceId: string;
        sourceIndex: number;
        targetIndex: number;
        offsetX: number;
        offsetY: number;
        startPointerX: number;
        startPointerY: number;
        startScrollLeft: number;
        startScrollTop: number;
        gridOriginLeft: number;
        gridOriginTop: number;
        rects: GridCardRect[];
        minOffsetX: number;
        maxOffsetX: number;
        minOffsetY: number;
        maxOffsetY: number;
      } | null = null;

      const cleanup = () => {
        window.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointerup", onPointerEnd);
        window.removeEventListener("pointercancel", onPointerEnd);
        window.removeEventListener("blur", onWindowBlur);
        window.removeEventListener("keydown", onWindowKeyDown);
        document.body.style.cursor = prevCursor;
        document.body.style.userSelect = prevUserSelect;
        cleanupDragRef.current = null;
      };

      const activateSession = (): typeof session => {
        const rects: GridCardRect[] = [];
        for (const id of orderedProviderIds) {
          const el = cardElsRef.current.get(id);
          if (!el) return null;
          const box = el.getBoundingClientRect();
          rects.push({
            id,
            left: box.left,
            top: box.top,
            width: box.width,
            height: box.height,
          });
        }

        const sourceIndex = rects.findIndex((item) => item.id === providerId);
        const sourceRect = rects[sourceIndex];
        if (sourceIndex < 0 || !sourceRect || rects.length < 2) return null;

        let minLeft = Number.POSITIVE_INFINITY;
        let maxRight = Number.NEGATIVE_INFINITY;
        let minTop = Number.POSITIVE_INFINITY;
        let maxBottom = Number.NEGATIVE_INFINITY;
        for (const rect of rects) {
          if (rect.left < minLeft) minLeft = rect.left;
          if (rect.left + rect.width > maxRight) maxRight = rect.left + rect.width;
          if (rect.top < minTop) minTop = rect.top;
          if (rect.top + rect.height > maxBottom) maxBottom = rect.top + rect.height;
        }

        const gridBox = gridRef.current?.getBoundingClientRect();
        document.body.style.cursor = "grabbing";
        document.body.style.userSelect = "none";

        return {
          sourceId: providerId,
          sourceIndex,
          targetIndex: sourceIndex,
          offsetX: 0,
          offsetY: 0,
          startPointerX: startX,
          startPointerY: startY,
          startScrollLeft: gridRef.current?.scrollLeft ?? 0,
          startScrollTop: gridRef.current?.scrollTop ?? 0,
          gridOriginLeft: gridBox?.left ?? minLeft,
          gridOriginTop: gridBox?.top ?? minTop,
          rects,
          minOffsetX: minLeft - sourceRect.left - 8,
          maxOffsetX: maxRight - (sourceRect.left + sourceRect.width) + 8,
          minOffsetY: minTop - sourceRect.top - 8,
          maxOffsetY: maxBottom - (sourceRect.top + sourceRect.height) + 8,
        };
      };

      const onPointerMove = (moveEvent: PointerEvent) => {
        if (moveEvent.pointerId !== pointerId) return;
        if (!session) {
          if (Math.hypot(moveEvent.clientX - startX, moveEvent.clientY - startY) < CARD_DRAG_THRESHOLD_PX) {
            return;
          }
          session = activateSession();
          if (!session) {
            cleanup();
            return;
          }
        }

        const scrollDeltaX = (gridRef.current?.scrollLeft ?? 0) - session.startScrollLeft;
        const scrollDeltaY = (gridRef.current?.scrollTop ?? 0) - session.startScrollTop;
        const rawOffsetX = moveEvent.clientX - session.startPointerX + scrollDeltaX;
        const rawOffsetY = moveEvent.clientY - session.startPointerY + scrollDeltaY;
        const offsetX = Math.max(session.minOffsetX, Math.min(session.maxOffsetX, rawOffsetX));
        const offsetY = Math.max(session.minOffsetY, Math.min(session.maxOffsetY, rawOffsetY));

        const sourceRect = session.rects[session.sourceIndex];
        if (!sourceRect) return;

        const dragCenterX = sourceRect.left + sourceRect.width * 0.5 + offsetX;
        const dragCenterY = sourceRect.top + sourceRect.height * 0.5 + offsetY;
        const nextTarget = computeGridTargetIndex(
          session.rects,
          dragCenterX,
          dragCenterY,
          session.targetIndex,
        );

        session.targetIndex = nextTarget;
        session.offsetX = offsetX;
        session.offsetY = offsetY;

        const layout = computeGridSlotOffsets(session.rects, session.sourceIndex, nextTarget);
        const targetSlotRect = session.rects[nextTarget];
        setDragView({
          sourceId: session.sourceId,
          sourceIndex: session.sourceIndex,
          targetIndex: nextTarget,
          offsetX,
          offsetY,
          offsets: layout.offsets,
          targetGuide: targetSlotRect
            ? {
                left: targetSlotRect.left - session.gridOriginLeft + session.startScrollLeft,
                top: targetSlotRect.top - session.gridOriginTop + session.startScrollTop,
                width: targetSlotRect.width,
                height: targetSlotRect.height,
              }
            : null,
        });
      };

      const finishDrag = (commit: boolean) => {
        cleanup();
        if (!session) return;

        const { sourceId, sourceIndex, targetIndex, offsetX, offsetY, rects } = session;
        const sourceRect = rects[sourceIndex];
        const targetRect = rects[targetIndex];
        setDragView(null);

        if (!sourceRect) return;
        if (commit && targetIndex !== sourceIndex && targetRect) {
          const residualX = sourceRect.left + offsetX - targetRect.left;
          const residualY = sourceRect.top + offsetY - targetRect.top;
          handleReorderProvider(sourceId, targetRect.id);
          startSettleAnimation(sourceId, residualX, residualY);
          return;
        }

        startSettleAnimation(sourceId, offsetX, offsetY);
      };

      const onPointerEnd = (endEvent: PointerEvent) => {
        if (endEvent.pointerId !== pointerId) return;
        finishDrag(endEvent.type === "pointerup");
      };

      const onWindowBlur = () => {
        finishDrag(false);
      };

      const onWindowKeyDown = (keyEvent: KeyboardEvent) => {
        if (keyEvent.key === "Escape") {
          finishDrag(false);
        }
      };

      cleanupDragRef.current = cleanup;
      window.addEventListener("pointermove", onPointerMove);
      window.addEventListener("pointerup", onPointerEnd);
      window.addEventListener("pointercancel", onPointerEnd);
      window.addEventListener("blur", onWindowBlur);
      window.addEventListener("keydown", onWindowKeyDown);
    },
    [clearSettleTimers, handleReorderProvider, orderedProviderIds, startSettleAnimation],
  );

  const handleProviderNavigate = useCallback(
    (providerId: string, rawTab: string) => {
      if (isFreeMirrorProviderId(providerId)) {
        const mapped = normalizeFreeProviderTab(
          providerId,
          rawTab === "chat" ? "mirror" : rawTab,
        );
        onNavigate(
          "free",
          mapped.tab,
          mapped.tab === "overview" ? undefined : { provider: providerId },
        );
        return;
      }
      onNavigate(providerId, rawTab);
    },
    [onNavigate],
  );

  const keysEnabled = data?.api_keys.enabled ?? 0;
  const keysTotal = data?.api_keys.total ?? 0;
  const keysPct = keysTotal > 0 ? Math.round((keysEnabled / keysTotal) * 100) : 0;

  const attentionItems = useMemo(
    () => (data ? deriveHubAttentionItems(data.providers) : []),
    [data],
  );
  const visibleAttention = attentionItems.slice(0, 3);
  const hiddenAttentionCount = Math.max(0, attentionItems.length - visibleAttention.length);
  const disabledProvidersCount = Math.max(0, rollup.providersCount - rollup.enabledProviders);

  const formatAttentionReason = (item: HubAttentionItem): string => {
    if (item.count !== undefined) {
      return t(`hub.overview.attention.${item.reasonKey}`, formatNumber(item.count, locale));
    }
    return t(`hub.overview.attention.${item.reasonKey}`);
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2 overflow-y-auto lg:overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2.5">
        <div className="min-w-0">
          <h1 className="text-[20px] tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            <span className="font-normal">Hub </span>
            <span className="font-semibold">{t("nav.hub.overview")}</span>
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)] truncate">
            {t("app.tagline")}
            {data ? ` · ${formatUptime(data.uptime_seconds)} · ${formatVersionBadge(data.version)}` : ""}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <HubQuickEndpointsBar
            gatewayOrigin={gatewayOrigin}
            activeTunnelUrl={activeTunnelUrl}
            isPublicOrigin={isPublicOrigin}
          />

          <button
            type="button"
            onClick={onRefresh}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          {error}
        </div>
      )}

      {/* Even 4-column operational telemetry strip */}
      <div className="shrink-0 grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-2.5">
        <MetricCard
          compact
          tint="slate"
          label={t("hub.overview.health")}
          value={data ? formatNumber(rollup.healthySlots, locale) : "—"}
          sub={
            data
              ? `/ ${formatNumber(rollup.totalSlots, locale)} · ${rollup.healthyProviders}/${rollup.providersCount} ${t("common.provider").toLowerCase()}`
              : undefined
          }
          callout={data ? `${rollup.pct}% ${t(`status.${data.status}`)}` : undefined}
          icon={<Activity className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.healthySlots,
                  max: Math.max(1, rollup.totalSlots),
                  segments: 10,
                  tone: data.status === "ok" ? "primary" : "warn",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="sage"
          label={t("hub.overview.keys")}
          value={data ? formatNumber(keysEnabled, locale) : "—"}
          sub={
            data
              ? `/ ${formatNumber(keysTotal, locale)} · ${formatNumber(data.api_keys.total_requests, locale)} ${t("hub.overview.totalRequests").toLowerCase()}`
              : undefined
          }
          callout={data ? `${keysPct}%` : undefined}
          icon={<KeyRound className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: keysEnabled,
                  max: Math.max(1, keysTotal),
                  segments: 10,
                  tone: "secondary",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="default"
          label={t("hub.overview.models")}
          value={data ? formatNumber(data.models_total, locale) : "—"}
          sub={
            data
              ? t("hub.overview.enabledProviders", rollup.enabledProviders, rollup.providersCount)
              : undefined
          }
          callout={t("nav.hub.playground")}
          onCalloutClick={() => onNavigate("hub", "playground")}
          icon={<Boxes className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.enabledProviders,
                  max: Math.max(1, rollup.providersCount),
                  segments: 8,
                  tone: "primary",
                }
              : undefined
          }
        />

        <MetricCard
          compact
          tint="default"
          label={t("hub.overview.runtime")}
          value={data ? formatUptime(data.uptime_seconds) : "—"}
          sub={
            data
              ? `${data.listeners.gateway_listen} · ${t("hub.overview.mirrorsActive", rollup.mirrorsActive, rollup.mirrorsTotal)}`
              : undefined
          }
          callout={data ? `${rollup.mirrorsActive}/${rollup.mirrorsTotal} MIR` : undefined}
          onCalloutClick={() => onNavigate("free", "mirror")}
          icon={<Server className="h-3.5 w-3.5" strokeWidth={1.75} />}
          meter={
            data
              ? {
                  value: rollup.mirrorsActive,
                  max: Math.max(1, rollup.mirrorsTotal),
                  segments: Math.max(2, rollup.mirrorsTotal),
                  tone: rollup.mirrorsActive > 0 ? "ok" : "pending",
                }
              : undefined
          }
        />
      </div>

      {/* Balanced 4x2 provider telemetry grid sized cleanly without stretching cards */}
      <section
        ref={gridRef}
        className="relative flex-1 min-h-0 grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-2 items-stretch content-start lg:overflow-y-auto pr-0.5"
      >
        {dragView?.targetGuide && (
          <div
            aria-hidden="true"
            style={{
              left: dragView.targetGuide.left,
              top: dragView.targetGuide.top,
              width: dragView.targetGuide.width,
              height: dragView.targetGuide.height,
            }}
            className="pointer-events-none absolute z-0 rounded-[var(--r-lg)] border border-dashed border-[var(--accent)] bg-[var(--accent-soft)] transition-[left,top,width,height] duration-150"
          />
        )}
        {orderedProviders.map((p, index) => {
          const mod = findProviderModule(p.id);
          const isDraggingThis = dragView?.sourceId === p.id;
          const isAnyDragging = dragView !== null;
          const isSettlingThis = !isAnyDragging && settleView?.id === p.id;

          let transform = "";
          let transition = "";
          if (isDraggingThis && dragView) {
            transform = `translate3d(${dragView.offsetX}px, ${dragView.offsetY}px, 0)`;
            transition = "none";
          } else if (isAnyDragging && dragView) {
            const slotOffset = dragView.offsets[index];
            const dx = slotOffset ? slotOffset.dx : 0;
            const dy = slotOffset ? slotOffset.dy : 0;
            transform = `translate3d(${dx}px, ${dy}px, 0)`;
            transition = "transform 180ms cubic-bezier(0.2, 0, 0, 1)";
          } else if (isSettlingThis && settleView) {
            transform = `translate3d(${settleView.offsetX}px, ${settleView.offsetY}px, 0)`;
            transition = settleView.animate ? "transform 160ms cubic-bezier(0.2, 0, 0, 1)" : "none";
          }

          const cardNode = mod?.OverviewCard ? (
            (() => {
              const CustomCard = mod.OverviewCard;
              return (
                <CustomCard
                  status={p}
                  onNavigate={(tab) => handleProviderNavigate(p.id, tab)}
                />
              );
            })()
          ) : (
            <FallbackProviderCard
              provider={p}
              onOpen={mod ? () => handleProviderNavigate(p.id, mod.defaultTab) : undefined}
            />
          );

          return (
            <div
              key={p.id}
              ref={(el) => {
                if (el) cardElsRef.current.set(p.id, el);
                else cardElsRef.current.delete(p.id);
              }}
              data-provider-card={p.id}
              style={transform || transition ? { transform, transition } : undefined}
              className={`relative h-full motion-reduce:transition-none ${
                isDraggingThis
                  ? "z-20"
                  : isAnyDragging
                    ? "z-10 pointer-events-none"
                    : isSettlingThis
                      ? "z-20"
                      : ""
              }`}
            >
              <OverviewCardDragContext.Provider
                value={{
                  enabled: orderedProviders.length > 1,
                  isDragging: isDraggingThis,
                  onPointerDown: (e) => handleCardGripPointerDown(e, p.id),
                  onKeyDown: (e) => {
                    if (e.key === "ArrowLeft" || e.key === "ArrowUp") {
                      e.preventDefault();
                      moveProviderByOffset(p.id, -1);
                    } else if (e.key === "ArrowRight" || e.key === "ArrowDown") {
                      e.preventDefault();
                      moveProviderByOffset(p.id, 1);
                    }
                  },
                }}
              >
                {cardNode}
              </OverviewCardDragContext.Provider>
            </div>
          );
        })}
      </section>

      {/* Actionable operational attention strip (never reports "all clear" while loading/errored) */}
      <section
        aria-label={t("hub.overview.attentionTitle")}
        className="shrink-0 panel-surface px-3 py-1.5 flex flex-wrap items-center justify-between gap-2"
      >
        {!data && !error ? (
          <div className="flex items-center gap-2 text-xs text-[var(--text-3)]">
            <StatusBar tone="neutral" size="xs" />
            <span className="font-semibold text-[var(--text-2)]">{t("hub.overview.attentionTitle")}</span>
            <span>{t("hub.overview.attentionLoading")}</span>
          </div>
        ) : !data && error ? (
          <div className="flex items-center gap-2 text-xs text-[var(--bad)]">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="font-semibold">{t("hub.overview.attentionTitle")}</span>
            <span>{t("hub.overview.attentionLoadError")}</span>
          </div>
        ) : visibleAttention.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 w-full">
            <div className="flex flex-wrap items-center gap-2 text-xs min-w-0">
              <StatusBar tone="ok" size="xs" />
              <span className="font-semibold text-[var(--text-1)]">{t("hub.overview.attentionTitle")}</span>
              <span className="text-[var(--text-2)]">{t("hub.overview.attentionAllClear")}</span>
              <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                {t(
                  "hub.overview.attentionDisabledSummary",
                  formatNumber(rollup.enabledProviders, locale),
                  formatNumber(disabledProvidersCount, locale),
                )}
              </span>
            </div>
            {error && (
              <span className="inline-flex items-center gap-1 text-[11px] text-[var(--warn)]">
                <AlertTriangle className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.overview.attentionStaleError")}</span>
              </span>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2 w-full">
            <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
              <div className="inline-flex items-center gap-1.5 shrink-0">
                <StatusBar
                  tone={visibleAttention.some((i) => i.severity === "bad") ? "bad" : "warn"}
                  size="xs"
                />
                <span className="text-xs font-semibold text-[var(--text-1)]">
                  {t("hub.overview.attentionTitle")}
                </span>
                <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                  ({formatNumber(attentionItems.length, locale)})
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                {visibleAttention.map((item) => (
                  <button
                    key={`${item.providerId}-${item.reasonKey}`}
                    type="button"
                    onClick={() => onNavigate(item.target.section, item.target.tab, item.target.query)}
                    className="btn-secondary inline-flex items-center gap-1.5 px-2.5 py-1 text-xs"
                  >
                    <StatusBar tone={item.severity} size="xs" />
                    <span className="font-medium text-[var(--text-1)]">{item.providerName}</span>
                    <span className="text-[var(--text-2)]">{formatAttentionReason(item)}</span>
                    <ArrowRight className="h-3 w-3 text-[var(--text-3)]" strokeWidth={1.75} />
                  </button>
                ))}
                {hiddenAttentionCount > 0 && (
                  <Badge tone="neutral" className="font-mono tabular-nums">
                    {t("hub.overview.attentionMore", formatNumber(hiddenAttentionCount, locale))}
                  </Badge>
                )}
              </div>
            </div>

            {error && (
              <span className="inline-flex items-center gap-1 text-[11px] text-[var(--warn)] shrink-0">
                <AlertTriangle className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.overview.attentionStaleError")}</span>
              </span>
            )}
          </div>
        )}
      </section>
    </div>
  );
}
