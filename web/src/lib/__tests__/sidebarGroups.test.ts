import { describe, expect, it } from "vitest";
import {
  computeDragTargetIndex,
  computeDragSlotTops,
  moveGroupOrder,
  normalizeGroupOrder,
  resolveActiveSidebarGroupId,
  toggleCollapsedSidebarGroup,
  type DragGroupRect,
} from "../sidebarGroups";

const available = ["hub", "opencode", "claude"];

describe("normalizeGroupOrder", () => {
  it("keeps the saved order and appends newly registered groups", () => {
    expect(normalizeGroupOrder(["claude", "hub"], available)).toEqual([
      "claude",
      "hub",
      "opencode",
    ]);
  });

  it("drops unknown and duplicate ids", () => {
    expect(normalizeGroupOrder(["claude", "ghost", "claude", "hub"], available)).toEqual([
      "claude",
      "hub",
      "opencode",
    ]);
  });

  it("falls back to the registry order for empty data", () => {
    expect(normalizeGroupOrder([], available)).toEqual(available);
  });
});

describe("moveGroupOrder", () => {
  it("moves a group before a target above it", () => {
    expect(moveGroupOrder(available, available, "claude", "opencode")).toEqual([
      "hub",
      "claude",
      "opencode",
    ]);
  });

  it("moves a group after a target below it", () => {
    expect(moveGroupOrder(available, available, "opencode", "claude")).toEqual([
      "hub",
      "claude",
      "opencode",
    ]);
  });

  it("normalizes stale storage before moving", () => {
    expect(moveGroupOrder(["claude", "ghost"], available, "hub", "claude")).toEqual([
      "hub",
      "claude",
      "opencode",
    ]);
  });

  it("returns the normalized order for self or unknown moves", () => {
    expect(moveGroupOrder(available, available, "hub", "hub")).toEqual(available);
    expect(moveGroupOrder(available, available, "ghost", "hub")).toEqual(available);
  });
});

describe("computeDragSlotTops and computeDragTargetIndex", () => {
  const mixedRects: DragGroupRect[] = [
    { id: "hub", top: 0, height: 32 },
    { id: "opencode", top: 44, height: 200 },
    { id: "claude", top: 256, height: 160 },
  ];
  const gap = 12;

  it("computes new slot tops cleanly when moving a short collapsed group past a tall expanded group", () => {
    const layout = computeDragSlotTops(mixedRects, gap, 0, 1);
    expect(layout.order).toEqual([1, 0, 2]);
    expect(layout.slotTops).toEqual([212, 0, 256]);
  });

  it("does not oscillate when dragging a short group across a tall group", () => {
    const swapped = computeDragTargetIndex(mixedRects, gap, 0, 0, 144);
    expect(swapped).toBe(1);
    // Re-evaluating at the exact same dragCenter after moving to index 1 must hold steady
    const held = computeDragTargetIndex(mixedRects, gap, 0, swapped, 144);
    expect(held).toBe(1);
    // Moving back above the tall group's new midpoint (100) reverts cleanly
    const reverted = computeDragTargetIndex(mixedRects, gap, 0, held, 99);
    expect(reverted).toBe(0);
  });

  it("moves smoothly across multiple groups in a single jump", () => {
    const endTarget = computeDragTargetIndex(mixedRects, gap, 0, 0, 360);
    expect(endTarget).toBe(2);
    const layout = computeDragSlotTops(mixedRects, gap, 0, endTarget);
    expect(layout.order).toEqual([1, 2, 0]);
    expect(layout.slotTops[0]).toBe(200 + gap + 160 + gap);
  });
});

describe("collapsed sidebar accordion helpers", () => {
  it("resolves free mirror provider sections to the free group", () => {
    const isFree = (id: string) => id === "claude" || id === "gemini";
    expect(resolveActiveSidebarGroupId("claude", true, isFree)).toBe("free");
    expect(resolveActiveSidebarGroupId("free", true, isFree)).toBe("free");
    expect(resolveActiveSidebarGroupId("hub", true, isFree)).toBe("hub");
    expect(resolveActiveSidebarGroupId("claude", false, isFree)).toBe("claude");
  });

  it("opens only the clicked group and collapses it on second click", () => {
    expect(toggleCollapsedSidebarGroup("free", "hub")).toBe("hub");
    expect(toggleCollapsedSidebarGroup("hub", "opencode")).toBe("opencode");
    expect(toggleCollapsedSidebarGroup("opencode", "opencode")).toBeNull();
    expect(toggleCollapsedSidebarGroup(null, "cmdcode")).toBe("cmdcode");
  });
});

