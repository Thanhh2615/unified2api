import { afterEach, describe, expect, it, vi } from "vitest";
import { claudeApi } from "../api";
import {
  buildAvailableModelsWithThinking,
  buildZeroFilledTrend,
  dedupeAvailableModels,
  extractPoolPlans,
  filterAndSortPoolAccounts,
  filterClaudeLogs,
  formatClaudeAccountsCopy,
  formatClaudeLogsCSV,
  formatClaudeLogsJSON,
  formatClaudePlan,
  getAccountWindowUtilization,
  hasMirrorRestartChange,
  latencyTone,
  parseChangelogMarkdown,
  parseLogRequest,
  refreshAllWithIsolation,
} from "../helpers";
import type { ClaudeAPILog, ClaudeAccount, ClaudeUsageGroup } from "../types";

function makeUsageRow(name: string, overrides: Partial<ClaudeUsageGroup> = {}): ClaudeUsageGroup {
  return {
    name,
    requests: 0,
    successes: 0,
    input_tokens: 0,
    output_tokens: 0,
    thinking_tokens: 0,
    total_tokens: 0,
    average_ms: 0,
    first_token_ms: 0,
    first_token_samples: 0,
    last_used: "",
    ...overrides,
  };
}

function makeAccount(
  email: string,
  models: Array<{ id: string; thinking?: boolean } | string>,
  overrides: Partial<ClaudeAccount> = {},
): ClaudeAccount {
  return {
    email,
    org_uuid: `org-${email}`,
    status: "active",
    subscription_plan: "claude_pro",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
    has_session: true,
    usage: null,
    models: models.map((item) => {
      if (typeof item === "string") {
        return { id: item, name: item, thinking: true, context_window: 200000 };
      }
      return {
        id: item.id,
        name: item.id,
        thinking: item.thinking ?? false,
        context_window: 200000,
      };
    }),
    ...overrides,
  };
}

function makeLog(id: number, overrides: Partial<ClaudeAPILog> = {}): ClaudeAPILog {
  return {
    id,
    created_at: "2026-12-08T10:00:00Z",
    endpoint: "/v1/messages",
    model: "claude-sonnet-4-6",
    account: "alice@example.com",
    stream: true,
    success: true,
    status_code: 200,
    input_tokens: 120,
    output_tokens: 240,
    thinking_tokens: 40,
    duration_ms: 3200,
    first_token_ms: 650,
    tps: 42.5,
    error: "",
    ...overrides,
  };
}

describe("claude helpers", () => {
  it("formats subscription plans cleanly", () => {
    expect(formatClaudePlan("claude_free")).toBe("Free");
    expect(formatClaudePlan("api_team")).toBe("API Team");
    expect(formatClaudePlan("claude_pro")).toBe("Pro");
    expect(formatClaudePlan("claude_max_5x")).toBe("Max 5x");
    expect(formatClaudePlan("claude_max_20x")).toBe("Max 20x");
    expect(formatClaudePlan("claude_enterprise")).toBe("Enterprise");
    expect(formatClaudePlan("", "Unknown")).toBe("Unknown");
    expect(formatClaudePlan(undefined)).toBe("—");
  });

  it("zero-fills daily trend for fixed day ranges", () => {
    const now = new Date(2026, 11, 8, 15, 30, 0);
    const rows = [
      makeUsageRow("2026-12-06", { requests: 4, input_tokens: 100, output_tokens: 50, thinking_tokens: 20 }),
      makeUsageRow("2026-12-08", { requests: 2, input_tokens: 40, output_tokens: 30, thinking_tokens: 10 }),
    ];
    const trend = buildZeroFilledTrend(rows, 3, now);
    expect(trend.dates).toEqual(["2026-12-06", "2026-12-07", "2026-12-08"]);
    expect(trend.labels).toEqual(["12-06", "12-07", "12-08"]);
    expect(trend.input).toEqual([100, 0, 40]);
    expect(trend.output).toEqual([50, 0, 30]);
    expect(trend.thinking).toEqual([20, 0, 10]);
    expect(trend.requests).toEqual([4, 0, 2]);
  });

  it("starts all-time trend (days=0) from the earliest daily row", () => {
    const now = new Date(2026, 11, 8, 12, 0, 0);
    const rows = [
      makeUsageRow("2026-12-05", { requests: 1, input_tokens: 10 }),
      makeUsageRow("2026-12-07", { requests: 3, input_tokens: 30 }),
    ];
    const trend = buildZeroFilledTrend(rows, 0, now);
    expect(trend.dates).toEqual(["2026-12-05", "2026-12-06", "2026-12-07", "2026-12-08"]);
    expect(trend.requests).toEqual([1, 0, 3, 0]);
  });

  it("deduplicates available models including -thinking variants for thinking-capable models and skips unusable accounts", () => {
    const accounts = [
      makeAccount("a@example.com", [
        { id: "claude-sonnet-4-5", thinking: true },
        { id: "claude-opus-4-1", thinking: true },
        { id: "", thinking: true },
      ]),
      makeAccount("b@example.com", [
        { id: "claude-opus-4-1", thinking: false },
        { id: "claude-haiku-4-5", thinking: false },
        { id: "claude-sonnet-4-5-thinking", thinking: true },
      ]),
      makeAccount(
        "expired@example.com",
        [{ id: "claude-legacy-expired", thinking: true }],
        { status: "expired" },
      ),
      makeAccount(
        "nosess@example.com",
        [{ id: "claude-no-session", thinking: true }],
        { has_session: false },
      ),
    ];

    const expected = [
      "claude-haiku-4-5",
      "claude-opus-4-1",
      "claude-opus-4-1-thinking",
      "claude-sonnet-4-5",
      "claude-sonnet-4-5-thinking",
    ];
    expect(dedupeAvailableModels(accounts)).toEqual(expected);
    expect(buildAvailableModelsWithThinking(accounts)).toEqual(expected);
  });

  it("runs refreshAllWithIsolation with bounded concurrency and error isolation", async () => {
    const emails = ["a@x.com", "b@x.com", "c@x.com", "d@x.com", "e@x.com", "f@x.com"];
    let active = 0;
    let maxActive = 0;
    const progress: number[] = [];

    const result = await refreshAllWithIsolation(
      emails,
      async (email) => {
        active += 1;
        maxActive = Math.max(maxActive, active);
        await new Promise((r) => setTimeout(r, 5));
        active -= 1;
        if (email === "b@x.com" || email === "e@x.com") {
          throw new Error(`boom:${email}`);
        }
        return email;
      },
      {
        concurrency: 2,
        onProgress: (completed) => progress.push(completed),
      },
    );

    expect(maxActive).toBeLessThanOrEqual(2);
    expect(result.total).toBe(6);
    expect(result.succeeded).toBe(4);
    expect(result.failed).toBe(2);
    expect(result.errors.map((e) => e.email).sort()).toEqual(["b@x.com", "e@x.com"]);
    expect(progress).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it("computes semantic latency tones for ttft and total duration", () => {
    expect(latencyTone(0, "ttft")).toBe("neutral");
    expect(latencyTone(2500, "ttft")).toBe("ok");
    expect(latencyTone(5000, "ttft")).toBe("warn");
    expect(latencyTone(12000, "ttft")).toBe("bad");

    expect(latencyTone(0, "total")).toBe("neutral");
    expect(latencyTone(15000, "total")).toBe("ok");
    expect(latencyTone(45000, "total")).toBe("warn");
    expect(latencyTone(75000, "total")).toBe("bad");
  });

  it("parses log request messages, tools, roles, and safe data images", () => {
    const parsed = parseLogRequest(
      JSON.stringify({
        system: "Be concise.",
        messages: [
          {
            role: "user",
            content: [
              { type: "text", text: "Inspect image" },
              { type: "image_url", image_url: { url: "data:image/png;base64,iVBORw0KGgo=" } },
              { type: "image_url", image_url: { url: "data:image/png;base64,[unsaved media placeholder]" } },
              { type: "image_url", image_url: { url: "javascript:alert(1)" } },
            ],
          },
          {
            type: "function_call",
            name: "get_weather",
            call_id: "call_1",
            arguments: '{"city":"Hanoi"}',
          },
          {
            type: "function_call_output",
            call_id: "call_1",
            output: "28C",
          },
        ],
        tools: [{ name: "get_weather" }],
      }),
    );

    expect(parsed).not.toBeNull();
    if (!parsed) throw new Error("expected parsed request");
    expect(parsed.messages.map((m) => m.roleLabel)).toEqual(["SYSTEM", "USER", "FUNCTION", "RESULT"]);
    expect(parsed.tools).toHaveLength(1);
    const userMsg = parsed.messages[1];
    expect(userMsg).toBeDefined();
    if (!userMsg) throw new Error("expected user message");
    const userParts = userMsg.parts;
    expect(userParts[0]).toEqual({ kind: "text", text: "Inspect image" });
    expect(userParts[1]).toEqual({
      kind: "image",
      url: "data:image/png;base64,iVBORw0KGgo=",
      caption: "image_url",
    });
    expect(userParts[2]?.kind).toBe("block");
    expect(userParts[3]?.kind).toBe("block");
  });

  it("parses changelog markdown into structured releases", () => {
    const md = [
      "# Changelog",
      "",
      "## v1.1.0 · 2026-11-01",
      "",
      "### Added",
      "- Usage overview and account quota bars.",
      "- Version check and release history.",
      "",
      "### Fixed",
      "- Token estimation and model plan matching.",
      "",
      "## v1.0.0 · 2026-08-31",
      "",
      "### Added",
      "- Initial release.",
    ].join("\n");

    const releases = parseChangelogMarkdown(md);
    expect(releases).toHaveLength(2);
    expect(releases[0]).toEqual({
      version: "v1.1.0",
      date: "2026-11-01",
      changes: [
        { kind: "Added", text: "Usage overview and account quota bars." },
        { kind: "Added", text: "Version check and release history." },
        { kind: "Fixed", text: "Token estimation and model plan matching." },
      ],
    });
    expect(releases[1]?.version).toBe("v1.0.0");
    expect(releases[1]?.changes).toHaveLength(1);
  });

  it("filters logs by query, status, and stream mode", () => {
    const logs = [
      makeLog(1, { model: "claude-sonnet-4-6", account: "a@x.com", success: true, stream: true }),
      makeLog(2, {
        model: "claude-opus-4-6",
        account: "b@x.com",
        success: false,
        stream: false,
        status_code: 429,
        error: "rate limit exceeded",
      }),
      makeLog(3, { model: "claude-haiku-4-5", account: "c@x.com", success: true, stream: false }),
    ];

    expect(filterClaudeLogs(logs, { query: "", status: "all", stream: "all" }).map((l) => l.id)).toEqual([1, 2, 3]);
    expect(filterClaudeLogs(logs, { query: "", status: "ok", stream: "all" }).map((l) => l.id)).toEqual([1, 3]);
    expect(filterClaudeLogs(logs, { query: "", status: "fail", stream: "all" }).map((l) => l.id)).toEqual([2]);
    expect(filterClaudeLogs(logs, { query: "", status: "all", stream: "stream" }).map((l) => l.id)).toEqual([1]);
    expect(filterClaudeLogs(logs, { query: "", status: "all", stream: "sync" }).map((l) => l.id)).toEqual([2, 3]);
    expect(filterClaudeLogs(logs, { query: "RATE LIMIT", status: "all", stream: "all" }).map((l) => l.id)).toEqual([2]);
    expect(filterClaudeLogs(logs, { query: "c@x.com", status: "ok", stream: "sync" }).map((l) => l.id)).toEqual([3]);
  });

  it("formats logs into JSON and RFC 4180 CSV with safe quoting and formula neutralization", () => {
    const logs = [
      makeLog(10, {
        model: "claude-sonnet-4-6",
        account: "alice@example.com",
        error: 'upstream "bad", =SUM(A1)',
      }),
      makeLog(11, {
        model: "claude-opus-4-6",
        account: "bob@example.com",
        thinking_tokens: null,
        error: "=CMD()",
      }),
    ];

    const json = formatClaudeLogsJSON(logs);
    const parsedJson: unknown = JSON.parse(json);
    expect(Array.isArray(parsedJson)).toBe(true);
    expect(Array.isArray(parsedJson) ? parsedJson.length : 0).toBe(2);

    const csv = formatClaudeLogsCSV(logs);
    const lines = csv.split("\n");
    expect(lines).toHaveLength(3);
    expect(lines[0]).toBe(
      "id,created_at,endpoint,model,account,stream,success,status_code,input_tokens,output_tokens,thinking_tokens,first_token_ms,duration_ms,tps,error",
    );
    expect(lines[1]).toContain('"upstream ""bad"", =SUM(A1)"');
    expect(lines[2]).toContain(`"'=CMD()"`);
  });

  it("filters and sorts pool accounts by query, plan, and 5h/7d utilization", () => {
    const nowMs = Date.UTC(2026, 11, 8, 12, 0, 0);
    const futureReset = Math.floor((nowMs + 3600_000) / 1000);
    const pastReset = Math.floor((nowMs - 60_000) / 1000);

    const accounts = [
      makeAccount("high@x.com", [], {
        subscription_plan: "claude_max_5x",
        usage: {
          windows: {
            "5h": { status: "ok", resets_at: futureReset, utilization: 0.85 },
            "7d": { status: "ok", resets_at: futureReset, utilization: 0.2 },
          },
        },
      }),
      makeAccount("pending@x.com", [], {
        subscription_plan: "claude_pro",
        usage: {
          windows: {
            "5h": { status: "ok", resets_at: pastReset, utilization: 0.99 },
            "7d": { status: "ok", resets_at: futureReset, utilization: 0.5 },
          },
        },
      }),
      makeAccount("low@x.com", [], {
        subscription_plan: "claude_pro",
        usage: {
          windows: {
            "5h": { status: "ok", resets_at: futureReset, utilization: 0.15 },
            "7d": { status: "ok", resets_at: futureReset, utilization: 0.9 },
          },
        },
      }),
      makeAccount("nodata@x.com", [], {
        subscription_plan: "claude_max_5x",
        usage: null,
      }),
    ];

    expect(extractPoolPlans(accounts)).toEqual(["claude_max_5x", "claude_pro"]);
    const pendingAcc = accounts[1];
    const noDataAcc = accounts[3];
    if (!pendingAcc || !noDataAcc) throw new Error("expected test accounts");
    expect(getAccountWindowUtilization(pendingAcc, "5h", nowMs)).toBe(0);
    expect(getAccountWindowUtilization(noDataAcc, "5h", nowMs)).toBe(-1);

    expect(
      filterAndSortPoolAccounts(accounts, { query: "", plan: "all", sort: "5h" }, nowMs).map((a) => a.email),
    ).toEqual(["pending@x.com", "low@x.com", "high@x.com", "nodata@x.com"]);

    expect(
      filterAndSortPoolAccounts(accounts, { query: "", plan: "all", sort: "7d" }, nowMs).map((a) => a.email),
    ).toEqual(["high@x.com", "pending@x.com", "low@x.com", "nodata@x.com"]);

    expect(
      filterAndSortPoolAccounts(accounts, { query: "low", plan: "claude_pro", sort: "default" }, nowMs).map(
        (a) => a.email,
      ),
    ).toEqual(["low@x.com"]);
  });

  it("detects mirror config changes requiring restart", () => {
    const base = { enabled: true, listen: "127.0.0.1:8789", legacy_api_enabled: false };
    expect(hasMirrorRestartChange(base, { ...base })).toEqual([]);
    expect(hasMirrorRestartChange(base, { ...base, legacy_api_enabled: true })).toEqual([]);
    expect(hasMirrorRestartChange(base, { ...base, enabled: false })).toEqual(["mirror.enabled"]);
    expect(hasMirrorRestartChange(base, { ...base, listen: "127.0.0.1:9999" })).toEqual(["mirror.listen"]);
    expect(
      hasMirrorRestartChange(base, { enabled: false, listen: " 127.0.0.1:9999 ", legacy_api_enabled: true }),
    ).toEqual(["mirror.enabled", "mirror.listen"]);
  });

  it("formats Claude accounts in bulk as emails, session_keys, or email|sessionKey", () => {
    const items = [
      { email: "alice@example.com", session_key: "sk-ant-sid01-a" },
      { email: "bob@example.com", session_key: "" },
      { email: "carol@example.com", session_key: "  sk-ant-sid01-c  " },
    ];
    expect(formatClaudeAccountsCopy(items, "emails")).toEqual({
      text: "alice@example.com\nbob@example.com\ncarol@example.com",
      count: 3,
      skipped: 0,
    });
    expect(formatClaudeAccountsCopy(items, "session_keys")).toEqual({
      text: "sk-ant-sid01-a\nsk-ant-sid01-c",
      count: 2,
      skipped: 1,
    });
    expect(formatClaudeAccountsCopy(items, "email_session")).toEqual({
      text: "alice@example.com|sk-ant-sid01-a\ncarol@example.com|sk-ant-sid01-c",
      count: 2,
      skipped: 1,
    });
  });
});

describe("claudeApi contracts", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("passes optional account parameter in getUsage", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ usage: {} }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    await claudeApi.getUsage({ days: 0, group: "model", offset: 0, limit: 10, account: "alice@example.com" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const firstCall = fetchMock.mock.calls[0];
    expect(firstCall).toBeDefined();
    const url = String(firstCall?.[0] ?? "");
    expect(url).toContain("account=alice%40example.com");
    expect(url).toContain("days=0");
  });

  it("preserves current active mirror account from listPool", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          accounts: [makeAccount("alice@example.com", [])],
          current: "alice@example.com",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );

    const res = await claudeApi.listPool();
    expect(res.current).toBe("alice@example.com");
    expect(res.accounts).toHaveLength(1);
  });

  it("returns restart_required metadata from saveConfig / updateConfig", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          config: {
            proxy: "",
            web_uc_host: "uc.localhost",
            status_check_interval_seconds: 21600,
            retry_count: 2,
            chat_delete: true,
            max_chat_history_length: 12000,
            remove_invalid_account: false,
            detailed_api_log: false,
            mirror: { enabled: true, listen: "127.0.0.1:8790", legacy_api_enabled: false },
          },
          restart_required: true,
          restart_fields: ["mirror.listen"],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );

    const res = await claudeApi.saveConfig({
      mirror: { enabled: true, listen: "127.0.0.1:8790", legacy_api_enabled: false },
    });
    expect(res.restart_required).toBe(true);
    expect(res.restart_fields).toEqual(["mirror.listen"]);
  });

  it("throws when getChangelog receives non-OK response", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("Not found", { status: 404 }));
    await expect(claudeApi.getChangelog()).rejects.toThrow(/404/);
  });

  it("posts password and optional emails to exportAccounts", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          accounts: [
            { email: "alice@example.com", session_key: "sk-ant-sid01-a", status: "active", subscription_plan: "claude_pro" },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    const res = await claudeApi.exportAccounts("master-pw", ["alice@example.com"]);
    expect(res.accounts).toHaveLength(1);
    expect(res.accounts[0]?.session_key).toBe("sk-ant-sid01-a");
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] ?? [];
    expect(String(url)).toBe("/api/providers/claude/accounts/export");
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body ?? "{}"))).toEqual({
      password: "master-pw",
      emails: ["alice@example.com"],
    });
  });
});
