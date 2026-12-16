import { isFreeMirrorProviderId } from "../../lib/routing";
import { persistOrderToStorage, readOrderFromStorage } from "../../lib/sidebarGroups";
import type { ProviderSummary } from "../../types/hub";

export const OVERVIEW_PROVIDER_ORDER_KEY = "unified2api.ui.overview.providerOrder";

export interface GridCardRect {
  readonly id: string;
  readonly left: number;
  readonly top: number;
  readonly width: number;
  readonly height: number;
}

export interface GridDragOffset {
  readonly dx: number;
  readonly dy: number;
}

export interface GridSlotLayout {
  readonly order: number[];
  readonly offsets: GridDragOffset[];
}

export function readOverviewProviderOrder(): string[] {
  return readOrderFromStorage(OVERVIEW_PROVIDER_ORDER_KEY);
}

export function persistOverviewProviderOrder(order: readonly string[]): void {
  persistOrderToStorage(OVERVIEW_PROVIDER_ORDER_KEY, order);
}

/**
 * Determine whether a provider is actively running or retains usable live capacity
 * (accounts, keys, healthy proxies, anonymous mode, or enabled web mirror).
 */
export function isProviderLive(p: ProviderSummary): boolean {
  if (!p.enabled || p.status === "disabled") return false;
  if (p.status === "ok") return true;

  const summary = p.summary;
  const hasLiveAccounts =
    readSummaryCount(summary, "accounts_active") > 0 ||
    readSummaryCount(summary, "accounts_healthy") > 0 ||
    readSummaryCount(summary, "accounts_enabled") > 0;
  const hasLiveKeys =
    readSummaryCount(summary, "keys_active") > 0 ||
    readSummaryCount(summary, "keys_enabled") > 0 ||
    readSummaryCount(summary, "keys_count") > 0;
  const hasLiveProxies = readSummaryCount(summary, "proxies_healthy") > 0;
  const hasAnonymous = summary?.anonymous === true;
  const hasMirror = Boolean(p.mirror_enabled) || summary?.mirror_enabled === true;

  return hasLiveAccounts || hasLiveKeys || hasLiveProxies || hasAnonymous || hasMirror;
}

export function computeGridSlotOffsets(
  rects: readonly GridCardRect[],
  sourceIndex: number,
  targetIndex: number,
): GridSlotLayout {
  const count = rects.length;
  if (count === 0) return { order: [], offsets: [] };

  const clampedSource = Math.max(0, Math.min(count - 1, sourceIndex));
  const clampedTarget = Math.max(0, Math.min(count - 1, targetIndex));
  const order = Array.from({ length: count }, (_, idx) => idx);
  const [moved] = order.splice(clampedSource, 1);
  if (moved !== undefined) {
    order.splice(clampedTarget, 0, moved);
  }

  const offsets: GridDragOffset[] = new Array<GridDragOffset>(count).fill({ dx: 0, dy: 0 });
  for (let slotIdx = 0; slotIdx < order.length; slotIdx += 1) {
    const origIdx = order[slotIdx];
    if (origIdx === undefined) continue;
    const origRect = rects[origIdx];
    const slotRect = rects[slotIdx];
    if (!origRect || !slotRect) continue;
    offsets[origIdx] = {
      dx: slotRect.left - origRect.left,
      dy: slotRect.top - origRect.top,
    };
  }

  return { order, offsets };
}

export function computeGridTargetIndex(
  rects: readonly GridCardRect[],
  dragCenterX: number,
  dragCenterY: number,
  fallbackIndex = 0,
): number {
  const count = rects.length;
  if (count <= 1) return 0;

  for (let idx = 0; idx < count; idx += 1) {
    const rect = rects[idx];
    if (!rect) continue;
    if (
      dragCenterX >= rect.left &&
      dragCenterX <= rect.left + rect.width &&
      dragCenterY >= rect.top &&
      dragCenterY <= rect.top + rect.height
    ) {
      return idx;
    }
  }

  let bestIdx = Math.max(0, Math.min(count - 1, fallbackIndex));
  let bestBoxDist = Number.POSITIVE_INFINITY;
  let bestCenterDist = Number.POSITIVE_INFINITY;

  for (let idx = 0; idx < count; idx += 1) {
    const rect = rects[idx];
    if (!rect) continue;
    const clampedX = Math.max(rect.left, Math.min(dragCenterX, rect.left + rect.width));
    const clampedY = Math.max(rect.top, Math.min(dragCenterY, rect.top + rect.height));
    const boxDx = dragCenterX - clampedX;
    const boxDy = dragCenterY - clampedY;
    const boxDist = boxDx * boxDx + boxDy * boxDy;

    const centerX = rect.left + rect.width * 0.5;
    const centerY = rect.top + rect.height * 0.5;
    const centerDx = dragCenterX - centerX;
    const centerDy = dragCenterY - centerY;
    const centerDist = centerDx * centerDx + centerDy * centerDy;

    if (
      boxDist < bestBoxDist - 0.5 ||
      (Math.abs(boxDist - bestBoxDist) <= 0.5 && centerDist < bestCenterDist)
    ) {
      bestIdx = idx;
      bestBoxDist = boxDist;
      bestCenterDist = centerDist;
    }
  }

  return bestIdx;
}

export type HubAttentionSeverity = "bad" | "warn";

export type HubAttentionReason =
  | "error"
  | "degraded"
  | "quotas_exceeded"
  | "accounts_dead"
  | "keys_cooling";

export interface HubAttentionTarget {
  section: string;
  tab: string;
  query?: Record<string, string | undefined>;
}

export interface HubAttentionItem {
  providerId: string;
  providerName: string;
  severity: HubAttentionSeverity;
  reasonKey: HubAttentionReason;
  count?: number;
  target: HubAttentionTarget;
}

function readSummaryCount(summary: Record<string, unknown> | undefined, key: string): number {
  if (!summary) return 0;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) && val > 0 ? Math.trunc(val) : 0;
}

function resolveAttentionTarget(providerId: string, reason: HubAttentionReason): HubAttentionTarget {
  if (isFreeMirrorProviderId(providerId)) {
    if (reason === "keys_cooling") {
      return { section: "free", tab: "pool" };
    }
    return { section: "free", tab: "keys", query: { provider: providerId } };
  }
  if (providerId === "cmdcode" || providerId === "codebuddy" || providerId === "chatgpt") {
    return { section: providerId, tab: "accounts" };
  }
  if (providerId === "opencode") {
    return { section: "opencode", tab: reason === "error" ? "diagnostics" : "quotas" };
  }
  return { section: providerId, tab: "overview" };
}

/**
 * Derive actionable operational attention items from HubOverviewResponse.providers.
 * Deliberately excludes disabled providers, ranks error before degraded before
 * active-provider sub-health warnings (exhausted quota, dead accounts, cooling keys).
 */
export function deriveHubAttentionItems(
  providers: readonly ProviderSummary[],
): HubAttentionItem[] {
  const items: Array<HubAttentionItem & { priority: number }> = [];

  for (const p of providers) {
    if (!p.enabled || p.status === "disabled") continue;

    if (p.status === "error") {
      items.push({
        priority: 0,
        providerId: p.id,
        providerName: p.name,
        severity: "bad",
        reasonKey: "error",
        target: resolveAttentionTarget(p.id, "error"),
      });
      continue;
    }

    if (p.status === "degraded") {
      items.push({
        priority: 1,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "degraded",
        target: resolveAttentionTarget(p.id, "degraded"),
      });
      continue;
    }

    const deadCount = readSummaryCount(p.summary, "accounts_dead");
    if (deadCount > 0) {
      items.push({
        priority: 2,
        providerId: p.id,
        providerName: p.name,
        severity: "bad",
        reasonKey: "accounts_dead",
        count: deadCount,
        target: resolveAttentionTarget(p.id, "accounts_dead"),
      });
      continue;
    }

    const quotasExceeded = readSummaryCount(p.summary, "quotas_exceeded");
    if (quotasExceeded > 0) {
      items.push({
        priority: 3,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "quotas_exceeded",
        count: quotasExceeded,
        target: resolveAttentionTarget(p.id, "quotas_exceeded"),
      });
      continue;
    }

    const coolingCount = readSummaryCount(p.summary, "keys_cooling");
    if (coolingCount > 0) {
      items.push({
        priority: 4,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "keys_cooling",
        count: coolingCount,
        target: resolveAttentionTarget(p.id, "keys_cooling"),
      });
    }
  }

  items.sort((a, b) => a.priority - b.priority);
  return items.map(({ priority: _priority, ...rest }) => rest);
}
