import { describe, expect, it, vi } from "vitest";
import { chatgptModule } from "../index";
import { chatgptApi } from "../api";
import { chatgptEn, chatgptVi } from "../i18n";
import {
  filterChatGPTAccounts,
  filterChatGPTLogs,
  filterChatGPTModels,
  formatChatGPTPlanLabel,
  isAccountCooling,
  isChatGPTModelExposed,
  resolveChatGPTStatusTone,
  runChatGPTBatchAction,
  toggleChatGPTModelExposure,
} from "../helpers";
import type { ChatGPTAccount, ChatGPTLogEntry, ChatGPTModel } from "../types";

const SAMPLE_ACCOUNTS: ChatGPTAccount[] = [
  {
    id: "cgpt-1",
    email: "plus-user@example.com",
    name: "Main Plus",
    plan: "plus",
    status: "active",
    enabled: true,
    token_masked: "eyJ...aaa",
    has_refresh_token: true,
    proxy: "socks5://127.0.0.1:1080",
    total_requests: 120,
    prompt_tokens: 4000,
    completion_tokens: 2000,
    fail_count: 0,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  },
  {
    id: "cgpt-2",
    email: "team@example.com",
    name: "Backup Team",
    plan: "team",
    status: "rate_limited",
    enabled: true,
    token_masked: "eyJ...bbb",
    has_refresh_token: false,
    total_requests: 8,
    prompt_tokens: 500,
    completion_tokens: 200,
    fail_count: 1,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  },
];

describe("ChatGPT UI module & helpers", () => {
  it("registers chatgpt in the unified free_mirror (Pools Account) group", () => {
    expect(chatgptModule.id).toBe("chatgpt");
    expect(chatgptModule.group).toBe("free_mirror");
    expect(chatgptModule.tabs.map((tab) => tab.id)).toEqual(["overview", "accounts", "models", "logs", "config"]);
  });

  it("formats status tones and plan labels cleanly without raw uppercase", () => {
    expect(resolveChatGPTStatusTone("active", true)).toBe("ok");
    expect(resolveChatGPTStatusTone("rate_limited", true)).toBe("warn");
    expect(resolveChatGPTStatusTone("error", true)).toBe("bad");
    expect(resolveChatGPTStatusTone("active", false)).toBe("neutral");
    expect(formatChatGPTPlanLabel("plus")).toBe("Plus");
    expect(formatChatGPTPlanLabel("team")).toBe("Team");
  });

  it("filters accounts, models, logs, and toggles exposure policy cleanly", () => {
    expect(
      filterChatGPTAccounts(SAMPLE_ACCOUNTS, { search: "1080", statusFilter: "active", planFilter: "plus" }),
    ).toHaveLength(1);
    expect(
      filterChatGPTAccounts(SAMPLE_ACCOUNTS, { search: "", statusFilter: "cooling", planFilter: "all" }),
    ).toHaveLength(1);

    const models: ChatGPTModel[] = [
      { id: "gpt-5", name: "GPT-5", plans: ["plus", "team"], context_window: 128000, exposed: true },
      { id: "gpt-4o-mini", name: "GPT-4o mini", plans: ["free", "plus"], context_window: 128000, exposed: true },
    ];
    expect(filterChatGPTModels(models, { search: "5", planFilter: "team" })).toHaveLength(1);
    expect(filterChatGPTModels(models, { search: "", planFilter: "free" })).toHaveLength(1);

    expect(isChatGPTModelExposed("gpt-5", "expose", ["gpt-5"], [])).toBe(false);
    expect(isChatGPTModelExposed("gpt-5", "hide", [], ["gpt-5"])).toBe(true);
    expect(toggleChatGPTModelExposure("gpt-5", false, "expose", [], [])).toEqual({
      exclude_models: ["gpt-5"],
      expose_models: [],
    });
    expect(toggleChatGPTModelExposure("gpt-5", true, "hide", [], [])).toEqual({
      exclude_models: [],
      expose_models: ["gpt-5"],
    });

    const logs: ChatGPTLogEntry[] = [
      { time: "10:00:00", level: "warn", message: "Cloudflare challenge retry" },
      { time: "10:01:00", level: "info", message: "Synced 2 accounts" },
    ];
    expect(filterChatGPTLogs(logs, "warn", "cloudflare")).toHaveLength(1);
  });

  it("supports dynamic subscription plans and memory/conversation admin API payloads", async () => {
    const baseAccount = SAMPLE_ACCOUNTS.at(0);
    if (!baseAccount) throw new Error("missing sample account");
    const dynamicPlanAccount: ChatGPTAccount = {
      ...baseAccount,
      plan: "self_serve_business_prolite",
    };
    expect(formatChatGPTPlanLabel("self_serve_business_prolite")).toBe("Business Pro Lite");
    expect(
      filterChatGPTAccounts([dynamicPlanAccount], {
        search: "prolite",
        statusFilter: "all",
        planFilter: "self_serve_business_prolite",
      }),
    ).toHaveLength(1);

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/conversations/clear") && method === "POST") {
        return {
          ok: true,
          status: 200,
          text: async () => JSON.stringify({ cleared: true, account: dynamicPlanAccount }),
        } as Response;
      }
      if (url.endsWith("/memory")) {
        const enabled = method === "PUT" ? Boolean(JSON.parse(String(init?.body)).enabled) : true;
        return {
          ok: true,
          status: 200,
          text: async () =>
            JSON.stringify({ memory_enabled: enabled, memory_opted_out: false, account: dynamicPlanAccount }),
        } as Response;
      }
      throw new Error(`unexpected request ${method} ${url}`);
    });
    vi.stubGlobal("fetch", fetchMock);
    try {
      const memory = await chatgptApi.getAccountMemory("cgpt/1");
      expect(memory.memory_enabled).toBe(true);
      expect(memory.account.plan).toBe("self_serve_business_prolite");
      expect(fetchMock).toHaveBeenNthCalledWith(
        1,
        "/api/providers/chatgpt/accounts/cgpt%2F1/memory",
        expect.objectContaining({ credentials: "same-origin" }),
      );

      const toggled = await chatgptApi.setAccountMemory("cgpt/1", false);
      expect(toggled.memory_enabled).toBe(false);
      expect(fetchMock).toHaveBeenNthCalledWith(
        2,
        "/api/providers/chatgpt/accounts/cgpt%2F1/memory",
        expect.objectContaining({ method: "PUT", body: JSON.stringify({ enabled: false }) }),
      );

      const cleared = await chatgptApi.clearAccountConversations("cgpt/1");
      expect(cleared.cleared).toBe(true);
      expect(fetchMock).toHaveBeenNthCalledWith(
        3,
        "/api/providers/chatgpt/accounts/cgpt%2F1/conversations/clear",
        expect.objectContaining({ method: "POST", body: "{}" }),
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("supports cooldown clear API, cooling detection/filter, batch runner, and VI/EN parity", async () => {
    const now = Date.parse("2026-12-29T12:00:00Z");
    const base = SAMPLE_ACCOUNTS[0];
    if (!base) throw new Error("missing sample account");
    const activeCooling: ChatGPTAccount = {
      ...base,
      id: "cgpt-cool",
      status: "active",
      cooldown_until: "2026-12-29T12:05:00Z",
      cooldown_reason: "upstream_429",
    };
    const expiredCooling: ChatGPTAccount = {
      ...base,
      id: "cgpt-exp",
      status: "active",
      cooldown_until: "2026-12-29T11:55:00Z",
    };
    const flagCooling: ChatGPTAccount = {
      ...base,
      id: "cgpt-flag",
      status: "active",
      cooldown_active: true,
    };
    expect(isAccountCooling(activeCooling, now)).toBe(true);
    expect(isAccountCooling(expiredCooling, now)).toBe(false);
    expect(isAccountCooling(flagCooling, now)).toBe(true);
    expect(isAccountCooling(base, now)).toBe(false);

    expect(
      filterChatGPTAccounts([base, activeCooling, expiredCooling, flagCooling], {
        search: "",
        statusFilter: "cooling",
        planFilter: "all",
        nowMs: now,
      }).map((a) => a.id),
    ).toEqual(["cgpt-cool", "cgpt-flag"]);

    expect(
      filterChatGPTAccounts([base, activeCooling, expiredCooling, flagCooling], {
        search: "",
        statusFilter: "active",
        planFilter: "all",
        nowMs: now,
      }).map((a) => a.id),
    ).toEqual(["cgpt-1", "cgpt-exp"]);

    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ ok: true, account: base }),
    }) as Response);
    vi.stubGlobal("fetch", fetchMock);
    try {
      const res = await chatgptApi.clearAccountCooldown("cgpt/cool");
      expect(res.ok).toBe(true);
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/providers/chatgpt/accounts/cgpt%2Fcool/cooldown/clear",
        expect.objectContaining({ method: "POST", body: "{}" }),
      );
    } finally {
      vi.unstubAllGlobals();
    }

    const progress: Array<{ done: number; total: number }> = [];
    const batchRes = await runChatGPTBatchAction(
      ["a1", "a2", "a3"],
      async (id) => {
        if (id === "a2") throw new Error("boom");
      },
      (done, total) => progress.push({ done, total }),
    );
    expect(batchRes).toEqual({
      succeeded: ["a1", "a3"],
      failed: [{ id: "a2", error: "boom" }],
    });
    expect(progress).toEqual([
      { done: 1, total: 3 },
      { done: 2, total: 3 },
      { done: 3, total: 3 },
    ]);

    expect(Object.keys(chatgptVi).sort()).toEqual(Object.keys(chatgptEn).sort());
  });
});
