import { afterEach, describe, expect, it, vi } from "vitest";
import type { ProviderSummary } from "../../../types/hub";
import {
  OVERVIEW_PROVIDER_ORDER_KEY,
  computeGridSlotOffsets,
  computeGridTargetIndex,
  deriveHubAttentionItems,
  isProviderLive,
  persistOverviewProviderOrder,
  readOverviewProviderOrder,
  type GridCardRect,
} from "../overviewHelpers";
import { moveGroupOrder, normalizeGroupOrder } from "../../../lib/sidebarGroups";
import { computePopoverRect } from "../../../components/SearchableSelect";
import { toggleScopeList, validateKeyScopesDraft } from "../KeyScopesModal";
import {
  buildPlaygroundModelOptions,
  resolvePlaygroundModelForProvider,
} from "../PlaygroundPage";
import {
  emptyChatGPTScopeDraft,
  emptyClaudeScopeDraft,
  emptyCmdCodeScopeDraft,
  emptyCodeBuddyScopeDraft,
} from "../../../lib/scopes";

function makeProvider(overrides: Partial<ProviderSummary>): ProviderSummary {
  return {
    id: "claude",
    name: "Claude",
    enabled: true,
    status: "ok",
    models_count: 10,
    max_body_bytes: 20 * 1024 * 1024,
    has_mirror: false,
    ...overrides,
  };
}

describe("deriveHubAttentionItems", () => {
  it("prioritizes enabled error providers before degraded and ignores disabled providers", () => {
    const providers: ProviderSummary[] = [
      makeProvider({ id: "nvidia-nim", name: "NVIDIA NIM", enabled: false, status: "disabled" }),
      makeProvider({ id: "cloudflare", name: "Cloudflare", enabled: false, status: "error" }),
      makeProvider({ id: "gemini", name: "Gemini", enabled: true, status: "degraded" }),
      makeProvider({ id: "claude", name: "Claude", enabled: true, status: "error" }),
      makeProvider({
        id: "cmdcode",
        name: "Command Code",
        enabled: true,
        status: "ok",
        summary: { quotas_exceeded: 2 },
      }),
      makeProvider({ id: "openrouter", name: "OpenRouter", enabled: true, status: "ok" }),
    ];

    const items = deriveHubAttentionItems(providers);
    expect(items.map((item) => item.providerId)).toEqual(["claude", "gemini", "cmdcode"]);
    expect(items[0]?.severity).toBe("bad");
    expect(items[1]?.severity).toBe("warn");
    expect(items[2]?.severity).toBe("warn");
    expect(items[2]?.reasonKey).toBe("quotas_exceeded");
    expect(items[2]?.count).toBe(2);
    expect(items[2]?.target).toEqual({ section: "cmdcode", tab: "accounts" });
  });

  it("returns empty list when all enabled providers are healthy with no operational warnings", () => {
    const providers: ProviderSummary[] = [
      makeProvider({ id: "opencode", name: "OpenCode2API", enabled: true, status: "ok" }),
      makeProvider({ id: "nvidia-nim", name: "NVIDIA NIM", enabled: false, status: "disabled" }),
    ];
    expect(deriveHubAttentionItems(providers)).toEqual([]);
  });

  it("maps freekit providers to free/keys with provider query and claude/gemini appropriately", () => {
    const items = deriveHubAttentionItems([
      makeProvider({ id: "openrouter", name: "OpenRouter", enabled: true, status: "degraded" }),
      makeProvider({ id: "opencode", name: "OpenCode2API", enabled: true, status: "error" }),
    ]);
    expect(items[0]?.target).toEqual({ section: "opencode", tab: "diagnostics" });
    expect(items[1]?.target).toEqual({
      section: "free",
      tab: "keys",
      query: { provider: "openrouter" },
    });
  });
});

describe("computePopoverRect", () => {
  it("expands wide model dropdown up to 400px while clamping inside viewport edges", () => {
    const rect = computePopoverRect(
      { left: 20, right: 280, top: 180, bottom: 212, width: 260, height: 32 },
      { viewportWidth: 1280, viewportHeight: 650, preferredWidth: 400, maxMenuHeight: 320 },
    );
    expect(rect.width).toBe(400);
    expect(rect.left).toBe(20);
    expect(rect.openAbove).toBe(false);
    expect(rect.top).toBe(216);

    // Near right edge: clamps left so menu does not overflow viewport
    const clampedRight = computePopoverRect(
      { left: 1000, right: 1260, top: 180, bottom: 212, width: 260, height: 32 },
      { viewportWidth: 1280, viewportHeight: 650, preferredWidth: 400, maxMenuHeight: 320 },
    );
    expect(clampedRight.width).toBe(400);
    expect(clampedRight.left + clampedRight.width).toBeLessThanOrEqual(1268);

    // Near bottom edge: flips above trigger
    const flippedUp = computePopoverRect(
      { left: 20, right: 280, top: 560, bottom: 592, width: 260, height: 32 },
      { viewportWidth: 1280, viewportHeight: 650, preferredWidth: 400, maxMenuHeight: 320 },
    );
    expect(flippedUp.openAbove).toBe(true);
  });
});

describe("isProviderLive", () => {
  it("treats disabled providers as inactive even with mirror or accounts", () => {
    expect(
      isProviderLive(
        makeProvider({
          id: "claude",
          enabled: false,
          status: "disabled",
          mirror_enabled: true,
          summary: { accounts_active: 3 },
        }),
      ),
    ).toBe(false);
    expect(
      isProviderLive(makeProvider({ id: "opencode", enabled: true, status: "disabled" })),
    ).toBe(false);
  });

  it("treats healthy providers and degraded providers with live capacity or mirrors as live", () => {
    expect(
      isProviderLive(
        makeProvider({
          id: "opencode",
          enabled: true,
          status: "ok",
          summary: { keys_count: 0, proxies_healthy: 0, anonymous: false },
        }),
      ),
    ).toBe(true);
    expect(
      isProviderLive(
        makeProvider({
          id: "claude",
          enabled: true,
          status: "degraded",
          mirror_enabled: true,
          summary: { accounts_active: 0 },
        }),
      ),
    ).toBe(true);
    expect(
      isProviderLive(
        makeProvider({
          id: "opencode",
          enabled: true,
          status: "degraded",
          summary: { anonymous: true, keys_count: 0, proxies_healthy: 0 },
        }),
      ),
    ).toBe(true);
    expect(
      isProviderLive(
        makeProvider({
          id: "gemini",
          enabled: true,
          status: "degraded",
          summary: { accounts_healthy: 0, proxies_healthy: 2 },
        }),
      ),
    ).toBe(true);
  });

  it("treats enabled providers with zero live capacity as subdued", () => {
    expect(
      isProviderLive(
        makeProvider({
          id: "openrouter",
          enabled: true,
          status: "degraded",
          summary: { keys_active: 0, keys_total: 4 },
        }),
      ),
    ).toBe(false);
    expect(
      isProviderLive(
        makeProvider({
          id: "chatgpt",
          enabled: true,
          status: "error",
          summary: { accounts_active: 0, mirror_enabled: false },
        }),
      ),
    ).toBe(false);
  });
});

describe("2D provider card drag reordering & storage", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const gridRects: GridCardRect[] = [
    { id: "opencode", left: 0, top: 0, width: 200, height: 150 },
    { id: "claude", left: 208, top: 0, width: 200, height: 150 },
    { id: "cmdcode", left: 416, top: 0, width: 200, height: 150 },
    { id: "gemini", left: 624, top: 0, width: 200, height: 150 },
    { id: "codebuddy", left: 0, top: 158, width: 200, height: 150 },
    { id: "chatgpt", left: 208, top: 158, width: 200, height: 150 },
    { id: "openrouter", left: 416, top: 158, width: 200, height: 150 },
    { id: "cloudflare", left: 624, top: 158, width: 200, height: 150 },
    { id: "nvidia-nim", left: 0, top: 316, width: 200, height: 150 },
  ];

  it("hit-tests cursor inside 2D grid cells and clamps outside empty quadrants", () => {
    expect(computeGridTargetIndex(gridRects, 300, 220)).toBe(5);
    expect(computeGridTargetIndex(gridRects, 100, 390)).toBe(8);
    // Gutter between opencode (0..200) and claude (208..408) closer to claude
    expect(computeGridTargetIndex(gridRects, 206, 75)).toBe(1);
    // Empty space below row 2 col 3 snaps to nearest card (cloudflare at index 7)
    expect(computeGridTargetIndex(gridRects, 720, 380)).toBe(7);
  });

  it("computes 2D translation offsets across row boundaries", () => {
    const layout = computeGridSlotOffsets(gridRects, 0, 5);
    expect(layout.order).toEqual([1, 2, 3, 4, 5, 0, 6, 7, 8]);
    // Card 1 (claude) moves left to slot 0
    expect(layout.offsets[1]).toEqual({ dx: -208, dy: 0 });
    // Card 4 (codebuddy, row 2 col 0) wraps up-right to row 1 col 3 (slot 3)
    expect(layout.offsets[4]).toEqual({ dx: 624, dy: -158 });
    // Cards after target stay stationary
    expect(layout.offsets[6]).toEqual({ dx: 0, dy: 0 });
    expect(layout.offsets[8]).toEqual({ dx: 0, dy: 0 });
  });

  it("persists and normalizes 9-provider order in localStorage", () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => {
        store.set(k, v);
      },
    });
    const allIds = gridRects.map((r) => r.id);
    const reordered = moveGroupOrder([], allIds, "nvidia-nim", "opencode");
    expect(reordered[0]).toBe("nvidia-nim");
    persistOverviewProviderOrder(reordered);
    expect(store.get(OVERVIEW_PROVIDER_ORDER_KEY)).toBe(JSON.stringify(reordered));
    expect(normalizeGroupOrder(readOverviewProviderOrder(), allIds)).toEqual(reordered);
  });
});

describe("KeyScopesModal helpers", () => {
  it("toggles wildcard and specific provider scopes cleanly", () => {
    expect(toggleScopeList(["*"], "claude")).toEqual(["claude"]);
    expect(toggleScopeList(["claude"], "chatgpt")).toEqual(["claude", "chatgpt"]);
    expect(toggleScopeList(["claude"], "claude")).toEqual(["*"]);
    expect(toggleScopeList(["claude", "chatgpt"], "*")).toEqual(["*"]);
  });

  it("validates account/plan selections and targets the failing provider", () => {
    const base = {
      scopes: ["*"],
      claude: emptyClaudeScopeDraft(),
      cmdcode: emptyCmdCodeScopeDraft(),
      codebuddy: emptyCodeBuddyScopeDraft(),
      chatgpt: emptyChatGPTScopeDraft(),
    };
    const available = new Set(["claude", "cmdcode", "codebuddy", "chatgpt"]);
    expect(validateKeyScopesDraft(base, available)).toBeNull();

    expect(
      validateKeyScopesDraft(
        {
          ...base,
          chatgpt: { mode: "accounts", accounts: [], plans: [] },
        },
        available,
      ),
    ).toEqual({
      provider: "chatgpt",
      messageKey: "hub.keys.chatgptScopeAccountsRequired",
    });
  });
});

describe("resolvePlaygroundModelForProvider", () => {
  it("switches to the selected provider's first model when current model belongs to another provider", () => {
    const models = [
      { id: "gpt-4o", name: "GPT-4o", owned_by: "openai", provider: "chatgpt", providers: ["chatgpt"] },
      { id: "gpt-6.2-astra", name: "GPT-6.2-Astra", owned_by: "codebuddy", provider: "codebuddy", providers: ["codebuddy"] },
      { id: "gemini-4-hydrogen", name: "Gemini-4-Hydrogen", owned_by: "codebuddy", provider: "codebuddy", providers: ["codebuddy"] },
    ];
    expect(resolvePlaygroundModelForProvider(models, "codebuddy", "gpt-4o")).toBe("gpt-6.2-astra");
    expect(resolvePlaygroundModelForProvider(models, "codebuddy", "gemini-4-hydrogen")).toBe("gemini-4-hydrogen");
    expect(resolvePlaygroundModelForProvider(models, "claude", "gpt-4o")).toBe("");
    expect(resolvePlaygroundModelForProvider(models, "auto", "gpt-4o")).toBe("gpt-4o");
  });

  it("hides cross-provider tags when a specific provider is selected and never leaks stale models from other providers", () => {
    const models = [
      { id: "opencode-big-pickle", name: "Big Pickle", owned_by: "opencode", provider: "opencode", providers: ["opencode"] },
      { id: "gemini-3.8-flash", name: "Gemini 3.8 Flash", owned_by: "google", provider: "gemini", providers: ["gemini", "codebuddy"] },
      { id: "deepseek-v4.1-flash", name: "DeepSeek V4.1 Flash", owned_by: "codebuddy", provider: "codebuddy", providers: ["codebuddy"] },
    ];
    // Specific provider selected while stale opencode model was previously active:
    const cbOpts = buildPlaygroundModelOptions(models, "codebuddy", "opencode-big-pickle");
    expect(cbOpts.map((o) => o.value)).toEqual(["gemini-3.8-flash", "deepseek-v4.1-flash"]);
    expect(cbOpts.every((o) => o.group === "codebuddy")).toBe(true);
    expect(cbOpts.every((o) => o.meta === undefined)).toBe(true);

    // Auto mode keeps multi-provider badges:
    const autoOpts = buildPlaygroundModelOptions(models, "auto", "opencode-big-pickle");
    const shared = autoOpts.find((o) => o.value === "gemini-3.8-flash");
    expect(shared?.group).toBe("gemini");
    expect(shared?.meta).toBe("gemini+codebuddy");
  });
});
