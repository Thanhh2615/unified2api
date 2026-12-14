import { describe, expect, it } from "vitest";
import { chatgptModule } from "../index";
import {
  filterChatGPTAccounts,
  filterChatGPTLogs,
  filterChatGPTModels,
  formatChatGPTPlanLabel,
  isChatGPTModelExposed,
  resolveChatGPTStatusTone,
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
    expect(chatgptModule.tabs.map((tab) => tab.id)).toEqual(["overview", "accounts", "mirror", "models", "logs", "config"]);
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
});
