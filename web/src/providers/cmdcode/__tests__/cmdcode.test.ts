import { describe, expect, it } from "vitest";
import { parseDashboardHash } from "../../../lib/routing";
import { cmdcodeModule } from "../index";
import { cmdcodeEn, cmdcodeVi } from "../i18n";
import {
  buildUpdateAccountPayload,
  classifyAccountHealth,
  CMDCODE_CAPABILITY_KEYS,
  coerceNonNegativeNumber,
  computeSettingsDirtyCount,
  filterAccounts,
  filterModelsByQueryAndVendor,
  formatQuotaResetDisplay,
  groupModelsByVendor,
  isValidBaseUrl,
  mergeLogEntries,
  quotaProgressTone,
  replaceAccountInList,
  summarizeQuotaWindow,
  validateOAuthCallbackInput,
} from "../helpers";
import type { CmdCodeAccount, CmdCodeModelItem, CmdCodeSettings } from "../types";

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;

function makeAccount(overrides: Partial<CmdCodeAccount> = {}): CmdCodeAccount {
  return {
    id: "acc-1",
    name: "primary",
    key_masked: "user_***1234",
    enabled: true,
    rate_limited: false,
    paused: false,
    pause_below_credits: 0,
    zdr: "inherit",
    status: "ok",
    errors: 0,
    auth_failures: 0,
    requests: 12,
    prompt_tokens: 1500,
    completion_tokens: 450,
    cache_read_tokens: 300,
    cache_write_tokens: 0,
    quota: {
      plan: "individual-pro",
      monthly_credits: 24.5,
      monthly_allowance: 30,
      purchased_credits: 0,
      free_credits: 0,
      total_remaining: 24.5,
      five_hour_pct: 20,
      weekly_pct: 35,
      exceeded: "",
      low_balance: false,
    },
    boosted: null,
    available_models: ["claude-sonnet-4-6"],
    available_model_count: 1,
    ...overrides,
  };
}

function makeModel(id: string, overrides: Partial<CmdCodeModelItem> = {}): CmdCodeModelItem {
  return {
    id,
    exposed: true,
    vision: false,
    thinking: false,
    hidden: false,
    in_plan_intersection: true,
    ...overrides,
  };
}

describe("cmdcode module & routing", () => {
  it("exposes 4 tabs (Config & Logs merged) and keeps #cmdcode/logs as an alias", () => {
    expect(cmdcodeModule.id).toBe("cmdcode");
    expect(cmdcodeModule.defaultTab).toBe("overview");
    expect(cmdcodeModule.tabs.map((tb) => tb.id)).toEqual([
      "overview",
      "accounts",
      "models",
      "config",
    ]);

    const mods = [cmdcodeModule];
    expect(parseDashboardHash("#cmdcode", mods)).toEqual({
      section: "cmdcode",
      tab: "overview",
      query: {},
    });
    for (const tab of ["overview", "accounts", "models", "config"]) {
      expect(parseDashboardHash(`#cmdcode/${tab}`, mods)).toEqual({
        section: "cmdcode",
        tab,
        query: {},
      });
    }
    expect(parseDashboardHash("#cmdcode/logs", mods)).toEqual({
      section: "cmdcode",
      tab: "config",
      query: { focus: "logs" },
    });
  });

  it("enriches account available_models with catalog metadata without expanding account scope", async () => {
    const helpers = await import("../helpers");
    const catalog = new Map<string, CmdCodeModelItem>([
      [
        "claude-sonnet-4-6",
        makeModel("claude-sonnet-4-6", {
          name: "Claude Sonnet 4.6",
          category: "Anthropic",
          context_window: 200000,
          vision: true,
          thinking: true,
        }),
      ],
      [
        "gpt-5-not-in-account",
        makeModel("gpt-5-not-in-account", {
          name: "GPT-5",
          category: "OpenAI",
        }),
      ],
    ]);

    const all = helpers.enrichAndFilterAccountModels(
      ["claude-sonnet-4-6", "custom-unknown-model"],
      catalog,
      "",
    );
    expect(all.map((m) => m.id)).toEqual(["claude-sonnet-4-6", "custom-unknown-model"]);
    expect(all[0]).toMatchObject({
      id: "claude-sonnet-4-6",
      name: "Claude Sonnet 4.6",
      category: "Anthropic",
      contextWindow: 200000,
      vision: true,
      thinking: true,
    });
    // Missing metadata stays undefined (never fabricated)
    expect(all[1]).toEqual({
      id: "custom-unknown-model",
      vision: false,
      thinking: false,
    });

    // Case-insensitive search by display name and category
    expect(
      helpers
        .enrichAndFilterAccountModels(["claude-sonnet-4-6", "custom-unknown-model"], catalog, "ANTHROPIC")
        .map((m) => m.id),
    ).toEqual(["claude-sonnet-4-6"]);
    expect(
      helpers.enrichAndFilterAccountModels(["claude-sonnet-4-6"], catalog, "nonexistent"),
    ).toEqual([]);
    // Catalog failed (empty map) still preserves account models
    expect(
      helpers.enrichAndFilterAccountModels(["claude-sonnet-4-6"], new Map(), "sonnet").map((m) => m.id),
    ).toEqual(["claude-sonnet-4-6"]);
  });

  it("maintains strict vi/en key parity and zero CJK characters", () => {
    const viEntries: Array<[string, string]> = Object.entries(cmdcodeVi);
    const enMap = new Map<string, string>(Object.entries(cmdcodeEn));
    expect(viEntries.map(([k]) => k).sort()).toEqual(Array.from(enMap.keys()).sort());
    for (const [key, viVal] of viEntries) {
      const enVal = enMap.get(key) ?? "";
      expect(viVal.trim().length, `vi[${key}] empty`).toBeGreaterThan(0);
      expect(enVal.trim().length, `en[${key}] empty`).toBeGreaterThan(0);
      expect(CJK_RE.test(viVal), `vi[${key}] CJK`).toBe(false);
      expect(CJK_RE.test(enVal), `en[${key}] CJK`).toBe(false);
    }
  });
});

describe("cmdcode Task 5 pure helpers", () => {
  it("classifies account health and filters by status/query", () => {
    const okAcc = makeAccount({ id: "a1", name: "alpha", status: "ok" });
    const limitedAcc = makeAccount({
      id: "a2",
      name: "bravo",
      status: "rate_limited",
      rate_limited: true,
    });
    const quotaIssueAcc = makeAccount({
      id: "a3",
      name: "charlie",
      status: "ok",
      quota: { plan: "individual-goat", low_balance: true, exceeded: "" },
    });
    const disabledAcc = makeAccount({
      id: "a4",
      name: "delta",
      enabled: false,
      status: "disabled",
    });

    expect(classifyAccountHealth(okAcc)).toBe("ok");
    expect(classifyAccountHealth(limitedAcc)).toBe("issue");
    expect(classifyAccountHealth(quotaIssueAcc)).toBe("issue");
    expect(classifyAccountHealth(disabledAcc)).toBe("disabled");

    const all = [okAcc, limitedAcc, quotaIssueAcc, disabledAcc];
    expect(filterAccounts(all, { filter: "all", query: "" })).toHaveLength(4);
    expect(filterAccounts(all, { filter: "ok", query: "" }).map((a) => a.id)).toEqual(["a1"]);
    expect(filterAccounts(all, { filter: "issue", query: "" }).map((a) => a.id)).toEqual(["a2", "a3"]);
    expect(filterAccounts(all, { filter: "disabled", query: "" }).map((a) => a.id)).toEqual(["a4"]);
    expect(filterAccounts(all, { filter: "all", query: "goat" }).map((a) => a.id)).toEqual(["a3"]);
  });

  it("maps quota percentages to semantic progress tones", () => {
    expect(quotaProgressTone(0)).toBe("ok");
    expect(quotaProgressTone(49.9)).toBe("ok");
    expect(quotaProgressTone(60)).toBe("accent");
    expect(quotaProgressTone(75)).toBe("warn");
    expect(quotaProgressTone(89.9)).toBe("warn");
    expect(quotaProgressTone(90)).toBe("bad");
    expect(quotaProgressTone(105)).toBe("bad");
  });

  it("groups models by vendor and folds small vendors (<5) into Other", () => {
    const models = [
      makeModel("anthropic/claude-sonnet-4-6"),
      makeModel("anthropic/claude-opus-4-6"),
      makeModel("claude-haiku-4-5"),
      makeModel("claude-sonnet-4-5"),
      makeModel("claude-opus-4-5"),
      makeModel("openai/gpt-5"),
      makeModel("openai/gpt-4o"),
      makeModel("custom/tiny-model"),
    ];

    const groups = groupModelsByVendor(models);
    expect(groups.map((g) => g.key)).toEqual(["Claude", "__other__"]);
    expect(groups[0]?.models).toHaveLength(5);
    expect(groups[1]?.models.map((m) => m.id)).toEqual([
      "openai/gpt-5",
      "openai/gpt-4o",
      "custom/tiny-model",
    ]);
  });

  it("coerces non-negative numeric strings explicitly and validates base URLs", () => {
    expect(coerceNonNegativeNumber("12.5")).toEqual({ ok: true, value: 12.5 });
    expect(coerceNonNegativeNumber(" 0 ")).toEqual({ ok: true, value: 0 });
    expect(coerceNonNegativeNumber("")).toEqual({ ok: true, value: 0 });
    expect(coerceNonNegativeNumber("-5")).toEqual({ ok: false, value: 0 });
    expect(coerceNonNegativeNumber("abc")).toEqual({ ok: false, value: 0 });

    expect(isValidBaseUrl("https://api.commandcode.ai")).toBe(true);
    expect(isValidBaseUrl("http://127.0.0.1:9000/v1")).toBe(true);
    expect(isValidBaseUrl("ftp://invalid.local")).toBe(false);
    expect(isValidBaseUrl("not a url")).toBe(false);
  });
});

describe("cmdcode Task 6 account, quota & OAuth helpers", () => {
  it("builds minimal PATCH payload with explicit Number coercion for pause_below_credits", () => {
    const base = makeAccount({ name: "primary", pause_below_credits: 5, zdr: "inherit" });

    expect(
      buildUpdateAccountPayload(base, {
        name: " primary ",
        apiKey: "",
        pauseBelowCredits: "5",
        zdr: "inherit",
      }),
    ).toEqual({ ok: true, payload: {} });

    expect(
      buildUpdateAccountPayload(base, {
        name: "backup",
        apiKey: " user_secret ",
        pauseBelowCredits: "12.5",
        zdr: "on",
      }),
    ).toEqual({
      ok: true,
      payload: {
        name: "backup",
        api_key: "user_secret",
        pause_below_credits: 12.5,
        zdr: "on",
      },
    });

    expect(
      buildUpdateAccountPayload(base, {
        name: "primary",
        apiKey: "",
        pauseBelowCredits: "-1",
        zdr: "inherit",
      }),
    ).toEqual({ ok: false, error: "invalid_pause" });
  });

  it("validates pasted OAuth callback URLs strictly", () => {
    expect(validateOAuthCallbackInput("")).toEqual({ ok: false, reason: "empty" });
    expect(validateOAuthCallbackInput("not a url")).toEqual({ ok: false, reason: "invalid_url" });
    expect(
      validateOAuthCallbackInput("https://commandcode.ai/studio/auth/cli?callback=http://127.0.0.1:5959/callback&state=abc"),
    ).toEqual({ ok: false, reason: "missing_params" });
    expect(
      validateOAuthCallbackInput("http://127.0.0.1:5959/callback?apiKey=user_123&state=xyz"),
    ).toEqual({
      ok: true,
      url: "http://127.0.0.1:5959/callback?apiKey=user_123&state=xyz",
    });
  });

  it("summarizes 5h, weekly, and derived monthly quota windows with exceeded/low_balance flags", () => {
    const now = Date.parse("2026-12-11T10:00:00Z");
    const labels = { d: "d", h: "h", m: "m", ready: "Ready", unknown: "Unknown" };
    const summary = summarizeQuotaWindow(
      {
        plan: "individual-goat",
        monthly_credits: 20,
        monthly_allowance: 70,
        usage_total_credits: 50,
        five_hour_pct: 80,
        five_hour_resets_at: "2026-12-11T12:30:00Z",
        weekly_pct: 95,
        weekly_resets_at: "2026-12-14T10:00:00Z",
        exceeded: "weekly",
        low_balance: true,
      },
      labels,
      now,
    );

    expect(summary).not.toBeNull();
    expect(summary?.fiveHour?.tone).toBe("warn");
    expect(summary?.fiveHour?.resetText).toBe("2h 30m");
    expect(summary?.weekly?.tone).toBe("bad");
    expect(summary?.weekly?.resetText).toBe("3d 0h");
    expect(summary?.monthly?.used).toBe(50);
    expect(summary?.monthly?.cap).toBe(70);
    expect(summary?.exceeded).toBe("weekly");
    expect(summary?.lowBalance).toBe(true);
  });
});

describe("cmdcode Task 7 models, settings & logs helpers", () => {
  it("merges incremental log entries, deduplicates by seq, and caps at 1200 lines", () => {
    const existing = Array.from({ length: 1198 }, (_, i) => ({
      seq: i + 1,
      time: "2026-12-11T09:00:00Z",
      line: `line-${i + 1}`,
    }));
    const incoming = [
      { seq: 1198, time: "2026-12-11T09:00:01Z", line: "line-1198-updated" },
      { seq: 1199, time: "2026-12-11T09:00:02Z", line: "line-1199" },
      { seq: 1200, time: "2026-12-11T09:00:03Z", line: "line-1200" },
      { seq: 1201, time: "2026-12-11T09:00:04Z", line: "line-1201" },
      { seq: 1202, time: "2026-12-11T09:00:05Z", line: "line-1202" },
    ];
    const merged = mergeLogEntries(existing, incoming);
    expect(merged).toHaveLength(1200);
    expect(merged[0]?.seq).toBe(3);
    expect(merged[merged.length - 1]?.seq).toBe(1202);
    expect(merged.find((e) => e.seq === 1198)?.line).toBe("line-1198-updated");
  });

  it("computes exact dirty count for CmdCode settings draft", () => {
    const base: CmdCodeSettings = {
      base_url: "https://api.commandcode.ai",
      zdr: "off",
      disable_session_identity: false,
      debug: false,
      new_models_default: "expose",
      exclude_models: [],
      expose_models: [],
    };
    expect(computeSettingsDirtyCount(base, { ...base })).toBe(0);
    expect(
      computeSettingsDirtyCount(base, {
        ...base,
        base_url: " https://custom.example ",
        zdr: "passthrough",
        debug: true,
      }),
    ).toBe(3);
  });

  it("filters models by query, exposed/hidden status, and vendor", () => {
    const catalog = [
      makeModel("anthropic/claude-sonnet-4-6", { exposed: true, vision: true, thinking: true }),
      makeModel("anthropic/claude-opus-4-6", { exposed: true, thinking: true }),
      makeModel("anthropic/claude-haiku-4-5", { exposed: false }),
      makeModel("claude-sonnet-4-5", { exposed: true }),
      makeModel("claude-opus-4-5", { exposed: false }),
      makeModel("openai/gpt-5", { exposed: true, zdr: true }),
    ];

    expect(
      filterModelsByQueryAndVendor(catalog, {
        query: "",
        status: "exposed",
        vendor: "Claude",
      }).map((m) => m.id),
    ).toEqual([
      "anthropic/claude-sonnet-4-6",
      "anthropic/claude-opus-4-6",
      "claude-sonnet-4-5",
    ]);

    expect(
      filterModelsByQueryAndVendor(catalog, {
        query: "zdr",
        status: "all",
        vendor: "all",
      }).map((m) => m.id),
    ).toEqual(["openai/gpt-5"]);

    expect(
      filterModelsByQueryAndVendor(catalog, {
        query: "",
        status: "hidden",
        vendor: "all",
      }).map((m) => m.id),
    ).toEqual(["anthropic/claude-haiku-4-5", "claude-opus-4-5"]);
  });
});

describe("cmdcode audit fixes (RED)", () => {
  it("replaceAccountInList replaces account by originalId even when key rotation changes id", () => {
    const first = makeAccount({ id: "old-id-1", name: "alpha" });
    const second = makeAccount({ id: "acc-2", name: "bravo" });
    const rotated = makeAccount({ id: "new-id-99", name: "alpha-rotated" });

    const next = replaceAccountInList([first, second], "old-id-1", rotated);
    expect(next).toHaveLength(2);
    expect(next.map((a) => a.id)).toEqual(["new-id-99", "acc-2"]);
    expect(next[0]?.name).toBe("alpha-rotated");
  });

  it("formatQuotaResetDisplay does not double-wrap ready or unknown reset states", () => {
    const now = Date.parse("2026-12-11T10:00:00Z");
    const labels = {
      d: "d",
      h: "h",
      m: "m",
      resetIn: (s: string) => `Resets in ${s}`,
      ready: "Ready to reset",
      unknown: "Reset time unknown",
    };

    expect(formatQuotaResetDisplay(null, labels, now)).toBe("Reset time unknown");
    expect(formatQuotaResetDisplay("0001-01-01T00:00:00Z", labels, now)).toBe("Reset time unknown");
    expect(formatQuotaResetDisplay("2026-12-11T09:59:00Z", labels, now)).toBe("Ready to reset");
    expect(formatQuotaResetDisplay("2026-12-11T12:30:00Z", labels, now)).toBe("Resets in 2h 30m");
  });

  it("maps web_tools capability key and validates strict base_url without userinfo/query/hash", () => {
    expect(CMDCODE_CAPABILITY_KEYS["web_tools"]).toBe("cc.card.cap.web_tools");
    expect(isValidBaseUrl("https://user:pass@api.commandcode.ai")).toBe(false);
    expect(isValidBaseUrl("https://api.commandcode.ai?q=1")).toBe(false);
    expect(isValidBaseUrl("https://api.commandcode.ai#frag")).toBe(false);
  });
});
