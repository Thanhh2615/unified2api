import { describe, expect, it } from "vitest";
import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { I18nProvider } from "../../../i18n";
import { ToastProvider } from "../../../components/Toast";
import {
  buildAnonymousBackoffPayload,
  buildOpenCodePutPayload,
  buildPlaygroundTemplate,
  classifyProxyCheckResponse,
  computeReadinessChecks,
  filterLogEvents,
  formatDraftProxyDisplay,
  formatLogEventDetailText,
  formatLogFieldEntries,
  formatLogFields,
  formatLogFieldsPreview,
  localizeAvailabilityReason,
  localizeProxyReason,
  localizeRateLimitReason,
  localizeRotationReason,
  matchesProxyPoolFilter,
  mergeLogEvents,
  normalizePromptEnvironmentPayload,
  normalizeProxyLookupKey,
  normalizeRotationSnapshot,
  persistSavedSecretRemoval,
  resolveBulkProxyCopyLines,
  resolveProxyOperationalInfo,
  runConcurrentQueue,
  serializeLogEventLine,
  statusCodeTone,
  summarizeProxyPoolCounts,
  summarizeRotationGroup,
  mergeRotationLiveState,
  validateOAuthVerificationUrl,
} from "../helpers";
import { opencodeEn, opencodeVi } from "../i18n";
import { opencodeModule } from "../index";
import { getProviderModules, registerProviderModules } from "../../registry";
import { OpenCodeLogStore, type EventSourceLike } from "../logStore";
import { ProxiesPanel } from "../components/ProxiesPanel";
import { OpenCodeConfigPage } from "../pages/ConfigPage";
import { ConfigRuntimeTabs } from "../pages/ConfigRuntimeTabs";
import { DiagnosticsLedgerTab, DiagnosticsLogsTab } from "../pages/DiagnosticsObservabilityTabs";
import { OpenCodeOverviewPage } from "../pages/OverviewPage";
import { OverviewRuntimePanels } from "../pages/OverviewRuntimePanels";
import { OpenCodeQuotasPage } from "../pages/QuotasPage";
import type { OpenCodeConfigPutPayload, OpenCodeConfigView, OpenCodeLogEvent } from "../types";

function renderWithProviders(node: ReactNode): string {
  const prevModules = [...getProviderModules()];
  registerProviderModules([opencodeModule]);
  try {
    return renderToStaticMarkup(
      createElement(I18nProvider, null, createElement(ToastProvider, null, node)),
    );
  } finally {
    registerProviderModules(prevModules);
  }
}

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

  it("distinguishes configured current, cooldown and routable models", () => {
    const now = Date.parse("2026-12-08T10:00:00Z");
    const [group] = normalizeRotationSnapshot({ groups: [{
      id: "sota", current: "old", order: ["old", "cool", "ready"],
      available: { cool: true, ready: true, removed: true },
      paused: { cool: "2026-12-08T11:00:00Z" },
    }] }).groups;
    if (!group) throw new Error("Missing fixture group");
    expect(summarizeRotationGroup(group, now)).toEqual({ currentState: "unavailable", readyCount: 1 });
    expect(summarizeRotationGroup({ ...group, current: "cool" }, now)).toEqual({ currentState: "paused", readyCount: 1 });
    expect(summarizeRotationGroup({ ...group, current: "ready" }, now)).toEqual({ currentState: "ready", readyCount: 1 });
    expect(summarizeRotationGroup({ ...group, current: "removed", order: [] }, now)).toEqual({ currentState: "waiting", readyCount: 0 });
  });

  it("adopts live availability without discarding pending alias and order edits", () => {
    const draft = normalizeRotationSnapshot({ first_output_seconds: 20, groups: [{ id: "sota", alias: "draft", order: ["second", "first"], available: { first: true } }] });
    const live = normalizeRotationSnapshot({ first_output_seconds: 15, groups: [{ id: "sota", alias: "saved", order: ["first", "second"], current: "second", available: { second: true } }] });
    expect(mergeRotationLiveState(draft, live)).toEqual({
      ...live,
      first_output_seconds: 20,
      groups: [{ ...live.groups[0], alias: "draft", order: ["second", "first"] }],
    });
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

    // Server reset event clears high-sequence buffer so restarted low sequences survive
    for (let seq = 101; seq <= 600; seq++) {
      src?.emit("log", {
        sequence: seq,
        time: "2026-12-08T10:00:04Z",
        level: "info",
        component: "core",
        message: `old-${seq}`,
      });
    }
    expect(store.getSnapshot().events).toHaveLength(500);
    src?.emit("reset", { message: "log sequence restarted" });
    expect(store.getSnapshot().events).toHaveLength(0);
    src?.emit("log", {
      sequence: 1,
      time: "2026-12-08T10:05:00Z",
      level: "info",
      component: "core",
      message: "after-restart",
    });
    expect(store.getSnapshot().events.map((e) => e.message)).toEqual(["after-restart"]);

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

  it("buildOpenCodePutPayload preserves embedded/standalone shape and applies secret overrides", () => {
    const baseCfg: OpenCodeConfigView = {
      embedded: true,
      listen: "127.0.0.1:8080",
      server_keys: [{ id: "sk1", display: "sk***1" }],
      zen_keys: [{ id: "zk1", display: "zen***1" }],
      go_keys: [{ id: "gk1", display: "go***1" }],
      anonymous: true,
      keys_direct: true,
      warp: { enabled: true, pool_size: 4, stack: "dual", proxy_fallback: true, source_ipv6: "2001:db8::1" },
      proxies: [
        { id: "p1", display: "http://1.1.1.1:80" },
        { id: "p2", display: "socks5://2.2.2.2:1080" },
      ],
      proxyfile: "/tmp/proxies.txt",
      proxy_bindings: { "123": "p1" },
      upstream: {
        zen: "https://zen.example",
        go: "https://go.example",
        anonymous: "https://anon.example",
        prompt_environment: { platform: "linux" },
      },
      retry: {
        max_attempts: 5,
        timeout_seconds: 30,
        stream_resume_enabled: true,
        stream_resume_max_attempts: 2,
        stream_resume_timeout: 45,
      },
      models: {
        refresh_seconds: 180,
        protocols: { m1: "openai" },
        aliases: { a1: "m1" },
        strip_free_suffix: true,
        free_only: false,
        active_probes: true,
        anonymous_backoff: { threshold: 3, base_hours: 2, max_hours: 12 },
      },
      performance: {
        max_idle_conns: 50,
        max_idle_conns_per_host: 10,
        max_conns_per_host: 25,
        idle_conn_timeout_seconds: 60,
        connect_timeout_seconds: 10,
        failure_cooldown_seconds: 30,
        attempt_timeout_seconds: 20,
        first_event_timeout_seconds: 5,
        stream_idle_timeout_seconds: 15,
        max_anonymous_exits: 4,
        free_tier_block_seconds: 120,
      },
      logging: { level: "debug", ring_size: 500, file_path: "oc.log", dump_request_bodies: true },
      prefer: "zen",
      reasoning: { effort: "high", effort_by_model: { m1: "medium" } },
      webui: { enabled: false, listen: "127.0.0.1:0", username: "admin", session_ttl_minutes: 60 },
      effective: { listen: "127.0.0.1:8080", webui_listen: "", webui_enabled: false },
    };

    const embeddedPayload = buildOpenCodePutPayload(baseCfg, {
      proxies: [{ id: "p2" }],
    });
    expect(embeddedPayload.listen).toBeUndefined();
    expect(embeddedPayload.server_keys).toBeUndefined();
    expect(embeddedPayload.proxies).toEqual([{ id: "p2" }]);
    expect(embeddedPayload.zen_keys).toEqual([{ id: "zk1" }]);
    expect(embeddedPayload.upstream.prompt_environment).toEqual({ platform: "linux" });
    expect(embeddedPayload.models.anonymous_backoff).toEqual({ threshold: 3, base_hours: 2, max_hours: 12 });

    const standalonePayload = buildOpenCodePutPayload(
      {
        ...baseCfg,
        embedded: false,
        webui: { ...baseCfg.webui, enabled: true, listen: "127.0.0.1:8081" },
      },
      { server_keys: [] },
    );
    expect(standalonePayload.listen).toBe("127.0.0.1:8080");
    expect(standalonePayload.server_keys).toEqual([]);
  });

  it("persistSavedSecretRemoval immediately saves deletions via getConfig + putConfig and propagates errors", async () => {
    const serverCfg: OpenCodeConfigView = {
      embedded: true,
      listen: "127.0.0.1:8080",
      server_keys: [{ id: "sk1", display: "sk***1" }],
      zen_keys: [{ id: "zk1", display: "zen***1" }, { id: "zk2", display: "zen***2" }],
      go_keys: [{ id: "gk1", display: "go***1" }],
      anonymous: false,
      keys_direct: false,
      warp: { enabled: false, pool_size: 2, stack: "ipv6" },
      proxies: [
        { id: "p1", display: "http://1.1.1.1:80" },
        { id: "p2", display: "http://2.2.2.2:80" },
        { id: "p3", display: "socks5://3.3.3.3:1080" },
      ],
      proxyfile: "",
      upstream: { zen: "https://zen", go: "https://go", anonymous: "https://anon" },
      retry: { max_attempts: 3, timeout_seconds: 60 },
      models: { refresh_seconds: 300 },
      performance: {
        max_idle_conns: 100,
        max_idle_conns_per_host: 20,
        max_conns_per_host: 0,
        idle_conn_timeout_seconds: 90,
        connect_timeout_seconds: 15,
        failure_cooldown_seconds: 60,
        attempt_timeout_seconds: 60,
      },
      logging: { level: "info", ring_size: 2000 },
      prefer: "go",
      webui: { enabled: false, listen: "", username: "admin", session_ttl_minutes: 1440 },
      effective: { listen: "127.0.0.1:8080", webui_listen: "", webui_enabled: false },
    };

    const captured: OpenCodeConfigPutPayload[] = [];
    const res = await persistSavedSecretRemoval({
      bucket: "proxies",
      removeIds: ["p1", "p3"],
      getConfig: async () => serverCfg,
      putConfig: async (payload) => {
        captured.push(payload);
        return {
          result: {},
          config: { ...serverCfg, proxies: [{ id: "p2", display: "http://2.2.2.2:80" }] },
        };
      },
    });

    expect(captured).toHaveLength(1);
    expect(captured[0]?.proxies).toEqual([{ id: "p2" }]);
    expect(captured[0]?.zen_keys).toEqual([{ id: "zk1" }, { id: "zk2" }]);
    expect(res?.config.proxies.map((p) => p.id)).toEqual(["p2"]);

    // No-op when removeIds is empty
    let getCalled = 0;
    expect(
      await persistSavedSecretRemoval({
        bucket: "proxies",
        removeIds: [],
        getConfig: async () => {
          getCalled++;
          return serverCfg;
        },
        putConfig: async () => ({ result: {}, config: serverCfg }),
      }),
    ).toBeNull();
    expect(getCalled).toBe(0);

    // No PUT when target ID does not exist on server
    let putCalled = 0;
    const noopRes = await persistSavedSecretRemoval({
      bucket: "zen_keys",
      removeIds: ["missing-id"],
      getConfig: async () => serverCfg,
      putConfig: async () => {
        putCalled++;
        return { result: {}, config: serverCfg };
      },
    });
    expect(putCalled).toBe(0);
    expect(noopRes?.config).toEqual(serverCfg);

    // Rejects cleanly when backend rejects deletion (so UI will not fake-delete)
    await expect(
      persistSavedSecretRemoval({
        bucket: "proxies",
        removeIds: ["p2"],
        getConfig: async () => serverCfg,
        putConfig: async () => {
          throw new Error("proxy_bindings references unknown proxy");
        },
      }),
    ).rejects.toThrow("proxy_bindings references unknown proxy");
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

  it("resolveProxyOperationalInfo classifies blacklisted, cooldown, 403-blocked, and check-die proxies deterministically", () => {
    const nowMs = Date.parse("2026-12-14T11:00:00Z");

    // 1. Daily 429 blacklist entry (from GET /proxies/blacklist)
    const dailyBlacklisted = resolveProxyOperationalInfo({
      checkState: "available",
      blacklistEntry: {
        id: "fp1",
        proxy: "http://***@1.1.1.1:8080",
        host: "1.1.1.1",
        reason: "body:daily_limit",
        model: "deepseek-v4.1-flash-free",
        day: "2026-12-14",
        hits: 2,
        blacklisted_at: "2026-12-14T10:00:00Z",
        expires_at: "2026-12-15T00:01:30Z",
      },
      nowMs,
    });
    expect(dailyBlacklisted.exclusionKind).toBe("blacklisted");
    expect(dailyBlacklisted.blacklistModel).toBe("deepseek-v4.1-flash-free");
    expect(dailyBlacklisted.blacklistHits).toBe(2);
    expect(dailyBlacklisted.checkDead).toBe(false);
    expect(dailyBlacklisted.isAvailable).toBe(false);

    // 2. Short 429 cooldown from runtime monitor
    const cooling = resolveProxyOperationalInfo({
      checkState: "unchecked",
      runtimeStatus: {
        id: "fp2",
        index: 1,
        address: "http://***@2.2.2.2:8080",
        healthy: true,
        checking: false,
        zen_keys: 0,
        go_keys: 0,
        anonymous: true,
        rate_limit_tier: "cooldown",
        rate_limited_until: "2026-12-14T11:15:00Z",
        rate_limit_reason: "429_burst_stage1",
      },
      nowMs,
    });
    expect(cooling.exclusionKind).toBe("cooldown");
    expect(cooling.isAvailable).toBe(false);
    expect(cooling.checkDead).toBe(false);

    // 3. Expired blacklist/cooldown must be ignored
    const expired = resolveProxyOperationalInfo({
      checkState: "unchecked",
      blacklistEntry: {
        id: "fp3",
        proxy: "http://***@3.3.3.3:8080",
        host: "3.3.3.3",
        reason: "header:retry-after",
        day: "2026-12-14",
        hits: 1,
        blacklisted_at: "2026-12-14T09:00:00Z",
        expires_at: "2026-12-14T10:59:00Z",
      },
      runtimeStatus: {
        id: "fp3",
        index: 2,
        address: "http://***@3.3.3.3:8080",
        healthy: true,
        checking: false,
        zen_keys: 0,
        go_keys: 0,
        anonymous: true,
      },
      nowMs,
    });
    expect(expired.exclusionKind).toBeNull();
    expect(expired.isAvailable).toBe(true);

    // 4. 403 free-tier IP block from runtime (including simultaneous 429 blacklist + 403 block)
    const blocked403 = resolveProxyOperationalInfo({
      runtimeStatus: {
        id: "fp4",
        index: 3,
        address: "http://***@4.4.4.4:8080",
        healthy: true,
        checking: false,
        zen_keys: 0,
        go_keys: 0,
        anonymous: true,
        rate_limit_tier: "daily",
        rate_limited_until: "2026-12-15T00:00:00Z",
        blocked_until: "2026-12-14T11:30:00Z",
      },
      nowMs,
    });
    expect(blocked403.exclusionKind).toBe("blacklisted");
    expect(blocked403.blocked403).toBe(true);
    expect(blocked403.canClearBlacklist).toBe(true);
    expect(blocked403.isAvailable).toBe(false);

    // 4b. Local check returning 'limited' does NOT set canClearBlacklist
    const localLimited = resolveProxyOperationalInfo({ checkState: "limited", nowMs });
    expect(localLimited.exclusionKind).toBeNull();
    expect(localLimited.checkLimited).toBe(true);
    expect(localLimited.canClearBlacklist).toBe(false);
    expect(localLimited.isAvailable).toBe(false);

    // 5. Check-die states: unavailable, inconclusive (timeout), rejected, or unchecked runtime healthy=false
    for (const deadState of ["unavailable", "inconclusive", "rejected"] as const) {
      const deadInfo = resolveProxyOperationalInfo({ checkState: deadState, nowMs });
      expect(deadInfo.checkDead).toBe(true);
      expect(deadInfo.isAvailable).toBe(false);
    }
    const runtimeDead = resolveProxyOperationalInfo({
      checkState: "unchecked",
      runtimeStatus: {
        id: "fp5",
        index: 4,
        address: "http://***@5.5.5.5:8080",
        healthy: false,
        checking: false,
        zen_keys: 0,
        go_keys: 0,
        anonymous: true,
      },
      nowMs,
    });
    expect(runtimeDead.checkDead).toBe(true);
    expect(runtimeDead.isAvailable).toBe(false);

    // 6. Fresh local check passing ('available') clears stale runtime healthy=false, while preserving 429 blacklist
    const recoveredCheck = resolveProxyOperationalInfo({
      checkState: "available",
      runtimeStatus: {
        id: "fp6",
        index: 5,
        address: "http://***@6.6.6.6:8080",
        healthy: false,
        checking: false,
        zen_keys: 0,
        go_keys: 0,
        anonymous: true,
        rate_limit_tier: "daily",
        rate_limited_until: "2026-12-15T00:00:00Z",
      },
      nowMs,
    });
    expect(recoveredCheck.checkDead).toBe(false);
    expect(recoveredCheck.exclusionKind).toBe("blacklisted");
    expect(recoveredCheck.canClearBlacklist).toBe(true);
    expect(recoveredCheck.isAvailable).toBe(false);
  });

  it("matchesProxyPoolFilter, summarizeProxyPoolCounts, and normalizeProxyLookupKey handle edge cases accurately", () => {
    const nowMs = Date.parse("2026-12-14T11:00:00Z");
    const items = [
      resolveProxyOperationalInfo({ checkState: "available", nowMs }),
      resolveProxyOperationalInfo({
        checkState: "unchecked",
        runtimeStatus: {
          id: "b1",
          index: 1,
          address: "http://***@1.1.1.2:80",
          healthy: true,
          checking: false,
          zen_keys: 0,
          go_keys: 0,
          anonymous: true,
          rate_limit_tier: "daily",
          rate_limited_until: "2026-12-15T00:00:00Z",
          blocked_until: "2026-12-14T11:30:00Z",
        },
        nowMs,
      }),
      resolveProxyOperationalInfo({ checkState: "limited", nowMs }),
      resolveProxyOperationalInfo({ checkState: "inconclusive", nowMs }),
      resolveProxyOperationalInfo({ checkState: "unavailable", nowMs }),
    ];

    expect(summarizeProxyPoolCounts(items)).toEqual({
      all: 5,
      available: 1,
      blacklisted: 2,
      dailyBlacklisted: 1,
      cooldown: 1,
      blocked: 1,
      dead: 2,
    });
    expect(items.filter((x) => matchesProxyPoolFilter(x, "all"))).toHaveLength(5);
    expect(items.filter((x) => matchesProxyPoolFilter(x, "available"))).toHaveLength(1);
    expect(items.filter((x) => matchesProxyPoolFilter(x, "blacklisted"))).toHaveLength(2);
    expect(items.filter((x) => matchesProxyPoolFilter(x, "dead"))).toHaveLength(2);

    expect(normalizeProxyLookupKey("http://***@1.2.3.4:80")).toBe("http://***@1.2.3.4");
    expect(normalizeProxyLookupKey("HTTPS://***@Example.com:443#pool")).toBe(
      "https://***@example.com#pool",
    );
  });

  it("localizeRateLimitReason localizes known backend reasons without leaking raw snake_case", () => {
    const tVi = (k: string) => (opencodeVi as Record<string, string>)[k] ?? k;
    const tEn = (k: string) => (opencodeEn as Record<string, string>)[k] ?? k;
    for (const reason of [
      "body:daily_limit",
      "429_escalated_daily",
      "429_burst_stage1",
      "header:retry-after",
      "header:retry-after-ms",
      "rate_limited",
    ]) {
      const viText = localizeRateLimitReason(reason, tVi);
      const enText = localizeRateLimitReason(reason, tEn);
      expect(viText).not.toContain("_");
      expect(enText).not.toContain("_");
      expect(viText.length).toBeGreaterThan(0);
      expect(enText.length).toBeGreaterThan(0);
    }
  });

  it("formats bounded log field previews, pretty JSON details, and overview nav labels", () => {
    expect(opencodeVi["oc.nav.overview"]).toBe("Tổng quan");
    expect(opencodeEn["oc.nav.overview"]).toBe("Overview");

    const hugeBody = JSON.stringify({
      model: "gpt-5",
      messages: [{ role: "user", content: "hello world ".repeat(30) }],
    });
    const fields = {
      request_id: "req-99",
      bytes: 1024,
      body: hugeBody,
    };

    const preview = formatLogFieldsPreview(fields, 90);
    expect(preview.length).toBeLessThanOrEqual(92);
    expect(preview).toContain("request_id=req-99");
    expect(preview.endsWith("…")).toBe(true);

    const entries = formatLogFieldEntries(fields);
    expect(entries).toHaveLength(3);
    expect(entries[0]).toEqual({ key: "request_id", value: "req-99", multiline: false });
    expect(entries[1]).toEqual({ key: "bytes", value: "1024", multiline: false });
    expect(entries[2]?.key).toBe("body");
    expect(entries[2]?.multiline).toBe(true);
    expect(entries[2]?.value).toContain('\n  "model": "gpt-5"');

    const ev: OpenCodeLogEvent = {
      sequence: 42,
      time: "2026-12-15T09:00:00Z",
      level: "debug",
      component: "upstream",
      event: "upstream_request_body",
      message: "outbound upstream request body",
      fields,
    };
    expect(serializeLogEventLine(ev)).toContain("outbound upstream request body");
    expect(serializeLogEventLine(ev)).toContain(hugeBody);
    expect(formatLogEventDetailText(ev)).toContain("body:\n{");
  });

  it("renders redesigned OpenCode ledger tabs, truncated SSE logs, 100vh config tabs, quotas, and overview", () => {
    const ledgerRequestsHtml = renderWithProviders(
      createElement(DiagnosticsLedgerTab, {
        requests: [
          {
            time: "2026-12-15T09:00:00Z",
            request_id: "req-1",
            model: "gpt-5",
            tier: "go",
            channel: "go",
            anonymous: false,
            attempts: 1,
            status: 200,
            duration_ms: 120,
            success: true,
            outcome: "ok",
          },
        ],
        attempts: [
          {
            time: "2026-12-15T09:00:00Z",
            request_id: "req-1",
            model: "gpt-5",
            tier: "go",
            attempt: 1,
            key_id: "k1",
            channel: "go",
            anonymous: false,
            proxy_node: "direct",
            status: 200,
            duration_ms: 118,
            success: true,
            outcome: "ok",
          },
          {
            time: "2026-12-15T09:00:05Z",
            request_id: "req-2",
            model: "gpt-5",
            tier: "zen",
            attempt: 1,
            key_id: "k2",
            channel: "zen",
            anonymous: false,
            proxy_node: "direct",
            status: 429,
            duration_ms: 80,
            success: false,
            outcome: "rate_limited",
          },
        ],
        activeTab: "requests",
        reqPage: 1,
        reqPageSize: 100,
        attPage: 1,
        attPageSize: 100,
        selectedRequestId: null,
        onReqPageChange: () => {},
        onReqPageSizeChange: () => {},
        onAttPageChange: () => {},
        onAttPageSizeChange: () => {},
        onSelectRequest: () => {},
      }),
    );
    expect(ledgerRequestsHtml).not.toContain("xl:grid-cols-12");
    expect(ledgerRequestsHtml).toContain("Yêu cầu Upstream");
    expect(ledgerRequestsHtml).toContain("Các lần thử Upstream");
    expect(ledgerRequestsHtml).toContain("(1)");
    expect(ledgerRequestsHtml).toContain("(2)");

    const ledgerFilteredAttemptsHtml = renderWithProviders(
      createElement(DiagnosticsLedgerTab, {
        requests: [],
        attempts: [
          {
            time: "2026-12-15T09:00:00Z",
            request_id: "req-1",
            model: "gpt-5",
            tier: "go",
            attempt: 1,
            key_id: "k1",
            channel: "go",
            anonymous: false,
            proxy_node: "direct",
            status: 200,
            duration_ms: 118,
            success: true,
            outcome: "ok",
          },
          {
            time: "2026-12-15T09:00:05Z",
            request_id: "req-2",
            model: "gpt-5",
            tier: "zen",
            attempt: 1,
            key_id: "k2",
            channel: "zen",
            anonymous: false,
            proxy_node: "direct",
            status: 429,
            duration_ms: 80,
            success: false,
            outcome: "rate_limited",
          },
        ],
        activeTab: "attempts",
        reqPage: 1,
        reqPageSize: 100,
        attPage: 1,
        attPageSize: 100,
        selectedRequestId: "req-1",
        onReqPageChange: () => {},
        onReqPageSizeChange: () => {},
        onAttPageChange: () => {},
        onAttPageSizeChange: () => {},
        onSelectRequest: () => {},
      }),
    );
    expect(ledgerFilteredAttemptsHtml).toContain("(1 / 2)");
    expect(ledgerFilteredAttemptsHtml).toContain("Đang lọc Request: req-1");
    expect(ledgerFilteredAttemptsHtml).not.toContain("req-2");

    const hugeToken = "HIDDEN_UNTIL_ROW_EXPANDED_TOKEN";
    const logsHtml = renderWithProviders(
      createElement(DiagnosticsLogsTab, {
        logSnap: {
          events: [
            {
              sequence: 11,
              time: "2026-12-15T09:00:00Z",
              level: "debug",
              component: "upstream",
              message: "outbound upstream request body",
              fields: {
                request_id: "req-11",
                body: JSON.stringify({ padding: "x".repeat(120), marker: hugeToken }),
              },
            },
          ],
          paused: false,
          connected: true,
          bufferedCount: 0,
          gapCount: 0,
        },
        logLevel: "",
        logComponent: "",
        logSearch: "",
        onLogLevelChange: () => {},
        onLogComponentChange: () => {},
        onLogSearchChange: () => {},
      }),
    );
    expect(logsHtml).toContain('aria-expanded="false"');
    expect(logsHtml).toContain("truncate");
    expect(logsHtml).toContain("2 trường");
    expect(logsHtml).not.toContain(hugeToken);

    const configPageHtml = renderWithProviders(createElement(OpenCodeConfigPage));
    expect(configPageHtml).toContain("Dịch vụ &amp; Truy cập");
    expect(configPageHtml).toContain("Proxies &amp; WARP");
    expect(configPageHtml).toContain("Upstream &amp; Models");
    expect(configPageHtml).toContain("Hiệu năng &amp; Nhật ký");
    expect(configPageHtml).not.toContain("Kết nối &amp; Mô hình");

    const upstreamTabHtml = renderWithProviders(
      createElement(ConfigRuntimeTabs, {
        tab: "upstream",
        mutating: false,
        upZen: "",
        setUpZen: () => {},
        upGo: "",
        setUpGo: () => {},
        upAnon: "",
        setUpAnon: () => {},
        promptEnvText: "",
        setPromptEnvText: () => {},
        refreshSeconds: 300,
        setRefreshSeconds: () => {},
        stripFreeSuffix: false,
        setStripFreeSuffix: () => {},
        freeOnly: false,
        setFreeOnly: () => {},
        activeProbes: false,
        setActiveProbes: () => {},
        backoffThreshold: "",
        setBackoffThreshold: () => {},
        backoffBaseHours: "",
        setBackoffBaseHours: () => {},
        backoffMaxHours: "",
        setBackoffMaxHours: () => {},
        protocolsText: "{}",
        setProtocolsText: () => {},
        aliasesText: "{}",
        setAliasesText: () => {},
        retryMaxAttempts: 3,
        setRetryMaxAttempts: () => {},
        retryTimeoutSeconds: 60,
        setRetryTimeoutSeconds: () => {},
        streamResumeEnabled: false,
        setStreamResumeEnabled: () => {},
        streamResumeMaxAttempts: 1,
        setStreamResumeMaxAttempts: () => {},
        streamResumeTimeout: 60,
        setStreamResumeTimeout: () => {},
        maxIdleConns: 100,
        setMaxIdleConns: () => {},
        maxIdleConnsPerHost: 20,
        setMaxIdleConnsPerHost: () => {},
        maxConnsPerHost: 0,
        setMaxConnsPerHost: () => {},
        idleConnTimeout: 90,
        setIdleConnTimeout: () => {},
        connectTimeout: 15,
        setConnectTimeout: () => {},
        failureCooldown: 60,
        setFailureCooldown: () => {},
        attemptTimeout: 60,
        setAttemptTimeout: () => {},
        firstEventTimeout: 0,
        setFirstEventTimeout: () => {},
        streamIdleTimeout: 0,
        setStreamIdleTimeout: () => {},
        maxAnonymousExits: 0,
        setMaxAnonymousExits: () => {},
        freeTierBlockSeconds: 0,
        setFreeTierBlockSeconds: () => {},
        reasoningEffort: "",
        setReasoningEffort: () => {},
        reasoningByModelText: "{}",
        setReasoningByModelText: () => {},
        logLevel: "info",
        setLogLevel: () => {},
        logRingSize: 2000,
        setLogRingSize: () => {},
        logFilePath: "",
        setLogFilePath: () => {},
        dumpBodies: false,
        setDumpBodies: () => {},
      }),
    );
    expect(upstreamTabHtml).toContain('id="oc-config-upstream"');
    expect(upstreamTabHtml).toContain("xl:grid-cols-3");
    expect(upstreamTabHtml).toContain("xl:col-span-1");

    const proxiesHtml = renderWithProviders(
      createElement(ProxiesPanel, {
        savedProxies: [
          {
            id: "p1",
            display: "http://1.1.1.1:8080",
            intel: {
              exit_ip: "14.224.147.195",
              ip_version: "ipv4",
              country_code: "VN",
              city: "Hanoi",
              isp: "VNPT",
              clean_score: 100,
              clean_level: "clean",
              ip_type: "residential",
              latency_ms: 140,
            },
          },
        ],
        trashedProxies: [{ id: "p-trash", display: "http://2.2.2.2:8080" }],
        resetNonce: 0,
        locked: false,
        proxyfile: "",
        proxyBindingsText: "{}",
        warp: { enabled: false, proxy_fallback: false, pool_size: 2, stack: "ipv6", source_ipv6: "" },
        onProxyfileChange: () => {},
        onProxyBindingsChange: () => {},
        onWarpChange: () => {},
        onInputsChange: () => {},
        onMutateTrashedProxies: async () => true,
      }),
    );
    expect(proxiesHtml).not.toContain("Blacklist 429:");
    expect(proxiesHtml).toContain('<option value="25" selected="">25</option>');
    expect(proxiesHtml).toContain('<option value="20">20</option>');
    expect(proxiesHtml).toContain("14.224.147.195");
    expect(proxiesHtml).toContain("VNPT");
    expect(proxiesHtml).toContain("Thùng rác (1)");

    const overviewPanelsHtml = renderWithProviders(
      createElement(OverviewRuntimePanels, {
        resources: {
          models: { zen: 0, go: 0, total: 0, exposed: 0, stale: false },
          keys: [],
          proxies: [
            {
              id: "p1",
              index: 0,
              address: "http://1.1.1.1:8080",
              healthy: true,
              checking: false,
              zen_keys: 0,
              go_keys: 0,
              anonymous: true,
              rate_limit_tier: "daily",
              rate_limited_until: "2099-01-01T00:00:00Z",
            },
          ],
          anonymous: true,
          metadata: { ready: true, models: 0, stale: false },
        },
        proxySearch: "",
        onProxySearchChange: () => {},
        proxyPage: 1,
        onProxyPageChange: () => {},
      }),
    );
    expect(overviewPanelsHtml).not.toContain("Blacklist 429:");
    expect(overviewPanelsHtml).toContain("Blacklist / Giới hạn (1)");

    const quotasHtml = renderWithProviders(createElement(OpenCodeQuotasPage));
    expect(quotasHtml).not.toContain("usage-meter");
    expect(quotasHtml).toContain('role="progressbar"');
    expect(quotasHtml).toContain("Không rõ");
    expect(quotasHtml).toContain(">—<");

    const overviewHtml = renderWithProviders(createElement(OpenCodeOverviewPage));
    expect(overviewHtml).toContain('aria-expanded="true"');
    expect(overviewHtml).toContain("Danh sách kiểm tra sẵn sàng");
  });

  it("moves OpenCode proxies between active and trashed buckets by ID without dropping config", async () => {
    const { persistOpenCodeProxyTrashMutation, classifyProxyCheckResponse } = await import("../helpers");

    const classified = classifyProxyCheckResponse({
      ok: true,
      state: "available",
      reason: "ok",
      latency_ms: 180,
      status: 200,
      intel: {
        exit_ip: "203.0.113.10",
        ip_version: "ipv4",
        country_code: "US",
        clean_score: 92,
        clean_level: "clean",
      },
    });
    expect(classified.intel?.country_code).toBe("US");
    expect(classified.intel?.clean_score).toBe(92);

    let cfg: import("../types").OpenCodeConfigView = {
      embedded: true,
      listen: "127.0.0.1:9000",
      server_keys: [],
      zen_keys: [{ id: "z1", display: "sk-***1" }],
      go_keys: [],
      anonymous: true,
      keys_direct: false,
      warp: { enabled: false, pool_size: 2, stack: "ipv6" },
      proxies: [
        { id: "px1", display: "http://***@1.1.1.1:8080" },
        { id: "px2", display: "http://***@2.2.2.2:8080" },
      ],
      trashed_proxies: [],
      proxyfile: "",
      upstream: { zen: "https://zen", go: "https://go", anonymous: "https://anon" },
      retry: { max_attempts: 3, timeout_seconds: 60 },
      models: { refresh_seconds: 300 },
      performance: {
        max_idle_conns: 100,
        max_idle_conns_per_host: 20,
        max_conns_per_host: 0,
        idle_conn_timeout_seconds: 90,
        connect_timeout_seconds: 15,
        failure_cooldown_seconds: 60,
        attempt_timeout_seconds: 60,
      },
      logging: { level: "info", ring_size: 2000 },
      prefer: "go",
      webui: { enabled: false, listen: "", username: "", session_ttl_minutes: 60 },
      effective: { listen: "", webui_listen: "", webui_enabled: false },
    };

    const putPayloads: import("../types").OpenCodeConfigPutPayload[] = [];
    const putConfig = async (payload: import("../types").OpenCodeConfigPutPayload) => {
      putPayloads.push(payload);
      const byId = new Map([...cfg.proxies, ...(cfg.trashed_proxies ?? [])].map((x) => [x.id, x]));
      const pickViews = (inputs: readonly import("../types").OpenCodeSecretInput[]) =>
        inputs
          .map((x) => (x.id ? byId.get(x.id) : undefined))
          .filter((x): x is import("../types").OpenCodeSecretView => x !== undefined);
      cfg = {
        ...cfg,
        proxies: pickViews(payload.proxies),
        trashed_proxies: pickViews(payload.trashed_proxies ?? []),
      };
      return { result: {}, config: cfg };
    };

    await persistOpenCodeProxyTrashMutation({
      action: "trash",
      ids: ["px1"],
      getConfig: async () => cfg,
      putConfig,
    });
    expect(putPayloads[0]?.proxies).toEqual([{ id: "px2" }]);
    expect(putPayloads[0]?.trashed_proxies).toEqual([{ id: "px1" }]);

    await persistOpenCodeProxyTrashMutation({
      action: "restore",
      ids: ["px1"],
      getConfig: async () => cfg,
      putConfig,
    });
    expect(putPayloads[1]?.proxies).toEqual([{ id: "px2" }, { id: "px1" }]);
    expect(putPayloads[1]?.trashed_proxies).toEqual([]);

    await persistOpenCodeProxyTrashMutation({
      action: "trash",
      ids: ["px2"],
      getConfig: async () => cfg,
      putConfig,
    });
    await persistOpenCodeProxyTrashMutation({
      action: "delete_forever",
      ids: ["px2"],
      getConfig: async () => cfg,
      putConfig,
    });
    expect(cfg.proxies.map((p) => p.id)).toEqual(["px1"]);
    expect(cfg.trashed_proxies).toEqual([]);
  });
});
