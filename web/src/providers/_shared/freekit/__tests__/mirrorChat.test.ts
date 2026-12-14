import { describe, expect, it } from "vitest";
import {
  API_CHAT_MIRROR_PROVIDER_IDS,
  appendMirrorChatDelta,
  buildMirrorChatApiMessages,
  isApiChatMirrorProviderId,
  loadMirrorChatStore,
  markMirrorChatError,
  MAX_STORED_MESSAGES_PER_PROVIDER,
  pickDefaultMirrorModel,
  saveMirrorChatStore,
  sliceMessagesForRetry,
  type MirrorChatMessage,
} from "../mirrorChat";
import type { FreeKitModelEntry } from "../types";

function makeMemoryStorage(initial?: Record<string, string>): Storage {
  const map = new Map<string, string>(Object.entries(initial ?? {}));
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, value);
    },
  };
}

describe("mirrorChat pure helpers", () => {
  it("picks a visible model first, preserves valid current selection, and falls back to first model", () => {
    const hiddenModel: FreeKitModelEntry = { id: "hidden-model", provider_id: "nvidia-nim", visible: false };
    const models: FreeKitModelEntry[] = [
      hiddenModel,
      { id: "llama-3.3-70b-versatile", provider_id: "nvidia-nim", visible: true },
      { id: "llama-3.1-8b-instant", provider_id: "nvidia-nim", visible: true },
    ];

    expect(pickDefaultMirrorModel(models, "")).toBe("llama-3.3-70b-versatile");
    expect(pickDefaultMirrorModel(models, "llama-3.1-8b-instant")).toBe("llama-3.1-8b-instant");
    expect(pickDefaultMirrorModel(models, "removed-model")).toBe("llama-3.3-70b-versatile");
    expect(pickDefaultMirrorModel([hiddenModel], "")).toBe("hidden-model");
    expect(pickDefaultMirrorModel([], "")).toBe("");
  });

  it("maps conversation messages to gateway API messages skipping empty error turns", () => {
    const history: MirrorChatMessage[] = [
      { id: "u1", role: "user", text: "Hello" },
      { id: "a1", role: "assistant", text: "Hi there!", meta: { durationMs: 120 } },
      { id: "u2", role: "user", text: "Try again" },
      { id: "a2", role: "assistant", text: "429 rate limited", meta: { isError: true } },
      { id: "u3", role: "user", text: "Now?" },
    ];

    expect(buildMirrorChatApiMessages(history)).toEqual([
      { role: "user", content: "Hello" },
      { role: "assistant", content: "Hi there!" },
      { role: "user", content: "Try again" },
      { role: "user", content: "Now?" },
    ]);
  });

  it("accumulates streaming text and reasoning deltas without mutating prior turns", () => {
    const initial: MirrorChatMessage[] = [
      { id: "u1", role: "user", text: "2+2?" },
      { id: "a1", role: "assistant", text: "", reasoning: "" },
    ];

    const step1 = appendMirrorChatDelta(initial, "a1", "", "Thinking...");
    const step2 = appendMirrorChatDelta(step1, "a1", "4", " done.");

    expect(initial[1]?.text).toBe("");
    expect(step2[1]?.reasoning).toBe("Thinking... done.");
    expect(step2[1]?.text).toBe("4");
  });

  it("marks assistant errors cleanly whether partial text arrived or not", () => {
    const emptyAssistant: MirrorChatMessage[] = [
      { id: "a1", role: "assistant", text: "" },
    ];
    const partialAssistant: MirrorChatMessage[] = [
      { id: "a1", role: "assistant", text: "Partial answer" },
    ];

    const err1 = markMirrorChatError(emptyAssistant, "a1", "provider disabled");
    const err2 = markMirrorChatError(partialAssistant, "a1", "stream interrupted");

    expect(err1[0]?.text).toBe("provider disabled");
    expect(err1[0]?.meta?.isError).toBe(true);
    expect(err2[0]?.text).toContain("Partial answer");
    expect(err2[0]?.text).toContain("stream interrupted");
    expect(err2[0]?.meta?.isError).toBe(true);
  });

  it("slices history up to the user message for both user and assistant retry clicks", () => {
    const history: MirrorChatMessage[] = [
      { id: "u1", role: "user", text: "first" },
      { id: "a1", role: "assistant", text: "reply 1" },
      { id: "u2", role: "user", text: "second" },
      { id: "a2", role: "assistant", text: "reply 2" },
    ];

    expect(sliceMessagesForRetry(history, 0).map((m) => m.id)).toEqual(["u1"]);
    expect(sliceMessagesForRetry(history, 1).map((m) => m.id)).toEqual(["u1"]);
    expect(sliceMessagesForRetry(history, 3).map((m) => m.id)).toEqual(["u1", "a1", "u2"]);
    expect(sliceMessagesForRetry(history, 99)).toEqual([]);
  });

  it("supports chatgpt, codebuddy, and all FreeKit API chat mirror providers in storage", () => {
    expect(API_CHAT_MIRROR_PROVIDER_IDS).toEqual([
      "openrouter",
      "cloudflare",
      "nvidia-nim",
      "codebuddy",
      "chatgpt",
    ]);
    expect(isApiChatMirrorProviderId("chatgpt")).toBe(true);
    expect(isApiChatMirrorProviderId("codebuddy")).toBe(true);
    expect(isApiChatMirrorProviderId("claude")).toBe(false);

    const storage = makeMemoryStorage();
    saveMirrorChatStore(
      {
        chatgpt: [{ id: "cg-1", role: "user", text: "Hi ChatGPT" }],
        codebuddy: [{ id: "cb-1", role: "user", text: "Hi CodeBuddy" }],
      },
      storage,
    );
    const loaded = loadMirrorChatStore(storage);
    expect(loaded["chatgpt"]).toEqual([{ id: "cg-1", role: "user", text: "Hi ChatGPT" }]);
    expect(loaded["codebuddy"]).toEqual([{ id: "cb-1", role: "user", text: "Hi CodeBuddy" }]);
  });

  it("persists and sanitizes per-provider chat history in sessionStorage with cap enforcement", () => {
    const storage = makeMemoryStorage();
    const many: MirrorChatMessage[] = Array.from(
      { length: MAX_STORED_MESSAGES_PER_PROVIDER + 12 },
      (_, i) => ({
        id: `m-${i}`,
        role: i % 2 === 0 ? "user" : "assistant",
        text: `msg ${i}`,
      }),
    );

    saveMirrorChatStore({ "nvidia-nim": many }, storage);
    const loaded = loadMirrorChatStore(storage);
    expect(loaded["nvidia-nim"]).toHaveLength(MAX_STORED_MESSAGES_PER_PROVIDER);
    expect(loaded["nvidia-nim"]?.[0]?.id).toBe("m-12");

    const corrupt = makeMemoryStorage({ u2a_free_mirror_chat_v1: "{not-json" });
    expect(loadMirrorChatStore(corrupt)).toEqual({});

    const malformed = makeMemoryStorage({
      u2a_free_mirror_chat_v1: JSON.stringify({
        "nvidia-nim": [
          { id: "ok-1", role: "user", text: "valid" },
          { id: 123, role: "system", text: "invalid" },
        ],
        unknown_provider: [{ id: "x", role: "user", text: "skip" }],
      }),
    });
    expect(loadMirrorChatStore(malformed)).toEqual({
      "nvidia-nim": [{ id: "ok-1", role: "user", text: "valid" }],
    });
  });
});
