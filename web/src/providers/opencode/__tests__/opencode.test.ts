import { describe, expect, it } from "vitest";
import {
  buildAnonymousBackoffPayload,
  buildPlaygroundTemplate,
  classifyProxyCheckResponse,
  computeReadinessChecks,
  filterLogEvents,
  formatDraftProxyDisplay,
  formatLogFields,
  localizeAvailabilityReason,
  localizeProxyReason,
  localizeRotationReason,
  mergeLogEvents,
  normalizePromptEnvironmentPayload,
  normalizeRotationSnapshot,
  resolveBulkProxyCopyLines,
  runConcurrentQueue,
  statusCodeTone,
  validateOAuthVerificationUrl,
} from "../helpers";
import { opencodeEn, opencodeVi } from "../i18n";
import { OpenCodeLogStore, type EventSourceLike } from "../logStore";
import type { OpenCodeLogEvent } from "../types";

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;

describe("opencode pure helpers", () => {
  it("normalizeRotationSnapshot handles Go nil slices and maps safely", () => {
    const raw = {
      first_output_seconds: 15,
      groups: [
        {
          id: "sota",
          alias: "sota",
          current: "",
          order: null,
          available: null,
          paused: null,
          switches: null,
        },
        {
          id: "sweet",
          alias: "sweet",
          current: "gpt-5",
          order: ["gpt-5"],
          available: { "gpt-5": true },
          paused: null,
          switches: null,
        },
      ],
      attempts: null,
    };
    const norm = normalizeRotationSnapshot(raw);
    expect(norm.first_output_seconds).toBe(15);
    expect(norm.groups).toHaveLength(2);
    expect(norm.groups[0]?.order).toEqual([]);
    expect(norm.groups[0]?.available).toEqual({});
    expect(norm.groups[0]?.paused).toEqual({});
    expect(norm.groups[0]?.switches).toEqual([]);
    expect(norm.attempts).toEqual([]);
  });

  it("mergeLogEvents deduplicates by sequence and bounds to maxSize", () => {
    const mk = (seq: number, message: string): OpenCodeLogEvent => ({
      sequence: seq,
      time: `2026-12-08T10:00:${String(seq % 60).padStart(2, "0")}Z`,
      level: "info",
      component: "gateway",
      message,
    });
    const initial = [mk(1, "one"), mk(2, "two"), mk(3, "three")];
    const incoming = [mk(2, "two-dup"), mk(3, "three-dup"), mk(4, "four"), mk(5, "five")];
    const merged = mergeLogEvents(initial, incoming, 4);
    expect(merged.map((e) => e.sequence)).toEqual([2, 3, 4, 5]);
    expect(merged[0]?.message).toBe("two-dup");
  });

  it("filterLogEvents filters by level, component, query and slices last maxDisplay", () => {
    const events: OpenCodeLogEvent[] = [
      { sequence: 1, time: "2026-12-08T10:00:01Z", level: "info", component: "gateway", message: "started" },
      { sequence: 2, time: "2026-12-08T10:00:02Z", level: "warn", component: "proxy", message: "timeout", fields: { node: "p1" } },
      { sequence: 3, time: "2026-12-08T10:00:03Z", level: "warn", component: "proxy", message: "retry", fields: { node: "p2" } },
      { sequence: 4, time: "2026-12-08T10:00:04Z", level: "error", component: "auth", message: "denied" },
    ];
    expect(filterLogEvents(events, { level: "warn", component: "prox", query: "p2" })).toHaveLength(1);
    expect(filterLogEvents(events, {}, 2).map((e) => e.sequence)).toEqual([3, 4]);
  });

  it("formatLogFields produces compact readable key=value pairs without empty braces", () => {
    expect(formatLogFields(undefined)).toBe("");
    expect(formatLogFields({})).toBe("");
    expect(formatLogFields({ status: 200, model: "claude-sonnet" })).toBe("status=200 model=claude-sonnet");
  });

  it("validateOAuthVerificationUrl strictly allows only https://opencode.ai without credentials", () => {
    expect(validateOAuthVerificationUrl("https://opencode.ai/device?code=ABCD")).toBe(
      "https://opencode.ai/device?code=ABCD",
    );
    expect(validateOAuthVerificationUrl("/device")).toBe("https://opencode.ai/device");
    expect(validateOAuthVerificationUrl("http://opencode.ai/device")).toBeNull();
    expect(validateOAuthVerificationUrl("https://evil.example/device")).toBeNull();
    expect(validateOAuthVerificationUrl("https://user:pass@opencode.ai/device")).toBeNull();
    expect(validateOAuthVerificationUrl("javascript:alert(1)")).toBeNull();
  });

  it("formatDraftProxyDisplay masks credentials as ***@ without percent-encoding and validates schemes", () => {
    expect(formatDraftProxyDisplay("direct", "Invalid")).toBe("direct");
    expect(formatDraftProxyDisplay("direct4", "Invalid")).toBe("direct4");
    expect(formatDraftProxyDisplay("direct#pool", "Invalid")).toBe("Invalid");
    expect(formatDraftProxyDisplay("http://alice:secret@1.2.3.4:8080", "Invalid")).toBe(
      "http://***@1.2.3.4:8080",
    );
    expect(formatDraftProxyDisplay("pool+socks5://u:p@proxy.local:1080", "Invalid")).toBe(
      "socks5://***@proxy.local:1080#pool",
    );
    expect(formatDraftProxyDisplay("ftp://1.2.3.4:21", "Invalid")).toBe("Invalid");
  });

  it("classifyProxyCheckResponse validates ok/state contract and preserves status and latency", () => {
    expect(
      classifyProxyCheckResponse({
        ok: true,
        state: "available",
        reason: "ok",
        latency_ms: 42.6,
        status: 200,
      }),
    ).toEqual({
      state: "available",
      reason: "ok",
      latency_ms: 43,
      status: 200,
    });

    expect(
      classifyProxyCheckResponse({
        ok: false,
        state: "unavailable",
        reason: "proxy_unreachable",
        latency_ms: 1200,
      }),
    ).toEqual({
      state: "unavailable",
      reason: "proxy_unreachable",
      latency_ms: 1200,
      status: null,
    });

    // Mismatched ok/state -> inconclusive invalid_response
    expect(
      classifyProxyCheckResponse({
        ok: false,
        state: "available",
        reason: "ok",
        latency_ms: 10,
      }),
    ).toEqual({
      state: "inconclusive",
      reason: "invalid_response",
      latency_ms: null,
      status: null,
    });
  });

  it("runConcurrentQueue processes all items beyond 20 with bounded concurrency and respects AbortSignal", async () => {
    const items = Array.from({ length: 25 }, (_, i) => i);
    let active = 0;
    let maxActive = 0;
    const done: number[] = [];
    await runConcurrentQueue(items, 4, async (item) => {
      active++;
      maxActive = Math.max(maxActive, active);
      await new Promise((r) => setTimeout(r, 2));
      done.push(item);
      active--;
    });
    expect(done).toHaveLength(25);
    expect(maxActive).toBeLessThanOrEqual(4);

    // Abort stops remaining items
    const controller = new AbortController();
    const partial: number[] = [];
    await runConcurrentQueue(
      items,
      2,
      async (item) => {
        partial.push(item);
        if (partial.length >= 3) controller.abort();
        await new Promise((r) => setTimeout(r, 2));
      },
      controller.signal,
    );
    expect(partial.length).toBeLessThan(25);
  });

  it("localizes availability, rotation, and proxy reasons without leaking raw snake_case", () => {
    const tVi = (k: string) => (opencodeVi as Record<string, string>)[k] ?? k;
    expect(localizeAvailabilityReason("passive_traffic_succeeded", tVi)).not.toContain("_");
    expect(localizeRotationReason("quota_or_rate_limit", tVi)).not.toContain("_");
    expect(localizeProxyReason("proxy_unreachable", tVi)).not.toContain("_");
  });

  it("statusCodeTone classifies HTTP status codes semantically", () => {
    expect(statusCodeTone("200")).toBe("ok");
    expect(statusCodeTone(302)).toBe("ok");
    expect(statusCodeTone("429")).toBe("warn");
    expect(statusCodeTone(502)).toBe("bad");
    expect(statusCodeTone("other")).toBe("neutral");
  });

  it("buildPlaygroundTemplate builds exact request shapes for chat, responses, and anthropic", () => {
    expect(buildPlaygroundTemplate("chat", "m1", "hi")).toEqual({
      model: "m1",
      messages: [{ role: "user", content: "hi" }],
    });
    expect(buildPlaygroundTemplate("responses", "m1", "hi")).toEqual({
      model: "m1",
      input: "hi",
    });
    expect(buildPlaygroundTemplate("anthropic", "m1", "hi")).toEqual({
      model: "m1",
      max_tokens: 512,
      messages: [{ role: "user", content: "hi" }],
    });
  });

  it("computeReadinessChecks evaluates all 4 steps accurately", () => {
    const { steps, allReady } = computeReadinessChecks(
      {
        server_keys: [{ id: "1", display: "sk-***" }],
        zen_keys: [],
        go_keys: [],
        anonymous: true,
      } as never,
      {
        resources: {
          proxies: [{ index: 0, address: "direct", healthy: true, checking: false, zen_keys: 0, go_keys: 0, anonymous: true }],
          keys: [],
          anonymous: true,
          models: { zen: 1, go: 0, total: 1, exposed: 1, updated_at: "2026-12-08T10:00:00Z", stale: false },
          metadata: { ready: true, models: 1, stale: false },
        },
      } as never,
    );
    expect(steps).toHaveLength(4);
    expect(allReady).toBe(true);
  });

  it("computeReadinessChecks treats embedded mode server_key as Hub-managed ready even when server_keys is empty", () => {
    const embeddedViaWebui = computeReadinessChecks(
      {
        server_keys: [],
        zen_keys: [],
        go_keys: [],
        anonymous: true,
        webui: { enabled: false, listen: "", username: "", session_ttl_minutes: 720 },
      } as never,
      {
        resources: {
          proxies: [{ index: 0, address: "direct", healthy: true, checking: false, zen_keys: 0, go_keys: 0, anonymous: true }],
          keys: [],
          anonymous: true,
          models: { zen: 1, go: 0, total: 1, exposed: 1, updated_at: "2026-12-08T10:00:00Z", stale: false },
          metadata: { ready: true, models: 1, stale: false },
        },
      } as never,
    );
    const serverKeyStep = embeddedViaWebui.steps.find((s) => s.id === "server_key");
    expect(serverKeyStep?.done).toBe(true);
    expect(serverKeyStep?.hubManaged).toBe(true);
    expect(embeddedViaWebui.allReady).toBe(true);

    const embeddedFlag = computeReadinessChecks(
      {
        embedded: true,
        server_keys: [],
        zen_keys: [],
        go_keys: [],
        anonymous: true,
      } as never,
      {
        resources: {
          proxies: [{ index: 0, address: "direct", healthy: true, checking: false, zen_keys: 0, go_keys: 0, anonymous: true }],
          keys: [],
          anonymous: true,
          models: { zen: 1, go: 0, total: 1, exposed: 1, updated_at: "2026-12-08T10:00:00Z", stale: false },
          metadata: { ready: true, models: 1, stale: false },
        },
      } as never,
    );
    expect(embeddedFlag.steps.find((s) => s.id === "server_key")?.done).toBe(true);
    expect(embeddedFlag.steps.find((s) => s.id === "server_key")?.hubManaged).toBe(true);
  });

  it("computeReadinessChecks detects active Go or Zen OAuth connections as ready upstream lanes", () => {
    const baseCfg = {
      embedded: true,
      server_keys: [],
      zen_keys: [],
      go_keys: [],
      anonymous: false,
    } as never;
    const baseMon = {
      resources: {
        proxies: [{ index: 0, address: "direct", healthy: true, checking: false, zen_keys: 0, go_keys: 0, anonymous: false }],
        keys: [],
        anonymous: false,
        models: { zen: 0, go: 3, total: 3, exposed: 3, updated_at: "2026-12-08T10:00:00Z", stale: false },
        metadata: { ready: true, models: 3, stale: false },
      },
    } as never;

    const noOAuth = computeReadinessChecks(baseCfg, baseMon);
    expect(noOAuth.steps.find((s) => s.id === "upstream")?.done).toBe(false);

    const withGoOAuth = computeReadinessChecks(baseCfg, baseMon, {
      go: {
        connected: true,
        account: {
          email: "ops@example.com",
          organization: "org-1",
          expires_at: "2026-12-10T00:00:00Z",
          models: 3,
          needs_login: false,
        },
      },
    });
    expect(withGoOAuth.steps.find((s) => s.id === "upstream")?.done).toBe(true);
    expect(withGoOAuth.allReady).toBe(true);

    const withExpiredOAuth = computeReadinessChecks(baseCfg, baseMon, {
      go: {
        connected: true,
        account: {
          email: "ops@example.com",
          organization: "org-1",
          expires_at: "2026-12-01T00:00:00Z",
          models: 0,
          needs_login: true,
        },
      },
      zen: { connected: false },
    });
    expect(withExpiredOAuth.steps.find((s) => s.id === "upstream")?.done).toBe(false);
  });

  it("normalizePromptEnvironmentPayload and buildAnonymousBackoffPayload handle empty and valid shapes", () => {
    expect(normalizePromptEnvironmentPayload({})).toBeUndefined();
    expect(normalizePromptEnvironmentPayload(null)).toBeUndefined();
    expect(normalizePromptEnvironmentPayload({ platform: "linux" })).toEqual({ platform: "linux" });

    expect(buildAnonymousBackoffPayload({ threshold: "", baseHours: "", maxHours: "" })).toBeNull();
    expect(
      buildAnonymousBackoffPayload({ threshold: "6", baseHours: "2", maxHours: "24" }),
    ).toEqual({ threshold: 6, base_hours: 2, max_hours: 24 });
  });

  it("OpenCodeLogStore keeps SSE stream alive across unsubscribe, bounds to 500 events, and buffers while paused", () => {
    class MockEventSource implements EventSourceLike {
      readyState = 1;
      closed = false;
      private handlers = new Map<string, Set<EventListener>>();

      addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
        if (typeof listener !== "function") return;
        const set = this.handlers.get(type) ?? new Set();
        set.add(listener);
        this.handlers.set(type, set);
      }
      removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
        if (typeof listener !== "function") return;
        this.handlers.get(type)?.delete(listener);
      }
      close(): void {
        this.closed = true;
        this.readyState = 2;
      }
      emit(type: string, data?: unknown): void {
        const evt = { data: data !== undefined ? JSON.stringify(data) : "" } as unknown as Event;
        for (const fn of this.handlers.get(type) ?? []) {
          fn(evt);
        }
      }
    }

    const created: MockEventSource[] = [];
    const store = new OpenCodeLogStore({
      urlFactory: () => "/api/providers/opencode/logs/stream",
      createSource: () => {
        const src = new MockEventSource();
        created.push(src);
        return src;
      },
      maxEvents: 500,
    });

    let notifications = 0;
    const unsub = store.subscribe(() => {
      notifications += 1;
    });
    store.ensureConnected();
    store.ensureConnected(); // idempotent while open
    expect(created).toHaveLength(1);
    expect(store.getSnapshot().connected).toBe(true);

    const src = created[0];
    expect(src).toBeDefined();

    // Unsubscribing (simulating tab switch) MUST NOT close stream or drop incoming events
    unsub();
    src?.emit("log", {
      sequence: 1,
      time: "2026-12-08T10:00:01Z",
      level: "info",
      component: "gateway",
      message: "first",
    });
    expect(src?.closed).toBe(false);
    expect(store.getSnapshot().events).toHaveLength(1);

    // Pause buffers incoming events and flushes on resume without loss
    store.setPaused(true);
    src?.emit("log", {
      sequence: 2,
      time: "2026-12-08T10:00:02Z",
      level: "warn",
      component: "proxy",
      message: "while-paused",
    });
    expect(store.getSnapshot().events).toHaveLength(1);
    expect(store.getSnapshot().bufferedCount).toBe(1);

    store.setPaused(false);
    expect(store.getSnapshot().events.map((e) => e.sequence)).toEqual([1, 2]);
    expect(store.getSnapshot().bufferedCount).toBe(0);

    // Ring buffer caps at 500 events
    for (let seq = 3; seq <= 520; seq++) {
      src?.emit("log", {
        sequence: seq,
        time: "2026-12-08T10:00:03Z",
        level: "info",
        component: "core",
        message: `msg-${seq}`,
      });
    }
    expect(store.getSnapshot().events).toHaveLength(500);
    expect(store.getSnapshot().events[0]?.sequence).toBe(21);
    expect(store.getSnapshot().events[499]?.sequence).toBe(520);

    // Clear resets buffer
    store.clear();
    expect(store.getSnapshot().events).toHaveLength(0);
    expect(notifications).toBeGreaterThanOrEqual(1);
    store.disconnect();
    expect(src?.closed).toBe(true);
  });

  it("resolveBulkProxyCopyLines copies drafts and unmasked proxies immediately and maps revealed credentials by saved index", () => {
    const saved = [
      { id: "p0", display: "http://***@1.2.3.4:8080" },
      { id: "p1", display: "socks5://5.6.7.8:1080" },
      { id: "p2", display: "direct" },
    ];
    const targets = [
      { input: { id: "p1" }, display: "socks5://5.6.7.8:1080" },
      { input: { value: "http://draft:pw@9.9.9.9:3128" }, display: "http://***@9.9.9.9:3128" },
    ];
    expect(resolveBulkProxyCopyLines(targets, saved)).toEqual({
      lines: ["socks5://5.6.7.8:1080", "http://draft:pw@9.9.9.9:3128"],
      needsReveal: false,
    });

    const maskedTargets = [
      { input: { id: "p0" }, display: "http://***@1.2.3.4:8080" },
      { input: { id: "p2" }, display: "direct" },
      { input: { value: "http://draft:pw@9.9.9.9:3128" }, display: "http://***@9.9.9.9:3128" },
    ];
    expect(resolveBulkProxyCopyLines(maskedTargets, saved)).toEqual({
      lines: ["http://***@1.2.3.4:8080", "direct", "http://draft:pw@9.9.9.9:3128"],
      needsReveal: true,
    });

    const revealed = ["http://alice:secret@1.2.3.4:8080", "socks5://5.6.7.8:1080", "direct"];
    expect(resolveBulkProxyCopyLines(maskedTargets, saved, revealed)).toEqual({
      lines: ["http://alice:secret@1.2.3.4:8080", "direct", "http://draft:pw@9.9.9.9:3128"],
      needsReveal: false,
    });
  });

  it("opencode i18n tables have exact vi/en parity and zero CJK characters", () => {
    const viKeys = Object.keys(opencodeVi).sort();
    const enKeys = Object.keys(opencodeEn).sort();
    expect(viKeys).toEqual(enKeys);
    for (const k of viKeys) {
      expect(CJK_RE.test(opencodeVi[k as keyof typeof opencodeVi])).toBe(false);
      expect(CJK_RE.test(opencodeEn[k as keyof typeof opencodeEn])).toBe(false);
    }
  });
});
