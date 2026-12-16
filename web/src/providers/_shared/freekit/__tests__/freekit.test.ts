import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BadgeTone } from "../../../../components/Badge";
import { setCsrfToken } from "../../../../lib/api";
import {
  cloudflareApi,
  createFreeKitApi,
  FreeKitLogStore,
  hubPoolApi,
  openRouterOAuthApi,
  type FreeKitEventSourceLike,
} from "../api";
import {
  buildProxySavePayload,
  detectProviderByKeyPrefix,
  filterFreeKitModels,
  formatCooldownCountdown,
  normalizeFreeProviderTab,
  parseBatchKeyLines,
  parseOpenRouterCallbackInput,
  parseProxyLines,
  resolveFreeConfigEntryAfterLoad,
  resolveFreeConfigEntryAfterSave,
} from "../helpers";
import { bridgeStatusBadgeTone, bridgeStatusLabelKey } from "../BrowserBridgeModal";
import { freekitEn, freekitVi } from "../i18n";
import { freekitStatusTone, getFreeKitStatusKey } from "../ProviderTabBar";
import type { FreeKitModelEntry, SharedProxyProfile } from "../types";

const CJK_REGEX = /[\u4E00-\u9FFF\u3400-\u4DBF\uF900-\uFAFF]/;

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function sseResponse(chunks: readonly string[]): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk));
      }
      controller.close();
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { "Content-Type": "text/event-stream" },
  });
}

describe("freekit helpers", () => {
  it("detects provider from key prefix", () => {
    expect(detectProviderByKeyPrefix("  sk-ant-sid01-abc  ")).toBe("claude");
    expect(detectProviderByKeyPrefix("AIzaSyD12345")).toBeNull();
    expect(detectProviderByKeyPrefix("sk-or-v1-xyz987")).toBe("openrouter");
    expect(detectProviderByKeyPrefix("nvapi-secret-01")).toBe("nvidia-nim");
    expect(detectProviderByKeyPrefix("cfat_token_abc")).toBe("cloudflare");
    expect(detectProviderByKeyPrefix("ck_live_token_abc")).toBe("codebuddy");
    expect(detectProviderByKeyPrefix("unknown-key")).toBeNull();
    expect(detectProviderByKeyPrefix("   ")).toBeNull();
  });

  it("parses batch key lines with BOM, CRLF, comments, delimiters, Cloudflare account_id, and JSON", () => {
    const raw =
      "\uFEFF# comment\r\n" +
      "// another comment\r\n" +
      "sk-or-v1-FirstKey   nvapi-SecondKey\r\n" +
      "or-main|sk-or-v1-abcdef123456|free-pool\r\n" +
      "0123456789abcdef0123456789abcdef|cf-secret-token\r\n" +
      "cf-prod|fedcba9876543210fedcba9876543210|cfat_live_12345|team-a\r\n";

    const parsed = parseBatchKeyLines(raw, "cloudflare");
    expect(parsed).toHaveLength(5);
    expect(parsed[0]).toMatchObject({ provider_id: "openrouter", api_key: "sk-or-v1-FirstKey" });
    expect(parsed[1]).toMatchObject({ provider_id: "nvidia-nim", api_key: "nvapi-SecondKey" });
    expect(parsed[2]).toEqual({
      provider_id: "openrouter",
      name: "or-main",
      api_key: "sk-or-v1-abcdef123456",
      note: "free-pool",
    });
    expect(parsed[3]).toEqual({
      provider_id: "cloudflare",
      name: "cf-01234567",
      account_id: "0123456789abcdef0123456789abcdef",
      api_key: "cf-secret-token",
    });
    expect(parsed[4]).toEqual({
      provider_id: "cloudflare",
      name: "cf-prod",
      account_id: "fedcba9876543210fedcba9876543210",
      api_key: "cfat_live_12345",
      note: "team-a",
    });

    const fromJson = parseBatchKeyLines(
      JSON.stringify([
        "nvapi-test-1",
        {
          provider_id: "openrouter",
          name: "oauth-k1",
          api_key: "sk-or-v1-json",
          quota_group: "team",
          note: "imported",
        },
      ]),
    );
    expect(fromJson).toEqual([
      { provider_id: "nvidia-nim", name: "nvidia-nim-1", api_key: "nvapi-test-1" },
      {
        provider_id: "openrouter",
        name: "oauth-k1",
        api_key: "sk-or-v1-json",
        quota_group: "team",
        note: "imported",
      },
    ]);
  });

  it("formats cooldown countdowns deterministically", () => {
    expect(formatCooldownCountdown(undefined)).toBe("—");
    expect(formatCooldownCountdown(0)).toBe("—");
    expect(formatCooldownCountdown(-15)).toBe("—");
    expect(formatCooldownCountdown("0001-01-01T00:00:00Z")).toBe("—");
    expect(formatCooldownCountdown(3661)).toBe("01:01:01");

    const nowMs = Date.parse("2026-01-01T12:00:00.000Z");
    expect(formatCooldownCountdown("2026-01-01T12:02:05.000Z", nowMs)).toBe("00:02:05");
    expect(formatCooldownCountdown("2026-01-01T11:59:59.000Z", nowMs)).toBe("—");
  });

  it("filters FreeKit models by provider, capability, and search query", () => {
    const models: FreeKitModelEntry[] = [
      {
        id: "qwen2.5-vl-72b-instruct",
        provider_id: "nvidia-nim",
        name: "Qwen 2.5 VL 72B",
        free: true,
        supports_reasoning: true,
        supports_tools: true,
        modalities: ["text", "image"],
      },
      {
        id: "deepseek/deepseek-r1:free",
        provider_id: "openrouter",
        name: "DeepSeek R1",
        supports_reasoning: true,
        supports_tools: false,
        modalities: ["text"],
        alias: "fast-r1",
      },
      {
        id: "llama-3.3-70b-versatile",
        provider_id: "nvidia-nim",
        name: "Llama 3.3 70B",
        free: false,
        supports_reasoning: false,
        supports_tools: true,
        modalities: ["text"],
      },
    ];

    expect(filterFreeKitModels(models, { provider: "openrouter" })).toHaveLength(1);
    expect(filterFreeKitModels(models, { capability: "free" }).map((m) => m.id)).toEqual([
      "qwen2.5-vl-72b-instruct",
      "deepseek/deepseek-r1:free",
    ]);
    expect(filterFreeKitModels(models, { capability: "vision" }).map((m) => m.id)).toEqual([
      "qwen2.5-vl-72b-instruct",
    ]);
    expect(filterFreeKitModels(models, { capability: "tools", query: "llama" }).map((m) => m.id)).toEqual([
      "llama-3.3-70b-versatile",
    ]);
    expect(filterFreeKitModels(models, { query: "fast-r1" }).map((m) => m.id)).toEqual([
      "deepseek/deepseek-r1:free",
    ]);
  });

  it("parses OpenRouter callback URL and query fragments safely", () => {
    expect(
      parseOpenRouterCallbackInput(
        "http://localhost:8080/oauth/openrouter/callback?code=pkce_code_1&state=st_1",
      ),
    ).toEqual({ ok: true, code: "pkce_code_1", state: "st_1" });

    expect(parseOpenRouterCallbackInput("code=pkce_code_2&state=st_2")).toEqual({
      ok: true,
      code: "pkce_code_2",
      state: "st_2",
    });

    expect(parseOpenRouterCallbackInput("https://example.com/#/cb?code=c3&state=s3")).toEqual({
      ok: true,
      code: "c3",
      state: "s3",
    });

    expect(parseOpenRouterCallbackInput("")).toEqual({ ok: false, error: "empty" });
    expect(parseOpenRouterCallbackInput("https://example.com/cb?state=only")).toEqual({
      ok: false,
      error: "missing_code",
    });
  });

  it("parses deduplicated proxy lines and normalizes provider tabs", () => {
    expect(
      parseProxyLines("# proxy list\nsocks5://127.0.0.1:1080\n\nhttp://127.0.0.1:8080\nsocks5://127.0.0.1:1080"),
    ).toEqual(["socks5://127.0.0.1:1080", "http://127.0.0.1:8080"]);

    expect(normalizeFreeProviderTab("nvidia-nim", "accounts")).toEqual({ tab: "keys", provider: "nvidia-nim" });
    expect(normalizeFreeProviderTab("openrouter", "unknown-tab")).toEqual({
      tab: "overview",
      provider: "openrouter",
    });
    expect(normalizeFreeProviderTab("free", "mirror")).toEqual({ tab: "mirror" });
  });
});

describe("freekit API contracts and SSE log store", () => {
  beforeEach(() => {
    setCsrfToken("csrf-test-token");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("dispatches REST requests with CSRF header and normalizes responses", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/providers/nvidia-nim/overview") {
        return jsonResponse({
          provider_id: "nvidia-nim",
          enabled: true,
          status: "healthy",
          keys_total: 3,
          keys_active: 2,
          requests_60m: 42,
          buckets: [{ label: "10:00", requests: 12, failovers: 1, errors: 0 }],
        });
      }
      if (url === "/api/providers/openrouter/oauth/complete" && init?.method === "POST") {
        return jsonResponse({ ok: true, key_id: "k-or-1", key_name: "or-pkce" });
      }
      if (url === "/api/providers/cloudflare/detect-account" && init?.method === "POST") {
        return jsonResponse({ accounts: [{ id: "acc-1", name: "Main CF" }] });
      }
      if (url === "/api/hub/pool/resilience" && init?.method === "PUT") {
        return jsonResponse({ base_cooldown_sec: 45, cb_failure_threshold: 4 });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const nimApi = createFreeKitApi("nvidia-nim");
    const overview = await nimApi.getOverview();
    expect(overview).toMatchObject({
      provider_id: "nvidia-nim",
      enabled: true,
      status: "healthy",
      keys_total: 3,
      keys_active: 2,
      requests_60m: 42,
    });
    expect(overview.buckets).toHaveLength(1);

    const oauthRes = await openRouterOAuthApi.complete({ code: "abc", state: "xyz" });
    expect(oauthRes.key_id).toBe("k-or-1");

    const cfRes = await cloudflareApi.detectAccount({ api_key: "cfat_abc" });
    expect(cfRes.accounts).toEqual([{ id: "acc-1", name: "Main CF" }]);

    const resCfg = await hubPoolApi.saveResilience({ base_cooldown_sec: 45, cb_failure_threshold: 4 });
    expect(resCfg.base_cooldown_sec).toBe(45);
    expect(resCfg.cb_failure_threshold).toBe(4);

    const postCall = fetchMock.mock.calls.find(
      ([url]) => url === "/api/providers/openrouter/oauth/complete",
    );
    expect(postCall).toBeDefined();
    const headers = new Headers(postCall?.[1]?.headers);
    expect(headers.get("X-CSRF-Token")).toBe("csrf-test-token");
  });

  it("sends admin password to reveal raw shared proxy URLs", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/hub/pool/proxies/reveal" && init?.method === "POST") {
        return jsonResponse({
          proxies: [{ id: "px-orig", url: "http://orig:OrigSecret@10.0.0.1:8080" }],
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const revealed = await hubPoolApi.revealProxies("correct-horse-battery", ["px-orig"]);
    expect(revealed).toEqual([
      { id: "px-orig", url: "http://orig:OrigSecret@10.0.0.1:8080" },
    ]);
    const call = fetchMock.mock.calls.find(([url]) => url === "/api/hub/pool/proxies/reveal");
    expect(call).toBeDefined();
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({
      password: "correct-horse-battery",
      ids: ["px-orig"],
    });
    const headers = new Headers(call?.[1]?.headers);
    expect(headers.get("X-CSRF-Token")).toBe("csrf-test-token");
  });

  it("defaults missing skipped counts from older pool sync servers to zero", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/hub/pool/proxies/sync/from-opencode") {
        return jsonResponse({
          proxies: [{ id: "px-1", name: "Imported", masked_url: "http://***:8080" }],
          imported: 1,
        });
      }
      if (url === "/api/hub/pool/proxies/sync/to-opencode") {
        return jsonResponse({
          proxies: [{ id: "px-1", name: "Synced", masked_url: "http://***:8080" }],
          synced: 1,
          skipped: 2,
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const from = await hubPoolApi.syncProxiesFromOpenCode();
    expect(from.imported).toBe(1);
    expect(from.skipped).toBe(0);
    expect(from.proxies).toHaveLength(1);

    const to = await hubPoolApi.syncProxiesToOpenCode();
    expect(to.synced).toBe(1);
    expect(to.skipped).toBe(2);
    expect(to.proxies).toHaveLength(1);
  });

  it("parses SSE events from POST /keys/import", async () => {
    const fetchMock = vi.fn(async () =>
      sseResponse([
        'event: start\ndata: {"type":"start","total":2}\n\n',
        'event: progress\ndata: {"type":"progress","index":1,"name":"g-1","ok":true}\n\n',
        'event: done\ndata: {"type":"done","added":2,"skipped":0,"invalid":0}\n\n',
      ]),
    );
    vi.stubGlobal("fetch", fetchMock);

    const events: Array<{ event: string; data: unknown }> = [];
    const nimApi = createFreeKitApi("nvidia-nim");
    await nimApi.importKeysSSE("nvapi-1\nnvapi-2", (event, data) => {
      events.push({ event, data });
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/providers/nvidia-nim/keys/import",
      expect.objectContaining({ method: "POST" }),
    );
    expect(events).toHaveLength(3);
    expect(events[0]?.event).toBe("start");
    expect(events[2]?.data).toMatchObject({ added: 2, skipped: 0, invalid: 0 });
  });

  it("maintains deduplicated ring buffer and pause state in FreeKitLogStore", () => {
    const listeners: Record<string, Array<(ev: MessageEvent<string>) => void>> = {};
    let closed = false;
    const fakeEs: FreeKitEventSourceLike = {
      onopen: null,
      onerror: null,
      onmessage: null,
      addEventListener: (type, fn) => {
        const list = listeners[type] ?? [];
        list.push(fn);
        listeners[type] = list;
      },
      close: () => {
        closed = true;
      },
    };

    const store = new FreeKitLogStore("nvidia-nim", 12, (url) => {
      expect(url).toBe("/api/providers/nvidia-nim/logs/stream");
      return fakeEs;
    });

    store.connect();
    fakeEs.onmessage?.({
      data: JSON.stringify({
        id: "log-1",
        time: "2026-01-01T10:00:00Z",
        provider_id: "nvidia-nim",
        model: "meta/llama-3.1-70b-instruct",
        status: 200,
        latency_ms: 180,
      }),
    } as MessageEvent<string>);
    expect(store.snapshot()).toHaveLength(1);

    const logHandler = listeners["log"]?.[0];
    logHandler?.({
      data: JSON.stringify({
        id: "log-1",
        time: "2026-01-01T10:00:01Z",
        provider_id: "nvidia-nim",
        model: "meta/llama-3.1-70b-instruct",
        status: 429,
        latency_ms: 95,
      }),
    } as MessageEvent<string>);
    expect(store.snapshot()).toHaveLength(1);
    expect(store.snapshot()[0]?.status).toBe(429);

    store.setPaused(true);
    fakeEs.onmessage?.({
      data: JSON.stringify({
        id: "log-2",
        time: "2026-01-01T10:00:02Z",
        provider_id: "nvidia-nim",
        model: "qwen/qwen2.5-72b-instruct",
        status: 200,
        latency_ms: 140,
      }),
    } as MessageEvent<string>);
    expect(store.snapshot()).toHaveLength(1);

    store.clear();
    expect(store.snapshot()).toHaveLength(0);

    store.disconnect();
    expect(closed).toBe(true);
  });
});

describe("freekit i18n", () => {
  it("keeps strict key parity between vi and en and contains zero CJK characters", () => {
    const viKeys = Object.keys(freekitVi).sort();
    const enKeys = Object.keys(freekitEn).sort();
    expect(enKeys).toEqual(viKeys);

    for (const key of viKeys) {
      const viVal = freekitVi[key as keyof typeof freekitVi];
      const enVal = freekitEn[key as keyof typeof freekitEn];
      expect(viVal.trim().length, `empty vi value for ${key}`).toBeGreaterThan(0);
      expect(enVal.trim().length, `empty en value for ${key}`).toBeGreaterThan(0);
      expect(CJK_REGEX.test(viVal), `CJK detected in vi[${key}]`).toBe(false);
      expect(CJK_REGEX.test(enVal), `CJK detected in en[${key}]`).toBe(false);
    }
  });
});

// Backend vocabulary, see internal/freekit/pool.go KeySnapshot.Status plus the
// legacy aliases the shared UI already rendered.
const STATUS_CASES: ReadonlyArray<{
  status: string;
  tone: BadgeTone;
  key: keyof typeof freekitVi;
}> = [
  { status: "ok", tone: "ok", key: "freekit.status.ok" },
  { status: "healthy", tone: "ok", key: "freekit.status.healthy" },
  { status: "active", tone: "ok", key: "freekit.status.healthy" },
  { status: "available", tone: "ok", key: "freekit.status.healthy" },
  { status: "cooldown", tone: "warn", key: "freekit.status.cooling" },
  { status: "cooling", tone: "warn", key: "freekit.status.cooling" },
  { status: "capped", tone: "warn", key: "freekit.status.capped" },
  { status: "degraded", tone: "warn", key: "freekit.status.degraded" },
  { status: "warn", tone: "warn", key: "freekit.status.degraded" },
  { status: "bad", tone: "bad", key: "freekit.status.error" },
  { status: "auth_error", tone: "bad", key: "freekit.status.auth_error" },
  { status: "circuit_open", tone: "bad", key: "freekit.status.circuit_open" },
  { status: "disabled", tone: "neutral", key: "freekit.status.disabled" },
  { status: "error", tone: "bad", key: "freekit.status.error" },
  { status: "invalid", tone: "bad", key: "freekit.status.invalid" },
  { status: "expired", tone: "bad", key: "freekit.status.invalid" },
];

describe("freekit status vocabulary", () => {
  it("maps every backend and alias status to an explicit tone and key", () => {
    for (const row of STATUS_CASES) {
      expect(freekitStatusTone(row.status), `tone for ${row.status}`).toBe(row.tone);
      const key = getFreeKitStatusKey(row.status);
      expect(key, `key for ${row.status}`).not.toBe("common.unknown");
      expect(key, `key for ${row.status}`).toBe(row.key);
    }
  });

  it("resolves every mapped key in both dictionaries with real text", () => {
    for (const row of STATUS_CASES) {
      const key = getFreeKitStatusKey(row.status);
      expect(Object.keys(freekitVi), `vi is missing ${key}`).toContain(key);
      expect(Object.keys(freekitEn), `en is missing ${key}`).toContain(key);
      expect(freekitVi[row.key].trim().length, `empty vi value for ${key}`).toBeGreaterThan(0);
      expect(freekitEn[row.key].trim().length, `empty en value for ${key}`).toBeGreaterThan(0);
      expect(CJK_REGEX.test(freekitVi[row.key]), `CJK detected in vi[${key}]`).toBe(false);
    }
  });

  it("leaves unknown statuses on the neutral fallback instead of faking health", () => {
    expect(freekitStatusTone(undefined)).toBe("neutral");
    expect(freekitStatusTone("something-new")).toBe("neutral");
    expect(getFreeKitStatusKey("something-new")).toBe("common.unknown");
  });
});

describe("freekit bridge event badges", () => {
  const BADGE_CASES: Array<{ status: string; tone: BadgeTone; key: keyof typeof freekitVi }> = [
    { status: "added", tone: "ok", key: "freekit.bridge.statusAdded" },
    { status: "updated", tone: "ok", key: "freekit.bridge.statusUpdated" },
    { status: "unchanged", tone: "neutral", key: "freekit.bridge.statusUnchanged" },
    { status: "exists", tone: "neutral", key: "freekit.bridge.statusExists" },
    { status: "failed", tone: "bad", key: "freekit.bridge.statusFailed" },
    { status: "invalid", tone: "bad", key: "freekit.bridge.statusFailed" },
  ];

  it("never renders a successful cookie rotation as a failure", () => {
    for (const row of BADGE_CASES) {
      expect(bridgeStatusBadgeTone(row.status), `tone for ${row.status}`).toBe(row.tone);
      expect(bridgeStatusLabelKey(row.status), `key for ${row.status}`).toBe(row.key);
    }
    // Exact regression: Gemini/Claude rotation reports action "updated"/"unchanged", and both
    // used to fall through to the "Thất bại" / Failed badge.
    expect(bridgeStatusLabelKey("updated")).not.toBe("freekit.bridge.statusFailed");
    expect(bridgeStatusLabelKey("unchanged")).not.toBe("freekit.bridge.statusFailed");
    expect(bridgeStatusBadgeTone("updated")).not.toBe("bad");
    expect(bridgeStatusBadgeTone("unchanged")).not.toBe("bad");
  });

  it("resolves every badge label in both dictionaries with real text", () => {
    for (const row of BADGE_CASES) {
      expect(Object.keys(freekitVi), `vi is missing ${row.key}`).toContain(row.key);
      expect(Object.keys(freekitEn), `en is missing ${row.key}`).toContain(row.key);
      expect(freekitVi[row.key].trim().length, `empty vi value for ${row.key}`).toBeGreaterThan(0);
      expect(freekitEn[row.key].trim().length, `empty en value for ${row.key}`).toBeGreaterThan(0);
      expect(CJK_REGEX.test(freekitVi[row.key]), `CJK detected in vi[${row.key}]`).toBe(false);
    }
    expect(freekitVi["freekit.bridge.statusUpdated"]).toBe("Đã cập nhật");
    expect(freekitEn["freekit.bridge.statusUpdated"]).toBe("Updated");
    expect(freekitVi["freekit.bridge.statusUnchanged"]).toBe("Không đổi");
    expect(freekitEn["freekit.bridge.statusUnchanged"]).toBe("Unchanged");  });

  it("keeps unmodelled sync statuses on the failure badge instead of faking success", () => {
    expect(bridgeStatusBadgeTone("needs_account")).toBe("warn");
    expect(bridgeStatusLabelKey("something-new")).toBe("freekit.bridge.statusFailed");
  });
});

describe("freekit proxy bulk payload", () => {
  const EXISTING: SharedProxyProfile[] = [
    {
      id: "px-office",
      name: "office",
      url: "http://127.0.0.1:8080",
      masked_url: "http://127.0.0.1:8080",
      enabled: true,
      paused: true,
    },
    {
      id: "px-rotating",
      name: "rotating",
      url: "socks5://***@10.0.0.1:1080",
      masked_url: "socks5://***@10.0.0.1:1080",
      enabled: false,
      paused: true,
    },
  ];

  it("preserves id, name, enabled, and paused for URLs already in the pool", () => {
    const payload = buildProxySavePayload(
      ["http://127.0.0.1:8080", "socks5://***@10.0.0.1:1080", "https://proxy.example:3128"],
      EXISTING,
    );

    expect(payload).toEqual([
      {
        id: "px-office",
        name: "office",
        url: "http://127.0.0.1:8080",
        enabled: true,
        paused: true,
      },
      {
        id: "px-rotating",
        name: "rotating",
        url: "socks5://***@10.0.0.1:1080",
        enabled: false,
        paused: true,
      },
      { name: "proxy-3", url: "https://proxy.example:3128", enabled: true, paused: false },
    ]);
  });

  it("keeps paused state when only the masked form of a URL is known", () => {
    const maskedOnly: SharedProxyProfile[] = [
      {
        id: "px-masked",
        name: "masked",
        url: "",
        masked_url: "http://user:***@192.0.2.10:8888",
        enabled: true,
        paused: true,
      },
    ];

    expect(buildProxySavePayload(["http://user:***@192.0.2.10:8888"], maskedOnly)).toEqual([
      {
        id: "px-masked",
        name: "masked",
        url: "http://user:***@192.0.2.10:8888",
        enabled: true,
        paused: true,
      },
    ]);
  });

  it("preserves existing trashed proxies during active bulk paste and restores if explicitly re-pasted", () => {
    const withTrash: SharedProxyProfile[] = [
      ...EXISTING,
      {
        id: "px-trashed",
        name: "old-v6",
        url: "http://***@203.0.113.55:9000",
        masked_url: "http://***@203.0.113.55:9000",
        enabled: false,
        paused: false,
        trashed: true,
        trashed_at: "2026-12-16T00:00:00Z",
      },
    ];

    const keptTrash = buildProxySavePayload(["http://127.0.0.1:8080"], withTrash);
    expect(keptTrash).toEqual([
      {
        id: "px-office",
        name: "office",
        url: "http://127.0.0.1:8080",
        enabled: true,
        paused: true,
      },
      {
        id: "px-trashed",
        name: "old-v6",
        url: "http://***@203.0.113.55:9000",
        enabled: false,
        paused: false,
        trashed: true,
        trashed_at: "2026-12-16T00:00:00Z",
      },
    ]);

    const restoredViaPaste = buildProxySavePayload(
      ["http://***@203.0.113.55:9000"],
      withTrash,
    );
    expect(restoredViaPaste).toEqual([
      {
        id: "px-trashed",
        name: "old-v6",
        url: "http://***@203.0.113.55:9000",
        enabled: true,
        paused: false,
      },
    ]);

    // Re-pasting the raw credentialed form must match the masked trashed profile without duplicating IDs.
    const restoredRawCreds = buildProxySavePayload(
      ["http://rawuser:rawpass@203.0.113.55:9000"],
      withTrash,
    );
    expect(restoredRawCreds).toEqual([
      {
        id: "px-trashed",
        name: "old-v6",
        url: "http://rawuser:rawpass@203.0.113.55:9000",
        enabled: true,
        paused: false,
      },
    ]);
  });
});

describe("Pools Account overview metrics and Claude quota formatting", () => {
  it("computes real cooldowns, excludes errored proxies, and distinguishes missing sources from 0", async () => {
    const mod = await import("../overviewMetrics");
    const nowMs = Date.parse("2026-12-12T10:00:00Z");
    const futureResetSec = Math.floor(Date.parse("2026-12-12T12:00:00Z") / 1000);

    const makeClaude = (email: string, status: string, util5h?: number) => ({
      email,
      org_uuid: "org-1",
      status,
      subscription_plan: "pro",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-12T00:00:00Z",
      usage:
        util5h !== undefined
          ? { windows: { "5h": { status: "active", utilization: util5h, resets_at: futureResetSec } } }
          : null,
      models: [],
    });

    const makeGemini = (
      id: number,
      label: string,
      status: "enabled" | "disabled",
      health: string,
      cooldownUntil = 0,
    ) => ({
      id,
      label,
      status,
      health,
      note: "",
      created_at: 0,
      last_used_at: 0,
      last_ok_at: 0,
      last_error: "",
      fail_count: 0,
      cookie_count: 1,
      key_cookies: [],
      has_1psid: true,
      has_1psidts: true,
      has_osid: true,
      sapisid_tail: "",
      authuser: 0,
      proxy_id: 0,
      proxy_name: "",
      cooldown_until: cooldownUntil,
    });

    const result = mod.computePoolsOverviewMetrics({
      nowMs,
      claudeLoaded: true,
      claudeAccounts: [
        makeClaude("ok@example.com", "active", 0.4),
        makeClaude("capped@example.com", "active", 1.12),
        makeClaude("disabled@example.com", "disabled"),
      ],
      geminiLoaded: true,
      geminiCookies: [
        makeGemini(1, "g1", "enabled", "ok"),
        makeGemini(2, "g2", "disabled", "dead"),
        makeGemini(3, "g3", "enabled", "ok", Math.floor(nowMs / 1000) + 300),
      ],
      proxiesLoaded: true,
      proxies: [
        { id: "p1", name: "ok", url: "http://1.1.1.1:80", enabled: true, paused: false, latency_ms: 120 },
        { id: "p2", name: "err", url: "http://2.2.2.2:80", enabled: true, paused: false, last_error: "timeout", latency_ms: 999 },
        { id: "p3", name: "paused", url: "http://3.3.3.3:80", enabled: true, paused: true, latency_ms: 50 },
      ],
      snapshots: {
        "nvidia-nim": {
          provider_id: "nvidia-nim",
          enabled: true,
          status: "ok",
          keys_total: 2,
          keys_active: 1,
          keys_cooling: 1,
          models_count: 4,
          requests_60m: 25,
          failovers_60m: 2,
          errors_60m: 1,
        },
        // openrouter/cloudflare intentionally omitted (failed/missing source)
      },
    });

    // Disabled Claude & dead Gemini accounts are NOT miscounted as cooling; future Gemini cooldown_until is counted
    expect(result.claudeCooling).toBe(1);
    expect(result.geminiCooling).toBe(1);
    expect(result.totalCooling).toBe(3); // 1 claude capped + 1 gemini cooldown + 1 nvidia-nim keys_cooling
    // Errored proxy p2 is NOT counted as healthy; latency only averages healthy/valid samples
    expect(result.healthyProxies).toBe(1);
    expect(result.totalProxies).toBe(3);
    expect(result.avgLatencyMs).toBe(120);
    // Traffic scope tracks how many of the 3 API providers reported
    expect(result.trafficSourcesLoaded).toBe(1);
    expect(result.req60m).toBe(25);
    expect(result.missingApiProviders).toEqual(["openrouter", "cloudflare"]);
  });

  it("caps active Claude quota display at 100% with overage metadata and resets expired windows to 0%", async () => {
    const mod = await import("../overviewMetrics");
    const nowMs = Date.parse("2026-12-15T10:00:00Z");
    const futureResetSec = Math.floor(Date.parse("2026-12-15T12:00:00Z") / 1000);
    const pastResetSec = Math.floor(Date.parse("2026-12-11T22:00:00Z") / 1000);
    expect(mod.formatClaudeQuotaWindow(undefined, nowMs)).toEqual({
      hasData: false,
      barRatio: 0,
      displayUtilization: null,
      rawUtilization: null,
      overagePercent: 0,
      isResetPending: false,
      isCapped: false,
      tone: "pending",
    });
    expect(
      mod.formatClaudeQuotaWindow({ status: "active", utilization: 0.85, resets_at: futureResetSec }, nowMs),
    ).toEqual({
      hasData: true,
      barRatio: 0.85,
      displayUtilization: 0.85,
      rawUtilization: 0.85,
      overagePercent: 0,
      isResetPending: false,
      isCapped: false,
      tone: "warn",
    });
    expect(
      mod.formatClaudeQuotaWindow({ status: "exceeded_limit", utilization: 1.12, resets_at: futureResetSec }, nowMs),
    ).toEqual({
      hasData: true,
      barRatio: 1,
      displayUtilization: 1,
      rawUtilization: 1.12,
      overagePercent: 12,
      isResetPending: false,
      isCapped: true,
      tone: "bad",
    });
    expect(
      mod.formatClaudeQuotaWindow({ status: "exceeded_limit", utilization: 1.35, resets_at: pastResetSec }, nowMs),
    ).toEqual({
      hasData: true,
      barRatio: 0,
      displayUtilization: 0,
      rawUtilization: 1.35,
      overagePercent: 0,
      isResetPending: true,
      isCapped: false,
      tone: "pending",
    });
  });

  it("ignores stale async config responses after switching providers", () => {
    const nimCfg = {
      base_url: "https://integrate.api.nvidia.com/v1",
      strategy: "round_robin",
      proxy_mode: "direct",
      default_rpm: 30,
      max_concurrency: 2,
    };
    const openrouterCfg = {
      base_url: "https://openrouter.ai/api/v1",
      strategy: "weighted",
      proxy_mode: "sticky",
      default_rpm: 20,
      max_concurrency: 4,
    };
    const activeOpenRouter = { provider: "openrouter" as const, value: openrouterCfg, error: "" };

    // Out-of-order Save/Load completion for nvidia-nim must not overwrite openrouter entry
    expect(
      resolveFreeConfigEntryAfterSave("openrouter", "nvidia-nim", nimCfg, activeOpenRouter),
    ).toBe(activeOpenRouter);
    expect(
      resolveFreeConfigEntryAfterLoad(
        "openrouter",
        "nvidia-nim",
        { value: nimCfg, error: "" },
        activeOpenRouter,
      ),
    ).toBe(activeOpenRouter);

    // Matching provider updates cleanly
    expect(
      resolveFreeConfigEntryAfterSave("openrouter", "openrouter", { ...openrouterCfg, default_rpm: 25 }, activeOpenRouter),
    ).toEqual({
      provider: "openrouter",
      value: { ...openrouterCfg, default_rpm: 25 },
      error: "",
    });
  });

  it("includes codebuddy and chatgpt in Pools Account metadata, overview cooling metrics, and proxy capability gates", async () => {
    const helpers = await import("../helpers");
    const metricsMod = await import("../overviewMetrics");
    const routing = await import("../../../../lib/routing");

    expect(routing.FREE_MIRROR_PROVIDER_IDS).toEqual([
      "claude",
      "openrouter",
      "cloudflare",
      "nvidia-nim",
      "gemini",
      "codebuddy",
      "chatgpt",
    ]);
    expect(helpers.FREE_MIRROR_PROVIDERS.map((m) => m.id)).toEqual(routing.FREE_MIRROR_PROVIDER_IDS);
    expect(helpers.getFreeProviderMeta("codebuddy").endpoint).toBe("/codebuddy/v1");
    expect(helpers.getFreeProviderMeta("codebuddy").keyPrefix).toBe("ck_");
    expect(helpers.getFreeProviderMeta("chatgpt").endpoint).toBe("/chatgpt/v1");
    expect(helpers.isManagedPeerProviderId("codebuddy")).toBe(true);
    expect(helpers.isManagedPeerProviderId("chatgpt")).toBe(true);
    expect(helpers.isPerAccountProxyProviderId("chatgpt")).toBe(true);
    expect(helpers.isPerAccountProxyProviderId("codebuddy")).toBe(true);
    expect(freekitStatusTone("rate_limited")).toBe("warn");
    expect(getFreeKitStatusKey("rate_limited")).toBe("freekit.status.cooling");

    const metrics = metricsMod.computePoolsOverviewMetrics({
      claudeLoaded: false,
      claudeAccounts: [],
      geminiLoaded: false,
      geminiCookies: [],
      codebuddyLoaded: true,
      codebuddyAccounts: [
        {
          id: "cb1",
          name: "cb-cool",
          enabled: true,
          status: "cooldown",
          region: "intl",
          auth_kind: "oauth",
          credential_masked: "***",
          has_refresh_token: true,
          created_at: "",
          updated_at: "",
          fail_count: 1,
          total_requests: 0,
          prompt_tokens: 0,
          completion_tokens: 0,
        },
      ],
      chatgptLoaded: true,
      chatgptAccounts: [
        {
          id: "cg1",
          email: "a@b.com",
          name: "cg-rl",
          plan: "plus",
          status: "rate_limited",
          enabled: true,
          token_masked: "***",
          has_refresh_token: true,
          total_requests: 0,
          prompt_tokens: 0,
          completion_tokens: 0,
          fail_count: 1,
          created_at: "",
          updated_at: "",
        },
      ],
      proxiesLoaded: true,
      proxies: [
        {
          id: "px-ok",
          name: "ok",
          url: "http://10.0.0.1:8080",
          masked_url: "http://10.0.0.1:8080",
          enabled: true,
          paused: false,
          latency_ms: 120,
        },
        {
          id: "px-trash",
          name: "trash",
          url: "http://10.0.0.2:8080",
          masked_url: "http://10.0.0.2:8080",
          enabled: true,
          paused: false,
          trashed: true,
          latency_ms: 500,
        },
      ],
      snapshots: {},
    });
    expect(metrics.codebuddyCooling).toBe(1);
    expect(metrics.chatgptCooling).toBe(1);
    expect(metrics.totalCooling).toBe(2);
    expect(metrics.totalProxies).toBe(1);
    expect(metrics.healthyProxies).toBe(1);
    expect(metrics.avgLatencyMs).toBe(120);
  });
});

