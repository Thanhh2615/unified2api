import { describe, expect, it } from "vitest";
import { codebuddyModule } from "../index";
import {
  buildCodeBuddyAppealDraft,
  classifyCodeBuddySecret,
  extractCodeBuddyRequestId,
  filterCodeBuddyAccounts,
  filterCodeBuddyLogs,
  filterCodeBuddyModels,
  formatCodeBuddyRegionLabel,
  formatCodeBuddyProxyOption,
  isCodeBuddyRestrictedAccount,
  resolveCodeBuddyStatusTone,
  summarizeCodeBuddyQuota,
} from "../helpers";
import type { CodeBuddyAccount, CodeBuddyLogEntry, CodeBuddyModelItem } from "../types";

const SAMPLE_ACCOUNTS: CodeBuddyAccount[] = [
  {
    id: "cb-1",
    name: "Primary INTL",
    enabled: true,
    status: "active",
    region: "intl",
    auth_kind: "oauth",
    credential_masked: "eyJ...111",
    has_refresh_token: true,
    email: "dev@example.com",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    fail_count: 0,
    total_requests: 42,
    prompt_tokens: 1200,
    completion_tokens: 300,
    quota: { remaining: 250, total: 1000, used: 750 },
  },
  {
    id: "cb-2",
    name: "CN Pool",
    enabled: false,
    status: "cooldown",
    region: "cn",
    auth_kind: "api_key",
    credential_masked: "ck_...999",
    has_refresh_token: false,
    enterprise_id: "ent-77",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    fail_count: 2,
    total_requests: 5,
    prompt_tokens: 100,
    completion_tokens: 20,
    quota: { remaining: 50, total: 1000, used_pct: 95 },
  },
];

describe("CodeBuddy UI module & helpers", () => {
  it("registers codebuddy in the unified free_mirror (Pools Account) group", () => {
    expect(codebuddyModule.id).toBe("codebuddy");
    expect(codebuddyModule.group).toBe("free_mirror");
    expect(codebuddyModule.tabs.map((tab) => tab.id)).toEqual(["overview", "accounts", "mirror", "models", "logs", "config"]);
  });

  it("shows the shared proxy address without exposing credentials or URL metadata", () => {
    expect(formatCodeBuddyProxyOption({
      id: "proxy-8",
      url: "http://operator:test-password@192.0.2.8:49295/private?key=hidden",
      type: "static",
    })).toBe("http://192.0.2.8:49295 (static)");
    expect(formatCodeBuddyProxyOption({
      id: "proxy-9",
      url: "pool+socks5://***@[2001:db8::9]:1080#pool",
    })).toBe("socks5://[2001:db8::9]:1080");
    expect(formatCodeBuddyProxyOption({ id: "proxy-10", url: "invalid", type: "static" })).toBe("proxy-10 (static)");
    expect(
      formatCodeBuddyProxyOption(
        {
          id: "proxy-11",
          url: "http://***@14.224.147.195:46795",
          type: "static",
          country_code: "VN",
          ip_version: "ipv4",
          clean_score: 100,
          clean_level: "clean",
          latency_ms: 120,
          isp: "VNPT",
        },
        "vi",
      ),
    ).toBe("http://14.224.147.195:46795 (static) · VN · IPv4 · Sạch 100 · 120 ms · VNPT");
    expect(
      formatCodeBuddyProxyOption(
        {
          id: "proxy-12",
          url: "http://***@103.162.30.198:34210",
          ip_version: "ipv6",
          country_code: "VN",
        },
        "en",
      ),
    ).toContain("IPv6-only");
  });

  it("summarizes quota percentage and semantic tones", () => {
    expect(summarizeCodeBuddyQuota(undefined)).toEqual({
      hasData: false,
      remaining: 0,
      used: 0,
      total: 0,
      pct: 0,
      meterTone: "secondary",
    });
    expect(summarizeCodeBuddyQuota(SAMPLE_ACCOUNTS[0]?.quota)).toMatchObject({
      hasData: true,
      pct: 75,
      meterTone: "warn",
    });
    expect(summarizeCodeBuddyQuota(SAMPLE_ACCOUNTS[1]?.quota)).toMatchObject({
      hasData: true,
      pct: 95,
      meterTone: "bad",
    });
  });

  it("filters accounts, models, and logs accurately", () => {
    expect(resolveCodeBuddyStatusTone("active", true)).toBe("ok");
    expect(resolveCodeBuddyStatusTone("cooldown", true)).toBe("warn");
    expect(resolveCodeBuddyStatusTone("active", false)).toBe("neutral");
    expect(formatCodeBuddyRegionLabel("cn")).toBe("CN");
    expect(formatCodeBuddyRegionLabel("intl")).toBe("INTL");
    expect(formatCodeBuddyRegionLabel("both")).toBe("INTL / CN");

    expect(
      filterCodeBuddyAccounts(SAMPLE_ACCOUNTS, { search: "ent-77", statusFilter: "all", regionFilter: "cn" }),
    ).toHaveLength(1);
    expect(
      filterCodeBuddyAccounts(SAMPLE_ACCOUNTS, { search: "", statusFilter: "active", regionFilter: "all" }),
    ).toHaveLength(1);

    const models: CodeBuddyModelItem[] = [
      { id: "deepseek-v3", name: "DeepSeek V3", region: "cn", is_free: true, supports_tools: true, exposed: true },
      { id: "claude-opus-4", name: "Claude Opus", region: "intl", supports_reasoning: true, exposed: false },
      { id: "glm-5.4", name: "GLM-5.4", region: "both", supports_reasoning: true, exposed: true },
    ];
    expect(filterCodeBuddyModels(models, { search: "opus", capFilter: "reasoning", regionFilter: "intl" })).toHaveLength(1);
    expect(filterCodeBuddyModels(models, { search: "", capFilter: "free", regionFilter: "intl" })).toHaveLength(0);
    expect(filterCodeBuddyModels(models, { search: "glm", capFilter: "all", regionFilter: "intl" })).toHaveLength(1);
    expect(filterCodeBuddyModels(models, { search: "glm", capFilter: "all", regionFilter: "cn" })).toHaveLength(1);

    const logs: CodeBuddyLogEntry[] = [
      { time: "12:00:00", level: "info", message: "Refreshed quota" },
      { time: "12:01:00", level: "error", message: "Upstream 429 rate limit" },
    ];
    expect(filterCodeBuddyLogs(logs, "error", "429")).toHaveLength(1);
    expect(filterCodeBuddyLogs(logs, "info", "429")).toHaveLength(0);
  });

  it("classifies ck_ secrets as api_key and other credentials as oauth", () => {
    expect(classifyCodeBuddySecret("ck_abc123")).toBe("api_key");
    expect(classifyCodeBuddySecret("  ck_live_999  ")).toBe("api_key");
    expect(classifyCodeBuddySecret("eyJhbGciOiJIUzI1NiJ9.payload.sig")).toBe("oauth");
    expect(classifyCodeBuddySecret("cb_legacy_key")).toBe("oauth");
    expect(classifyCodeBuddySecret("sk-proj-123")).toBe("oauth");
  });

  it("identifies 11140 restricted accounts, extracts requestId, and formats appeal draft", () => {
    const baseAccount = SAMPLE_ACCOUNTS[0];
    if (!baseAccount) throw new Error("missing sample account");
    const restrictedAcc: CodeBuddyAccount = {
      ...baseAccount,
      id: "cb-restricted",
      name: "newnew261500@gmail.com",
      email: "newnew261500@gmail.com",
      user_id: "uid-11140",
      status: "restricted",
      last_error:
        '{"code":11140,"msg":"request illegal","requestId":"177c2afb2553937ea0c40c0647883866","displayMsg":{"en":"Your account has been restricted due to unusual activity"}}',
    };

    expect(resolveCodeBuddyStatusTone("restricted", true)).toBe("bad");
    expect(isCodeBuddyRestrictedAccount(restrictedAcc)).toBe(true);
    expect(isCodeBuddyRestrictedAccount(baseAccount)).toBe(false);
    expect(extractCodeBuddyRequestId(restrictedAcc.last_error)).toBe("177c2afb2553937ea0c40c0647883866");
    expect(extractCodeBuddyRequestId("plain error")).toBe("");

    expect(
      filterCodeBuddyAccounts([baseAccount, restrictedAcc], {
        search: "",
        statusFilter: "disabled",
        regionFilter: "all",
      }).map((a) => a.id),
    ).toEqual(["cb-restricted"]);

    const draft = buildCodeBuddyAppealDraft(restrictedAcc);
    expect(draft).toContain("newnew261500@gmail.com");
    expect(draft).toContain("uid-11140");
    expect(draft).toContain("177c2afb2553937ea0c40c0647883866");
    expect(draft).toContain("11140");
  });
});
