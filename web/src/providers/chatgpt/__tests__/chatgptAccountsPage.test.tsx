import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SecurityPolicyContext } from "../../../lib/securityPolicy";
import { ChatGPTAccountsPage } from "../pages/AccountsPage";
import type { ChatGPTAccount, ChatGPTMemoryResponse } from "../types";

let useMockHooks = false;
const stateSlots: unknown[] = [];
const refSlots = new Map<number, { current: unknown }>();
const pendingEffects: Array<() => void> = [];
let cursor = 0;

function hookRef<T>(initial: T): { current: T } {
  const slot = cursor++;
  if (!refSlots.has(slot)) {
    refSlots.set(slot, { current: initial });
  }
  return refSlots.get(slot) as { current: T };
}

function hookState(initial: unknown) {
  const slot = cursor++;
  if (!(slot in stateSlots)) {
    stateSlots[slot] = typeof initial === "function" ? (initial as () => unknown)() : initial;
  }
  return [
    stateSlots[slot],
    (next: unknown) => {
      stateSlots[slot] =
        typeof next === "function" ? (next as (prev: unknown) => unknown)(stateSlots[slot]) : next;
    },
  ] as const;
}

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => (useMockHooks ? hookState(initial) : original.useState(initial)),
    useRef: <T,>(initial: T) => (useMockHooks ? hookRef(initial) : original.useRef(initial)),
    useMemo: (compute: () => unknown, deps: React.DependencyList) =>
      useMockHooks ? compute() : original.useMemo(compute, deps),
    useCallback: <T extends (...args: never[]) => unknown>(
      callback: T,
      deps: React.DependencyList,
    ) => (useMockHooks ? callback : original.useCallback(callback, deps)),
    useEffect: (effect: React.EffectCallback, deps?: React.DependencyList) =>
      useMockHooks ? void pendingEffects.push(() => void effect()) : original.useEffect(effect, deps),
    useContext: <T,>(ctx: React.Context<T>) => {
      if (useMockHooks && (ctx as unknown) === (SecurityPolicyContext as unknown)) {
        return {
          requireReauthForReveal: true,
          setRequireReauthForReveal: () => {},
        } as unknown as T;
      }
      return original.useContext(ctx);
    },
  };
});

const pushToast = vi.fn();
vi.mock("../../../i18n", () => ({
  useI18n: () => ({ locale: "en", lang: "en", t: (key: string) => key }),
}));
vi.mock("../../../components/Toast", () => ({
  useToast: () => ({ pushToast }),
}));

function collectElements(node: React.ReactNode): React.ReactElement<Record<string, unknown>>[] {
  if (Array.isArray(node)) return node.flatMap(collectElements);
  if (!React.isValidElement<Record<string, unknown>>(node)) return [];
  return [
    node,
    ...Object.values(node.props).flatMap((value) =>
      React.isValidElement(value) || Array.isArray(value) ? collectElements(value) : [],
    ),
  ];
}

function makeAccount(id: string, email: string): ChatGPTAccount {
  return {
    id,
    email,
    name: id,
    plan: "plus",
    status: "active",
    enabled: true,
    token_masked: "eyJ***",
    has_refresh_token: true,
    total_requests: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    fail_count: 0,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function renderPage() {
  cursor = 0;
  pendingEffects.length = 0;
  return ChatGPTAccountsPage();
}

function findButtonByLabel(tree: React.ReactNode, label: string) {
  return collectElements(tree).find(
    (el) =>
      el.type === "button" &&
      (el.props["children"] === label ||
        collectElements(el.props["children"] as React.ReactNode).some(
          (child) => child.props["children"] === label,
        )),
  );
}

afterEach(() => {
  useMockHooks = false;
  stateSlots.length = 0;
  refSlots.clear();
  pendingEffects.length = 0;
  cursor = 0;
  pushToast.mockClear();
  vi.unstubAllGlobals();
});

describe("ChatGPTAccountsPage concurrency guards", () => {
  it("queues a trailing reload when a mutation finishes while an earlier load is in flight", async () => {
    useMockHooks = true;
    const acct = makeAccount("cg-1", "a@example.com");
    const cooledAcct: ChatGPTAccount = { ...acct, cooldown_active: true, cooldown_until: "2099-01-01T00:00:00Z" };
    const secondLoad = deferred<Response>();
    let listCalls = 0;

    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/providers/chatgpt/accounts") {
        listCalls += 1;
        if (listCalls === 1) return jsonResponse({ accounts: [cooledAcct], stats: {} });
        if (listCalls === 2) return secondLoad.promise;
        return jsonResponse({ accounts: [acct], stats: {} });
      }
      if (url === "/api/providers/chatgpt/sources") return jsonResponse({ sources: [] });
      if (url === "/api/hub/pool/proxies") return jsonResponse({ proxies: [] });
      if (url === "/api/providers/chatgpt/accounts/cg-1/cooldown/clear") {
        return jsonResponse({ ok: true, account: acct });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    const visListeners: Array<() => void> = [];
    vi.stubGlobal("document", {
      visibilityState: "visible",
      addEventListener: (_evt: string, fn: () => void) => visListeners.push(fn),
      removeEventListener: () => {},
    });
    vi.stubGlobal("fetch", fetchMock);

    renderPage();
    pendingEffects.slice().forEach((fn) => fn());
    await vi.waitFor(() => {
      expect(findButtonByLabel(renderPage(), "chatgpt.accounts.clearCooldown")).toBeDefined();
    });
    expect(listCalls).toBe(1);

    // Start an overlapping pre-mutation reload via visibilitychange.
    visListeners[0]?.();
    await vi.waitFor(() => expect(listCalls).toBe(2));

    // Mutation finishes while load #2 is still in flight; its finally load() must queue load #3.
    const clearBtn = findButtonByLabel(renderPage(), "chatgpt.accounts.clearCooldown");
    expect(typeof clearBtn?.props["onClick"]).toBe("function");
    (clearBtn?.props["onClick"] as () => void)();
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("chatgpt.accounts.clearCooldownDone", "ok"));

    // Resolve load #2 -> queued trailing load #3 must run.
    secondLoad.resolve(jsonResponse({ accounts: [cooledAcct], stats: {} }));
    await vi.waitFor(() => expect(listCalls).toBe(3));
  });

  it("ignores stale PUT /memory responses after switching selected account", async () => {
    useMockHooks = true;
    const acctA = makeAccount("cg-a", "a@example.com");
    const acctB = makeAccount("cg-b", "b@example.com");
    const putMemory = deferred<Response>();
    const memA: ChatGPTMemoryResponse = { memory_enabled: true, memory_opted_out: false, account: acctA };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url === "/api/providers/chatgpt/accounts") return jsonResponse({ accounts: [acctA, acctB], stats: {} });
      if (url === "/api/providers/chatgpt/sources") return jsonResponse({ sources: [] });
      if (url === "/api/hub/pool/proxies") return jsonResponse({ proxies: [] });
      if (url === "/api/providers/chatgpt/accounts/cg-a/memory" && method === "GET") return jsonResponse(memA);
      if (url === "/api/providers/chatgpt/accounts/cg-a/memory" && method === "PUT") return putMemory.promise;
      return jsonResponse({});
    });
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("document", {
      visibilityState: "visible",
      addEventListener: () => {},
      removeEventListener: () => {},
    });
    vi.stubGlobal("fetch", fetchMock);

    renderPage();
    pendingEffects.slice().forEach((fn) => fn());
    await vi.waitFor(() => {
      expect(findButtonByLabel(renderPage(), "chatgpt.accounts.memoryCheckBtn")).toBeDefined();
    });

    // Query memory on account A.
    const queryBtn = findButtonByLabel(renderPage(), "chatgpt.accounts.memoryCheckBtn");
    (queryBtn?.props["onClick"] as () => void)();
    await vi.waitFor(() => {
      expect(findButtonByLabel(renderPage(), "chatgpt.accounts.memoryDisable")).toBeDefined();
    });

    // Start PUT /memory on account A.
    const disableBtn = findButtonByLabel(renderPage(), "chatgpt.accounts.memoryDisable");
    (disableBtn?.props["onClick"] as () => void)();
    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/providers/chatgpt/accounts/cg-a/memory",
        expect.objectContaining({ method: "PUT" }),
      );
    });

    // Switch selection to account B and run selection effect (bumps memoryRequestSeq & resets memoryState).
    const rowB = collectElements(renderPage()).find(
      (el) => el.type === "tr" && collectElements(el.props["children"] as React.ReactNode).some((c) => c.props["children"] === "b@example.com"),
    );
    expect(typeof rowB?.props["onClick"]).toBe("function");
    (rowB?.props["onClick"] as () => void)();
    renderPage();
    pendingEffects.slice().forEach((fn) => fn());
    expect(findButtonByLabel(renderPage(), "chatgpt.accounts.memoryDisable")).toBeUndefined();
    expect(findButtonByLabel(renderPage(), "chatgpt.accounts.memoryEnable")).toBeUndefined();

    // Now account A's PUT /memory resolves; account B must stay unqueried (no stale overwrite).
    putMemory.resolve(jsonResponse({ memory_enabled: false, memory_opted_out: false, account: acctA }));
    await new Promise((res) => setTimeout(res, 50));

    const treeAfter = renderPage();
    expect(findButtonByLabel(treeAfter, "chatgpt.accounts.memoryEnable")).toBeUndefined();
    expect(findButtonByLabel(treeAfter, "chatgpt.accounts.memoryDisable")).toBeUndefined();
  });
});
