import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const stateSlots: unknown[] = [];
const refSlots = new Map<number, { current: unknown }>();
const pendingEffects: Array<() => void | (() => void)> = [];
const effectCleanups: Array<() => void> = [];
let cursor = 0;

function hookRef(value: unknown) {
  const slot = cursor++;
  if (!refSlots.has(slot)) refSlots.set(slot, { current: value });
  return refSlots.get(slot);
}

function hookState(initial: unknown) {
  const slot = cursor++;
  if (!(slot in stateSlots)) {
    stateSlots[slot] = typeof initial === "function" ? (initial as () => unknown)() : initial;
  }
  return [
    stateSlots[slot],
    (value: unknown) => {
      stateSlots[slot] =
        typeof value === "function" ? (value as (prev: unknown) => unknown)(stateSlots[slot]) : value;
    },
  ];
}

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => hookState(initial),
    useMemo: (compute: () => unknown) => compute(),
    useCallback: (callback: unknown) => callback,
    useRef: (value: unknown) => hookRef(value),
    useEffect: (effect: () => void | (() => void)) => {
      pendingEffects.push(effect);
    },
  };
});

vi.mock("../i18n", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../i18n")>()),
  useFreeKitI18n: () => ({ lang: "en", locale: "en-US", t: (key: string) => key }),
}));

vi.mock("../../../../components/Toast", () => ({
  useToast: () => ({ pushToast: vi.fn() }),
}));

vi.mock("../helpers", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../helpers")>()),
  useActiveFreeProvider: () => ["claude", vi.fn()],
}));

const claudeListLogs = vi.fn();
const geminiListLogs = vi.fn();
const geminiListRequests = vi.fn();
const codebuddyGetLogs = vi.fn();
const chatgptGetLogs = vi.fn();
const cmdcodeGetLogs = vi.fn();
const opencodeGetLogs = vi.fn();
const freeKitListLogs = vi.fn();

vi.mock("../../../claude/api", () => ({
  claudeApi: { listLogs: (...args: unknown[]) => claudeListLogs(...args) },
}));
vi.mock("../../../gemini/api", () => ({
  listGeminiLogs: (...args: unknown[]) => geminiListLogs(...args),
  listGeminiRequests: (...args: unknown[]) => geminiListRequests(...args),
}));
vi.mock("../../../codebuddy/api", () => ({
  codebuddyApi: { getLogs: (...args: unknown[]) => codebuddyGetLogs(...args) },
}));
vi.mock("../../../chatgpt/api", () => ({
  chatgptApi: { getLogs: (...args: unknown[]) => chatgptGetLogs(...args) },
}));
vi.mock("../../../cmdcode/api", () => ({
  cmdcodeApi: { getLogs: (...args: unknown[]) => cmdcodeGetLogs(...args) },
}));
vi.mock("../../../opencode/api", () => ({
  opencodeApi: { getLogs: (...args: unknown[]) => opencodeGetLogs(...args) },
}));
vi.mock("../../../opencode/logStore", () => ({
  OpenCodeLogStore: class {
    subscribe() {
      return () => {};
    }
    getSnapshot() {
      return { events: [] };
    }
    setPaused() {}
    ensureConnected() {}
    clear() {}
    disconnect() {}
  },
}));
vi.mock("../api", () => ({
  createFreeKitApi: () => ({
    listLogs: (...args: unknown[]) => freeKitListLogs(...args),
  }),
  FreeKitLogStore: class {
    subscribe() {
      return () => {};
    }
    snapshot() {
      return [];
    }
    setPaused() {}
    connect() {}
    clear() {}
    disconnect() {}
  },
}));

import { UnifiedLogsPage } from "../UnifiedLogsPage";

function collectElements(
  node: React.ReactNode,
): React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] {
  if (Array.isArray(node)) return node.flatMap(collectElements);
  if (!React.isValidElement<{ children?: React.ReactNode; [key: string]: unknown }>(node)) return [];
  const elements: React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] = [node];
  for (const value of Object.values(node.props)) {
    if (React.isValidElement(value) || Array.isArray(value)) {
      elements.push(...collectElements(value));
    }
  }
  return elements;
}

function renderUnifiedLogs() {
  cursor = 0;
  pendingEffects.length = 0;
  return UnifiedLogsPage({});
}

function runEffects() {
  const queue = pendingEffects.splice(0);
  for (const eff of queue) {
    const cleanup = eff();
    if (typeof cleanup === "function") effectCleanups.push(cleanup);
  }
}

async function flushMicrotasks() {
  for (let i = 0; i < 6; i += 1) {
    await Promise.resolve();
  }
}

describe("UnifiedLogsPage Clear Buffer", () => {
  const intervals: Array<() => void> = [];

  beforeEach(() => {
    stateSlots.length = 0;
    refSlots.clear();
    pendingEffects.length = 0;
    effectCleanups.length = 0;
    intervals.length = 0;

    vi.stubGlobal("window", {
      setInterval: (fn: () => void) => {
        intervals.push(fn);
        return intervals.length;
      },
      clearInterval: vi.fn(),
      setTimeout: (fn: () => void) => {
        fn();
        return 1;
      },
      clearTimeout: vi.fn(),
    });
    vi.stubGlobal("document", { hidden: false });

    claudeListLogs.mockResolvedValue({
      logs: [
        {
          id: 101,
          created_at: "2026-12-29T04:00:00.000Z",
          endpoint: "/v1/messages",
          model: "claude-sonnet-4",
          account: "acc-1",
          status_code: 200,
          success: true,
          duration_ms: 120,
          first_token_ms: 50,
          input_tokens: 10,
          output_tokens: 20,
          tps: 10,
          stream: false,
        },
      ],
    });
    geminiListLogs.mockResolvedValue({ items: [] });
    geminiListRequests.mockResolvedValue({ items: [] });
    codebuddyGetLogs.mockResolvedValue({ logs: [] });
    chatgptGetLogs.mockResolvedValue({ logs: [] });
    cmdcodeGetLogs.mockResolvedValue({
      entries: [
        {
          seq: 10,
          time: "2026-12-29T04:00:01.000Z",
          line: "[CmdCode] status=200 model=gpt-5",
        },
      ],
    });
    opencodeGetLogs.mockResolvedValue({ events: [] });
    freeKitListLogs.mockResolvedValue([]);
  });

  afterEach(() => {
    for (const fn of effectCleanups.splice(0)) fn();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it("keeps cleared logs hidden across subsequent background polls and only shows genuinely new logs", async () => {
    // 1. Initial mount & snapshot load
    let tree = renderUnifiedLogs();
    runEffects();
    await flushMicrotasks();

    // Re-render to observe loaded logs
    tree = renderUnifiedLogs();
    let elements = collectElements(tree);
    let clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn).toBeDefined();
    expect(clearBtn?.props.disabled).toBe(false);

    // 2. Click "Clear Buffer"
    (clearBtn?.props.onClick as () => void)();

    // Re-render immediately: buffer should be empty
    tree = renderUnifiedLogs();
    elements = collectElements(tree);
    clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn?.props.disabled).toBe(true);

    // 3. Simulate the 4-second background poll returning the EXACT SAME server snapshot
    expect(intervals.length).toBeGreaterThan(0);
    intervals[intervals.length - 1]?.();
    await flushMicrotasks();

    // Re-render: cleared logs MUST NOT reappear!
    tree = renderUnifiedLogs();
    elements = collectElements(tree);
    clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn?.props.disabled).toBe(true);

    // 4. Now a brand new log arrives on the server
    const newerTime = new Date(Date.now() + 5000).toISOString();
    claudeListLogs.mockResolvedValue({
      logs: [
        {
          id: 101,
          created_at: "2026-12-29T04:00:00.000Z",
          endpoint: "/v1/messages",
          model: "claude-sonnet-4",
          account: "acc-1",
          status_code: 200,
          success: true,
          duration_ms: 120,
          first_token_ms: 50,
          input_tokens: 10,
          output_tokens: 20,
          tps: 10,
          stream: false,
        },
        {
          id: 102,
          created_at: newerTime,
          endpoint: "/v1/messages",
          model: "claude-opus-4",
          account: "acc-2",
          status_code: 200,
          success: true,
          duration_ms: 220,
          first_token_ms: 80,
          input_tokens: 15,
          output_tokens: 30,
          tps: 12,
          stream: false,
        },
      ],
    });

    intervals[intervals.length - 1]?.();
    await flushMicrotasks();

    tree = renderUnifiedLogs();
    elements = collectElements(tree);
    clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn?.props.disabled).toBe(false);
    // Only the new log (claude-opus-4) should be present, NOT the cleared ones (claude-sonnet-4 / gpt-5)
    const serialized = JSON.stringify(tree);
    expect(serialized).toContain("claude-opus-4");
    expect(serialized).not.toContain("claude-sonnet-4");
    expect(serialized).not.toContain("gpt-5");
  });

  it("discards an in-flight snapshot that started before Clear Buffer was clicked", async () => {
    const firstDeferred: { resolve?: (value: { logs: unknown[] }) => void } = {};
    claudeListLogs.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          firstDeferred.resolve = resolve;
        }),
    );

    // Mount with initial snapshot still in-flight
    let tree = renderUnifiedLogs();
    runEffects();

    firstDeferred.resolve?.({
      logs: [
        {
          id: 201,
          created_at: "2026-12-29T04:10:00.000Z",
          endpoint: "/v1/messages",
          model: "claude-sonnet-4",
          account: "acc-1",
          status_code: 200,
          success: true,
          duration_ms: 100,
          first_token_ms: 40,
          input_tokens: 10,
          output_tokens: 20,
          tps: 10,
          stream: false,
        },
      ],
    });
    await flushMicrotasks();

    // Start a slow background poll
    const slowDeferred: { resolve?: (value: { logs: unknown[] }) => void } = {};
    claudeListLogs.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          slowDeferred.resolve = resolve;
        }),
    );
    intervals[intervals.length - 1]?.();

    // User clicks Clear Buffer while the poll is still in-flight
    tree = renderUnifiedLogs();
    let elements = collectElements(tree);
    let clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn?.props.disabled).toBe(false);
    (clearBtn?.props.onClick as () => void)();

    // Now the in-flight poll resolves with stale logs
    slowDeferred.resolve?.({
      logs: [
        {
          id: 201,
          created_at: "2026-12-29T04:10:00.000Z",
          endpoint: "/v1/messages",
          model: "claude-sonnet-4",
          account: "acc-1",
          status_code: 200,
          success: true,
          duration_ms: 100,
          first_token_ms: 40,
          input_tokens: 10,
          output_tokens: 20,
          tps: 10,
          stream: false,
        },
      ],
    });
    await flushMicrotasks();

    tree = renderUnifiedLogs();
    elements = collectElements(tree);
    clearBtn = elements.find(
      (el) => el.type === "button" && el.props["aria-label"] === "freekit.logs.clear",
    );
    expect(clearBtn?.props.disabled).toBe(true);
  });
});
