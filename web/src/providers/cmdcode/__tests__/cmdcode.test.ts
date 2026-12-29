import { describe, expect, it } from "vitest";
import { parseDashboardHash } from "../../../lib/routing";
import { cmdcodeModule } from "../index";
import { cmdcodeEn, cmdcodeVi } from "../i18n";
import { normalizeSettingsPayload } from "../api";
import {
  accountHasActivePlan,
  accountHasMoat,
  accountMoatMembership,
  buildUpdateAccountPayload,
  classifyAccountHealth,
  CMDCODE_CAPABILITY_KEYS,
  coerceNonNegativeNumber,
  computeAllTimeTokens,
  computeSettingsDirtyCount,
  filterAccounts,
  filterModelsByQueryAndVendor,
  formatCmdCodeDateTimeWithYear,
  formatCmdCodePeriodRange,
  formatCmdCodePlanStatusTone,
  formatCmdCodeShortDate,
  formatQuotaResetDisplay,
  groupModelsByVendor,
  hasUpstreamUsageError,
  isValidBaseUrl,
  mergeLogEntries,
  quotaProgressTone,
  replaceAccountInList,
  resolveCurrentCycle,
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
      moat_credits: "off",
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

describe("cmdcode v0.4.5 billing cycles & MOAT", () => {
  it("classifies MOAT membership and active plan statuses", () => {
    const moatWithPlan = makeAccount({
      quota: { plan: "individual-pro-moat", plan_status: "trialing" },
    });
    expect(accountHasMoat(moatWithPlan)).toBe(true);
    expect(accountHasActivePlan(moatWithPlan)).toBe(true);
    expect(accountMoatMembership(moatWithPlan)).toBe("with-plan");

    const pastDueMoat = makeAccount({
      quota: { plan: "individual-goat", plan_status: "past_due", moat: { interval: "year" } },
    });
    expect(accountMoatMembership(pastDueMoat)).toBe("with-plan");

    const moatOnlyByPlan = makeAccount({
      quota: { plan: "moat-monthly", plan_status: "canceled" },
    });
    expect(accountMoatMembership(moatOnlyByPlan)).toBe("moat-only");

    const moatOnlyByMeta = makeAccount({
      quota: { plan_status: "canceled", moat: { interval: "month" } },
    });
    expect(accountMoatMembership(moatOnlyByMeta)).toBe("moat-only");

    const regular = makeAccount({
      quota: { plan: "individual-pro", plan_status: "active" },
    });
    expect(accountHasMoat(regular)).toBe(false);
    expect(accountMoatMembership(regular)).toBe("none");

    const paused = makeAccount({
      quota: { plan: "individual-go", plan_status: "paused", moat: { interval: "month" } },
    });
    expect(accountHasActivePlan(paused)).toBe(false);
    expect(accountMoatMembership(paused)).toBe("moat-only");

    expect(accountHasActivePlan(makeAccount({ quota: { plan: "individual-go" } }))).toBe(true);
    expect(accountHasActivePlan(makeAccount({ quota: { plan: "   " } }))).toBe(false);
    expect(accountHasActivePlan(makeAccount({ quota: null }))).toBe(false);
  });

  it("includes moat_credits in PATCH payload only when changed", () => {
    const base = makeAccount({
      name: "primary",
      pause_below_credits: 0,
      zdr: "inherit",
      moat_credits: "inherit",
    });
    expect(
      buildUpdateAccountPayload(base, {
        name: "primary",
        apiKey: "",
        pauseBelowCredits: "0",
        zdr: "inherit",
        moatCredits: "inherit",
      }),
    ).toEqual({ ok: true, payload: {} });
    expect(
      buildUpdateAccountPayload(base, {
        name: "primary",
        apiKey: "",
        pauseBelowCredits: "0",
        zdr: "inherit",
        moatCredits: "off",
      }),
    ).toEqual({ ok: true, payload: { moat_credits: "off" } });
    expect(
      buildUpdateAccountPayload(base, {
        name: "primary",
        apiKey: "",
        pauseBelowCredits: "0",
        zdr: "inherit",
      }),
    ).toEqual({ ok: true, payload: {} });
  });

  it("resolves current cycle from billing_cycles with quota period fallback", () => {
    const account = makeAccount({
      quota: {
        plan: "individual-pro",
        billing_period_start: "2026-12-01T00:00:00Z",
        billing_period_end: "2026-12-31T23:59:59Z",
      },
      billing_cycles: {
        current: {
          period_start: "2026-12-02T00:00:00Z",
          period_end: "2027-01-02T00:00:00Z",
          first_recorded_at: "2026-12-02T01:00:00Z",
          last_recorded_at: "2026-12-10T12:00:00Z",
          requests: 7,
          prompt_tokens: 100,
          completion_tokens: 50,
          cache_read_tokens: 10,
          cache_write_tokens: 2,
        },
      },
    });
    expect(resolveCurrentCycle(account)).toEqual({
      period_start: "2026-12-02T00:00:00Z",
      period_end: "2027-01-02T00:00:00Z",
      first_recorded_at: "2026-12-02T01:00:00Z",
      last_recorded_at: "2026-12-10T12:00:00Z",
      requests: 7,
      prompt_tokens: 100,
      completion_tokens: 50,
      cache_read_tokens: 10,
      cache_write_tokens: 2,
    });

    const fallback = makeAccount({
      quota: {
        plan: "individual-pro",
        billing_period_start: "2026-12-01T00:00:00Z",
        billing_period_end: "2026-12-31T23:59:59Z",
      },
      billing_cycles: null,
    });
    expect(resolveCurrentCycle(fallback)).toMatchObject({
      period_start: "2026-12-01T00:00:00Z",
      period_end: "2026-12-31T23:59:59Z",
      first_recorded_at: "",
      requests: 0,
      prompt_tokens: 0,
      completion_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    });

    expect(resolveCurrentCycle(makeAccount({ quota: null, billing_cycles: undefined }))).toMatchObject({
      period_start: "",
      period_end: "",
      requests: 0,
    });
  });

  it("formats period ranges, history fallbacks, and invalid dates", () => {
    const labels = {
      from: (s: string) => `From ${s}`,
      until: (e: string) => `Until ${e}`,
      historyFallback: "Before period sync",
      unavailable: "No billing period",
      unsynced: "Not synced",
    };
    const title = (iso: string) => `T:${iso}`;

    expect(formatCmdCodeShortDate("2026-12-01T12:00:00Z", "en-US")).toBe("12/01/2026");
    expect(formatCmdCodeShortDate("", "en-US")).toBe("");
    expect(formatCmdCodeShortDate("0001-01-01T00:00:00Z", "en-US")).toBe("");
    expect(formatCmdCodeShortDate("not-a-date", "en-US")).toBe("");

    expect(
      formatCmdCodePeriodRange(
        "2026-12-01T12:00:00Z",
        "2026-12-31T12:00:00Z",
        true,
        "",
        labels,
        "en-US",
        title,
      ),
    ).toEqual({
      label: "12/01/2026 – 12/31/2026",
      title: "T:2026-12-01T12:00:00Z – T:2026-12-31T12:00:00Z",
      anchored: true,
    });

    expect(
      formatCmdCodePeriodRange("2026-12-01T12:00:00Z", null, true, "", labels, "en-US", title),
    ).toEqual({
      label: "From 12/01/2026",
      title: "T:2026-12-01T12:00:00Z",
      anchored: true,
    });
    expect(
      formatCmdCodePeriodRange(null, "2026-12-31T12:00:00Z", true, "", labels, "en-US", title),
    ).toEqual({
      label: "Until 12/31/2026",
      title: "T:2026-12-31T12:00:00Z",
      anchored: true,
    });
    expect(
      formatCmdCodePeriodRange(null, null, true, "2026-11-15T12:00:00Z", labels, "en-US", title),
    ).toEqual({
      label: "Before period sync · 11/15/2026",
      title: "T:2026-11-15T12:00:00Z",
      anchored: false,
    });
    expect(formatCmdCodePeriodRange(null, null, true, "", labels)).toEqual({
      label: "No billing period",
      title: "",
      anchored: false,
    });
    expect(formatCmdCodePeriodRange(null, null, false, "", labels)).toEqual({
      label: "Not synced",
      title: "",
      anchored: false,
    });
  });

  it("detects upstream usage errors from last_error or usage/summary failures", () => {
    expect(hasUpstreamUsageError(null)).toBe(false);
    expect(hasUpstreamUsageError({ plan: "individual-pro" })).toBe(false);
    expect(hasUpstreamUsageError({ plan: "individual-pro", last_error: "boom" })).toBe(true);
    expect(
      hasUpstreamUsageError({
        plan: "individual-pro",
        failures: ["models ok", "GET /v1/usage/summary: 503"],
      }),
    ).toBe(true);
    expect(
      hasUpstreamUsageError({ plan: "individual-pro", failures: ["billing/credits timeout"] }),
    ).toBe(false);
  });

  it("computes all-time tokens from prompt + completion only (excluding cache)", () => {
    expect(
      computeAllTimeTokens({
        prompt_tokens: 100,
        completion_tokens: 50,
      }),
    ).toBe(150);
    const withCache = makeAccount({
      prompt_tokens: 100,
      completion_tokens: 50,
      cache_read_tokens: 900,
      cache_write_tokens: 200,
    });
    expect(computeAllTimeTokens(withCache)).toBe(150);
  });

  it("formats timestamps with year and guards zero Go times", () => {
    expect(formatCmdCodeDateTimeWithYear("", "en-US")).toBe("");
    expect(formatCmdCodeDateTimeWithYear(null, "en-US")).toBe("");
    expect(formatCmdCodeDateTimeWithYear("0001-01-01T00:00:00Z", "en-US")).toBe("");
    expect(formatCmdCodeDateTimeWithYear("not-a-date", "en-US")).toBe("");
    expect(formatCmdCodeDateTimeWithYear("2026-12-15T10:20:30Z", "en-US")).toContain("2026");
  });

  it("normalizes global moat_credits and counts moat_credits dirty state", () => {
    expect(
      normalizeSettingsPayload({
        settings: {
          base_url: "https://api.commandcode.ai",
          zdr: "on",
          moat_credits: "passthrough",
          new_models_default: "expose",
        },
      }),
    ).toMatchObject({ moat_credits: "passthrough", zdr: "on" });
    expect(normalizeSettingsPayload({ moat_credits: "on" }).moat_credits).toBe("on");
    expect(normalizeSettingsPayload({ moat_credits: "invalid" }).moat_credits).toBe("passthrough");
    expect(normalizeSettingsPayload(null).moat_credits).toBe("passthrough");

    const snap: CmdCodeSettings = {
      base_url: "https://api.commandcode.ai",
      zdr: "off",
      moat_credits: "off",
      disable_session_identity: false,
      debug: false,
      new_models_default: "expose",
      exclude_models: [],
      expose_models: [],
    };
    expect(computeSettingsDirtyCount(snap, { ...snap, moat_credits: "on" })).toBe(1);
    expect(computeSettingsDirtyCount(snap, { ...snap, moat_credits: "passthrough" })).toBe(1);
  });

  it("maps plan_status to tone and keeps localized EN/VI keys synced without dead keys", () => {
    expect(formatCmdCodePlanStatusTone("active")).toBe("ok");
    expect(formatCmdCodePlanStatusTone("trialing")).toBe("ok");
    expect(formatCmdCodePlanStatusTone("past_due")).toBe("warn");
    expect(formatCmdCodePlanStatusTone("paused")).toBe("warn");
    expect(formatCmdCodePlanStatusTone("canceled")).toBe("bad");
    expect(formatCmdCodePlanStatusTone("unpaid")).toBe("bad");
    expect(formatCmdCodePlanStatusTone("mystery")).toBe("neutral");

    for (const s of ["active", "trialing", "past_due", "paused", "canceled", "unpaid"]) {
      const k = `cc.accounts.planStatusValue.${s}` as keyof typeof cmdcodeVi;
      expect(cmdcodeVi[k]).toBeTruthy();
      expect(cmdcodeEn[k]).toBeTruthy();
    }
    expect("cc.accounts.usage.tokensTotal" in cmdcodeVi).toBe(false);
    expect("cc.accounts.usage.errorsLastUsed" in cmdcodeVi).toBe(false);
  });
});
