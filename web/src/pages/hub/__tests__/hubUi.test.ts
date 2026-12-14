import { describe, expect, it } from "vitest";
import type { ProviderSummary } from "../../../types/hub";
import { deriveHubAttentionItems } from "../overviewHelpers";
import { computePopoverRect } from "../../../components/SearchableSelect";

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
