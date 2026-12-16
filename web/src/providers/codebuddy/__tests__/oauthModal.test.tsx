import { afterEach, describe, expect, it, vi } from "vitest";
import * as React from "react";
import { CodeBuddyAccountModals } from "../components/CodeBuddyAccountModals";
import { codebuddyApi } from "../api";
import { BrowserBridgeModal } from "../../_shared/freekit/BrowserBridgeModal";
import { hubBridgeApi } from "../../_shared/freekit/api";

type CleanupFn = void | (() => void);
interface EffectSlot {
  deps: unknown[] | undefined;
  cleanup: CleanupFn;
}
interface CallbackSlot {
  deps: unknown[] | undefined;
  fn: unknown;
}

const stateSlots: unknown[] = [];
const refSlots = new Map<number, { current: unknown }>();
const effectSlots = new Map<number, EffectSlot>();
const callbackSlots = new Map<number, CallbackSlot>();
const queuedEffects: Array<{ slot: number; effect: () => CleanupFn; deps: unknown[] | undefined }> = [];
const pushToast = vi.fn();
let cursor = 0;

function depsChanged(prev: unknown[] | undefined, next: unknown[] | undefined): boolean {
  if (!prev || !next || prev.length !== next.length) return true;
  for (let i = 0; i < prev.length; i += 1) {
    if (!Object.is(prev[i], next[i])) return true;
  }
  return false;
}

function hookState(initial: unknown) {
  const slot = cursor++;
  if (!(slot in stateSlots)) {
    stateSlots[slot] = typeof initial === "function" ? (initial as () => unknown)() : initial;
  }
  return [
    stateSlots[slot],
    (value: unknown) => {
      stateSlots[slot] = typeof value === "function" ? (value as (prev: unknown) => unknown)(stateSlots[slot]) : value;
    },
  ];
}

function hookRef(initial: unknown) {
  const slot = cursor++;
  if (!refSlots.has(slot)) {
    refSlots.set(slot, { current: initial });
  }
  return refSlots.get(slot);
}

function hookCallback(fn: unknown, deps?: unknown[]) {
  const slot = cursor++;
  const existing = callbackSlots.get(slot);
  if (!existing || depsChanged(existing.deps, deps)) {
    callbackSlots.set(slot, { deps, fn });
    return fn;
  }
  return existing.fn;
}

function hookEffect(effect: () => CleanupFn, deps?: unknown[]) {
  const slot = cursor++;
  queuedEffects.push({ slot, effect, deps });
}

function flushEffects() {
  const batch = queuedEffects.splice(0, queuedEffects.length);
  for (const item of batch) {
    const existing = effectSlots.get(item.slot);
    if (!existing || depsChanged(existing.deps, item.deps)) {
      if (typeof existing?.cleanup === "function") {
        existing.cleanup();
      }
      const cleanup = item.effect();
      effectSlots.set(item.slot, { deps: item.deps, cleanup });
    }
  }
}

function unmountAllEffects() {
  for (const slot of effectSlots.values()) {
    if (typeof slot.cleanup === "function") {
      slot.cleanup();
    }
  }
  effectSlots.clear();
}

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => hookState(initial),
    useRef: (initial: unknown) => hookRef(initial),
    useCallback: (fn: unknown, deps?: unknown[]) => hookCallback(fn, deps),
    useMemo: (compute: () => unknown) => compute(),
    useEffect: (effect: () => CleanupFn, deps?: unknown[]) => hookEffect(effect, deps),
  };
});

vi.mock("../../../i18n", () => ({
  useI18n: () => ({
    locale: "vi-VN",
    lang: "vi",
    t: (key: string, ...args: unknown[]) => (args.length ? `${key}:${args.join(",")}` : key),
  }),
}));

vi.mock("../../_shared/freekit/i18n", () => ({
  useFreeKitI18n: () => ({
    locale: "vi-VN",
    lang: "vi",
    t: (key: string, ...args: unknown[]) => (args.length ? `${key}:${args.join(",")}` : key),
  }),
}));

vi.mock("../../../components/Toast", () => ({
  useToast: () => ({ pushToast }),
}));

function collectElements(
  node: React.ReactNode,
): React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] {
  if (Array.isArray(node)) return node.flatMap(collectElements);
  if (!React.isValidElement<{ children?: React.ReactNode; [key: string]: unknown }>(node)) return [];
  const list: React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] = [node];
  for (const value of Object.values(node.props)) {
    if (React.isValidElement(value) || Array.isArray(value)) {
      list.push(...collectElements(value));
    }
  }
  return list;
}

function elementText(node: React.ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(elementText).join("");
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return elementText(node.props.children);
  }
  return "";
}

function createEventTargetStub() {
  const listeners = new Map<string, Set<() => void>>();
  return {
    addEventListener(type: string, fn: () => void) {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener(type: string, fn: () => void) {
      listeners.get(type)?.delete(fn);
    },
    dispatch(type: string) {
      for (const fn of Array.from(listeners.get(type) ?? [])) {
        fn();
      }
    },
  };
}

function stubBrowserGlobals() {
  const winEvents = createEventTargetStub();
  const docEvents = createEventTargetStub();
  const docObj = {
    hidden: false,
    addEventListener: docEvents.addEventListener,
    removeEventListener: docEvents.removeEventListener,
  };
  const winObj = {
    setInterval: globalThis.setInterval.bind(globalThis),
    clearInterval: globalThis.clearInterval.bind(globalThis),
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
    open: vi.fn(),
    addEventListener: winEvents.addEventListener,
    removeEventListener: winEvents.removeEventListener,
  };
  vi.stubGlobal("window", winObj);
  vi.stubGlobal("document", docObj);
  return { winObj, docObj, winEvents, docEvents };
}

afterEach(() => {
  unmountAllEffects();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  stateSlots.length = 0;
  refSlots.clear();
  callbackSlots.clear();
  queuedEffects.length = 0;
  pushToast.mockClear();
  cursor = 0;
});

describe("CodeBuddyAccountModals OAuth polling & incognito sync", () => {
  it("keeps polling and completes even when parent re-renders every 1000ms with fresh inline callbacks", async () => {
    vi.useFakeTimers();
    stubBrowserGlobals();

    const onCloseSpy = vi.fn();
    const onChangedSpy = vi.fn();

    vi.spyOn(codebuddyApi, "oauthStart").mockResolvedValue({
      auth_state: "st-incognito-1",
      region: "intl",
      auth_url: "https://www.codebuddy.ai/login?platform=CLI&state=st-incognito-1",
      status: "pending",
    });

    let pollCount = 0;
    const pollSpy = vi.spyOn(codebuddyApi, "oauthPoll").mockImplementation(async () => {
      pollCount += 1;
      if (pollCount === 1) {
        return {
          auth_state: "st-incognito-1",
          region: "intl",
          auth_url: "https://www.codebuddy.ai/login?platform=CLI&state=st-incognito-1",
          status: "pending",
        };
      }
      return {
        auth_state: "st-incognito-1",
        region: "intl",
        status: "completed",
        account_id: "cb_new_1",
        account_name: "second@example.com",
      };
    });

    const renderWithFreshInlineCallbacks = (oauthOpen = true) => {
      cursor = 0;
      const tree = CodeBuddyAccountModals({
        oauthOpen,
        onCloseOAuth: () => onCloseSpy(),
        addOpen: false,
        onCloseAdd: () => {},
        importOpen: false,
        onCloseImport: () => {},
        onChanged: async (id) => {
          onChangedSpy(id);
        },
      });
      flushEffects();
      return tree;
    };

    const initialTree = renderWithFreshInlineCallbacks(true);
    const startBtn = collectElements(initialTree).find(
      (el) => el.type === "button" && elementText(el) === "codebuddy.accounts.oauthStart",
    );
    expect(startBtn).toBeDefined();
    await (startBtn?.props.onClick as () => Promise<void>)();

    // Re-render once to commit pending oauthSession, then simulate UnifiedKeysPage's 1000ms clock ticks.
    renderWithFreshInlineCallbacks(true);
    for (let sec = 0; sec < 4; sec += 1) {
      await vi.advanceTimersByTimeAsync(1000);
      renderWithFreshInlineCallbacks(true);
    }

    expect(pollSpy).toHaveBeenCalledWith("st-incognito-1");
    expect(pollCount).toBeGreaterThanOrEqual(2);
    expect(onChangedSpy).toHaveBeenCalledWith("cb_new_1");
    expect(pushToast).toHaveBeenCalledWith("codebuddy.accounts.oauthSuccess:second@example.com", "ok");

    // Visible green success status must be rendered inside the modal before auto-close.
    const completedTree = renderWithFreshInlineCallbacks(true);
    const statusBanner = collectElements(completedTree).find((el) => el.props.role === "status");
    expect(statusBanner).toBeDefined();
    expect(elementText(statusBanner)).toContain("codebuddy.accounts.oauthSuccess:second@example.com");
    expect(onCloseSpy).toHaveBeenCalledTimes(0);

    // Auto-close triggers cleanly after the brief readable delay.
    await vi.advanceTimersByTimeAsync(1300);
    expect(onCloseSpy).toHaveBeenCalledTimes(1);

    // Closing and reopening resets stale completed session cleanly.
    renderWithFreshInlineCallbacks(false);
    const reopenedTree = renderWithFreshInlineCallbacks(true);
    expect(collectElements(reopenedTree).find((el) => el.props.role === "status")).toBeUndefined();
  });

  it("polls while hidden/incognito, triggers immediate poll on focus without overlapping, and surfaces transient errors", async () => {
    vi.useFakeTimers();
    const { docObj, winEvents } = stubBrowserGlobals();

    vi.spyOn(codebuddyApi, "oauthStart").mockResolvedValue({
      auth_state: "st-hidden-1",
      region: "intl",
      auth_url: "https://www.codebuddy.ai/login?platform=CLI&state=st-hidden-1",
      status: "pending",
    });

    let callNum = 0;
    const inFlightHolder: {
      resolve: ((val: Awaited<ReturnType<typeof codebuddyApi.oauthPoll>>) => void) | null;
    } = { resolve: null };
    const pollSpy = vi.spyOn(codebuddyApi, "oauthPoll").mockImplementation(() => {
      callNum += 1;
      if (callNum === 1) {
        return Promise.reject(new Error("network offline"));
      }
      if (callNum === 2) {
        return new Promise((resolve) => {
          inFlightHolder.resolve = resolve;
        });
      }
      return Promise.resolve({
        auth_state: "st-hidden-1",
        status: "completed",
        account_id: "cb_incog",
        account_name: "incog@example.com",
      });
    });

    const renderModal = () => {
      cursor = 0;
      const tree = CodeBuddyAccountModals({
        oauthOpen: true,
        onCloseOAuth: () => {},
        addOpen: false,
        onCloseAdd: () => {},
        importOpen: false,
        onCloseImport: () => {},
        onChanged: () => {},
      });
      flushEffects();
      return tree;
    };

    const startBtn = collectElements(renderModal()).find(
      (el) => el.type === "button" && elementText(el) === "codebuddy.accounts.oauthStart",
    );
    await (startBtn?.props.onClick as () => Promise<void>)();
    renderModal();

    // User switches to Edge InPrivate window -> document.hidden becomes true.
    docObj.hidden = true;
    await vi.advanceTimersByTimeAsync(2200);
    const afterTransientErr = renderModal();

    // Must have polled even while hidden AND surfaced the transient error warning instead of swallowing it.
    expect(pollSpy).toHaveBeenCalledTimes(1);
    const warnText = elementText(afterTransientErr);
    expect(warnText).toContain("network offline");

    // User returns to Unified2API tab -> focus triggers immediate poll #2.
    docObj.hidden = false;
    winEvents.dispatch("focus");
    await Promise.resolve();
    expect(pollSpy).toHaveBeenCalledTimes(2);

    // Another focus/timer while poll #2 is in-flight must NOT start an overlapping poll #3.
    winEvents.dispatch("focus");
    await vi.advanceTimersByTimeAsync(2500);
    expect(pollSpy).toHaveBeenCalledTimes(2);

    // Resolve poll #2 as completed -> syncs cleanly.
    inFlightHolder.resolve?.({
      auth_state: "st-hidden-1",
      status: "completed",
      account_id: "cb_incog",
      account_name: "incog@example.com",
    });
    await vi.advanceTimersByTimeAsync(10);
    const doneTree = renderModal();
    expect(elementText(doneTree)).toContain("codebuddy.accounts.oauthSuccess:incog@example.com");
  });

  it("preserves auth_state and renders alert when poll terminates with error and no auth_state", async () => {
    vi.useFakeTimers();
    stubBrowserGlobals();

    vi.spyOn(codebuddyApi, "oauthStart").mockResolvedValue({
      auth_state: "st-err-1",
      region: "intl",
      auth_url: "https://www.codebuddy.ai/login?platform=CLI&state=st-err-1",
      status: "pending",
    });
    vi.spyOn(codebuddyApi, "oauthPoll").mockResolvedValue({
      status: "error",
      error: "oauth session expired",
    });

    const renderModal = () => {
      cursor = 0;
      const tree = CodeBuddyAccountModals({
        oauthOpen: true,
        onCloseOAuth: () => {},
        addOpen: false,
        onCloseAdd: () => {},
        importOpen: false,
        onCloseImport: () => {},
        onChanged: () => {},
      });
      flushEffects();
      return tree;
    };

    const startBtn = collectElements(renderModal()).find(
      (el) => el.type === "button" && elementText(el) === "codebuddy.accounts.oauthStart",
    );
    await (startBtn?.props.onClick as () => Promise<void>)();
    renderModal();
    await vi.advanceTimersByTimeAsync(2100);
    const errTree = renderModal();
    const alertEl = collectElements(errTree).find((el) => el.props.role === "alert");
    expect(alertEl).toBeDefined();
    expect(elementText(alertEl)).toContain("oauth session expired");
    const pendingPanel = collectElements(errTree).find((el) => elementText(el).includes("codebuddy.accounts.oauthWaiting"));
    expect(pendingPanel).toBeUndefined();
  });
});

describe("BrowserBridgeModal pairing poller stability under parent re-renders", () => {
  it("continues polling challenge status when parent re-renders every 1000ms with fresh inline callbacks", async () => {
    vi.useFakeTimers();
    stubBrowserGlobals();

    const onCloseSpy = vi.fn();
    const onSyncedSpy = vi.fn();

    let challengePollCount = 0;
    const statusSpy = vi.spyOn(hubBridgeApi, "getStatus").mockImplementation(async (_signal, challengeId) => {
      if (challengeId === "chg-1") {
        challengePollCount += 1;
        return {
          paired: challengePollCount >= 2,
          paired_count: challengePollCount >= 2 ? 1 : 0,
          bridge_url: "http://127.0.0.1:8081",
          extension_path: "",
          recent_events: [],
          challenge_status: challengePollCount >= 2 ? "paired" : "pending",
        };
      }
      return {
        paired: false,
        paired_count: 0,
        bridge_url: "http://127.0.0.1:8081",
        extension_path: "",
        recent_events: [],
      };
    });

    vi.spyOn(hubBridgeApi, "createPairCode").mockResolvedValue({
      challenge_id: "chg-1",
      code: "PAIR-1234",
      bridge_url: "http://127.0.0.1:8081",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
      expires_in_sec: 60,
    });

    const renderBridge = () => {
      cursor = 0;
      const tree = BrowserBridgeModal({
        open: true,
        initialTab: "extension",
        onClose: () => onCloseSpy(),
        onSynced: () => onSyncedSpy(),
      });
      flushEffects();
      return tree;
    };

    const tree0 = renderBridge();
    await Promise.resolve();
    const pairBtn = collectElements(tree0).find(
      (el) => el.type === "button" && elementText(el).includes("freekit.bridge.generate"),
    );
    expect(pairBtn).toBeDefined();
    await (pairBtn?.props.onClick as () => Promise<void>)();
    renderBridge();

    // Simulate UnifiedKeysPage re-rendering every 1000ms with fresh inline arrows.
    for (let sec = 0; sec < 4; sec += 1) {
      await vi.advanceTimersByTimeAsync(1000);
      renderBridge();
    }

    const challengeCalls = statusSpy.mock.calls.filter((args) => args[1] === "chg-1");
    expect(challengeCalls.length).toBeGreaterThanOrEqual(2);
    expect(onSyncedSpy).toHaveBeenCalledTimes(1);
    expect(onCloseSpy).toHaveBeenCalledTimes(1);
  });
});
