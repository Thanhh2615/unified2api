import { existsSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const require = createRequire(import.meta.url);
const extDirUrl = new URL("../../../../../../extension/", import.meta.url);
const manifestUrl = new URL("manifest.json", extDirUrl);
const patternsPath = fileURLToPath(new URL("key-patterns.js", extDirUrl));
const i18nPath = fileURLToPath(new URL("i18n.js", extDirUrl));
const popupSource = readFileSync(fileURLToPath(new URL("popup.js", extDirUrl)), "utf8");
const popupHtml = readFileSync(fileURLToPath(new URL("popup.html", extDirUrl)), "utf8");
const popupCss = readFileSync(fileURLToPath(new URL("popup.css", extDirUrl)), "utf8");
const keyPatterns = require(patternsPath);
const extI18n = require(i18nPath);

function makeTestJwt(claims) {
  const hdr = Buffer.from(JSON.stringify({ alg: "RS256", typ: "JWT" })).toString("base64url");
  const body = Buffer.from(JSON.stringify(claims)).toString("base64url");
  return `${hdr}.${body}.sig`;
}

describe("Unified2API MV3 extension manifest, font/UI hygiene, and key patterns", () => {
  it("ships a valid MV3 manifest with icons, ChatGPT/CodeBuddy host permissions, and no passive content scripts", () => {
    const manifest = JSON.parse(readFileSync(manifestUrl, "utf8"));
    expect(manifest.manifest_version).toBe(3);
    expect(manifest.incognito).toBe("not_allowed");
    expect(manifest.content_scripts).toBeUndefined();
    expect(manifest.content_security_policy?.extension_pages).toBe("script-src 'self'; object-src 'none'");
    expect(manifest.permissions).toEqual(
      expect.arrayContaining(["cookies", "storage", "alarms", "activeTab", "scripting", "clipboardRead"]),
    );
    expect(manifest.host_permissions).toContain("https://claude.ai/*");
    expect(manifest.host_permissions).toContain("http://127.0.0.1/*");
    for (const host of [
      "https://chatgpt.com/*",
      "https://*.chatgpt.com/*",
      "https://auth.openai.com/*",
      "https://www.codebuddy.ai/*",
      "https://*.codebuddy.ai/*",
      "https://copilot.tencent.com/*",
      "https://*.codebuddy.cn/*",
    ]) {
      expect(manifest.host_permissions, `missing host permission ${host}`).toContain(host);
    }
    for (const size of ["16", "32", "48", "128"]) {
      expect(manifest.icons?.[size]).toBe(`icons/icon-${size}.png`);
      expect(manifest.action?.default_icon?.[size]).toBe(`icons/icon-${size}.png`);
      expect(existsSync(fileURLToPath(new URL(`icons/icon-${size}.png`, extDirUrl)))).toBe(true);
    }
  });

  // Chrome/Edge MV3 silently drops non-Secure cookies (SID, HSID, APISID, SIDCC) from
  // chrome.cookies.getAll({ url: "https://gemini.google.com/" }) unless the extension also
  // holds http:// host permissions. Verified against a real Edge profile: account #3 had 16
  // cookies and no SID/HSID/APISID/SIDCC until "http://google.com/*" was granted.
  it("grants http host permissions so non-Secure Google cookies are not silently dropped", () => {
    const manifest = JSON.parse(readFileSync(manifestUrl, "utf8"));
    for (const host of [
      "https://gemini.google.com/*",
      "https://*.google.com/*",
      "http://google.com/*",
      "http://*.google.com/*",
    ]) {
      expect(manifest.host_permissions, `missing host permission ${host}`).toContain(host);
    }
    // Bumping the manifest version is what makes Chrome/Edge re-read host permissions
    // instead of keeping the cached permission set of the previous unpacked build.
    expect(manifest.version).toBe("2.2.0");
  });

  it("bundles Geist woff2 font and matches Sapphire OLED / Cool Porcelain tokens with slim scrollbars", () => {
    expect(existsSync(fileURLToPath(new URL("fonts/geist.woff2", extDirUrl)))).toBe(true);
    expect(popupCss).toMatch(/@font-face[\s\S]*font-family:\s*"Geist"[\s\S]*url\("fonts\/geist\.woff2"\)/);
    expect(popupCss).toContain("--bg: #000000");
    expect(popupCss).toContain("--surface: #0c0d12");
    expect(popupCss).toContain("--surface-2: #13151d");
    expect(popupCss).toContain("--bg: #f1f3f7");
    expect(popupCss).toContain("scrollbar-width: thin");
    expect(popupCss).toContain("::-webkit-scrollbar");
    expect(popupCss).toMatch(/width:\s*5px/);
    expect(popupCss).not.toContain("#0d9488");
    expect(popupCss).not.toContain("#14b8a6");
    expect(popupCss).not.toContain("999px");
    expect(popupCss).not.toContain(".status-dot");
    expect(popupCss).not.toContain(".context-eyebrow");
    expect(popupHtml).not.toContain("status-dot");
    expect(popupHtml).not.toContain("context-eyebrow");
    expect(popupHtml).toContain('class="status-bar"');
    expect(popupHtml).toContain('id="lang-btn"');
    expect(popupHtml).toContain('id="view-tab-sessions"');
    expect(popupHtml).toContain('id="view-tab-portals"');
    expect(popupHtml).toContain('id="view-tab-recent"');
    expect(popupHtml).toContain("https://chatgpt.com");
    expect(popupHtml).toContain("https://www.codebuddy.ai");
  });

  it("maintains full VI/EN i18n parity with zero CJK or exclamation marks", () => {
    const viKeys = Object.keys(extI18n.MESSAGES.vi).sort();
    const enKeys = Object.keys(extI18n.MESSAGES.en).sort();
    expect(viKeys).toEqual(enKeys);
    for (const lang of ["vi", "en"]) {
      for (const [k, val] of Object.entries(extI18n.MESSAGES[lang])) {
        expect(val, `${lang}.${k} empty`).toBeTruthy();
        expect(val, `${lang}.${k} exclamation`).not.toContain("!");
        expect(val, `${lang}.${k} CJK`).not.toMatch(/[\u4e00-\u9fff]/);
      }
    }
    expect(extI18n.t("en", "msg.healthHttpDetail", [403, "forbidden_origin"])).toBe(
      "Bridge returned HTTP 403 (forbidden_origin).",
    );
    expect(extI18n.t("vi", "msg.healthHttpDetail", [403, "forbidden_origin"])).toBe(
      "Bridge phản hồi HTTP 403 (forbidden_origin).",
    );
  });

  it("identifies all 8 supported portals and extracts Cloudflare account ID from dashboard URLs", () => {
    expect(keyPatterns.identifyPortalFromUrl("https://claude.ai/new")?.provider).toBe("claude");
    expect(keyPatterns.identifyPortalFromUrl("https://gemini.google.com/u/1/app")?.provider).toBe("gemini");
    expect(keyPatterns.identifyPortalFromUrl("https://gemini.google.com/app")?.kind).toBe("cookie");
    expect(keyPatterns.identifyPortalFromUrl("https://aistudio.google.com/app/apikey")).toBeNull();
    expect(keyPatterns.identifyPortalFromUrl("https://chatgpt.com/")?.provider).toBe("chatgpt");
    expect(keyPatterns.identifyPortalFromUrl("https://auth.openai.com/authorize")?.provider).toBe("chatgpt");
    expect(keyPatterns.identifyPortalFromUrl("https://www.codebuddy.ai/profile")?.provider).toBe("codebuddy");
    expect(keyPatterns.identifyPortalFromUrl("https://copilot.tencent.com/")?.provider).toBe("codebuddy");
    expect(keyPatterns.identifyPortalFromUrl("https://www.codebuddy.cn/")?.provider).toBe("codebuddy");
    const or = keyPatterns.identifyPortalFromUrl("https://openrouter.ai/settings/keys");
    expect(or?.provider).toBe("openrouter");
    expect(or?.supportsOAuth).toBe(true);
    const cf = keyPatterns.identifyPortalFromUrl(
      "https://dash.cloudflare.com/0123456789abcdef0123456789abcdef/ai/workers-ai",
    );
    expect(cf?.provider).toBe("cloudflare");
    expect(cf?.accountId).toBe("0123456789abcdef0123456789abcdef");
    expect(keyPatterns.identifyPortalFromUrl("https://build.nvidia.com/explore/discover")?.provider).toBe("nvidia-nim");
    expect(keyPatterns.identifyPortalFromUrl("https://commandcode.ai/studio")?.provider).toBe("cmdcode");
  });

  it("detects modern key formats including CodeBuddy ck_, ChatGPT/CodeBuddy JWTs, and ignores AIza", () => {
    const cgJwt = makeTestJwt({
      "https://api.openai.com/profile": { email: "user@openai.com" },
      "https://api.openai.com/auth": { chatgpt_plan_type: "plus" },
    });
    const cbJwt = makeTestJwt({
      iss: "https://www.codebuddy.ai",
      email: "dev@codebuddy.ai",
    });

    const samples = [
      ["openrouter", "sk-or-v1-" + "a1b2c3d4".repeat(8), "https://openrouter.ai/settings/keys"],
      ["cloudflare", "cfut_ModernScopedCloudflareToken1234567890", "https://dash.cloudflare.com/abc/ai/workers-ai"],
      ["cloudflare", "cfat_AccountOwnedCloudflareToken1234567890", "https://dash.cloudflare.com/profile/api-tokens"],
      ["nvidia-nim", "nvapi-AbCdEf1234567890_-AbCdEf1234567890_-", "https://build.nvidia.com/explore/discover"],
      ["cmdcode", "cc_liveTestKey1234567890abcdef-", "https://commandcode.ai/studio"],
      ["codebuddy", "ck_liveTestCodeBuddyKey1234567890", "https://www.codebuddy.ai"],
      ["claude", "sk-ant-sid01-testCookieValue1234567890abcdef", "https://claude.ai"],
      ["chatgpt", cgJwt, "https://chatgpt.com"],
      ["codebuddy", cbJwt, "https://www.codebuddy.ai"],
    ];
    for (const [expectedProvider, rawKey, url] of samples) {
      const detected = keyPatterns.detectKeyFromText(`Key: ${rawKey} (copy)`, url);
      expect(detected).not.toBeNull();
      expect(detected?.provider).toBe(expectedProvider);
      expect(detected?.value).toBe(rawKey);
      expect(detected?.masked).not.toBe(rawKey);
      expect(detected?.masked).toContain("...");
    }

    // Structured Codex auth.json and CodeBuddy .info JSON detection
    const codexDetected = keyPatterns.detectKeyFromText(
      JSON.stringify({ tokens: { access_token: cgJwt, refresh_token: "rt_123", account_id: "acc_1" } }),
    );
    expect(codexDetected?.provider).toBe("chatgpt");
    expect(codexDetected?.kind).toBe("oauth");

    const cbInfoDetected = keyPatterns.detectKeyFromText(
      JSON.stringify({ auth: { accessToken: cbJwt, domain: "www.codebuddy.cn" }, account: { email: "cn@example.com" } }),
    );
    expect(cbInfoDetected?.provider).toBe("codebuddy");
    expect(cbInfoDetected?.kind).toBe("oauth");
  });

  it("extracts ChatGPT session watches and CodeBuddy credentials from storage/cookies", () => {
    expect(
      keyPatterns.isChatGPTWatchedCookie({ name: "__Secure-next-auth.session-token", domain: "chatgpt.com" }),
    ).toBe(true);
    expect(
      keyPatterns.isChatGPTWatchedCookie({ name: "__Secure-next-auth.session-token", domain: "evil.com" }),
    ).toBe(false);
    expect(
      keyPatterns.hasChatGPTSessionCookie([{ name: "__Secure-next-auth.session-token.0", value: "tok" }]),
    ).toBe(true);

    expect(
      keyPatterns.isCodeBuddyWatchedCookie({ name: "accessToken", domain: ".codebuddy.cn", value: "abc" }),
    ).toBe(true);
    expect(
      keyPatterns.isCodeBuddyWatchedCookie({ name: "accessToken", domain: "example.com", value: "abc" }),
    ).toBe(false);

    const cbJwt = makeTestJwt({ iss: "https://www.codebuddy.cn", email: "cn@codebuddy.cn", uid: "uid_9" });
    const extracted = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.cn/dashboard",
      storageItems: [
        {
          key: "local:codebuddy_auth",
          value: JSON.stringify({
            auth: { accessToken: cbJwt, refreshToken: "rt_cb", domain: "www.codebuddy.cn" },
            account: { email: "cn@codebuddy.cn", uid: "uid_9" },
          }),
        },
      ],
    });
    expect(extracted?.kind).toBe("oauth");
    expect(extracted?.region).toBe("cn");
    expect(extracted?.label).toBe("cn@codebuddy.cn");
    expect(JSON.parse(extracted.value).auth.refreshToken).toBe("rt_cb");
  });

  it("prioritizes active-tab provider candidates and handles Cloudflare legacy 40-char tokens safely", () => {
    const cfLegacy = "Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90";
    const pureHex40 = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";

    expect(
      keyPatterns.detectKeyFromText(cfLegacy, "https://dash.cloudflare.com/0123456789abcdef0123456789abcdef/ai/workers-ai")
        ?.provider,
    ).toBe("cloudflare");
    expect(
      keyPatterns.detectKeyFromText(pureHex40, "https://dash.cloudflare.com/profile/api-tokens"),
    ).toBeNull();
    expect(keyPatterns.detectKeyFromText(cfLegacy, "https://openrouter.ai/settings/keys")).toBeNull();

    // When an OpenRouter page contains both an nvapi example snippet and a real sk-or-v1 key, OpenRouter ranks first!
    const mixed = "Example nvapi-AbCdEf1234567890_-AbCdEf1234567890_- and real sk-or-v1-" + "a1b2c3d4".repeat(8);
    const list = keyPatterns.extractAllKeysFromText(mixed, {
      pageUrl: "https://openrouter.ai/settings/keys",
    });
    expect(list.length).toBe(2);
    expect(list[0]?.provider).toBe("openrouter");

    // AIza / AQ. API keys are no longer captured by the extension.
    expect(keyPatterns.detectKeyFromText("AIzaSyA1234567890abcdefghijklmnopqrstuv")).toBeNull();
  });

  it("extracts Gemini /u/N/ authuser slot and summarizes watched Google cookies", () => {
    expect(keyPatterns.extractGeminiAuthuserFromUrl("https://gemini.google.com/u/3/app")).toBe(3);
    expect(keyPatterns.extractGeminiAuthuserFromUrl("https://gemini.google.com/app")).toBeNull();
    expect(keyPatterns.isGeminiWatchedCookie({ name: "__Secure-1PSIDTS", domain: ".google.com" })).toBe(true);
    expect(keyPatterns.isGeminiWatchedCookie({ name: "OSID", domain: "gemini.google.com" })).toBe(true);
    expect(keyPatterns.isGeminiWatchedCookie({ name: "SID", domain: ".google.com" })).toBe(false);
    expect(keyPatterns.isGeminiWatchedCookie({ name: "OSID", domain: "evilgoogle.com" })).toBe(false);

    const summary = keyPatterns.summarizeGeminiCookies([
      { name: "__Secure-1PSID", value: "psid-val" },
      { name: "__Secure-1PSIDTS", value: "ts-val" },
      { name: "OSID", value: "osid-val" },
    ]);
    expect(summary).toEqual({
      cookieHeader: "__Secure-1PSID=psid-val; __Secure-1PSIDTS=ts-val; OSID=osid-val",
      cookies: [
        { name: "__Secure-1PSID", value: "psid-val", domain: "", path: "" },
        { name: "__Secure-1PSIDTS", value: "ts-val", domain: "", path: "" },
        { name: "OSID", value: "osid-val", domain: "", path: "" },
      ],
      count: 3,
      has1PSID: true,
      has1PSIDTS: true,
      hasOSID: true,
      hasSAPISID: false,
      hasSID: false,
    });
  });

  it("filters Gemini cookies by RFC 6265 domain-match and lets the most specific domain win", () => {
    // Old exports carry no domain at all: they must keep working unchanged.
    expect(keyPatterns.cookieDomainMatchesGemini(undefined)).toBe(true);
    expect(keyPatterns.cookieDomainMatchesGemini("  ")).toBe(true);
    expect(keyPatterns.cookieDomainMatchesGemini("gemini.google.com")).toBe(true);
    expect(keyPatterns.cookieDomainMatchesGemini(".google.com")).toBe(true);
    expect(keyPatterns.cookieDomainMatchesGemini("GOOGLE.COM")).toBe(true);
    expect(keyPatterns.cookieDomainMatchesGemini(".youtube.com")).toBe(false);
    expect(keyPatterns.cookieDomainMatchesGemini("accounts.google.com")).toBe(false);
    expect(keyPatterns.cookieDomainMatchesGemini("evilgoogle.com")).toBe(false);

    // A "export all cookies" dump mixes youtube.com and accounts.google.com in. The latter
    // also owns an OSID, so an unfiltered jar silently overwrites the real Gemini one.
    const summary = keyPatterns.summarizeGeminiCookies([
      { name: "OSID", value: "wrong-osid", domain: ".google.com", path: "/" },
      { name: "YSC", value: "youtube-session", domain: ".youtube.com", path: "/" },
      { name: "OSID", value: "account-osid", domain: "accounts.google.com", path: "/" },
      { name: "__Secure-1PSID", value: "psid-val", domain: ".google.com", path: "/" },
      { name: "SAPISID", value: "sapisid-val", domain: ".google.com", path: "/" },
      { name: "OSID", value: "right-osid", domain: "gemini.google.com", path: "/" },
      { name: "SID", value: "sid-val", domain: ".google.com", path: "/" },
    ]);
    expect(summary.cookies).toEqual([
      { name: "OSID", value: "right-osid", domain: "gemini.google.com", path: "/" },
      { name: "__Secure-1PSID", value: "psid-val", domain: ".google.com", path: "/" },
      { name: "SAPISID", value: "sapisid-val", domain: ".google.com", path: "/" },
      { name: "SID", value: "sid-val", domain: ".google.com", path: "/" },
    ]);
    expect(summary.cookieHeader).toBe(
      "OSID=right-osid; __Secure-1PSID=psid-val; SAPISID=sapisid-val; SID=sid-val",
    );
    expect(summary.cookieHeader).not.toContain("wrong-osid");
    expect(summary.cookieHeader).not.toContain("account-osid");
    expect(summary.cookieHeader).not.toContain("youtube-session");
    expect(summary.count).toBe(4);
    expect(summary.has1PSID).toBe(true);
    expect(summary.hasSAPISID).toBe(true);
    expect(summary.hasOSID).toBe(true);
    expect(summary.hasSID).toBe(true);

    // Export order must not decide the winner: the /u/N-specific cookie always wins.
    const reversed = keyPatterns.summarizeGeminiCookies([
      { name: "OSID", value: "right-osid", domain: "gemini.google.com" },
      { name: "OSID", value: "wrong-osid", domain: ".google.com" },
    ]);
    expect(reversed.cookieHeader).toBe("OSID=right-osid");
    expect(reversed.cookies).toEqual([
      { name: "OSID", value: "right-osid", domain: "gemini.google.com", path: "" },
    ]);

    // hasSID is a diagnostic only: SID stays out of the change-trigger watch list.
    const sidOnly = keyPatterns.summarizeGeminiCookies([
      { name: "SID", value: "only-sid", domain: ".google.com" },
    ]);
    expect(sidOnly.hasSID).toBe(true);
    expect(sidOnly.count).toBe(1);
    expect(keyPatterns.isGeminiWatchedCookie({ name: "SID", domain: ".google.com" })).toBe(false);
  });

  it("restricts bridge URLs strictly to HTTP loopback origins including IPv6 loopback", () => {
    expect(keyPatterns.normalizeLoopbackBridgeUrl("http://127.0.0.1:8081/extra")).toBe("http://127.0.0.1:8081");
    expect(keyPatterns.normalizeLoopbackBridgeUrl("http://localhost:8081")).toBe("http://localhost:8081");
    expect(keyPatterns.normalizeLoopbackBridgeUrl("http://[::1]:8081")).toBe("http://[::1]:8081");
    expect(keyPatterns.normalizeLoopbackBridgeUrl("https://evil.example:8081")).toBeNull();
    expect(keyPatterns.normalizeLoopbackBridgeUrl("http://192.168.1.5:8081")).toBeNull();
  });

  it("keeps the popup/background message protocol in sync so a stale worker is never silent", () => {
    const bg = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");

    // Every message type the popup can send must have a background case. A missing case
    // makes the popup show a dead-end error whenever Chrome keeps an older service worker.
    const sentTypes = new Set(
      [...popupSource.matchAll(/type:\s*"([A-Z][A-Z0-9_]*)"/g)].map((match) => match[1]),
    );
    const handledTypes = new Set(
      [...bg.matchAll(/case\s+"([A-Z][A-Z0-9_]*)":/g)].map((match) => match[1]),
    );
    expect(sentTypes.size).toBeGreaterThan(5);
    for (const type of sentTypes) {
      expect(handledTypes.has(type), `background.js is missing a case for "${type}"`).toBe(true);
    }

    // Both pages must agree on the protocol version, and a mismatch must be reported as
    // "reload the extension" instead of an unexplained failure.
    const popupVersion = Number(
      popupSource.match(/EXPECTED_PROTOCOL_VERSION\s*=\s*(\d+)/)?.[1] ?? NaN,
    );
    const backgroundVersion = Number(
      bg.match(/const PROTOCOL_VERSION\s*=\s*(\d+)/)?.[1] ?? NaN,
    );
    expect(popupVersion).toBeGreaterThan(0);
    expect(backgroundVersion).toBe(popupVersion);
    expect(bg).toMatch(/code:\s*"unknown_message_type"/);
    expect(bg).toMatch(/protocolVersion:\s*PROTOCOL_VERSION/);

    // A stale worker is almost always an old permission set too (missing http://google.com/*),
    // so every reload instruction in both locales must name both browser extension pages.
    for (const lang of ["vi", "en"]) {
      for (const key of ["msg.staleWorker", "msg.unknownType", "msg.geminiWarnSid"]) {
        expect(extI18n.MESSAGES[lang][key]).toMatch(/edge:\/\/extensions/);
        expect(extI18n.MESSAGES[lang][key]).toMatch(/chrome:\/\/extensions/);
      }
    }

    // The structured cookie array is what lets Go apply RFC 6265 domain filtering.
    expect(bg).toMatch(/cookies:\s*summary\.cookies/);
    expect(bg).toMatch(/summary\.hasSAPISID/);
    expect(bg).toMatch(/summary\.hasSID/);
  });

  it("extracts valid nested CodeBuddy credentials, rejects foreign/malformed tokens, and never redeems another client's CLI OAuth state", async () => {
    const tencentStyleJwt = makeTestJwt({
      iss: "https://cloud.tencent.com/login",
      sub: "u_cb_99",
      email: "cb.user@example.com",
    });
    const openaiJwt = makeTestJwt({
      iss: "https://auth.openai.com",
      "https://api.openai.com/auth": { chatgpt_plan_type: "plus" },
      "https://api.openai.com/profile": { email: "user@openai.com" },
    });
    const googleJwt = makeTestJwt({
      iss: "https://accounts.google.com",
      sub: "g_123",
      email: "user@gmail.com",
    });

    // 1. Nested SPA JSON in localStorage ({ state: { auth: ... } } and { code: 0, data: ... })
    const nestedResp = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.ai/profile",
      storageItems: [
        {
          key: "local:cb_session_store",
          value: JSON.stringify({
            state: {
              userInfo: { email: "cb.user@example.com", uid: "u_cb_99" },
              auth: { accessToken: tencentStyleJwt, refreshToken: "rt_nested_1", domain: "www.codebuddy.ai" },
            },
          }),
        },
      ],
    });
    expect(nestedResp?.kind).toBe("oauth");
    expect(nestedResp?.label).toBe("cb.user@example.com");
    expect(nestedResp?.region).toBe("intl");
    expect(JSON.parse(nestedResp.value).auth.refreshToken).toBe("rt_nested_1");

    const dataEnvelopeResp = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.cn/dashboard",
      storageItems: [
        {
          key: "session:auth_response",
          value: JSON.stringify(
            JSON.stringify({
              code: 0,
              data: { access_token: tencentStyleJwt, refresh_token: "rt_data_2", uid: "u_cb_cn" },
            }),
          ),
        },
      ],
    });
    expect(dataEnvelopeResp?.kind).toBe("oauth");
    expect(dataEnvelopeResp?.region).toBe("cn");
    expect(JSON.parse(dataEnvelopeResp.value).auth.refreshToken).toBe("rt_data_2");

    // 2. Neutral storage key JWT on verified CodeBuddy page succeeds, while foreign JWTs and junk are rejected
    const neutralKeyJwt = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.ai/profile",
      storageItems: [{ key: "local:user", value: tencentStyleJwt }],
    });
    expect(neutralKeyJwt?.kind).toBe("oauth");
    expect(neutralKeyJwt?.region).toBe("intl");

    const rejectedForeign = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.ai/profile",
      storageItems: [
        { key: "local:user", value: openaiJwt },
        { key: "local:google", value: googleJwt },
        { key: "local:opaque_junk", value: "plain-opaque-string-not-jwt" },
        { key: "local:bad_json", value: "{not valid json" },
      ],
    });
    expect(rejectedForeign).toBeNull();

    // 3. Real background.js: subdomain cookie succeeds + /started?platform=CLI&state= does NOT steal CLI OAuth state
    const vm = await import("node:vm");
    const bgCode = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");
    const createSandbox = ({ cookiesByDomain, pageUrl, fetchHandler }) => {
      const storeData = {
        token: "a".repeat(64),
        bridgeUrl: "http://127.0.0.1:8081",
        connectionState: "connected",
      };
      const listeners = [];
      const sandbox = {
        U2AI18n: extI18n,
        U2AKeyPatterns: keyPatterns,
        URL,
        TextEncoder,
        TextDecoder,
        AbortController,
        crypto: globalThis.crypto,
        setTimeout,
        clearTimeout,
        console,
        fetch: fetchHandler,
        chrome: {
          runtime: {
            id: "ext-test-id",
            getURL: (p) => `chrome-extension://ext-test-id/${p}`,
            getManifest: () => ({ version: "2.2.0" }),
            onInstalled: { addListener: () => {} },
            onStartup: { addListener: () => {} },
            onMessage: { addListener: (fn) => listeners.push(fn) },
          },
          storage: {
            local: {
              setAccessLevel: async () => {},
              get: async (keys) => {
                const out = {};
                for (const k of keys) {
                  if (k in storeData) out[k] = storeData[k];
                }
                return out;
              },
              set: async (obj) => Object.assign(storeData, obj),
              remove: async (keys) => {
                for (const k of keys) delete storeData[k];
              },
            },
          },
          alarms: {
            get: async () => null,
            create: async () => {},
            onAlarm: { addListener: () => {} },
          },
          action: {
            setBadgeBackgroundColor: async () => {},
            setBadgeText: async () => {},
          },
          cookies: {
            get: async () => null,
            getAll: async (filter) => {
              if (filter && filter.domain && cookiesByDomain[filter.domain]) {
                return cookiesByDomain[filter.domain];
              }
              return [];
            },
            onChanged: { addListener: () => {} },
          },
          tabs: {
            query: async () => [{ id: 42, active: true, url: pageUrl }],
            onUpdated: { addListener: () => {} },
          },
          scripting: {
            executeScript: async ({ func }) => {
              const prevWin = globalThis.window;
              const prevDoc = globalThis.document;
              globalThis.window = {
                location: { href: pageUrl },
                localStorage: { length: 0 },
                sessionStorage: { length: 0 },
              };
              globalThis.document = { querySelectorAll: () => [] };
              try {
                return [{ result: await func() }];
              } finally {
                globalThis.window = prevWin;
                globalThis.document = prevDoc;
              }
            },
          },
        },
      };
      vm.runInNewContext(bgCode, sandbox);
      return { listeners, storeData };
    };

    // 3a. Subdomain cookie (auth.codebuddy.ai) is picked up via domain cookie lookup and synced
    const postedPayloads = [];
    const subCookieHost = createSandbox({
      pageUrl: "https://www.codebuddy.ai/profile",
      cookiesByDomain: {
        "codebuddy.ai": [
          {
            name: "cb_auth",
            domain: "auth.codebuddy.ai",
            path: "/v2",
            value: encodeURIComponent(
              JSON.stringify({ auth: { accessToken: tencentStyleJwt, refreshToken: "rt_sub_cookie" } }),
            ),
          },
        ],
      },
      fetchHandler: async (url, init) => {
        if (String(url) === "http://127.0.0.1:8081/api/hub/bridge/sync") {
          postedPayloads.push(JSON.parse(init.body));
          return {
            ok: true,
            status: 200,
            json: async () => ({
              ok: true,
              provider: "codebuddy",
              status: "added",
              label: "cb.user@example.com",
              masked_key: "eyJ***",
              verified: true,
              provider_enabled: true,
            }),
          };
        }
        return { ok: false, status: 404, json: async () => ({}) };
      },
    });
    const subRes = await new Promise((resolve) => {
      subCookieHost.listeners[0](
        { type: "SYNC_CODEBUDDY_NOW", tabId: 42 },
        { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
        resolve,
      );
    });
    expect(subRes.ok).toBe(true);
    expect(postedPayloads.length).toBe(1);
    expect(JSON.parse(postedPayloads[0].value).auth.refreshToken).toBe("rt_sub_cookie");

    // 3b. On /started?platform=CLI&state=... with empty storage/cookies and offline Bridge, never call /v2/plugin/auth/token
    const cliFetchedUrls = [];
    const cliHost = createSandbox({
      pageUrl: "https://www.codebuddy.ai/started?platform=CLI&state=0b57bb93-27a5-45c4-8903-66557fc2df92",
      cookiesByDomain: {},
      fetchHandler: async (url) => {
        cliFetchedUrls.push(String(url));
        throw new Error("ECONNREFUSED");
      },
    });
    const cliRes = await new Promise((resolve) => {
      cliHost.listeners[0](
        { type: "SYNC_CODEBUDDY_NOW", tabId: 42 },
        { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
        resolve,
      );
    });
    expect(cliRes.ok).toBe(false);
    expect(cliRes.status).toBe("needs_login");
    expect(cliFetchedUrls.some((u) => u.includes("/v2/plugin/auth/token"))).toBe(false);
    expect(cliRes.message).toMatch(/OAuth|\.info|ck_/);
    expect(cliRes.message).toMatch(/ngoại tuyến|offline/i);
  });

  it("extracts ChatGPT session from nested session.accessToken and domain cookies without throwing on missing session", async () => {
    const cgJwt = makeTestJwt({
      iss: "https://auth.openai.com",
      "https://api.openai.com/profile": { email: "cg@example.com" },
      "https://api.openai.com/auth": { chatgpt_plan_type: "plus" },
    });
    const vm = await import("node:vm");
    const bgCode = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");
    const storeData = {
      token: "b".repeat(64),
      bridgeUrl: "http://127.0.0.1:8081",
      connectionState: "connected",
    };
    const posted = [];
    const listeners = [];
    const sandbox = {
      U2AI18n: extI18n,
      U2AKeyPatterns: keyPatterns,
      URL,
      TextEncoder,
      TextDecoder,
      AbortController,
      crypto: globalThis.crypto,
      setTimeout,
      clearTimeout,
      console,
      fetch: async (url, init) => {
        if (String(url) === "https://chatgpt.com/api/auth/session") {
          return {
            ok: true,
            status: 200,
            json: async () => ({
              session: { accessToken: cgJwt },
              user: { email: "cg@example.com", name: "CG User" },
              account: { id: "acc_cg_1" },
            }),
          };
        }
        if (String(url) === "http://127.0.0.1:8081/api/hub/bridge/sync") {
          posted.push(JSON.parse(init.body));
          return {
            ok: true,
            status: 200,
            json: async () => ({
              ok: true,
              provider: "chatgpt",
              status: "added",
              label: "cg@example.com",
              verified: true,
              provider_enabled: true,
            }),
          };
        }
        return { ok: false, status: 404, json: async () => ({}) };
      },
      chrome: {
        runtime: {
          id: "ext-test-id",
          getURL: (p) => `chrome-extension://ext-test-id/${p}`,
          getManifest: () => ({ version: "2.2.0" }),
          onInstalled: { addListener: () => {} },
          onStartup: { addListener: () => {} },
          onMessage: { addListener: (fn) => listeners.push(fn) },
        },
        storage: {
          local: {
            setAccessLevel: async () => {},
            get: async (keys) => {
              const out = {};
              for (const k of keys) if (k in storeData) out[k] = storeData[k];
              return out;
            },
            set: async (obj) => Object.assign(storeData, obj),
            remove: async (keys) => {
              for (const k of keys) delete storeData[k];
            },
          },
        },
        alarms: { get: async () => null, create: async () => {}, onAlarm: { addListener: () => {} } },
        action: { setBadgeBackgroundColor: async () => {}, setBadgeText: async () => {} },
        cookies: {
          get: async () => null,
          getAll: async (filter) => {
            if (filter && filter.domain === "chatgpt.com") {
              return [{ name: "__Secure-next-auth.session-token", domain: ".chatgpt.com", value: "sess_tok" }];
            }
            return [];
          },
          onChanged: { addListener: () => {} },
        },
        tabs: { query: async () => [], onUpdated: { addListener: () => {} } },
        scripting: { executeScript: async () => [] },
      },
    };
    vm.runInNewContext(bgCode, sandbox);

    const res = await new Promise((resolve) => {
      listeners[0](
        { type: "SYNC_CHATGPT_NOW" },
        { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
        resolve,
      );
    });
    expect(res.ok).toBe(true);
    expect(posted.length).toBe(1);
    expect(posted[0].provider).toBe("chatgpt");
    expect(JSON.parse(posted[0].value).access_token).toBe(cgJwt);

    // Quick-paste / clipboard structured nested CodeBuddy JSON + foreign rejection + CLI callback URL guard + Gemini badge wrap CSS
    const nestedPaste = keyPatterns.detectKeyFromText(
      JSON.stringify({ data: { accessToken: makeTestJwt({ iss: "https://www.codebuddy.cn", email: "cn2@codebuddy.cn" }), refreshToken: "rt_p" } }),
      "https://www.codebuddy.cn/profile",
    );
    expect(nestedPaste?.provider).toBe("codebuddy");
    expect(nestedPaste?.kind).toBe("oauth");

    expect(keyPatterns.isCodeBuddyCliCallbackUrl("https://www.codebuddy.ai/started?platform=CLI&state=abc")).toBe(true);
    expect(keyPatterns.isCodeBuddyCliCallbackUrl("https://www.codebuddy.ai/profile")).toBe(false);
    expect(keyPatterns.isCodeBuddyCliCallbackUrl("https://evil.example/started?platform=CLI&state=abc")).toBe(false);
    expect(popupCss).toMatch(/\.row-inline[\s\S]*flex-wrap:\s*wrap/);
  });

  it("rejects Keycloak SSO identity cookies on codebuddy.ai and defaults Gemini sync label to detected Gmail", async () => {
    const keycloakIdentityJwt = makeTestJwt({
      exp: 1828843456,
      iat: 1797307456,
      jti: "jti-1",
      iss: "https://www.codebuddy.ai/auth/realms/copilot",
      sub: "640396ef-59c9-42fd-bbd6-619efdde352a",
      typ: "Serialized-ID",
      sid: "sid-1",
      state_checker: "checker-1",
    });

    const rejectedKc = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.ai/agents",
      cookies: [
        {
          name: "KEYCLOAK_IDENTITY",
          domain: "www.codebuddy.ai",
          path: "/auth/realms/copilot/",
          value: keycloakIdentityJwt,
        },
      ],
    });
    expect(rejectedKc).toBeNull();

    // Email extraction prefers Gmail and ignores noreply addresses
    expect(
      keyPatterns.extractPreferredEmail("Support noreply@google.com | Google Account: Minh (minh.dev@gmail.com)"),
    ).toBe("minh.dev@gmail.com");

    // Gemini sync uses detected Gmail automatically over generic gemini-uN fallback
    const vm = await import("node:vm");
    const bgCode = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");
    const storeData = {
      token: "c".repeat(64),
      bridgeUrl: "http://127.0.0.1:8081",
      connectionState: "connected",
      geminiLabel: "gemini-u0",
      geminiAuthuser: 4,
    };
    const posted = [];
    const listeners = [];
    const sandbox = {
      U2AI18n: extI18n,
      U2AKeyPatterns: keyPatterns,
      URL,
      TextEncoder,
      TextDecoder,
      AbortController,
      crypto: globalThis.crypto,
      setTimeout,
      clearTimeout,
      console,
      fetch: async (url, init) => {
        if (String(url) === "http://127.0.0.1:8081/api/hub/bridge/sync") {
          const body = JSON.parse(init.body);
          posted.push(body);
          return {
            ok: true,
            status: 200,
            json: async () => ({
              ok: true,
              provider: "gemini",
              status: "updated",
              label: body.label,
              verified: true,
              provider_enabled: true,
            }),
          };
        }
        return { ok: false, status: 404, json: async () => ({}) };
      },
      chrome: {
        runtime: {
          id: "ext-test-id",
          getURL: (p) => `chrome-extension://ext-test-id/${p}`,
          getManifest: () => ({ version: "2.2.0" }),
          onInstalled: { addListener: () => {} },
          onStartup: { addListener: () => {} },
          onMessage: { addListener: (fn) => listeners.push(fn) },
        },
        storage: {
          local: {
            setAccessLevel: async () => {},
            get: async (keys) => {
              const out = {};
              for (const k of keys) if (k in storeData) out[k] = storeData[k];
              return out;
            },
            set: async (obj) => Object.assign(storeData, obj),
            remove: async (keys) => {
              for (const k of keys) delete storeData[k];
            },
          },
        },
        alarms: { get: async () => null, create: async () => {}, onAlarm: { addListener: () => {} } },
        action: { setBadgeBackgroundColor: async () => {}, setBadgeText: async () => {} },
        cookies: {
          get: async () => null,
          getAll: async () => [
            { name: "__Secure-1PSID", value: "psid-val", domain: ".google.com", path: "/" },
            { name: "SAPISID", value: "sapisid-val", domain: ".google.com", path: "/" },
            { name: "OSID", value: "osid-val", domain: "gemini.google.com", path: "/" },
            { name: "SID", value: "sid-val", domain: ".google.com", path: "/" },
          ],
          onChanged: { addListener: () => {} },
        },
        tabs: {
          query: async () => [{ id: 77, active: true, url: "https://gemini.google.com/u/4/app" }],
          onUpdated: { addListener: () => {} },
        },
        scripting: {
          executeScript: async ({ func }) => {
            const prevWin = sandbox.window;
            const prevDoc = sandbox.document;
            sandbox.window = { WIZ_global_data: { oPEP7c: "tano261006@gmail.com" } };
            sandbox.document = {
              querySelectorAll: () => [
                { getAttribute: (attr) => (attr === "aria-label" ? "Google Account: Tano (tano261006@gmail.com)" : "") },
              ],
            };
            try {
              return [{ result: await func() }];
            } finally {
              sandbox.window = prevWin;
              sandbox.document = prevDoc;
            }
          },
        },
      },
    };
    vm.runInNewContext(bgCode, sandbox);

    const res = await new Promise((resolve) => {
      listeners[0](
        { type: "SYNC_GEMINI_NOW", authuser: 4, label: "gemini-u0" },
        { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
        resolve,
      );
    });
    expect(res.ok).toBe(true);
    expect(posted.length).toBe(1);
    expect(posted[0].label).toBe("tano261006@gmail.com");
  });

  it("recognizes workbuddy.ai / workbuddy.cn portals, cookies, and tabs for CodeBuddy sync", async () => {
    const manifest = JSON.parse(readFileSync(fileURLToPath(new URL("manifest.json", extDirUrl)), "utf8"));
    expect(manifest.host_permissions).toEqual(
      expect.arrayContaining([
        "https://www.workbuddy.ai/*",
        "https://*.workbuddy.ai/*",
        "https://www.workbuddy.cn/*",
        "https://*.workbuddy.cn/*",
      ]),
    );
    expect(keyPatterns.identifyPortalFromUrl("https://www.workbuddy.ai/")?.provider).toBe("codebuddy");
    expect(keyPatterns.identifyPortalFromUrl("https://www.workbuddy.cn/agents")?.provider).toBe("codebuddy");
    expect(keyPatterns.isCodeBuddyCookieDomain(".workbuddy.ai")).toBe(true);
    expect(keyPatterns.isCodeBuddyCookieDomain("www.workbuddy.cn")).toBe(true);
    expect(
      keyPatterns.isCodeBuddyWatchedCookie({ name: "session", domain: ".workbuddy.ai", value: "abc" }),
    ).toBe(true);

    const wbJwt = makeTestJwt({ iss: "https://www.workbuddy.ai", email: "wb.user@gmail.com", uid: "wb_1" });
    const extracted = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.workbuddy.ai/agents",
      storageItems: [
        {
          key: "local:workbuddy_auth",
          value: JSON.stringify({
            auth: { accessToken: wbJwt, refreshToken: "rt_wb_1", domain: "www.workbuddy.ai" },
            account: { email: "wb.user@gmail.com", uid: "wb_1" },
          }),
        },
      ],
      cookies: [],
    });
    expect(extracted?.kind).toBe("oauth");
    expect(extracted?.region).toBe("intl");
    expect(extracted?.domain).toBe("www.workbuddy.ai");
    expect(extracted?.label).toBe("wb.user@gmail.com");

    const wbKey = keyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.workbuddy.ai/settings",
      cookies: [{ name: "wb_api_key", domain: "www.workbuddy.ai", value: "ck_workbuddyKey1234567890" }],
    });
    expect(wbKey?.kind).toBe("api_key");
    expect(wbKey?.domain).toBe("www.workbuddy.ai");

    // Verify background.js queries workbuddy.ai tabs and cookies on SYNC_CODEBUDDY_NOW
    const vm = await import("node:vm");
    const bgCode = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");
    const storeData = {
      token: "d".repeat(64),
      bridgeUrl: "http://127.0.0.1:8081",
      connectionState: "connected",
    };
    const queriedCookieDomains = [];
    const posted = [];
    const listeners = [];
    const sandbox = {
      U2AI18n: extI18n,
      U2AKeyPatterns: keyPatterns,
      URL,
      TextEncoder,
      TextDecoder,
      AbortController,
      crypto: globalThis.crypto,
      setTimeout,
      clearTimeout,
      console,
      fetch: async (url, init) => {
        if (String(url) === "http://127.0.0.1:8081/api/hub/bridge/sync") {
          posted.push(JSON.parse(init.body));
          return {
            ok: true,
            status: 200,
            json: async () => ({
              ok: true,
              provider: "codebuddy",
              status: "added",
              label: "wb.user@gmail.com",
              verified: true,
              provider_enabled: true,
            }),
          };
        }
        return { ok: false, status: 404, json: async () => ({}) };
      },
      chrome: {
        runtime: {
          id: "ext-test-id",
          getURL: (p) => `chrome-extension://ext-test-id/${p}`,
          getManifest: () => ({ version: "2.2.0" }),
          onInstalled: { addListener: () => {} },
          onStartup: { addListener: () => {} },
          onMessage: { addListener: (fn) => listeners.push(fn) },
        },
        storage: {
          local: {
            setAccessLevel: async () => {},
            get: async (keys) => {
              const out = {};
              for (const k of keys) if (k in storeData) out[k] = storeData[k];
              return out;
            },
            set: async (obj) => Object.assign(storeData, obj),
            remove: async (keys) => {
              for (const k of keys) delete storeData[k];
            },
          },
        },
        alarms: { get: async () => null, create: async () => {}, onAlarm: { addListener: () => {} } },
        action: { setBadgeBackgroundColor: async () => {}, setBadgeText: async () => {} },
        cookies: {
          get: async () => null,
          getAll: async (spec) => {
            if (spec && spec.domain) queriedCookieDomains.push(spec.domain);
            if (spec && spec.domain === "workbuddy.ai") {
              return [
                {
                  name: "wb_session",
                  domain: ".workbuddy.ai",
                  value: encodeURIComponent(
                    JSON.stringify({
                      auth: { accessToken: wbJwt, refreshToken: "rt_wb_cookie", domain: "www.workbuddy.ai" },
                      account: { email: "wb.user@gmail.com" },
                    }),
                  ),
                },
              ];
            }
            return [];
          },
          onChanged: { addListener: () => {} },
        },
        tabs: {
          query: async (q) => {
            const patternsList = Array.isArray(q && q.url) ? q.url : [];
            if (patternsList.some((p) => p.includes("workbuddy.ai"))) {
              return [{ id: 88, active: true, url: "https://www.workbuddy.ai/agents" }];
            }
            return [];
          },
          onUpdated: { addListener: () => {} },
        },
        scripting: {
          executeScript: async () => [{ result: { url: "https://www.workbuddy.ai/agents", storageItems: [], textSnippets: [] } }],
        },
      },
    };
    vm.runInNewContext(bgCode, sandbox);

    const res = await new Promise((resolve) => {
      listeners[0](
        { type: "SYNC_CODEBUDDY_NOW", tabId: 88 },
        { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
        resolve,
      );
    });
    expect(queriedCookieDomains).toContain("workbuddy.ai");
    expect(res.ok).toBe(true);
    expect(posted.length).toBe(1);
    expect(JSON.parse(posted[0].value).auth.domain).toBe("www.workbuddy.ai");
  });

  it("checks bridge health with POST first, falls back to GET on 405, and localizes error codes", async () => {
    const vm = await import("node:vm");
    const bgCode = readFileSync(fileURLToPath(new URL("background.js", extDirUrl)), "utf8");
    const storeData = {
      token: "e".repeat(64),
      bridgeUrl: "http://127.0.0.1:8081",
      connectionState: "connected",
      lang: "en",
    };
    const calls = [];
    const listeners = [];
    let postStatus = 405;
    let getStatus = 200;
    const sandbox = {
      U2AI18n: extI18n,
      U2AKeyPatterns: keyPatterns,
      URL,
      TextEncoder,
      TextDecoder,
      AbortController,
      crypto: globalThis.crypto,
      setTimeout,
      clearTimeout,
      console,
      fetch: async (url, init) => {
        calls.push({ url: String(url), method: init.method });
        if (init.method === "POST") {
          return {
            ok: postStatus >= 200 && postStatus < 300,
            status: postStatus,
            json: async () =>
              postStatus === 200
                ? { ok: true, server_version: "v2.2.0" }
                : { error: { code: "method_not_allowed", message: "Method not allowed" } },
          };
        }
        return {
          ok: getStatus >= 200 && getStatus < 300,
          status: getStatus,
          json: async () =>
            getStatus === 200
              ? { ok: true, server_version: "v2.2.0" }
              : { error: { code: "forbidden_origin", message: "Bridge accepts paired browser extension origins only." } },
        };
      },
      chrome: {
        runtime: {
          id: "ext-test-id",
          getURL: (p) => `chrome-extension://ext-test-id/${p}`,
          getManifest: () => ({ version: "2.2.0" }),
          onInstalled: { addListener: () => {} },
          onStartup: { addListener: () => {} },
          onMessage: { addListener: (fn) => listeners.push(fn) },
        },
        storage: {
          local: {
            setAccessLevel: async () => {},
            get: async (keys) => {
              const out = {};
              for (const k of keys) if (k in storeData) out[k] = storeData[k];
              return out;
            },
            set: async (obj) => Object.assign(storeData, obj),
            remove: async (keys) => {
              for (const k of keys) delete storeData[k];
            },
          },
        },
        alarms: { get: async () => null, create: async () => {}, onAlarm: { addListener: () => {} } },
        action: { setBadgeBackgroundColor: async () => {}, setBadgeText: async () => {} },
        cookies: { get: async () => null, getAll: async () => [], onChanged: { addListener: () => {} } },
        tabs: { query: async () => [], onUpdated: { addListener: () => {} } },
        scripting: { executeScript: async () => [] },
      },
    };
    vm.runInNewContext(bgCode, sandbox);

    const send = (msg) =>
      new Promise((resolve) => {
        listeners[0](
          msg,
          { id: "ext-test-id", url: "chrome-extension://ext-test-id/popup.html" },
          resolve,
        );
      });

    // 1. Old server returns 404 (catch-all /api/) or 405 for POST -> falls back to GET and succeeds
    const fallback404Res = await send({ type: "CHECK_HEALTH" });
    expect(calls).toEqual([
      { url: "http://127.0.0.1:8081/api/hub/bridge/health", method: "POST" },
      { url: "http://127.0.0.1:8081/api/hub/bridge/health", method: "GET" },
    ]);
    expect(fallback404Res.connectionState).toBe("connected");
    expect(fallback404Res.lang).toBe("en");

    calls.length = 0;
    postStatus = 404;
    const fallbackRes = await send({ type: "CHECK_HEALTH" });
    expect(calls).toEqual([
      { url: "http://127.0.0.1:8081/api/hub/bridge/health", method: "POST" },
      { url: "http://127.0.0.1:8081/api/hub/bridge/health", method: "GET" },
    ]);
    expect(fallbackRes.connectionState).toBe("connected");
    expect(fallbackRes.lang).toBe("en");

    // 2. When health fails with 403 forbidden_origin, localized detail surfaces clearly
    calls.length = 0;
    getStatus = 403;
    const failRes = await send({ type: "CHECK_HEALTH" });
    expect(failRes.connectionState).toBe("offline");
    expect(failRes.lastError).toBe("Bridge returned HTTP 403 (forbidden_origin).");

    // 3. SET_LANG switches background error text to Vietnamese
    await send({ type: "SET_LANG", lang: "vi" });
    const failViRes = await send({ type: "CHECK_HEALTH" });
    expect(failViRes.lang).toBe("vi");
    expect(failViRes.lastError).toBe("Bridge phản hồi HTTP 403 (forbidden_origin).");

    // 4. Modern server accepting POST /health completes in one POST without GET fallback
    calls.length = 0;
    postStatus = 200;
    const postRes = await send({ type: "CHECK_HEALTH" });
    expect(calls).toEqual([{ url: "http://127.0.0.1:8081/api/hub/bridge/health", method: "POST" }]);
    expect(postRes.connectionState).toBe("connected");
  });
});
