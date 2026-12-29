const SIDEBAR_ORDER_KEY = "unified2api.ui.sidebar.order";

export interface DragGroupRect {
  readonly id: string;
  readonly top: number;
  readonly height: number;
}

export interface DragSlotLayout {
  readonly order: number[];
  readonly slotTops: number[];
}

export function computeDragSlotTops(
  rects: readonly DragGroupRect[],
  gap: number,
  sourceIndex: number,
  targetIndex: number,
): DragSlotLayout {
  const count = rects.length;
  if (count === 0) return { order: [], slotTops: [] };

  const clampedSource = Math.max(0, Math.min(count - 1, sourceIndex));
  const clampedTarget = Math.max(0, Math.min(count - 1, targetIndex));
  const order = Array.from({ length: count }, (_, idx) => idx);
  const [moved] = order.splice(clampedSource, 1);
  if (moved !== undefined) {
    order.splice(clampedTarget, 0, moved);
  }

  const slotTops = new Array<number>(count).fill(0);
  const firstRect = rects[0];
  let cursorY = firstRect ? firstRect.top : 0;
  for (const origIdx of order) {
    slotTops[origIdx] = cursorY;
    const rect = rects[origIdx];
    cursorY += (rect ? rect.height : 0) + gap;
  }

  return { order, slotTops };
}

export function computeDragTargetIndex(
  rects: readonly DragGroupRect[],
  gap: number,
  sourceIndex: number,
  currentTargetIndex: number,
  dragCenterY: number,
): number {
  const count = rects.length;
  if (count <= 1) return 0;

  let nextTarget = Math.max(0, Math.min(count - 1, currentTargetIndex));

  while (nextTarget < count - 1) {
    const layout = computeDragSlotTops(rects, gap, sourceIndex, nextTarget);
    const belowOrigIdx = layout.order[nextTarget + 1];
    if (belowOrigIdx === undefined) break;
    const belowRect = rects[belowOrigIdx];
    const belowTop = layout.slotTops[belowOrigIdx];
    if (!belowRect || belowTop === undefined) break;
    const threshold = belowTop + belowRect.height * 0.5;
    if (dragCenterY < threshold) break;
    nextTarget += 1;
  }

  while (nextTarget > 0) {
    const layout = computeDragSlotTops(rects, gap, sourceIndex, nextTarget);
    const aboveOrigIdx = layout.order[nextTarget - 1];
    if (aboveOrigIdx === undefined) break;
    const aboveRect = rects[aboveOrigIdx];
    const aboveTop = layout.slotTops[aboveOrigIdx];
    if (!aboveRect || aboveTop === undefined) break;
    const threshold = aboveTop + aboveRect.height * 0.5;
    if (dragCenterY > threshold) break;
    nextTarget -= 1;
  }

  return nextTarget;
}

export function normalizeGroupOrder(
  order: readonly string[],
  availableIds: readonly string[],
): string[] {
  const available = new Set(availableIds);
  const seen = new Set<string>();
  const normalized: string[] = [];

  for (const id of order) {
    if (!available.has(id) || seen.has(id)) continue;
    seen.add(id);
    normalized.push(id);
  }

  for (const id of availableIds) {
    if (!seen.has(id)) normalized.push(id);
  }

  return normalized;
}

export function moveGroupOrder(
  order: readonly string[],
  availableIds: readonly string[],
  sourceId: string,
  targetId: string,
): string[] {
  const normalized = normalizeGroupOrder(order, availableIds);
  const sourceIndex = normalized.indexOf(sourceId);
  const targetIndex = normalized.indexOf(targetId);
  if (sourceIndex < 0 || targetIndex < 0 || sourceIndex === targetIndex) return normalized;

  const next = [...normalized];
  const [moved] = next.splice(sourceIndex, 1);
  if (moved === undefined) return normalized;
  next.splice(targetIndex, 0, moved);
  return next;
}

export function readOrderFromStorage(storageKey: string): string[] {
  try {
    if (typeof localStorage === "undefined") return [];
    const raw = localStorage.getItem(storageKey);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((id): id is string => typeof id === "string");
  } catch {
    return [];
  }
}

export function persistOrderToStorage(storageKey: string, order: readonly string[]): void {
  try {
    if (typeof localStorage === "undefined") return;
    localStorage.setItem(storageKey, JSON.stringify(order));
  } catch {
    // ignore storage errors
  }
}

export function readSidebarOrder(): string[] {
  return readOrderFromStorage(SIDEBAR_ORDER_KEY);
}

export function persistSidebarOrder(order: readonly string[]): void {
  persistOrderToStorage(SIDEBAR_ORDER_KEY, order);
}

export function resolveActiveSidebarGroupId(
  activeSection: string,
  hasFreeGroup: boolean,
  isFreeProvider: (section: string) => boolean,
): string {
  if (hasFreeGroup && (activeSection === "free" || isFreeProvider(activeSection))) {
    return "free";
  }
  return activeSection;
}

export function toggleCollapsedSidebarGroup(
  currentOpenGroupId: string | null,
  clickedGroupId: string,
): string | null {
  return currentOpenGroupId === clickedGroupId ? null : clickedGroupId;
}
