import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { createPortal } from "react-dom";
import {
  Activity,
  Boxes,
  ChevronDown,
  ChevronRight,
  FoldVertical,
  Globe,
  GripVertical,
  KeyRound,
  Layers,
  LogOut,
  Menu,
  Minimize2,
  Monitor,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Pause,
  Radio,
  RefreshCw,
  RotateCw,
  ScrollText,
  Search,
  Settings,
  Sun,
  Terminal,
  UnfoldVertical,
  X,
} from "lucide-react";
import { useI18n } from "../i18n";
import { formatNumber, formatVersionBadge } from "../lib/format";
import { FREE_MIRROR_PROVIDER_IDS, isFreeMirrorProviderId } from "../lib/routing";
import {
  moveGroupOrder,
  normalizeGroupOrder,
  persistSidebarOrder,
  readSidebarOrder,
  resolveActiveSidebarGroupId,
  toggleCollapsedSidebarGroup,
  computeDragSlotTops,
  computeDragTargetIndex,
  type DragGroupRect,
} from "../lib/sidebarGroups";
import type { ThemeMode } from "../lib/theme";
import type { ProviderModule } from "../providers/registry";
import type { HubOverviewResponse, ProviderHealthState } from "../types/hub";
import {
  ChatGPTMark,
  ClaudeMark,
  CloudflareMark,
  CodeBuddyMark,
  GeminiMark,
  NvidiaMark,
  OpenRouterMark,
} from "./BrandMark";
import { MiniHealthCells, StatusBar, StatusTag, type StatusTone } from "./StatusIndicator";

export interface TopTabDef {
  id: string;
  labelKey: string;
  icon: typeof Activity;
}

export const HUB_TABS: readonly TopTabDef[] = [
  { id: "overview", labelKey: "nav.hub.overview", icon: Activity },
  { id: "keys", labelKey: "nav.hub.keys", icon: KeyRound },
  { id: "playground", labelKey: "nav.hub.playground", icon: Terminal },
  { id: "access", labelKey: "nav.hub.access", icon: Layers },
  { id: "logs", labelKey: "nav.hub.logs", icon: ScrollText },
  { id: "settings", labelKey: "nav.hub.settings", icon: Settings },
  { id: "compression", labelKey: "nav.hub.compression", icon: Minimize2 },
];

export const FREE_MIRROR_TABS: readonly TopTabDef[] = [
  { id: "overview", labelKey: "nav.freeMirror.overview", icon: Activity },
  { id: "keys", labelKey: "nav.freeMirror.keys", icon: KeyRound },
  { id: "mirror", labelKey: "nav.freeMirror.mirror", icon: Globe },
  { id: "models", labelKey: "nav.freeMirror.models", icon: Boxes },
  { id: "pool", labelKey: "nav.freeMirror.pool", icon: Layers },
  { id: "logs", labelKey: "nav.freeMirror.logs", icon: ScrollText },
  { id: "config", labelKey: "nav.freeMirror.config", icon: Settings },
];

type MarkComponent = ComponentType<{ className?: string; strokeWidth?: number | string }>;

const FREE_MIRROR_META: Record<string, { label: string; mark: MarkComponent }> = {
  claude: { label: "Claude", mark: ClaudeMark },
  openrouter: { label: "OpenRouter", mark: OpenRouterMark },
  cloudflare: { label: "Cloudflare Workers AI", mark: CloudflareMark },
  "nvidia-nim": { label: "NVIDIA NIM", mark: NvidiaMark },
  gemini: { label: "Gemini", mark: GeminiMark },
  codebuddy: { label: "CodeBuddy", mark: CodeBuddyMark },
  chatgpt: { label: "ChatGPT", mark: ChatGPTMark },
};

function isModuleInFreeMirrorGroup(mod: ProviderModule): boolean {
  return mod.group === "free_mirror" || isFreeMirrorProviderId(mod.id);
}

function resolveFreeMirrorTabId(rawTab: string): string {
  if (rawTab === "accounts") return "keys";
  return rawTab;
}

type SidebarGroupState = Record<string, boolean>;

const SIDEBAR_GROUPS_KEY = "unified2api.ui.sidebar.groups";

function readSidebarGroups(): SidebarGroupState {
  try {
    const raw = localStorage.getItem(SIDEBAR_GROUPS_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return {};
    const state: SidebarGroupState = {};
    for (const [groupId, value] of Object.entries(parsed)) {
      if (typeof value === "boolean") state[groupId] = value;
    }
    return state;
  } catch {
    return {};
  }
}

function persistSidebarGroups(state: SidebarGroupState): void {
  try {
    localStorage.setItem(SIDEBAR_GROUPS_KEY, JSON.stringify(state));
  } catch {
    // ignore storage errors
  }
}

function SidebarGroupHeader({
  label,
  icon: Icon,
  open,
  active,
  dragging,
  canMoveUp,
  canMoveDown,
  onToggle,
  onMove,
  onGripPointerDown,
}: {
  label: string;
  icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
  open: boolean;
  active: boolean;
  dragging: boolean;
  canMoveUp: boolean;
  canMoveDown: boolean;
  onToggle: () => void;
  onMove: (direction: -1 | 1) => void;
  onGripPointerDown: (event: ReactPointerEvent<HTMLButtonElement>) => void;
}) {
  const { t } = useI18n();

  const handleMoveKeyDown = (event: ReactKeyboardEvent<HTMLButtonElement>, requireAlt: boolean) => {
    if (requireAlt && !event.altKey) return;
    if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
    const direction: -1 | 1 = event.key === "ArrowUp" ? -1 : 1;
    if ((direction === -1 && !canMoveUp) || (direction === 1 && !canMoveDown)) return;
    event.preventDefault();
    event.stopPropagation();
    onMove(direction);
  };

  return (
    <div
      data-group-header="true"
      className={`group relative flex h-8 items-center rounded-[var(--r-sm)] border transition-colors duration-150 ${
        dragging
          ? "border-[var(--accent-border)] bg-[var(--surface-2)]"
          : "border-transparent hover:bg-[var(--surface-2)] focus-within:bg-[var(--surface-2)]"
      }`}
    >
      {active && (
        <span
          className="absolute inset-y-1.5 left-0 w-[2.5px] rounded-[2px] bg-[var(--accent-hover)]"
          aria-hidden="true"
        />
      )}
      <button
        type="button"
        onClick={onToggle}
        onKeyDown={(event) => handleMoveKeyDown(event, true)}
        aria-expanded={open}
        aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown"
        className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-[var(--r-sm)] border border-transparent pl-2 text-left text-[13px] font-semibold text-[var(--text-2)] transition-colors group-hover:text-[var(--text-1)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent-border)] focus-visible:ring-inset"
      >
        <Icon
          className={`h-3.5 w-3.5 shrink-0 ${active ? "text-[var(--accent-text)]" : ""}`}
          strokeWidth={1.75}
        />
        <span className={`truncate ${active ? "text-[var(--text-1)]" : ""}`}>{label}</span>
      </button>
      <button
        type="button"
        onPointerDown={onGripPointerDown}
        onClick={(event) => event.stopPropagation()}
        onKeyDown={(event) => handleMoveKeyDown(event, false)}
        title={t("nav.reorderGroup")}
        aria-label={t("nav.reorderGroup")}
        aria-keyshortcuts="ArrowUp ArrowDown Alt+ArrowUp Alt+ArrowDown"
        className={`flex h-full w-6 shrink-0 touch-none select-none items-center justify-center rounded-[var(--r-sm)] transition-[color,opacity] focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent-border)] focus-visible:ring-inset ${
          dragging
            ? "cursor-grabbing text-[var(--accent-text)] opacity-100"
            : "cursor-grab text-[var(--text-3)] opacity-45 hover:text-[var(--text-1)] group-hover:opacity-95 group-focus-within:opacity-95"
        }`}
      >
        <GripVertical className="h-3.5 w-3.5" strokeWidth={1.75} />
      </button>
      <button
        type="button"
        onClick={onToggle}
        tabIndex={-1}
        aria-hidden="true"
        className="flex h-full w-6 shrink-0 items-center justify-center rounded-[var(--r-sm)] text-[var(--text-3)] transition-colors"
      >
        <ChevronRight
          className={`h-3 w-3 transition-transform duration-150 ${open ? "rotate-90" : ""}`}
          strokeWidth={1.75}
        />
      </button>
    </div>
  );
}

function normalizeHealthStatus(state?: ProviderHealthState | string): ProviderHealthState {
  switch (state) {
    case "ok":
    case "healthy":
      return "ok";
    case "degraded":
    case "cooling":
      return "degraded";
    case "error":
    case "invalid":
      return "error";
    default:
      return "disabled";
  }
}

function healthStatusTone(state?: ProviderHealthState | string): Exclude<StatusTone, "ink"> {
  switch (normalizeHealthStatus(state)) {
    case "ok":
      return "ok";
    case "degraded":
      return "warn";
    case "error":
      return "bad";
    default:
      return "neutral";
  }
}

function normalizeHealthStatusKey(state: ProviderHealthState | string): string {
  return `status.${normalizeHealthStatus(state)}`;
}

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

type SidebarNavTab = {
  readonly id: string;
  readonly labelKey: string;
  readonly icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
};

type SidebarNavGroup = {
  id: string;
  label: string;
  icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
  tabs: readonly SidebarNavTab[];
  active: boolean;
  defaultCollapsed?: boolean;
};

type ActiveDragView = {
  sourceId: string;
  sourceIndex: number;
  targetIndex: number;
  offsetY: number;
  rects: readonly DragGroupRect[];
  gap: number;
  slotTops: readonly number[];
};

type SettleView = {
  id: string;
  offsetY: number;
  animate: boolean;
};

const DRAG_THRESHOLD_PX = 4;

function buildAvailableGroupIds(modules: readonly ProviderModule[]): string[] {
  const hasFreeGroup = modules.some(isModuleInFreeMirrorGroup);
  const standalone = modules.filter((mod) => !isModuleInFreeMirrorGroup(mod)).map((mod) => mod.id);
  return ["hub", ...(hasFreeGroup ? ["free"] : []), ...standalone];
}

function buildDefaultCollapsedMap(modules: readonly ProviderModule[]): Record<string, boolean> {
  const map: Record<string, boolean> = {};
  for (const mod of modules) {
    if (!isModuleInFreeMirrorGroup(mod) && mod.defaultCollapsed) {
      map[mod.id] = true;
    }
  }
  return map;
}

function SidebarNavContent({
  activeSection,
  activeTab,
  modules,
  collapsed,
  collapsedOpenGroupId,
  openGroups,
  groupOrder,
  onToggleGroup,
  onToggleCollapsedGroup,
  onReorderGroup,
  onNavigate,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  collapsed: boolean;
  collapsedOpenGroupId: string | null;
  openGroups: SidebarGroupState;
  groupOrder: readonly string[];
  onToggleGroup: (groupId: string) => void;
  onToggleCollapsedGroup: (groupId: string) => void;
  onReorderGroup: (sourceId: string, targetId: string) => void;
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
}) {
  const { t } = useI18n();
  const navRef = useRef<HTMLElement | null>(null);
  const groupElsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const cleanupDragRef = useRef<(() => void) | null>(null);
  const settleFrameRef = useRef<number | null>(null);
  const settleTimerRef = useRef<number | null>(null);
  const [dragView, setDragView] = useState<ActiveDragView | null>(null);
  const [settleView, setSettleView] = useState<SettleView | null>(null);

  const availableGroupIds = useMemo(() => buildAvailableGroupIds(modules), [modules]);
  const orderedGroupIds = useMemo(
    () => normalizeGroupOrder(groupOrder, availableGroupIds),
    [availableGroupIds, groupOrder],
  );
  const groups = useMemo<SidebarNavGroup[]>(() => {
    const byId = new Map<string, SidebarNavGroup>();
    byId.set("hub", {
      id: "hub",
      label: t("nav.hub"),
      icon: Boxes,
      tabs: HUB_TABS,
      active: activeSection === "hub",
    });
    if (modules.some(isModuleInFreeMirrorGroup)) {
      byId.set("free", {
        id: "free",
        label: t("nav.freeMirror"),
        icon: Globe,
        tabs: FREE_MIRROR_TABS,
        active: activeSection === "free" || isFreeMirrorProviderId(activeSection),
      });
    }
    for (const mod of modules) {
      if (isModuleInFreeMirrorGroup(mod)) continue;
      byId.set(mod.id, {
        id: mod.id,
        label: mod.name,
        icon: mod.icon,
        tabs: mod.tabs,
        active: activeSection === mod.id,
        defaultCollapsed: mod.defaultCollapsed,
      });
    }
    return orderedGroupIds.flatMap((id) => {
      const group = byId.get(id);
      return group ? [group] : [];
    });
  }, [activeSection, modules, orderedGroupIds, t]);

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
    (id: string, residualOffset: number) => {
      clearSettleTimers();
      const reducedMotion =
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (reducedMotion || Math.abs(residualOffset) <= 0.5) {
        setSettleView(null);
        return;
      }

      setSettleView({ id, offsetY: residualOffset, animate: false });
      settleFrameRef.current = window.requestAnimationFrame(() => {
        settleFrameRef.current = window.requestAnimationFrame(() => {
          settleFrameRef.current = null;
          setSettleView({ id, offsetY: 0, animate: true });
          settleTimerRef.current = window.setTimeout(() => {
            settleTimerRef.current = null;
            setSettleView(null);
          }, 180);
        });
      });
    },
    [clearSettleTimers],
  );

  const handleGripPointerDown = (event: ReactPointerEvent<HTMLButtonElement>, groupId: string) => {
    if (event.button !== 0 || orderedGroupIds.length <= 1) return;
    cleanupDragRef.current?.();
    clearSettleTimers();
    setSettleView(null);

    const startY = event.clientY;
    const pointerId = event.pointerId;
    const prevCursor = document.body.style.cursor;
    const prevUserSelect = document.body.style.userSelect;

    let session: {
      sourceId: string;
      sourceIndex: number;
      targetIndex: number;
      offsetY: number;
      startPointerY: number;
      startScrollTop: number;
      rects: DragGroupRect[];
      gap: number;
      minOffset: number;
      maxOffset: number;
    } | null = null;

    const cleanup = () => {
      window.removeEventListener("pointermove", onPointerMove);
      window.removeEventListener("pointerup", onPointerEnd);
      window.removeEventListener("pointercancel", onPointerEnd);
      window.removeEventListener("blur", onWindowBlur);
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevUserSelect;
      cleanupDragRef.current = null;
    };

    const activateSession = (): typeof session => {
      const rects: DragGroupRect[] = [];
      for (const id of orderedGroupIds) {
        const el = groupElsRef.current.get(id);
        if (!el) return null;
        const box = el.getBoundingClientRect();
        rects.push({ id, top: box.top, height: box.height });
      }
      const sourceIndex = rects.findIndex((item) => item.id === groupId);
      if (sourceIndex < 0 || rects.length < 2) return null;

      const firstRect = rects[0];
      const secondRect = rects[1];
      const lastRect = rects[rects.length - 1];
      const sourceRect = rects[sourceIndex];
      if (!firstRect || !secondRect || !lastRect || !sourceRect) return null;

      const gap = Math.max(0, secondRect.top - (firstRect.top + firstRect.height));
      const minOffset = firstRect.top - sourceRect.top - 6;
      const maxOffset = lastRect.top + lastRect.height - (sourceRect.top + sourceRect.height) + 6;

      document.body.style.cursor = "grabbing";
      document.body.style.userSelect = "none";

      return {
        sourceId: groupId,
        sourceIndex,
        targetIndex: sourceIndex,
        offsetY: 0,
        startPointerY: startY,
        startScrollTop: navRef.current?.scrollTop ?? 0,
        rects,
        gap,
        minOffset,
        maxOffset,
      };
    };

    const onPointerMove = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId) return;
      if (!session) {
        if (Math.abs(moveEvent.clientY - startY) < DRAG_THRESHOLD_PX) return;
        session = activateSession();
        if (!session) {
          cleanup();
          return;
        }
      }

      const scrollDelta = (navRef.current?.scrollTop ?? 0) - session.startScrollTop;
      const rawOffset = moveEvent.clientY - session.startPointerY + scrollDelta;
      const offsetY = Math.max(session.minOffset, Math.min(session.maxOffset, rawOffset));
      const sourceRect = session.rects[session.sourceIndex];
      if (!sourceRect) return;

      const dragCenterY = sourceRect.top + sourceRect.height * 0.5 + offsetY;
      const nextTarget = computeDragTargetIndex(
        session.rects,
        session.gap,
        session.sourceIndex,
        session.targetIndex,
        dragCenterY,
      );

      session.targetIndex = nextTarget;
      session.offsetY = offsetY;

      const layout = computeDragSlotTops(
        session.rects,
        session.gap,
        session.sourceIndex,
        nextTarget,
      );
      setDragView({
        sourceId: session.sourceId,
        sourceIndex: session.sourceIndex,
        targetIndex: nextTarget,
        offsetY,
        rects: session.rects,
        gap: session.gap,
        slotTops: layout.slotTops,
      });
    };

    const finishDrag = (commit: boolean) => {
      cleanup();
      if (!session) return;

      const { sourceId, sourceIndex, targetIndex, offsetY, rects, gap } = session;
      const sourceRect = rects[sourceIndex];
      const targetRect = rects[targetIndex];
      setDragView(null);

      if (!sourceRect) return;
      if (commit && targetIndex !== sourceIndex && targetRect) {
        const layout = computeDragSlotTops(rects, gap, sourceIndex, targetIndex);
        const newSlotTop = layout.slotTops[sourceIndex] ?? sourceRect.top;
        const residualOffset = sourceRect.top + offsetY - newSlotTop;
        onReorderGroup(sourceId, targetRect.id);
        startSettleAnimation(sourceId, residualOffset);
        return;
      }

      startSettleAnimation(sourceId, offsetY);
    };

    const onPointerEnd = (endEvent: PointerEvent) => {
      if (endEvent.pointerId !== pointerId) return;
      finishDrag(endEvent.type === "pointerup");
    };

    const onWindowBlur = () => {
      finishDrag(false);
    };

    cleanupDragRef.current = cleanup;
    window.addEventListener("pointermove", onPointerMove);
    window.addEventListener("pointerup", onPointerEnd);
    window.addEventListener("pointercancel", onPointerEnd);
    window.addEventListener("blur", onWindowBlur);
  };

  const moveGroupByOffset = (groupId: string, offset: -1 | 1) => {
    const index = orderedGroupIds.indexOf(groupId);
    const targetId = orderedGroupIds[index + offset];
    if (targetId) onReorderGroup(groupId, targetId);
  };

  return (
    <nav
      ref={navRef}
      className="flex-1 min-h-0 overflow-y-auto overflow-x-hidden px-2 py-2"
      aria-label="Console navigation"
    >
      {groups.map((group, index) => {
        const isGroupExpanded = openGroups[group.id] ?? !group.defaultCollapsed;
        const isDraggingThis = dragView?.sourceId === group.id;
        const isAnyDragging = dragView !== null;
        const isSettlingThis = !isAnyDragging && settleView?.id === group.id;

        let transform = "";
        let transition = "";
        if (isDraggingThis && dragView) {
          transform = `translate3d(0, ${dragView.offsetY}px, 0)`;
          transition = "none";
        } else if (isAnyDragging && dragView) {
          const rect = dragView.rects[index];
          const slotTop = dragView.slotTops[index];
          const shiftY = rect && slotTop !== undefined ? slotTop - rect.top : 0;
          transform = `translate3d(0, ${shiftY}px, 0)`;
          transition = "transform 180ms cubic-bezier(0.2, 0, 0, 1)";
        } else if (isSettlingThis && settleView) {
          transform = `translate3d(0, ${settleView.offsetY}px, 0)`;
          transition = settleView.animate ? "transform 160ms cubic-bezier(0.2, 0, 0, 1)" : "none";
        }

        const dividerClass =
          index > 0 && !isDraggingThis
            ? "mt-3 before:pointer-events-none before:absolute before:inset-x-0 before:-top-1.5 before:border-t before:border-[var(--border-1)]"
            : index > 0
              ? "mt-3"
              : "";

        const GroupIcon = group.icon;

        return (
          <div
            key={group.id}
            ref={(el) => {
              if (el) groupElsRef.current.set(group.id, el);
              else groupElsRef.current.delete(group.id);
            }}
            data-sidebar-group={group.id}
            style={transform || transition ? { transform, transition } : undefined}
            className={`relative motion-reduce:transition-none ${dividerClass} ${
              isDraggingThis
                ? "z-20 rounded-[var(--r-md)] bg-[var(--surface)] shadow-[var(--shadow-md)] ring-1 ring-[var(--accent-border)]"
                : isAnyDragging
                  ? "pointer-events-none"
                  : ""
            }`}
          >
            {collapsed ? (
              (() => {
                const isCollapsedGroupOpen = collapsedOpenGroupId === group.id;
                return (
                  <div className="flex flex-col items-center">
                    <button
                      type="button"
                      data-collapsed-group={group.id}
                      onClick={() => onToggleCollapsedGroup(group.id)}
                      title={group.label}
                      aria-label={group.label}
                      aria-expanded={isCollapsedGroupOpen}
                      aria-controls={`collapsed-group-${group.id}`}
                      aria-current={group.active ? "page" : undefined}
                      className={`mx-auto flex h-9 w-9 items-center justify-center rounded-[var(--r-md)] border transition-colors duration-150 ${
                        group.active
                          ? "border-[var(--nav-active-border)] bg-[var(--nav-active-bg)] text-[var(--nav-active-text)]"
                          : isCollapsedGroupOpen
                            ? "border-[var(--border-2)] bg-[var(--surface-2)] text-[var(--text-1)]"
                            : "border-transparent text-[var(--nav-item-text)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                      }`}
                    >
                      <GroupIcon className="h-4 w-4 shrink-0" strokeWidth={1.75} />
                    </button>

                    {isCollapsedGroupOpen && group.tabs.length > 0 && (
                      <div
                        id={`collapsed-group-${group.id}`}
                        className="mt-1 flex flex-col items-center gap-0.5 rounded-[var(--r-md)] bg-[var(--surface-2)]/60 p-0.5"
                      >
                        {group.tabs.map((tab) => {
                          const Icon = tab.icon;
                          const isActive =
                            group.id === "free"
                              ? (activeSection === "free" && activeTab === tab.id) ||
                                (isFreeMirrorProviderId(activeSection) &&
                                  resolveFreeMirrorTabId(activeTab) === tab.id)
                              : activeSection === group.id && activeTab === tab.id;
                          const label = t(tab.labelKey);
                          return (
                            <button
                              key={`${group.id}-${tab.id}`}
                              type="button"
                              data-collapsed-subtab={`${group.id}:${tab.id}`}
                              onClick={() => onNavigate(group.id, tab.id)}
                              title={label}
                              aria-label={label}
                              aria-current={isActive ? "page" : undefined}
                              className={`flex h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border transition-colors duration-150 ${
                                isActive
                                  ? "border-[var(--nav-active-border)] bg-[var(--nav-active-bg)] text-[var(--nav-active-text)]"
                                  : "border-transparent text-[var(--text-3)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
                              }`}
                            >
                              <Icon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                );
              })()
            ) : (
              <>
                <SidebarGroupHeader
                  label={group.label}
                  icon={group.icon}
                  open={isGroupExpanded}
                  active={group.active}
                  dragging={isDraggingThis}
                  canMoveUp={index > 0}
                  canMoveDown={index < groups.length - 1}
                  onToggle={() => onToggleGroup(group.id)}
                  onMove={(direction) => moveGroupByOffset(group.id, direction)}
                  onGripPointerDown={(event) => handleGripPointerDown(event, group.id)}
                />

                {isGroupExpanded && (
                  <div className="space-y-0.5 pt-0.5">
                    {group.tabs.map((tab) => {
                      const Icon = tab.icon;
                      const isActive =
                        group.id === "free"
                          ? (activeSection === "free" && activeTab === tab.id) ||
                            (isFreeMirrorProviderId(activeSection) &&
                              resolveFreeMirrorTabId(activeTab) === tab.id)
                          : activeSection === group.id && activeTab === tab.id;
                      const label = t(tab.labelKey);
                      return (
                        <button
                          key={`${group.id}-${tab.id}`}
                          type="button"
                          onClick={() => onNavigate(group.id, tab.id)}
                          aria-current={isActive ? "page" : undefined}
                          className={`flex h-8 w-full items-center gap-2 rounded-[var(--r-md)] border px-2.5 text-[12.5px] font-medium transition-colors duration-150 ${
                            isActive
                              ? "border-[var(--nav-active-border)] bg-[var(--nav-active-bg)] text-[var(--nav-active-text)]"
                              : "border-transparent text-[var(--nav-item-text)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                          }`}
                        >
                          <Icon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                          <span className="truncate">{label}</span>
                        </button>
                      );
                    })}
                  </div>
                )}
              </>
            )}
          </div>
        );
      })}
    </nav>
  );
}

export function AppSidebar({
  activeSection,
  activeTab,
  modules,
  version,
  channel = "dev",
  overview = null,
  gatewayListen = ":8080",
  collapsed,
  mobileOpen,
  onToggleCollapse,
  onCloseMobile,
  onNavigate,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  version: string;
  channel?: "dev" | "production";
  overview?: HubOverviewResponse | null;
  gatewayListen?: string;
  collapsed: boolean;
  mobileOpen: boolean;
  onToggleCollapse: () => void;
  onCloseMobile: () => void;
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
}) {
  const { t } = useI18n();
  const badgeVersion = formatVersionBadge(version);
  const gwStatus = normalizeHealthStatus(overview?.status ?? "ok");
  const gwPort = (() => {
    const raw = overview?.listeners?.gateway_listen || gatewayListen;
    const idx = raw.lastIndexOf(":");
    return idx >= 0 ? raw.slice(idx) : raw;
  })();
  const mobileDrawerRef = useRef<HTMLDivElement | null>(null);
  const prevFocusRef = useRef<HTMLElement | null>(null);

  const availableGroupIds = useMemo(() => buildAvailableGroupIds(modules), [modules]);
  const defaultCollapsedMap = useMemo(() => buildDefaultCollapsedMap(modules), [modules]);
  const hasFreeGroup = useMemo(() => modules.some(isModuleInFreeMirrorGroup), [modules]);
  const activeGroupId = useMemo(
    () => resolveActiveSidebarGroupId(activeSection, hasFreeGroup, isFreeMirrorProviderId),
    [activeSection, hasFreeGroup],
  );
  const [groupOrder, setGroupOrder] = useState<string[]>(readSidebarOrder);
  const orderedGroupIds = useMemo(
    () => normalizeGroupOrder(groupOrder, availableGroupIds),
    [availableGroupIds, groupOrder],
  );

  const [openGroups, setOpenGroups] = useState<SidebarGroupState>(readSidebarGroups);
  const [collapsedOpenGroupId, setCollapsedOpenGroupId] = useState<string | null>(activeGroupId);

  useEffect(() => {
    setCollapsedOpenGroupId(activeGroupId);
  }, [activeGroupId, collapsed]);

  const toggleCollapsedGroup = useCallback((groupId: string) => {
    setCollapsedOpenGroupId((prev) => toggleCollapsedSidebarGroup(prev, groupId));
  }, []);
  const toggleGroup = useCallback(
    (groupId: string) => {
      setOpenGroups((prev) => {
        const current = prev[groupId] ?? !defaultCollapsedMap[groupId];
        const next = { ...prev, [groupId]: !current };
        persistSidebarGroups(next);
        return next;
      });
    },
    [defaultCollapsedMap],
  );

  const setAllGroups = useCallback(
    (open: boolean) => {
      setOpenGroups((prev) => {
        const next = { ...prev };
        for (const id of availableGroupIds) next[id] = open;
        persistSidebarGroups(next);
        return next;
      });
    },
    [availableGroupIds],
  );

  const allGroupsOpen = orderedGroupIds.every(
    (id) => openGroups[id] ?? !defaultCollapsedMap[id],
  );

  const reorderGroups = useCallback(
    (sourceId: string, targetId: string) => {
      setGroupOrder((prev) => {
        const next = moveGroupOrder(prev, availableGroupIds, sourceId, targetId);
        persistSidebarOrder(next);
        return next;
      });
    },
    [availableGroupIds],
  );

  useEffect(() => {
    if (!mobileOpen) return;
    prevFocusRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onCloseMobile();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      const prev = prevFocusRef.current;
      prevFocusRef.current = null;
      if (prev && prev.isConnected) prev.focus();
    };
  }, [mobileOpen, onCloseMobile]);

  const handleMobileNavigate = (section: string, tab: string) => {
    onNavigate(section, tab);
    onCloseMobile();
  };

  return (
    <>
      <aside
        className={`hidden lg:flex lg:flex-col shrink-0 h-full border-r border-[var(--border-1)] bg-[var(--sidebar-bg)] sidebar-rail ${
          collapsed ? "w-[56px]" : "w-[216px]"
        }`}
      >
        <div
          className={`h-11 shrink-0 border-b border-[var(--border-1)] flex items-center ${
            collapsed ? "justify-center px-1.5" : "justify-between gap-1 px-2"
          }`}
        >
          {!collapsed && (
            <button
              type="button"
              onClick={() => onNavigate("hub", "overview")}
              className="flex items-center gap-1.5 min-w-0 text-left"
            >
              <img src="/favicon.svg" alt="" className="h-4 w-4 shrink-0" />
              <span className="text-[13px] font-semibold tracking-tight text-[var(--text-1)] truncate">
                {t("app.name")}
              </span>
              <span
                title={`${channel} · ${badgeVersion}`}
                className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10px] font-mono tabular-nums text-[var(--text-2)] shrink-0"
              >
                {badgeVersion}
              </span>
            </button>
          )}
          <div className="flex items-center gap-0.5 shrink-0">
            {!collapsed && (
              <button
                type="button"
                onClick={() => setAllGroups(!allGroupsOpen)}
                title={allGroupsOpen ? t("nav.collapseAll") : t("nav.expandAll")}
                aria-label={allGroupsOpen ? t("nav.collapseAll") : t("nav.expandAll")}
                className="rounded-[var(--r-sm)] p-1.5 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors shrink-0"
              >
                {allGroupsOpen ? (
                  <FoldVertical className="h-4 w-4" strokeWidth={1.75} />
                ) : (
                  <UnfoldVertical className="h-4 w-4" strokeWidth={1.75} />
                )}
              </button>
            )}
            <button
              type="button"
              onClick={onToggleCollapse}
              title={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
              aria-label={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
              className="rounded-[var(--r-sm)] p-1.5 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors shrink-0"
            >
              {collapsed ? (
                <PanelLeftOpen className="h-4 w-4" strokeWidth={1.75} />
              ) : (
                <PanelLeftClose className="h-4 w-4" strokeWidth={1.75} />
              )}
            </button>
          </div>
        </div>

        <SidebarNavContent
          activeSection={activeSection}
          activeTab={activeTab}
          modules={modules}
          collapsed={collapsed}
          collapsedOpenGroupId={collapsedOpenGroupId}
          openGroups={openGroups}
          groupOrder={orderedGroupIds}
          onToggleGroup={toggleGroup}
          onToggleCollapsedGroup={toggleCollapsedGroup}
          onReorderGroup={reorderGroups}
          onNavigate={onNavigate}
        />

        {!collapsed && (
          <div className="shrink-0 border-t border-[var(--border-1)] p-2.5">
            <button
              type="button"
              onClick={() => onNavigate("hub", "overview")}
              className="flex w-full items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-2 text-left transition-colors hover:border-[var(--border-2)]"
              title={t("hub.overview.health")}
            >
              <div className="flex min-w-0 items-center gap-2">
                <StatusBar tone={healthStatusTone(gwStatus)} size="md" />
                <div className="min-w-0">
                  <div className="truncate text-xs font-medium text-[var(--text-1)] leading-tight">
                    Gateway {gwPort}
                  </div>
                  <div className="truncate font-mono text-[10.5px] text-[var(--text-3)] tabular-nums">
                    {overview ? t("hub.overview.providersCount", overview.providers.length) : badgeVersion}
                  </div>
                </div>
              </div>
              <StatusTag tone={healthStatusTone(gwStatus)}>
                {gwStatus === "ok" ? "UP" : gwStatus === "degraded" ? "WARN" : gwStatus === "error" ? "ERR" : "OFF"}
              </StatusTag>
            </button>
          </div>
        )}
      </aside>

      {mobileOpen && (
        <div
          className="fixed inset-0 z-50 flex lg:hidden bg-[var(--overlay)]"
          role="dialog"
          aria-modal="true"
          aria-label="Mobile navigation"
          onClick={(e) => {
            if (e.target === e.currentTarget) onCloseMobile();
          }}
        >
          <div
            ref={mobileDrawerRef}
            className="flex h-full w-[248px] flex-col border-r border-[var(--border-1)] bg-[var(--sidebar-bg)] shadow-[var(--shadow-md)]"
          >
            <div className="h-11 shrink-0 border-b border-[var(--border-1)] px-3 flex items-center justify-between gap-2">
              <button
                type="button"
                onClick={() => handleMobileNavigate("hub", "overview")}
                className="flex items-center gap-2 min-w-0 text-left"
              >
                <img src="/favicon.svg" alt="" className="h-5 w-5 shrink-0" />
                <span className="text-[13px] font-semibold tracking-tight text-[var(--text-1)] truncate">
                  {t("app.name")}
                </span>
                <span
                  title={`${channel} · ${badgeVersion}`}
                  className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10px] font-mono tabular-nums text-[var(--text-2)]"
                >
                  {badgeVersion}
                </span>
              </button>
              <div className="flex items-center gap-0.5 shrink-0">
                <button
                  type="button"
                  onClick={() => setAllGroups(!allGroupsOpen)}
                  title={allGroupsOpen ? t("nav.collapseAll") : t("nav.expandAll")}
                  aria-label={allGroupsOpen ? t("nav.collapseAll") : t("nav.expandAll")}
                  className="rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                >
                  {allGroupsOpen ? (
                    <FoldVertical className="h-4 w-4" strokeWidth={1.75} />
                  ) : (
                    <UnfoldVertical className="h-4 w-4" strokeWidth={1.75} />
                  )}
                </button>
                <button
                  type="button"
                  onClick={onCloseMobile}
                  className="rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                  aria-label={t("common.close")}
                >
                  <X className="h-4 w-4" strokeWidth={1.75} />
                </button>
              </div>
            </div>
            <SidebarNavContent
              activeSection={activeSection}
              activeTab={activeTab}
              modules={modules}
              collapsed={false}
              collapsedOpenGroupId={collapsedOpenGroupId}
              openGroups={openGroups}
              groupOrder={orderedGroupIds}
              onToggleGroup={toggleGroup}
              onToggleCollapsedGroup={toggleCollapsedGroup}
              onReorderGroup={reorderGroups}
              onNavigate={handleMobileNavigate}
            />
          </div>
        </div>
      )}
    </>
  );
}

export function TopUtilityBar({
  activeSection,
  activeTab,
  modules,
  overview,
  gatewayListen,
  username,
  themeMode,
  livePoll,
  hasUpdates,
  checkingUpdates,
  restartingProcess = false,
  onToggleMobileMenu,
  onNavigate,
  onOpenCommandPalette,
  onToggleLivePoll,
  onOpenUpdates,
  onRequestRestart,
  onCycleTheme,
  onLogout,
}: {
  activeSection: string;
  activeTab: string;
  modules: readonly ProviderModule[];
  overview: HubOverviewResponse | null;
  gatewayListen: string;
  username: string;
  themeMode: ThemeMode;
  livePoll: boolean;
  hasUpdates: boolean;
  checkingUpdates: boolean;
  restartingProcess?: boolean;
  onToggleMobileMenu: () => void;
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onOpenCommandPalette: () => void;
  onToggleLivePoll: () => void;
  onOpenUpdates: () => void;
  onRequestRestart?: () => void;
  onCycleTheme: () => void;
  onLogout: () => void;
}) {
  const { t, lang, locale, setLang } = useI18n();
  const [freePopoverOpen, setFreePopoverOpen] = useState(false);
  const [freePopoverPos, setFreePopoverPos] = useState<{ top: number; left: number }>({
    top: 48,
    left: 320,
  });
  const freePillRef = useRef<HTMLButtonElement | null>(null);
  const freePopoverRef = useRef<HTMLDivElement | null>(null);

  const isFreeMirrorActive = activeSection === "free" || isFreeMirrorProviderId(activeSection);
  const activeProvider = modules.find((m) => m.id === activeSection);
  const sectionLabel =
    activeSection === "hub"
      ? t("nav.hub")
      : isFreeMirrorActive
        ? t("nav.freeMirror")
        : (activeProvider?.name ?? activeSection);
  const resolvedTabId = isFreeMirrorActive ? resolveFreeMirrorTabId(activeTab) : activeTab;
  const currentTabMeta =
    activeSection === "hub"
      ? HUB_TABS.find((tb) => tb.id === activeTab)
      : isFreeMirrorActive
        ? FREE_MIRROR_TABS.find((tb) => tb.id === resolvedTabId)
        : activeProvider?.tabs.find((tb) => tb.id === activeTab);
  const tabLabel = currentTabMeta ? t(currentTabMeta.labelKey) : resolvedTabId;

  const opencodeSummary = overview?.providers.find((p) => p.id === "opencode");
  const cmdcodeSummary = overview?.providers.find((p) => p.id === "cmdcode");
  const geminiSummary = overview?.providers.find((p) => p.id === "gemini");

  const ocHealthy = readNum(opencodeSummary?.summary, "proxies_healthy");
  const ocTotal = readNum(opencodeSummary?.summary, "proxies_total");
  const ccActive = readNum(cmdcodeSummary?.summary, "accounts_active");
  const ccTotal = readNum(cmdcodeSummary?.summary, "accounts_total");
  const gemActive =
    readNum(geminiSummary?.summary, "accounts_healthy") ??
    readNum(geminiSummary?.summary, "accounts_enabled") ??
    readNum(geminiSummary?.summary, "accounts_active");
  const gemTotal = readNum(geminiSummary?.summary, "accounts_total");

  const freePeerItems = useMemo(() => {
    const byId = new Map((overview?.providers ?? []).map((p) => [p.id, p]));
    return FREE_MIRROR_PROVIDER_IDS.map((pid) => {
      const summary = byId.get(pid);
      const mod = modules.find((m) => m.id === pid);
      const fallback = FREE_MIRROR_META[pid] ?? { label: pid, mark: Globe };
      const label = mod?.name ?? summary?.name ?? fallback.label;
      const Mark = mod?.icon ?? fallback.mark;
      const status = normalizeHealthStatus(summary?.status);
      const activeCount =
        pid === "claude"
          ? readNum(summary?.summary, "accounts_active")
          : pid === "gemini"
            ? gemActive
            : (readNum(summary?.summary, "keys_active") ??
              readNum(summary?.summary, "keys_enabled") ??
              readNum(summary?.summary, "accounts_active"));
      const totalCount =
        pid === "claude"
          ? readNum(summary?.summary, "accounts_total")
          : pid === "gemini"
            ? gemTotal
            : (readNum(summary?.summary, "keys_total") ??
              readNum(summary?.summary, "accounts_total"));
      const countText =
        activeCount !== null && totalCount !== null
          ? `${formatNumber(activeCount, locale)}/${formatNumber(totalCount, locale)}`
          : totalCount !== null
            ? formatNumber(totalCount, locale)
            : summary?.models_count !== undefined
              ? t("claude.accounts.modelsCount", formatNumber(summary.models_count, locale))
              : "—";
      return { id: pid, label, Mark, status, countText };
    });
  }, [gemActive, gemTotal, locale, modules, overview?.providers]);

  const freeOkCount = freePeerItems.filter((item) => item.status === "ok").length;
  const freeHasError = freePeerItems.some((item) => item.status === "error");
  const freeHasDegraded = freePeerItems.some((item) => item.status === "degraded");
  const freeOverallStatus: ProviderHealthState = freeHasError
    ? "error"
    : freeHasDegraded
      ? "degraded"
      : freeOkCount > 0
        ? "ok"
        : "disabled";

  const syncPopoverPos = useCallback(() => {
    const btn = freePillRef.current;
    if (!btn) return;
    const rect = btn.getBoundingClientRect();
    const maxLeft = typeof window !== "undefined" ? Math.max(12, window.innerWidth - 324) : rect.left;
    setFreePopoverPos({
      top: Math.round(rect.bottom + 6),
      left: Math.round(Math.min(rect.left, maxLeft)),
    });
  }, []);

  useEffect(() => {
    if (!freePopoverOpen) return;
    syncPopoverPos();
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target;
      if (!(target instanceof Node)) return;
      if (freePillRef.current?.contains(target)) return;
      if (freePopoverRef.current?.contains(target)) return;
      setFreePopoverOpen(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFreePopoverOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("resize", syncPopoverPos);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("resize", syncPopoverPos);
    };
  }, [freePopoverOpen, syncPopoverPos]);

  const listenPort = (() => {
    const raw = overview?.listeners?.gateway_listen || gatewayListen;
    const idx = raw.lastIndexOf(":");
    return idx >= 0 ? raw.slice(idx) : raw;
  })();

  const ThemeIcon = themeMode === "dark" ? Moon : themeMode === "light" ? Sun : Monitor;

  return (
    <header className="shrink-0 h-11 border-b border-[var(--border-1)] bg-[var(--topbar-bg)] px-3 lg:px-4 flex items-center justify-between gap-2">
      <div className="flex items-center gap-2 min-w-0">
        <button
          type="button"
          onClick={onToggleMobileMenu}
          className="lg:hidden rounded-[var(--r-sm)] p-1.5 text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          aria-label="Open navigation"
        >
          <Menu className="h-4 w-4" strokeWidth={1.75} />
        </button>

        <nav className="flex items-center gap-1 text-xs min-w-0" aria-label="Breadcrumb">
          <button
            type="button"
            onClick={() =>
              onNavigate(
                isFreeMirrorActive ? "free" : activeSection,
                activeSection === "hub"
                  ? "overview"
                  : isFreeMirrorActive
                    ? "overview"
                    : (activeProvider?.defaultTab ?? "overview"),
              )
            }
            className="text-[var(--text-3)] hover:text-[var(--text-1)] transition-colors truncate"
          >
            {sectionLabel}
          </button>
          <ChevronRight className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
          <span className="font-semibold text-[var(--text-1)] truncate">{tabLabel}</span>
        </nav>

        <span className="hidden xl:block h-4 w-px bg-[var(--border-1)] mx-1 shrink-0" />

        <div className="hidden xl:flex items-center gap-1.5 shrink-0">
          <button
            ref={freePillRef}
            type="button"
            aria-expanded={freePopoverOpen}
            aria-haspopup="dialog"
            onClick={() => {
              syncPopoverPos();
              setFreePopoverOpen((prev) => !prev);
            }}
            className={`inline-flex h-7 items-center gap-2 px-2.5 text-[11px] font-mono tabular-nums ${
              freePopoverOpen ? "btn-soft-blue" : "btn-secondary"
            }`}
            title={t("nav.freeMirror.popoverTitle", FREE_MIRROR_PROVIDER_IDS.length)}
          >
            <StatusBar tone={freePopoverOpen ? "ink" : healthStatusTone(freeOverallStatus)} size="xs" />
            <span>GW {listenPort}</span>
            <span className="h-3 w-px bg-current opacity-20" aria-hidden="true" />
            <span>{t("nav.freeMirror.pill", freeOkCount, FREE_MIRROR_PROVIDER_IDS.length)}</span>
            <ChevronDown className="h-3 w-3 opacity-70" strokeWidth={1.75} />
          </button>

          {freePopoverOpen &&
            typeof document !== "undefined" &&
            createPortal(
              <div
                ref={freePopoverRef}
                role="dialog"
                aria-label={t("nav.freeMirror.popoverTitle", FREE_MIRROR_PROVIDER_IDS.length)}
                style={{ top: `${freePopoverPos.top}px`, left: `${freePopoverPos.left}px` }}
                className="fixed z-[70] w-[328px] rounded-[var(--r-lg)] border border-[var(--border-2)] bg-[var(--surface)] p-3 shadow-[var(--shadow-md)]"
              >
                <div className="mb-2 flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                  <span className="text-[13px] font-semibold text-[var(--text-1)]">
                    {t("nav.freeMirror.popoverTitle", FREE_MIRROR_PROVIDER_IDS.length)}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setFreePopoverOpen(false);
                      onNavigate("free", "mirror");
                    }}
                    className="btn-soft-blue px-2.5 py-1 text-[11px] font-medium"
                  >
                    {t("nav.freeMirror.openMirror")}
                  </button>
                </div>

                {(ocHealthy !== null || ccActive !== null) && (
                  <div className="mb-2 grid grid-cols-2 gap-1.5 border-b border-[var(--border-1)] pb-2">
                    {ocHealthy !== null && ocTotal !== null && (
                      <button
                        type="button"
                        onClick={() => {
                          setFreePopoverOpen(false);
                          onNavigate("opencode", "overview");
                        }}
                        className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-1.5 text-left text-xs hover:border-[var(--border-2)]"
                      >
                        <span className="inline-flex items-center gap-1.5 font-medium text-[var(--text-1)]">
                          <StatusBar tone={healthStatusTone(opencodeSummary?.status)} size="xs" />
                          <span>OpenCode</span>
                        </span>
                        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                          {ocHealthy}/{ocTotal}
                        </span>
                      </button>
                    )}
                    {ccActive !== null && ccTotal !== null && (
                      <button
                        type="button"
                        onClick={() => {
                          setFreePopoverOpen(false);
                          onNavigate("cmdcode", "accounts");
                        }}
                        className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-1.5 text-left text-xs hover:border-[var(--border-2)]"
                      >
                        <span className="inline-flex items-center gap-1.5 font-medium text-[var(--text-1)]">
                          <StatusBar tone={healthStatusTone(cmdcodeSummary?.status)} size="xs" />
                          <span>CmdCode</span>
                        </span>
                        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                          {ccActive}/{ccTotal}
                        </span>
                      </button>
                    )}
                  </div>
                )}

                <div className="space-y-0.5">
                  {freePeerItems.map((peer) => {
                    const PeerMark = peer.Mark;
                    const peerStatusLabel = t(normalizeHealthStatusKey(peer.status));
                    const tone = healthStatusTone(peer.status);
                    return (
                      <button
                        key={peer.id}
                        type="button"
                        title={`${peer.label} · ${peerStatusLabel}`}
                        onClick={() => {
                          setFreePopoverOpen(false);
                          onNavigate("free", peer.id === "claude" || peer.id === "gemini" ? "mirror" : "keys", {
                            provider: peer.id,
                          });
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-[var(--r-md)] px-2 text-left text-[12.5px] text-[var(--text-1)] hover:bg-[var(--surface-2)] transition-colors"
                      >
                        <StatusBar tone={tone} size="xs" />
                        <PeerMark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.75} />
                        <span className="min-w-0 flex-1 truncate">{peer.label}</span>
                        <MiniHealthCells
                          active={peer.status === "ok" ? 3 : peer.status === "degraded" ? 2 : 0}
                          total={3}
                          tone={tone}
                        />
                        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums min-w-[32px] text-right">
                          {peer.countText}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>,
              document.body,
            )}
        </div>
      </div>

      <div className="flex items-center gap-1.5 shrink-0">
        <button
          type="button"
          onClick={onOpenCommandPalette}
          className="btn-secondary inline-flex items-center gap-2 px-2.5 h-7 text-xs"
          title={t("nav.commandPalette")}
          aria-label={t("nav.commandPalette")}
        >
          <Search className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
          <span className="hidden md:inline text-[11.5px]">{t("common.search")}</span>
          <kbd className="kbd-keycap">
            {typeof navigator !== "undefined" && /Mac/i.test(navigator.platform) ? "⌘K" : "Ctrl K"}
          </kbd>
        </button>

        <button
          type="button"
          onClick={onToggleLivePoll}
          className={`inline-flex items-center justify-center h-7 w-7 text-xs ${
            livePoll ? "btn-soft-emerald" : "btn-secondary text-[var(--text-3)]"
          }`}
          title={livePoll ? t("nav.livePoll") : t("nav.pollPaused")}
          aria-label={livePoll ? t("nav.livePoll") : t("nav.pollPaused")}
          aria-pressed={livePoll}
        >
          {livePoll ? (
            <Radio className="h-3.5 w-3.5" strokeWidth={1.75} />
          ) : (
            <Pause className="h-3.5 w-3.5" strokeWidth={1.75} />
          )}
        </button>

        <button
          type="button"
          onClick={onOpenUpdates}
          className="btn-secondary relative inline-flex items-center gap-1.5 px-2.5 h-7 text-xs font-medium"
          title={t("nav.checkUpdate")}
          aria-label={t("nav.checkUpdate")}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${checkingUpdates ? "animate-spin" : ""}`} strokeWidth={1.75} />
          <span className="hidden 2xl:inline">
            {checkingUpdates ? t("nav.checkingUpdate") : t("nav.checkUpdate")}
          </span>
          {hasUpdates && (
            <StatusTag tone="warn" aria-label={t("updates.hasUpdate")}>
              NEW
            </StatusTag>
          )}
        </button>

        {onRequestRestart && (
          <button
            type="button"
            disabled={restartingProcess}
            onClick={onRequestRestart}
            className="btn-secondary inline-flex items-center gap-1.5 px-2.5 h-7 text-xs font-medium disabled:opacity-50"
            title={restartingProcess ? t("nav.restarting") : t("nav.restart")}
            aria-label={restartingProcess ? t("nav.restarting") : t("nav.restart")}
          >
            <RotateCw
              className={`h-3.5 w-3.5 ${restartingProcess ? "animate-spin" : ""}`}
              strokeWidth={1.75}
            />
            <span className="hidden 2xl:inline">
              {restartingProcess ? t("nav.restarting") : t("nav.restart")}
            </span>
          </button>
        )}

        <button
          type="button"
          onClick={() => setLang(lang === "vi" ? "en" : "vi")}
          className="btn-secondary inline-flex items-center gap-1 px-2.5 h-7 text-xs font-medium"
          title={lang === "vi" ? "Vietnamese" : "English"}
          aria-label={t("cmd.toggleLang")}
        >
          <Globe className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>{lang.toUpperCase()}</span>
        </button>

        <button
          type="button"
          onClick={onCycleTheme}
          className="btn-secondary inline-flex items-center justify-center w-7 h-7 text-xs"
          title={t(`theme.${themeMode}`)}
          aria-label={t(`theme.${themeMode}`)}
        >
          <ThemeIcon className="h-3.5 w-3.5" strokeWidth={1.75} />
        </button>

        <span className="hidden lg:inline px-1 text-xs text-[var(--text-3)] font-mono">
          {username}
        </span>

        <button
          type="button"
          onClick={onLogout}
          className="btn-danger inline-flex items-center justify-center w-7 h-7 text-xs"
          title={t("nav.logout")}
          aria-label={t("nav.logout")}
        >
          <LogOut className="h-3.5 w-3.5" strokeWidth={1.75} />
        </button>
      </div>
    </header>
  );
}
