import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "../../../components/Toast";
import { I18nProvider } from "../../../i18n";
import { FREE_MIRROR_PROVIDER_IDS } from "../../../lib/routing";
import { FREE_PROVIDER_IDS } from "../../_shared/freekit/helpers";
import { geminiEn, geminiModule, geminiVi } from "../index";
import {
  isGeminiRequestOk,
  listGeminiModels,
  mergeGeminiRuntimeConfig,
  parseManualCookieInput,
} from "../api";
import { applyGeminiChatSSEEvent, parseGeminiMediaSegments } from "../pages/ChatPage";
import { GeminiMirrorPage } from "../pages/MirrorPage";
import { classifyGeminiModel } from "../pages/ModelsPage";
import { GEMINI_RUNTIME_CONFIG_KEYS, type GeminiRuntimeConfig } from "../types";

const CJK_RE = /[\u4E00-\u9FFF\u3400-\u4DBF]/;

describe("Gemini standalone provider module", () => {
  it("registers Gemini as a 7-tab provider that joins Free & Mirror without freekit key APIs", () => {
    expect(geminiModule.id).toBe("gemini");
    expect(geminiModule.group).toBeUndefined();
    expect(geminiModule.defaultTab).toBe("overview");
    expect(geminiModule.OverviewCard).toBeDefined();
    expect(geminiModule.tabs.map((t) => t.id)).toEqual([
      "overview",
      "accounts",
      "chat",
      "models",
      "proxies",
      "config",
      "logs",
    ]);

    expect(FREE_MIRROR_PROVIDER_IDS).toContain("gemini");
    expect(FREE_PROVIDER_IDS).not.toContain("gemini");
    expect(FREE_MIRROR_PROVIDER_IDS).toHaveLength(7);
  });

  it("enforces strict Gemini display name, VI/EN parity, and zero CJK characters", () => {
    expect(geminiVi["gemini.name"]).toBe("Gemini");
    expect(geminiEn["gemini.name"]).toBe("Gemini");

    const viKeys = Object.keys(geminiVi).sort();
    const enKeys = Object.keys(geminiEn).sort();
    expect(viKeys).toEqual(enKeys);

    for (const key of viKeys) {
      expect(key.startsWith("gemini.")).toBe(true);
      const viVal = geminiVi[key as keyof typeof geminiVi];
      const enVal = geminiEn[key as keyof typeof geminiEn];
      expect(viVal.trim().length).toBeGreaterThan(0);
      expect(enVal.trim().length).toBeGreaterThan(0);
      expect(CJK_RE.test(viVal)).toBe(false);
      expect(CJK_RE.test(enVal)).toBe(false);
      expect(viVal.toLowerCase()).not.toContain("gemini web");
      expect(enVal.toLowerCase()).not.toContain("gemini web");
    }
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("parses {items, total} from GET /models and checks numeric/string request statuses", async () => {
    const fetchMock = vi.fn(async () =>
      new Response(
        JSON.stringify({
          items: [
            {
              id: "gemini-2.5-flash",
              name: "Gemini 2.5 Flash",
              capability: "text",
              needs_login: false,
              available: true,
            },
            {
              id: "gemini-image",
              name: "Gemini Image",
              capability: "image",
              needs_login: true,
              available: true,
            },
            {
              id: "gemini-gif",
              name: "Gemini GIF",
              capability: "gif",
              needs_login: true,
              available: true,
            },
          ],
          total: 3,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const res = await listGeminiModels();
    expect(res.total).toBe(3);
    expect(res.data).toHaveLength(3);
    expect(res.data[1]).toMatchObject({
      id: "gemini-image",
      capability: "image",
      needs_login: true,
    });
    expect(res.data[2]).toMatchObject({
      id: "gemini-gif",
      capability: "gif",
      needs_login: true,
    });
    const [flashModel, imageModel, gifModel] = res.data;
    if (!flashModel || !imageModel || !gifModel) {
      throw new Error("expected 3 Gemini models in test fixture");
    }
    expect(classifyGeminiModel(flashModel)).toBe("text");
    expect(classifyGeminiModel(imageModel)).toBe("media");
    expect(classifyGeminiModel(gifModel)).toBe("media");
    expect(classifyGeminiModel({ id: "gemini-gif" })).toBe("media");

    expect(isGeminiRequestOk(200)).toBe(true);
    expect(isGeminiRequestOk("200")).toBe(true);
    expect(isGeminiRequestOk("ok")).toBe(true);
    expect(isGeminiRequestOk(400)).toBe(false);
    expect(isGeminiRequestOk(429)).toBe(false);
    expect(isGeminiRequestOk(500)).toBe(false);
    expect(isGeminiRequestOk("fail")).toBe(false);
  });

  it("preserves all 32 RuntimeConfig fields when saving partial UI edits", () => {
    expect(GEMINI_RUNTIME_CONFIG_KEYS).toHaveLength(32);

    const loaded: GeminiRuntimeConfig = {
      retry_attempts: 3,
      retry_delay_sec: 2,
      request_timeout_sec: 120,
      default_model: "gemini-2.5-flash",
      per_ip_concurrent: 4,
      per_ip_rpm: 30,
      per_ip_rph: 600,
      per_account_concurrent: 1,
      per_account_min_interval_sec: 3,
      retention_days: 14,
      log_requests: true,
      impersonate: "chrome_146",
      gemini_bl: "boq_assistant-bard-web-server_20260401.00_p0",
      proxy_cooldown_min: 15,
      fallback_direct: true,
      strict_proxy_binding: true,
      fallback_anon: false,
      gemini_bl_auto: true,
      max_prompt_bytes: 512000,
      multi_turn: true,
      auto_delete_conversation: false,
      anon_first: false,
      temporary_chat: true,
      image_upscale: true,
      web_channel: true,
      firefox_fingerprint: false,
      strict_model: true,
      strict_model_cooldown_min: 30,
      retry_on_timeout: true,
      stream_keepalive_sec: 15,
      stream_idle_timeout_sec: 90,
      image_fallback_models: "gemini-4-carbon,gemini-4-neon",
    };

    const merged = mergeGeminiRuntimeConfig(
      loaded,
      { ...loaded, future_backend_flag: "preserve-me" },
      { retry_attempts: 5, strict_model: false },
    );

    for (const key of GEMINI_RUNTIME_CONFIG_KEYS) {
      expect(merged).toHaveProperty(key);
    }
    expect(merged.retry_attempts).toBe(5);
    expect(merged.strict_model).toBe(false);
    expect(merged.per_ip_rph).toBe(600);
    expect(merged.temporary_chat).toBe(true);
    expect(merged.image_fallback_models).toBe("gemini-4-carbon,gemini-4-neon");
    expect(merged.future_backend_flag).toBe("preserve-me");
  });

  it("parses raw cookie strings, Copy-as-cURL, and Cookie-Editor JSON imports", () => {
    const rawParsed = parseManualCookieInput(
      "Cookie: __Secure-1PSID=abc; __Secure-1PSIDTS=def; OSID=ghi",
    );
    expect(rawParsed.format).toBe("raw");
    expect(rawParsed.has1PSID).toBe(true);
    expect(rawParsed.has1PSIDTS).toBe(true);
    expect(rawParsed.hasOSID).toBe(true);
    expect(rawParsed.cookieHeader).toBe("__Secure-1PSID=abc; __Secure-1PSIDTS=def; OSID=ghi");

    const curlParsed = parseManualCookieInput(
      "curl 'https://gemini.google.com/u/2/app' -H 'cookie: __Secure-1PSID=p1; SAPISID=s1'",
    );
    expect(curlParsed.format).toBe("curl");
    expect(curlParsed.detectedAuthuser).toBe(2);
    expect(curlParsed.has1PSID).toBe(true);
    expect(curlParsed.hasOSID).toBe(false);
    expect(curlParsed.hasSAPISID).toBe(true);

    const jsonParsed = parseManualCookieInput(
      JSON.stringify([
        { name: "__Secure-1PSID", value: "j1" },
        { name: "OSID", value: "j2" },
      ]),
    );
    expect(jsonParsed.format).toBe("json");
    expect(jsonParsed.cookieNames).toEqual(["__Secure-1PSID", "OSID"]);
    expect(jsonParsed.hasOSID).toBe(true);
  });

  it("filters multi-domain cookie exports down to the cookies gemini.google.com actually receives", () => {
    // A Cookie-Editor "export all" dump mixes youtube.com and accounts.google.com in. The
    // latter carries its own OSID, so keeping every duplicate silently sends the wrong one.
    const multi = parseManualCookieInput(
      JSON.stringify([
        { name: "OSID", value: "wrong-osid", domain: ".google.com", path: "/" },
        { name: "YSC", value: "youtube-session", domain: ".youtube.com", path: "/" },
        { name: "OSID", value: "account-osid", domain: "accounts.google.com", path: "/" },
        { name: "__Secure-1PSID", value: "psid", domain: ".google.com", path: "/" },
        { name: "SAPISID", value: "sapisid", domain: ".google.com", path: "/" },
        { name: "OSID", value: "right-osid", domain: "gemini.google.com", path: "/" },
      ]),
    );
    expect(multi.format).toBe("json");
    expect(multi.cookieNames).toEqual(["OSID", "__Secure-1PSID", "SAPISID"]);
    expect(multi.cookieHeader).toBe("OSID=right-osid; __Secure-1PSID=psid; SAPISID=sapisid");
    expect(multi.cookieHeader).not.toContain("wrong-osid");
    expect(multi.cookieHeader).not.toContain("account-osid");
    expect(multi.cookieHeader).not.toContain("youtube-session");
    expect(multi.hasOSID).toBe(true);
    expect(multi.hasSAPISID).toBe(true);

    // Playwright storageState: { cookies: [...], origins: [] }
    const storageState = parseManualCookieInput(
      JSON.stringify({
        cookies: [
          { name: "__Secure-1PSID", value: "psid-google", domain: ".google.com", path: "/" },
          { name: "__Secure-1PSID", value: "psid-gemini", domain: "gemini.google.com", path: "/" },
          { name: "OSID", value: "osid-gemini", domain: "gemini.google.com", path: "/" },
          { name: "YSC", value: "yt-session", domain: ".youtube.com", path: "/" },
        ],
        origins: [],
      }),
    );
    expect(storageState.format).toBe("json");
    expect(storageState.cookieHeader).toBe("__Secure-1PSID=psid-gemini; OSID=osid-gemini");
    expect(storageState.has1PSID).toBe(true);
    expect(storageState.hasOSID).toBe(true);
  });

  it("returns an empty json result when every pasted cookie belongs to another domain", () => {
    // A jar with nothing Gemini ever receives must not fall through to the raw branch, which
    // would hand the whole JSON text back as the Cookie header.
    const foreignArray = parseManualCookieInput(
      JSON.stringify([{ name: "YSC", value: "yt-session", domain: ".youtube.com", path: "/" }]),
    );
    expect(foreignArray.format).toBe("json");
    expect(foreignArray.cookieHeader).toBe("");
    expect(foreignArray.cookieNames).toEqual([]);

    const foreignState = parseManualCookieInput(
      JSON.stringify({
        cookies: [{ name: "OSID", value: "account-osid", domain: "accounts.google.com", path: "/" }],
        origins: [],
      }),
    );
    expect(foreignState.format).toBe("json");
    expect(foreignState.cookieHeader).toBe("");
    expect(foreignState.cookieNames).toEqual([]);
  });

  it("splits Gemini inline base64 images, audio links, and HTML canvas fences cleanly", () => {
    const raw = [
      "Here is your image:",
      "![render](data:image/png;base64,AAAA)",
      "[song](data:audio/mp3;base64,BBBB)",
      "```html\n<div>Canvas</div>\n```",
      "Done.",
    ].join("\n\n");

    const parts = parseGeminiMediaSegments(raw);
    expect(parts.map((p) => p.kind)).toEqual(["markdown", "image", "audio", "html", "markdown"]);
  });

  it("ignores OpenAI SSE role-prelude and metadata chunks instead of stringifying JSON into chat text", () => {
    let state = { text: "", reasoning: "" };
    const events: Array<[string, unknown]> = [
      [
        "message",
        {
          id: "chatcmpl-f67df6ad29ab",
          object: "chat.completion.chunk",
          created: 1797061528,
          model: "gemini-4-hydrogen",
          choices: [{ index: 0, delta: { role: "assistant" }, finish_reason: null }],
        },
      ],
      ["message", { choices: [{ index: 0, delta: { reasoning_content: "Suy luận 1. " } }] }],
      ["message", { choices: [{ index: 0, delta: { content: "Chủ tịch nước " } }] }],
      ["message", { choices: [{ index: 0, delta: { content: "là ông Tô Lâm." } }] }],
      ["message", { choices: [{ index: 0, delta: {}, finish_reason: "stop" }] }],
      ["message", "[DONE]"],
    ];

    for (const [ev, data] of events) {
      const next = applyGeminiChatSSEEvent(state, ev, data);
      state = { text: next.text, reasoning: next.reasoning };
    }

    expect(state.text).toBe("Chủ tịch nước là ông Tô Lâm.");
    expect(state.text).not.toContain("chat.completion.chunk");
    expect(state.text).not.toContain('"choices"');
    expect(state.reasoning).toBe("Suy luận 1. ");

    expect(() =>
      applyGeminiChatSSEEvent(state, "error", { error: { message: "rate limited" } }),
    ).toThrow("rate limited");
  });

  it("keeps the Gemini Mirror stage pane mounted (hidden) when switching to API Chat mode", () => {
    const html = renderToStaticMarkup(
      createElement(
        I18nProvider,
        null,
        createElement(
          ToastProvider,
          null,
          createElement(GeminiMirrorPage, {
            railOpen: true,
            fullscreen: false,
            initialMode: "chat",
            onToggleRail: () => {},
            onToggleFullscreen: () => {},
          }),
        ),
      ),
    );

    // Must render both the API Chat view AND keep the mirror pane mounted (hidden)
    // so returning to Web Mirror never remounts the iframe with a consumed single-use ticket.
    expect(html).toContain('data-gemini-mirror-pane="true"');
    expect(html).toMatch(/data-gemini-mirror-pane="true"[^>]*class="hidden"|class="hidden"[^>]*data-gemini-mirror-pane="true"/);
  });
});
