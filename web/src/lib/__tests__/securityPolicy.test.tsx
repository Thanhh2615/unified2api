import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setUnauthorizedHandler, updateRevealPolicy } from "../api";
import {
  isReauthRequiredError,
  SecurityPolicyContext,
  SecurityPolicyProvider,
  useSecurityPolicy,
  type SecurityPolicyContextValue,
} from "../securityPolicy";
import { HubApiKeysPage } from "../../pages/hub/ApiKeysPage";
import { HubSettingsPage } from "../../pages/hub/SettingsPage";
import { ChatGPTAccountsPage } from "../../providers/chatgpt/pages/AccountsPage";
import { CodeBuddyAccountsPage } from "../../providers/codebuddy/pages/AccountsPage";
import { DataTable, type ColumnDef } from "../../components/DataTable";
import { PromptModal } from "../../components/ConfirmModal";
import type { APIKeyView, SessionInfo } from "../../types/hub";

let useMockHooks = false;
const stateSlots: unknown[] = [];
const refSlots = new Map<number, { current: unknown }>();
const pendingEffects: Array<() => void> = [];
let cursor = 0;
let mockPolicyState: SecurityPolicyContextValue = {
  requireReauthForReveal: true,
  setRequireReauthForReveal: () => {},
};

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
        return mockPolicyState as unknown as T;
      }
      return original.useContext(ctx);
    },
  };
});

const pushToast = vi.fn();
vi.mock("../../i18n", () => ({
  useI18n: () => ({ locale: "en", lang: "en", t: (key: string) => key }),
}));
vi.mock("../../components/Toast", () => ({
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

function renderApiKeysPage() {
  cursor = 0;
  pendingEffects.length = 0;
  return HubApiKeysPage();
}

function findPasswordPrompt(tree: React.ReactNode) {
  return collectElements(tree).find(
    (element) => element.type === PromptModal && element.props["inputType"] === "password",
  );
}

const sampleKeyRow: APIKeyView = {
  id: "key-1",
  name: "Personal",
  masked_key: "sk-***",
  scopes: ["*"],
  enabled: true,
  usage: { requests: 0, by_provider: {} },
};

function clickApiKeyCopyButton() {
  const table = collectElements(renderApiKeysPage()).find((element) => element.type === DataTable);
  const columns = table?.props["columns"] as ColumnDef<APIKeyView>[];
  const actions = columns.find((column) => column.key === "actions")?.render(sampleKeyRow, 0);
  const button = collectElements(actions).find(
    (element) => element.props["title"] === "hub.keys.copyRowTitle",
  );
  if (typeof button?.props["onClick"] !== "function") {
    throw new Error("Copy action button not found");
  }
  (button.props["onClick"] as () => void)();
}

function PolicyProbe() {
  const { requireReauthForReveal } = useSecurityPolicy();
  return <span data-policy={String(requireReauthForReveal)}>{String(requireReauthForReveal)}</span>;
}

afterEach(() => {
  useMockHooks = false;
  stateSlots.length = 0;
  refSlots.clear();
  pendingEffects.length = 0;
  cursor = 0;
  pushToast.mockClear();
  setUnauthorizedHandler(null);
  vi.unstubAllGlobals();
});

describe("SecurityPolicyProvider & helpers", () => {
  it("defaults fail-closed to requireReauthForReveal=true outside any provider", () => {
    const html = renderToStaticMarkup(<PolicyProbe />);
    expect(html).toContain('data-policy="true"');
  });

  it("propagates provider values (false and true) to consumers", () => {
    const offHtml = renderToStaticMarkup(
      <SecurityPolicyProvider requireReauthForReveal={false} setRequireReauthForReveal={() => {}}>
        <PolicyProbe />
      </SecurityPolicyProvider>,
    );
    expect(offHtml).toContain('data-policy="false"');

    const onHtml = renderToStaticMarkup(
      <SecurityPolicyProvider requireReauthForReveal={true} setRequireReauthForReveal={() => {}}>
        <PolicyProbe />
      </SecurityPolicyProvider>,
    );
    expect(onHtml).toContain('data-policy="true"');
  });

  it("identifies 400 and 403 ApiErrors as reauth-required errors only", () => {
    expect(isReauthRequiredError(new ApiError(400, "bad_request", "Password required"))).toBe(true);
    expect(isReauthRequiredError(new ApiError(403, "invalid_credentials", "Wrong password"))).toBe(true);
    expect(isReauthRequiredError(new ApiError(429, "rate_limited", "Too many attempts"))).toBe(false);
    expect(isReauthRequiredError(new ApiError(500, "internal", "Server error"))).toBe(false);
    expect(isReauthRequiredError(new Error("network"))).toBe(false);
  });

  it("updateRevealPolicy calls PUT /api/hub/auth/reveal-policy and 403 does not trigger auto-logout", async () => {
    const unauthorized = vi.fn();
    setUnauthorizedHandler(unauthorized);
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ require_reauth_for_reveal: false }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ error: { code: "invalid_credentials", message: "Admin password is incorrect." } }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const res = await updateRevealPolicy({
      password: "correct-password",
      require_reauth_for_reveal: false,
    });
    expect(res).toEqual({ require_reauth_for_reveal: false });
    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "/api/hub/auth/reveal-policy",
      expect.objectContaining({
        method: "PUT",
        body: JSON.stringify({
          password: "correct-password",
          require_reauth_for_reveal: false,
        }),
      }),
    );

    await expect(
      updateRevealPolicy({ password: "wrong", require_reauth_for_reveal: true }),
    ).rejects.toMatchObject({ status: 403, code: "invalid_credentials" });
    expect(unauthorized).not.toHaveBeenCalled();
  });
});

describe("HubApiKeysPage reveal policy integration", () => {
  it("skips password modal and copies directly with empty password when requireReauthForReveal is false", async () => {
    useMockHooks = true;
    const setRequireReauthForReveal = vi.fn();
    mockPolicyState = { requireReauthForReveal: false, setRequireReauthForReveal };

    const writeText = vi.fn(async () => {});
    const fetchMock = vi.fn(async () =>
      new Response(JSON.stringify({ id: "key-1", raw_key: "sk-bypass-secret" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    vi.stubGlobal("fetch", fetchMock);

    clickApiKeyCopyButton();
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("hub.keys.copiedKey", "ok"));

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/hub/api-keys/key-1/reveal",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ password: "" }),
      }),
    );
    expect(writeText).toHaveBeenCalledWith("sk-bypass-secret");
    expect(setRequireReauthForReveal).not.toHaveBeenCalled();
    expect(findPasswordPrompt(renderApiKeysPage())?.props["open"]).toBe(false);
  });

  it("syncs policy back to true and opens password modal on stale-tab 403 rejection", async () => {
    useMockHooks = true;
    const setRequireReauthForReveal = vi.fn((next: boolean) => {
      mockPolicyState = { ...mockPolicyState, requireReauthForReveal: next };
    });
    mockPolicyState = { requireReauthForReveal: false, setRequireReauthForReveal };

    const writeText = vi.fn(async () => {});
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ error: { code: "password_required", message: "Admin password is required." } }),
          { status: 400, headers: { "Content-Type": "application/json" } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ id: "key-1", raw_key: "sk-fallback-ok" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    vi.stubGlobal("fetch", fetchMock);

    clickApiKeyCopyButton();
    await vi.waitFor(() =>
      expect(pushToast).toHaveBeenCalledWith("Admin password is required.", "bad"),
    );

    expect(setRequireReauthForReveal).toHaveBeenCalledWith(true);
    expect(writeText).not.toHaveBeenCalled();

    const prompt = findPasswordPrompt(renderApiKeysPage());
    expect(prompt?.props["open"]).toBe(true);

    // User now enters their admin password in the fallback modal
    (prompt?.props["onSubmit"] as (pw: string) => void)("admin-pw");
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("hub.keys.copiedKey", "ok"));
    expect(writeText).toHaveBeenCalledWith("sk-fallback-ok");
    expect(findPasswordPrompt(renderApiKeysPage())?.props["open"]).toBe(false);
  });
});

describe("Provider reveal bypass without !password.trim() blocker", () => {
  it("ChatGPTAccountsPage reveals directly with empty password when policy is disabled and falls back on 403", async () => {
    useMockHooks = true;
    const setRequireReauthForReveal = vi.fn((next: boolean) => {
      mockPolicyState = { ...mockPolicyState, requireReauthForReveal: next };
    });
    mockPolicyState = { requireReauthForReveal: false, setRequireReauthForReveal };

    let revealCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/providers/chatgpt/accounts") {
        return new Response(
          JSON.stringify({
            accounts: [
              {
                id: "cg-1",
                name: "CG User",
                email: "cg@example.com",
                plan: "plus",
                status: "active",
                enabled: true,
                token_masked: "eyJ***",
                total_requests: 0,
                prompt_tokens: 0,
                completion_tokens: 0,
                has_refresh_token: true,
              },
            ],
            stats: {},
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url === "/api/providers/chatgpt/sources") {
        return new Response(JSON.stringify({ sources: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/hub/pool/proxies") {
        return new Response(JSON.stringify({ proxies: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/providers/chatgpt/accounts/cg-1/reveal") {
        revealCalls += 1;
        if (revealCalls === 1) {
          return new Response(
            JSON.stringify({ access_token: "at-bypass-1", refresh_token: "rt-bypass-1" }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(
          JSON.stringify({ error: { code: "invalid_credentials", message: "Admin password is required." } }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("fetch", fetchMock);

    const renderChatGPT = () => {
      cursor = 0;
      pendingEffects.length = 0;
      return ChatGPTAccountsPage();
    };

    renderChatGPT();
    pendingEffects.slice().forEach((fn) => fn());
    await vi.waitFor(() => {
      const tree = renderChatGPT();
      expect(collectElements(tree).some((el) => el.props["children"] === "chatgpt.accounts.revealSecret")).toBe(true);
    });

    const findRevealBtn = (tree: React.ReactNode) =>
      collectElements(tree).find(
        (el) =>
          el.type === "button" &&
          collectElements(el.props["children"] as React.ReactNode).some(
            (child) => child.props["children"] === "chatgpt.accounts.revealSecret",
          ),
      );

    // 1. Direct bypass succeeds with empty password
    const revealBtn = findRevealBtn(renderChatGPT());
    expect(typeof revealBtn?.props["onClick"]).toBe("function");
    (revealBtn?.props["onClick"] as () => void)();

    await vi.waitFor(() => {
      const tree = renderChatGPT();
      expect(collectElements(tree).some((el) => el.props["children"] === "at-bypass-1")).toBe(true);
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/providers/chatgpt/accounts/cg-1/reveal",
      expect.objectContaining({ method: "POST", body: JSON.stringify({ password: "" }) }),
    );
    expect(findPasswordPrompt(renderChatGPT())?.props["open"]).toBe(false);

    // 2. Stale-tab 403 flips policy back to true and opens password modal
    (findRevealBtn(renderChatGPT())?.props["onClick"] as () => void)();
    await vi.waitFor(() =>
      expect(pushToast).toHaveBeenCalledWith("Admin password is required.", "bad"),
    );
    expect(setRequireReauthForReveal).toHaveBeenCalledWith(true);
    expect(findPasswordPrompt(renderChatGPT())?.props["open"]).toBe(true);
  });

  it("CodeBuddyAccountsPage reveals directly with empty password when policy is disabled", async () => {
    useMockHooks = true;
    const setRequireReauthForReveal = vi.fn();
    mockPolicyState = { requireReauthForReveal: false, setRequireReauthForReveal };

    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/providers/codebuddy/accounts") {
        return new Response(
          JSON.stringify({
            accounts: [
              {
                id: "cb-1",
                name: "CB User",
                email: "cb@example.com",
                region: "intl",
                auth_kind: "oauth",
                status: "active",
                enabled: true,
                credential_masked: "cb-***",
                total_requests: 0,
                prompt_tokens: 0,
                completion_tokens: 0,
                has_refresh_token: true,
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url === "/api/hub/pool/proxies") {
        return new Response(JSON.stringify({ proxies: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/providers/codebuddy/accounts/cb-1/reveal") {
        return new Response(JSON.stringify({ api_key: "cb-bypass-secret" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("fetch", fetchMock);

    const renderCodeBuddy = () => {
      cursor = 0;
      pendingEffects.length = 0;
      return CodeBuddyAccountsPage();
    };

    renderCodeBuddy();
    pendingEffects.slice().forEach((fn) => fn());
    await vi.waitFor(() => {
      const tree = renderCodeBuddy();
      expect(collectElements(tree).some((el) => el.props["children"] === "codebuddy.accounts.revealSecret")).toBe(true);
    });

    const revealBtn = collectElements(renderCodeBuddy()).find(
      (el) =>
        el.type === "button" &&
        collectElements(el.props["children"] as React.ReactNode).some(
          (child) => child.props["children"] === "codebuddy.accounts.revealSecret",
        ),
    );
    expect(typeof revealBtn?.props["onClick"]).toBe("function");
    (revealBtn?.props["onClick"] as () => void)();

    await vi.waitFor(() => {
      const tree = renderCodeBuddy();
      expect(collectElements(tree).some((el) => el.props["children"] === "cb-bypass-secret")).toBe(true);
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/providers/codebuddy/accounts/cb-1/reveal",
      expect.objectContaining({ method: "POST", body: JSON.stringify({ password: "" }) }),
    );
    expect(findPasswordPrompt(renderCodeBuddy())?.props["open"]).toBe(false);
    expect(setRequireReauthForReveal).not.toHaveBeenCalled();
  });
});

describe("HubSettingsPage reveal policy password-gated toggle", () => {
  const baseSession: SessionInfo = {
    authenticated: true,
    username: "admin",
    csrf_token: "csrf-1",
    expires_at: "2026-12-31T00:00:00Z",
    version: "1.0.0",
    require_reauth_for_reveal: true,
    listeners: {
      gateway_listen: ":8080",
      webui_listen: ":8081",
      webui_enabled: true,
    },
  };

  it("requires password modal for both disabling and re-enabling reveal policy, preserving state on 403", async () => {
    useMockHooks = true;
    const setRequireReauthForReveal = vi.fn((next: boolean) => {
      mockPolicyState = { ...mockPolicyState, requireReauthForReveal: next };
    });
    mockPolicyState = { requireReauthForReveal: true, setRequireReauthForReveal };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/hub/auth/reveal-policy" && init?.method === "PUT") {
        const body = JSON.parse(String(init.body ?? "{}")) as {
          password?: string;
          require_reauth_for_reveal?: boolean;
        };
        if (body.password === "wrong-pass") {
          return new Response(
            JSON.stringify({
              error: { code: "invalid_credentials", message: "Admin password is incorrect." },
            }),
            { status: 403, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(
          JSON.stringify({ require_reauth_for_reveal: Boolean(body.require_reauth_for_reveal) }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("fetch", fetchMock);

    const renderSettings = () => {
      cursor = 0;
      pendingEffects.length = 0;
      return HubSettingsPage({
        session: baseSession,
        onAccountUpdated: () => {},
        initialTab: "account",
      });
    };

    const findButtonByText = (tree: React.ReactNode, label: string) =>
      collectElements(tree).find(
        (el) => el.type === "button" && el.props["children"] === label,
      );

    // 1. Initially required: caution hidden, Disable button opens password modal without calling fetch
    const initialTree = renderSettings();
    expect(collectElements(initialTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.statusRequired")).toBe(true);
    expect(collectElements(initialTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.disabledCaution")).toBe(false);

    const disableBtn = findButtonByText(initialTree, "hub.settings.revealPolicy.disableBtn");
    expect(typeof disableBtn?.props["onClick"]).toBe("function");
    (disableBtn?.props["onClick"] as () => void)();

    expect(fetchMock).not.toHaveBeenCalled();
    const disablePrompt = findPasswordPrompt(renderSettings());
    expect(disablePrompt?.props["open"]).toBe(true);
    expect(disablePrompt?.props["title"]).toBe("hub.settings.revealPolicy.disableModalTitle");

    // 2. Wrong password returns 403 -> keeps modal open, does not flip policy
    (disablePrompt?.props["onSubmit"] as (pw: string) => void)("wrong-pass");
    await vi.waitFor(() =>
      expect(pushToast).toHaveBeenCalledWith("Admin password is incorrect.", "bad"),
    );
    expect(setRequireReauthForReveal).not.toHaveBeenCalled();
    expect(findPasswordPrompt(renderSettings())?.props["open"]).toBe(true);

    // 3. Valid password turns policy OFF -> updates context, closes modal, shows caution note
    const retryDisablePrompt = findPasswordPrompt(renderSettings());
    (retryDisablePrompt?.props["onSubmit"] as (pw: string) => void)("admin-pass");
    await vi.waitFor(() =>
      expect(pushToast).toHaveBeenCalledWith("hub.settings.revealPolicy.disabledToast", "ok"),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/hub/auth/reveal-policy",
      expect.objectContaining({
        method: "PUT",
        body: JSON.stringify({ password: "admin-pass", require_reauth_for_reveal: false }),
      }),
    );
    expect(setRequireReauthForReveal).toHaveBeenCalledWith(false);

    const disabledTree = renderSettings();
    expect(findPasswordPrompt(disabledTree)?.props["open"]).toBe(false);
    expect(collectElements(disabledTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.statusDisabled")).toBe(true);
    expect(collectElements(disabledTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.disabledCaution")).toBe(true);

    // 4. Turning policy back ON ALSO requires password modal before calling PUT
    const callsBeforeEnable = fetchMock.mock.calls.length;
    const enableBtn = findButtonByText(disabledTree, "hub.settings.revealPolicy.enableBtn");
    expect(typeof enableBtn?.props["onClick"]).toBe("function");
    (enableBtn?.props["onClick"] as () => void)();

    expect(fetchMock.mock.calls.length).toBe(callsBeforeEnable);
    const enablePrompt = findPasswordPrompt(renderSettings());
    expect(enablePrompt?.props["open"]).toBe(true);
    expect(enablePrompt?.props["title"]).toBe("hub.settings.revealPolicy.enableModalTitle");

    (enablePrompt?.props["onSubmit"] as (pw: string) => void)("admin-pass");
    await vi.waitFor(() =>
      expect(pushToast).toHaveBeenCalledWith("hub.settings.revealPolicy.enabledToast", "ok"),
    );
    expect(fetchMock).toHaveBeenLastCalledWith(
      "/api/hub/auth/reveal-policy",
      expect.objectContaining({
        method: "PUT",
        body: JSON.stringify({ password: "admin-pass", require_reauth_for_reveal: true }),
      }),
    );
    expect(setRequireReauthForReveal).toHaveBeenLastCalledWith(true);

    const reenabledTree = renderSettings();
    expect(findPasswordPrompt(reenabledTree)?.props["open"]).toBe(false);
    expect(collectElements(reenabledTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.statusRequired")).toBe(true);
    expect(collectElements(reenabledTree).some((el) => el.props["children"] === "hub.settings.revealPolicy.disabledCaution")).toBe(false);
  });
});
