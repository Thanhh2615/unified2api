import { describe, expect, it } from "vitest";
import {
  formatLogSummary,
  formatLogTime,
  getLogEntryBadgeTone,
  getLogEntryKey,
  mapClaudeLogs,
  mapCmdCodeLogs,
  mapDiagnosticLogs,
  mapGeminiRequestLogs,
  mapGeminiSystemLogs,
  mapOpenCodeLogs,
  matchesLogStatusFilter,
  replaceDiagnosticSnapshot,
  truncateLogLine,
} from "../diagnosticLogs";
import { getLogsText } from "../logsText";

const CJK_RE = /[\u4E00-\u9FFF\u3400-\u4DBF]/;

describe("diagnostic log snapshots", () => {
  it("keeps a log identity when earlier rows disappear", () => {
    const first = { time: "2026-01-01T00:00:00Z", level: "info", message: "first" };
    const second = { time: "2026-01-01T00:00:01Z", level: "warn", message: "limited" };
    const before = mapDiagnosticLogs("chatgpt", [first, second]);
    const after = mapDiagnosticLogs("chatgpt", [second]);
    expect(before[1]?.id).toBe(after[0]?.id);
    expect(after[0]?.status).toBe(0);
    expect(after[0]?.level).toBe("warn");
  });

  it("replaces successful provider snapshots without erasing other providers", () => {
    const row = { time: "2026-01-01T00:00:00Z", level: "info", message: "same" };
    const old = [...mapDiagnosticLogs("chatgpt", [row, row]), ...mapDiagnosticLogs("codebuddy", [row])];
    const fresh = mapDiagnosticLogs("chatgpt", [row]);
    const result = replaceDiagnosticSnapshot(old, fresh, ["chatgpt"]);
    expect(result.filter((entry) => entry.provider_id === "chatgpt")).toHaveLength(1);
    expect(result.filter((entry) => entry.provider_id === "codebuddy")).toHaveLength(1);
  });

  it("preserves duplicate rows within one snapshot", () => {
    const row = { time: "2026-01-01T00:00:00Z", level: "info", message: "same" };
    const result = mapDiagnosticLogs("codebuddy", [row, row]);
    expect(result).toHaveLength(2);
    expect(result[0]?.id).not.toBe(result[1]?.id);
  });
});

describe("multi-provider normalization and case-insensitive levels", () => {
  it("normalizes Gemini uppercase levels and Go time.Time ts timestamps", () => {
    const entries = mapGeminiSystemLogs([
      {
        id: 11,
        ts: "2026-12-15T09:30:00Z" as unknown as number,
        time: "09:30:00",
        level: "ERROR",
        source: "rotate",
        message: "Cookie rotation failed with HTTP 403",
        raw: "raw trace line",
      },
      {
        id: 12,
        ts: 1765791060,
        time: "09:31:00",
        level: "WARN",
        source: "scheduler",
        message: "Account cooldown triggered on model=gemini-2.5-pro",
      },
      {
        id: 13,
        ts: 0,
        time: "09:32:00",
        level: "INFO",
        source: "config",
        message: "Loaded 12 cookies",
      },
    ]);

    expect(entries).toHaveLength(3);
    expect(entries[0]).toMatchObject({
      id: "gm-sys-11",
      provider_id: "gemini",
      level: "error",
      status: 0,
      protocol: "rotate",
      error: "Cookie rotation failed with HTTP 403",
      payload: "raw trace line",
      time: "2026-12-15T09:30:00Z",
    });
    expect(getLogEntryBadgeTone(entries[0]!)).toBe("bad");
    expect(matchesLogStatusFilter(entries[0]!, "errors")).toBe(true);
    expect(matchesLogStatusFilter(entries[0]!, "2xx")).toBe(false);

    expect(entries[1]).toMatchObject({
      level: "warn",
      model: "gemini-2.5-pro",
    });
    expect(getLogEntryBadgeTone(entries[1]!)).toBe("warn");
    expect(matchesLogStatusFilter(entries[1]!, "errors")).toBe(true);

    expect(entries[2]?.level).toBe("info");
    expect(entries[2]?.time).toBe("09:32:00");
    expect(formatLogTime(entries[2]?.time, "en-US")).toBe("09:32:00");
    expect(getLogEntryBadgeTone(entries[2]!)).toBe("neutral");
    expect(matchesLogStatusFilter(entries[2]!, "2xx")).toBe(true);
    expect(matchesLogStatusFilter(entries[2]!, "errors")).toBe(false);
  });

  it("normalizes Gemini API request logs with upstream mismatch and status parsing", () => {
    const reqs = mapGeminiRequestLogs(
      [
        {
          id: 42,
          ts: 1765791000,
          model: "gemini-2.5-pro",
          upstream_model: "gemini-2.5-flash",
          proxy_id: 1,
          proxy_name: "sg-proxy",
          account_id: 7,
          account_label: "main-cookie",
          status: 429,
          error: "Too many requests",
          ttfb_ms: 120,
          total_ms: 480,
          prompt_chars: 120,
          response_chars: 0,
          prompt_tokens: 30,
          output_tokens: 0,
          endpoint: "/v1/chat/completions",
          stream: true,
        },
        {
          id: 43,
          ts: 1765791100,
          model: "gemini-2.5-flash",
          upstream_model: "gemini-2.5-flash",
          proxy_id: 0,
          proxy_name: "",
          account_id: 2,
          account_label: "work",
          status: "200",
          error: "",
          ttfb_ms: 90,
          total_ms: 350,
          prompt_chars: 40,
          response_chars: 210,
          prompt_tokens: 12,
          output_tokens: 48,
          endpoint: "/v1/responses",
          stream: false,
        },
      ],
      "en-US",
    );

    expect(reqs[0]).toMatchObject({
      id: "gm-req-42",
      provider_id: "gemini",
      model: "gemini-2.5-pro -> gemini-2.5-flash",
      status: 429,
      latency_ms: 480,
      key_name: "main-cookie",
      quota_group: "sg-proxy",
      error: "Too many requests",
    });
    expect(reqs[0]?.trace?.join("\n")).toContain("upstream: gemini-2.5-flash");
    expect(getLogEntryBadgeTone(reqs[0]!)).toBe("warn");
    expect(matchesLogStatusFilter(reqs[0]!, "errors")).toBe(true);

    expect(reqs[1]).toMatchObject({
      id: "gm-req-43",
      status: 200,
      model: "gemini-2.5-flash",
    });
    expect(getLogEntryBadgeTone(reqs[1]!)).toBe("ok");
    expect(matchesLogStatusFilter(reqs[1]!, "2xx")).toBe(true);
    expect(matchesLogStatusFilter(reqs[1]!, "errors")).toBe(false);
  });

  it("normalizes CmdCode log lines with inferred levels, models, and HTTP statuses", () => {
    const entries = mapCmdCodeLogs([
      {
        seq: 101,
        time: "2026-12-15T09:00:00Z",
        line: "[CmdCode] Generate model=claude-sonnet-4-5 reasoning_effort=high",
      },
      {
        seq: 102,
        time: "2026-12-15T09:00:01Z",
        line: "[CmdCode] Account primary request failed, failing over: HTTP 429 rate limited",
      },
      {
        seq: 103,
        time: "2026-12-15T09:00:02Z",
        line: "[CmdCode] Debug error status=502 type=upstream message=bad gateway",
      },
    ]);

    expect(entries[0]).toMatchObject({
      id: "cc-101",
      provider_id: "cmdcode",
      level: "info",
      model: "claude-sonnet-4-5",
      status: 0,
      detail: "Generate model=claude-sonnet-4-5 reasoning_effort=high",
    });
    expect(entries[1]).toMatchObject({
      id: "cc-102",
      level: "error",
      status: 429,
      key_name: "primary",
    });
    expect(entries[2]).toMatchObject({
      id: "cc-103",
      level: "error",
      status: 502,
    });
    expect(matchesLogStatusFilter(entries[2]!, "errors")).toBe(true);
  });

  it("normalizes OpenCode SSE events and preserves structured JSON payload", () => {
    const entries = mapOpenCodeLogs([
      {
        sequence: 55,
        time: "2026-12-15T09:10:00Z",
        level: "WARN",
        component: "upstream",
        event: "attempt_retry",
        message: "Upstream rate limit",
        fields: {
          model: "minimax-m2.5-free",
          key_id: "zen-01",
          tier: "zen",
          status: 429,
          duration_ms: 820,
          attempt: 2,
        },
      },
    ]);

    expect(entries[0]).toMatchObject({
      id: "oc-55",
      provider_id: "opencode",
      protocol: "upstream",
      model: "minimax-m2.5-free",
      key_name: "zen-01",
      quota_group: "zen",
      level: "warn",
      status: 429,
      latency_ms: 820,
      hops: 2,
    });
    expect(entries[0]?.payload).toContain('"model": "minimax-m2.5-free"');
    expect(getLogEntryBadgeTone(entries[0]!)).toBe("warn");
    expect(matchesLogStatusFilter(entries[0]!, "errors")).toBe(true);
  });

  it("normalizes Claude API call logs cleanly", () => {
    const entries = mapClaudeLogs(
      [
        {
          id: 9,
          created_at: "2026-12-15T09:15:00Z",
          endpoint: "/v1/messages",
          model: "claude-sonnet-4-5",
          account: "alice@example.com",
          stream: true,
          success: true,
          status_code: 200,
          input_tokens: 150,
          output_tokens: 420,
          thinking_tokens: 80,
          duration_ms: 1450,
          first_token_ms: 320,
          tps: 44.2,
          error: "",
        },
      ],
      "en-US",
    );

    expect(entries[0]).toMatchObject({
      id: "cl-9",
      provider_id: "claude",
      protocol: "/v1/messages",
      model: "claude-sonnet-4-5",
      status: 200,
      latency_ms: 1450,
      key_name: "alice@example.com",
    });
    expect(getLogEntryKey(entries[0]!)).toBe("claude:cl-9");
    expect(matchesLogStatusFilter(entries[0]!, "2xx")).toBe(true);
  });
});

describe("log summary truncation and bilingual copy", () => {
  it("collapses multiline whitespace and truncates long log summaries with an ellipsis", () => {
    const longMsg = "line one\n   line two\t\t" + "x".repeat(200);
    const truncated = truncateLogLine(longMsg, 40);
    expect(truncated.length).toBe(40);
    expect(truncated.endsWith("…")).toBe(true);
    expect(truncated).not.toContain("\n");

    expect(truncateLogLine("   ", 40)).toBe("—");

    const summary = formatLogSummary(
      {
        time: "2026-12-15T00:00:00Z",
        provider_id: "chatgpt",
        model: "",
        status: 0,
        latency_ms: 0,
        detail: "normal detail",
        error: "upstream failure\nwith stack",
      },
      80,
    );
    expect(summary).toBe("upstream failure with stack");
  });

  it("formats numeric and string Unix timestamps cleanly in formatLogTime", () => {
    const epochSec = 1765789200;
    const expected = formatLogTime(new Date(epochSec * 1000).toISOString(), "en-US");
    expect(formatLogTime(epochSec, "en-US")).toBe(expected);
    expect(formatLogTime(epochSec * 1000, "en-US")).toBe(expected);
    expect(formatLogTime(String(epochSec), "en-US")).toBe(expected);
    expect(formatLogTime(String(epochSec * 1000), "en-US")).toBe(expected);
    expect(formatLogTime(0, "en-US")).toBe("—");
  });

  it("provides clean VI/EN copy without CJK or exclamation marks", () => {
    const vi = getLogsText("vi-VN");
    const en = getLogsText("en-US");
    for (const bundle of [vi, en]) {
      for (const value of Object.values(bundle)) {
        expect(value.trim().length).toBeGreaterThan(0);
        expect(CJK_RE.test(value)).toBe(false);
        expect(value.includes("!")).toBe(false);
      }
    }
  });
});
