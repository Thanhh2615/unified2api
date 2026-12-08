import { describe, expect, it } from "vitest";
import {
  formatBytes,
  formatClaudePlan,
  formatCompact,
  formatDateTime,
  formatDurationMs,
  formatDurationSeconds,
  formatNumber,
  formatPercent,
  formatProxyDisplay,
  formatShortDate,
  formatSurvived,
  formatTimeOnly,
  formatUptime,
  formatVersionBadge,
  parseMarkdownBlocks,
  shortCommit,
  isZeroGoTime,
} from "../format";
import {
  buildProviderScopesPayload,
  extractClaudeScopeDraft,
  matchesKeySearch,
  summarizeClaudeScope,
  validateClaudeScopeDraft,
} from "../scopes";
import { extractPlaygroundResponse, extractPlaygroundSSEDelta } from "../api";
import { buildHash, parseDashboardHash } from "../routing";
import { buildPaginationItems } from "../../components/Pagination";
import { hubVi } from "../../i18n/vi";
import { hubEn } from "../../i18n/en";

describe("format helpers", () => {
  it("formats version badges consistently", () => {
    expect(formatVersionBadge(undefined)).toBe("dev");
    expect(formatVersionBadge("")).toBe("dev");
    expect(formatVersionBadge("  dev  ")).toBe("dev");
    expect(formatVersionBadge("DEV")).toBe("dev");
    expect(formatVersionBadge("1.5.2")).toBe("v1.5.2");
    expect(formatVersionBadge("v1.5.2")).toBe("v1.5.2");
    expect(formatVersionBadge("V1.5.2")).toBe("v1.5.2");
  });

  it("shortens commit SHAs safely", () => {
    expect(shortCommit(undefined)).toBe("");
    expect(shortCommit("")).toBe("");
    expect(shortCommit("389637e2ab2551cb1ce4ace28e44b7dff425a298")).toBe("389637e");
    expect(shortCommit("abc1234", 7)).toBe("abc1234");
    expect(shortCommit("abc1234def", 10)).toBe("abc1234def");
    expect(shortCommit("abc", 7)).toBe("abc");
  });

  it("normalizes percent-encoded masked proxy credentials", () => {
    expect(formatProxyDisplay("http://%2A%2A%2A@127.0.0.1:8080")).toBe("http://***@127.0.0.1:8080");
    expect(formatProxyDisplay("socks5://%2a%2a%2a@proxy.example.com:1080#pool")).toBe(
      "socks5://***@proxy.example.com:1080#pool",
    );
    expect(formatProxyDisplay("direct")).toBe("direct");
  });

  it("detects Go zero times and invalid timestamps", () => {
    expect(isZeroGoTime(undefined)).toBe(true);
    expect(isZeroGoTime(null)).toBe(true);
    expect(isZeroGoTime("")).toBe(true);
    expect(isZeroGoTime(0)).toBe(true);
    expect(isZeroGoTime(-5)).toBe(true);
    expect(isZeroGoTime("0001-01-01T00:00:00Z")).toBe(true);
    expect(isZeroGoTime("0001-01-01T00:00:00+07:00")).toBe(true);
    expect(isZeroGoTime("not-a-date")).toBe(true);
    expect(isZeroGoTime("2026-12-08T10:00:00Z")).toBe(false);
    expect(isZeroGoTime(1733652000)).toBe(false);
  });

  it("formats time-only values and handles zero Go times", () => {
    expect(formatTimeOnly("0001-01-01T00:00:00Z", "en-US")).toBe("—");
    expect(formatTimeOnly(undefined, "en-US")).toBe("—");
    const rendered = formatTimeOnly("2026-12-08T10:15:30Z", "en-US");
    expect(rendered).not.toBe("—");
    expect(rendered).toMatch(/^\d{2}:\d{2}:\d{2}$/);
  });

  it("formats duration seconds with em-dash on non-positive inputs", () => {
    expect(formatDurationSeconds(undefined)).toBe("—");
    expect(formatDurationSeconds(null)).toBe("—");
    expect(formatDurationSeconds(0)).toBe("—");
    expect(formatDurationSeconds(-120)).toBe("—");
    expect(formatDurationSeconds(150)).toBe("0.15 s");
    expect(formatDurationSeconds(1234)).toBe("1.23 s");
  });

  it("formats survived durations across units", () => {
    const labels = { d: "d", h: "h", m: "m", s: "s" };
    const now = Date.parse("2026-12-08T12:00:00Z");
    expect(formatSurvived("0001-01-01T00:00:00Z", labels, now)).toBe("—");
    expect(formatSurvived("2026-12-08T11:59:15Z", labels, now)).toBe("45s");
    expect(formatSurvived("2026-12-08T11:45:00Z", labels, now)).toBe("15m");
    expect(formatSurvived("2026-12-08T09:30:00Z", labels, now)).toBe("2h 30m");
    expect(formatSurvived("2026-12-05T08:00:00Z", labels, now)).toBe("3d 4h");
    expect(formatSurvived("2026-12-08T13:00:00Z", labels, now)).toBe("0s");
  });

  it("preserves existing formatters", () => {
    expect(formatNumber(1234, "en-US")).toBe("1,234");
    expect(formatCompact(1500, "en-US")).toBe("1.5K");
    expect(formatDurationMs(450)).toBe("450 ms");
    expect(formatDurationMs(2500)).toBe("2.50 s");
    expect(formatPercent(0.875)).toBe("87.5%");
    expect(formatBytes(2048)).toBe("2.0 KiB");
    expect(formatDateTime("0001-01-01T00:00:00Z")).toBe("—");
    expect(formatShortDate("0001-01-01T00:00:00Z")).toBe("—");
    expect(formatUptime(3661)).toBe("1h 1m");
  });
});

describe("parseMarkdownBlocks", () => {
  it("parses fenced code blocks, inline code, bold, links, and linebreaks", () => {
    const input = [
      "Hello **world** with `const x = 1`.",
      "Visit [Docs](https://example.com/docs) now.",
      "",
      "```ts",
      "console.log('hi');",
      "```",
    ].join("\n");

    const blocks = parseMarkdownBlocks(input);
    expect(blocks).toHaveLength(2);
    expect(blocks[0]).toEqual({
      type: "paragraph",
      tokens: [
        { type: "text", value: "Hello " },
        { type: "bold", value: "world" },
        { type: "text", value: " with " },
        { type: "code", value: "const x = 1" },
        { type: "text", value: "." },
        { type: "br" },
        { type: "text", value: "Visit " },
        { type: "link", label: "Docs", href: "https://example.com/docs" },
        { type: "text", value: " now." },
      ],
    });
    expect(blocks[1]).toEqual({
      type: "codeblock",
      lang: "ts",
      code: "console.log('hi');",
    });
  });

  it("rejects javascript:, data:, and non-http(s) links and avoids HTML injection", () => {
    const unsafe = [
      "[xss](javascript:alert(1))",
      "[data](data:text/html,<script>alert(1)</script>)",
      "[vb](vbscript:msgbox(1))",
      "<script>alert('xss')</script>",
    ].join("\n");

    const blocks = parseMarkdownBlocks(unsafe);
    expect(blocks).toHaveLength(1);
    const para = blocks[0];
    expect(para?.type).toBe("paragraph");
    if (para?.type === "paragraph") {
      const linkTokens = para.tokens.filter((t) => t.type === "link");
      expect(linkTokens).toHaveLength(0);
      const serialized = JSON.stringify(para.tokens);
      expect(serialized).not.toContain('"type":"link"');
    }
  });
});

describe("buildPaginationItems", () => {
  it("builds 1-based pages with ellipsis for large page counts", () => {
    expect(buildPaginationItems(1, 5)).toEqual([1, 2, 3, 4, 5]);
    expect(buildPaginationItems(1, 12)).toEqual([1, 2, 3, 4, 5, "ellipsis", 12]);
    expect(buildPaginationItems(6, 12)).toEqual([1, "ellipsis", 5, 6, 7, "ellipsis", 12]);
    expect(buildPaginationItems(11, 12)).toEqual([1, "ellipsis", 8, 9, 10, 11, 12]);
  });
});

describe("extractPlaygroundSSEDelta", () => {
  it("extracts text deltas from chat, responses, and messages SSE events", () => {
    expect(extractPlaygroundSSEDelta("message", "[DONE]")).toEqual({ done: true });
    expect(
      extractPlaygroundSSEDelta("message", {
        id: "chatcmpl-1",
        choices: [{ delta: { content: "Hi" } }],
      }),
    ).toEqual({ text: "Hi", requestId: "chatcmpl-1" });
    expect(
      extractPlaygroundSSEDelta("response.output_text.delta", {
        type: "response.output_text.delta",
        delta: "World",
      }),
    ).toEqual({ text: "World", requestId: undefined });
    expect(
      extractPlaygroundSSEDelta("content_block_delta", {
        type: "content_block_delta",
        delta: { type: "text_delta", text: "Claude" },
      }),
    ).toEqual({ text: "Claude", requestId: undefined });
    expect(
      extractPlaygroundSSEDelta("error", {
        type: "error",
        error: { message: "rate limited" },
      }),
    ).toEqual({ error: "rate limited", requestId: undefined });
  });

  it("extracts reasoning and thinking deltas across OpenAI Chat, Anthropic, and Responses SSE", () => {
    expect(
      extractPlaygroundSSEDelta("message", {
        id: "chatcmpl-r1",
        choices: [{ delta: { reasoning_content: "Step 1" } }],
      }),
    ).toEqual({ reasoning: "Step 1", requestId: "chatcmpl-r1" });

    expect(
      extractPlaygroundSSEDelta("message", {
        id: "chatcmpl-r2",
        choices: [{ delta: { reasoning: "Think", content: "Answer" } }],
      }),
    ).toEqual({ reasoning: "Think", text: "Answer", requestId: "chatcmpl-r2" });

    expect(
      extractPlaygroundSSEDelta("content_block_delta", {
        type: "content_block_delta",
        delta: { type: "thinking_delta", thinking: "Deep thought" },
      }),
    ).toEqual({ reasoning: "Deep thought", requestId: undefined });

    expect(
      extractPlaygroundSSEDelta("response.reasoning_summary_text.delta", {
        type: "response.reasoning_summary_text.delta",
        delta: "Summary line",
      }),
    ).toEqual({ reasoning: "Summary line", requestId: undefined });

    expect(
      extractPlaygroundSSEDelta("response.reasoning.delta", {
        type: "response.reasoning.delta",
        delta: "Raw reasoning",
      }),
    ).toEqual({ reasoning: "Raw reasoning", requestId: undefined });

    expect(
      extractPlaygroundSSEDelta("response.reasoning_text.delta", {
        type: "response.reasoning_text.delta",
        delta: "More reasoning",
      }),
    ).toEqual({ reasoning: "More reasoning", requestId: undefined });
  });
});

describe("extractPlaygroundResponse", () => {
  it("extracts text and reasoning from OpenAI Chat, Anthropic Messages, and Responses payloads", () => {
    expect(
      extractPlaygroundResponse({
        choices: [
          {
            message: {
              reasoning_content: "Checked math",
              content: "42",
            },
          },
        ],
      }),
    ).toEqual({ text: "42", reasoning: "Checked math" });

    expect(
      extractPlaygroundResponse({
        content: [
          { type: "thinking", thinking: "Plan first" },
          { type: "text", text: "Done." },
        ],
      }),
    ).toEqual({ text: "Done.", reasoning: "Plan first" });

    expect(
      extractPlaygroundResponse({
        output: [
          {
            type: "reasoning",
            summary: [{ type: "summary_text", text: "Reason summary" }],
          },
          {
            type: "message",
            content: [{ type: "output_text", text: "Final output" }],
          },
        ],
      }),
    ).toEqual({ text: "Final output", reasoning: "Reason summary" });
  });
});

describe("hub i18n checks", () => {
  it("translates nav.checkUpdate to Vietnamese and preserves key parity without CJK", () => {
    expect(hubVi["nav.checkUpdate"]).toBe("Kiểm tra cập nhật");
    expect(hubEn["nav.checkUpdate"]).toBe("Check Update");
    const cjk = /[\u4e00-\u9fff\u3400-\u4dbf]/;
    for (const [k, v] of Object.entries(hubVi)) {
      expect(cjk.test(v), `vi[${k}] contains CJK`).toBe(false);
    }
    for (const [k, v] of Object.entries(hubEn)) {
      expect(cjk.test(v), `en[${k}] contains CJK`).toBe(false);
    }
    expect(Object.keys(hubVi).sort()).toEqual(Object.keys(hubEn).sort());
  });
});

describe("parseDashboardHash and buildHash", () => {
  const modules = [
    {
      id: "opencode",
      defaultTab: "overview",
      tabs: [{ id: "overview" }, { id: "quotas" }, { id: "rotation" }, { id: "diagnostics" }, { id: "config" }],
    },
    {
      id: "claude",
      defaultTab: "overview",
      tabs: [{ id: "overview" }, { id: "accounts" }, { id: "mirror" }, { id: "logs" }, { id: "config" }],
    },
  ];

  it("parses query parameters without breaking route matching", () => {
    expect(
      parseDashboardHash("#hub/playground?model=claude-sonnet-4-6&provider=claude", modules),
    ).toEqual({
      section: "hub",
      tab: "playground",
      query: { model: "claude-sonnet-4-6", provider: "claude" },
    });
  });

  it("maps legacy aliases including #claude/pool", () => {
    expect(parseDashboardHash("#claude/pool", modules)).toEqual({
      section: "claude",
      tab: "mirror",
      query: { pool: "1" },
    });
    expect(parseDashboardHash("#guide", modules)).toEqual({ section: "hub", tab: "access", query: {} });
    expect(parseDashboardHash("#usage", modules)).toEqual({ section: "opencode", tab: "overview", query: {} });
    expect(parseDashboardHash("#playground?model=gpt-5", modules)).toEqual({
      section: "hub",
      tab: "playground",
      query: { model: "gpt-5" },
    });
    expect(parseDashboardHash("#logs", modules)).toEqual({ section: "opencode", tab: "diagnostics", query: {} });
    expect(parseDashboardHash("#availability", modules)).toEqual({ section: "opencode", tab: "quotas", query: {} });
  });

  it("builds clean hashes with optional query params", () => {
    expect(buildHash("hub", "overview")).toBe("#hub/overview");
    expect(buildHash("hub", "playground", { model: "claude-sonnet-4-6", provider: "claude" })).toBe(
      "#hub/playground?model=claude-sonnet-4-6&provider=claude",
    );
  });
});

describe("Claude API key scope helpers", () => {
  it("extracts, validates, builds, summarizes, and searches Claude account/plan scopes", () => {
    expect(extractClaudeScopeDraft(undefined)).toEqual({ mode: "all", accounts: [], plans: [] });

    const draftAcct = extractClaudeScopeDraft({
      claude: { mode: "accounts", accounts: [" a@example.com ", "a@example.com", "b@example.com"] },
    });
    expect(draftAcct).toEqual({
      mode: "accounts",
      accounts: ["a@example.com", "b@example.com"],
      plans: [],
    });

    expect(validateClaudeScopeDraft(["*"], { mode: "accounts", accounts: [], plans: [] })).toBe("accounts_required");
    expect(validateClaudeScopeDraft(["claude"], { mode: "plans", accounts: [], plans: [] })).toBe("plans_required");
    expect(validateClaudeScopeDraft(["opencode"], { mode: "accounts", accounts: [], plans: [] })).toBeNull();

    expect(buildProviderScopesPayload(["claude"], draftAcct, false)).toEqual({
      claude: { mode: "accounts", accounts: ["a@example.com", "b@example.com"] },
    });
    expect(buildProviderScopesPayload(["opencode"], draftAcct, true)).toEqual({});
    expect(buildProviderScopesPayload(["*"], { mode: "all", accounts: [], plans: [] }, false)).toBeUndefined();
    expect(buildProviderScopesPayload(["*"], { mode: "all", accounts: [], plans: [] }, true)).toEqual({});

    const row = {
      id: "k1",
      name: "Pro Client",
      masked_key: "sk-u2a-...abcd",
      scopes: ["*"],
      provider_scopes: {
        claude: { mode: "plans" as const, plans: ["claude_pro", "claude_max_5x"] },
      },
      enabled: true,
      usage: { requests: 0, by_provider: {} },
    };
    expect(formatClaudePlan("claude_max_5x")).toBe("Max 5x");
    expect(summarizeClaudeScope(row)).toEqual({
      mode: "plans",
      formattedPlans: "Pro, Max 5x",
      title: "claude_pro, claude_max_5x",
    });
    expect(matchesKeySearch(row, "max 5x")).toBe(true);
    expect(matchesKeySearch(row, "opus")).toBe(false);
  });

  it("preserves allowed non-Claude provider_scopes when resetting Claude scope", () => {
    const existing = {
      claude: { mode: "plans" as const, plans: ["claude_pro"] },
      opencode: { mode: "plans" as const, plans: ["zen"] },
    };
    expect(
      buildProviderScopesPayload(["*"], { mode: "all", accounts: [], plans: [] }, true, existing),
    ).toEqual({
      opencode: { mode: "plans", plans: ["zen"] },
    });
    expect(
      buildProviderScopesPayload(["claude"], { mode: "all", accounts: [], plans: [] }, true, existing),
    ).toEqual({});
  });
});
