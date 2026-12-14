import { existsSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const require = createRequire(import.meta.url);
const extDirUrl = new URL("../../../../../../extension/", import.meta.url);
const manifestUrl = new URL("manifest.json", extDirUrl);
const patternsPath = fileURLToPath(new URL("key-patterns.js", extDirUrl));
const popupSource = readFileSync(fileURLToPath(new URL("popup.js", extDirUrl)), "utf8");
const keyPatterns = require(patternsPath);

describe("Unified2API MV3 extension v2 manifest, icons, and key patterns", () => {
  it("ships a valid MV3 manifest with icons, minimal host permissions, and no passive content scripts", () => {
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
    expect(manifest.version).toBe("2.1.2");
  });

  it("identifies all 6 supported portals and extracts Cloudflare account ID from dashboard URLs", () => {
    expect(keyPatterns.identifyPortalFromUrl("https://claude.ai/new")?.provider).toBe("claude");
    expect(keyPatterns.identifyPortalFromUrl("https://gemini.google.com/u/1/app")?.provider).toBe("gemini");
    expect(keyPatterns.identifyPortalFromUrl("https://gemini.google.com/app")?.kind).toBe("cookie");
    expect(keyPatterns.identifyPortalFromUrl("https://aistudio.google.com/app/apikey")).toBeNull();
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

  it("detects modern key formats including Cloudflare cfut_/cfat_, trailing hyphens, and ignores AIza", () => {
    const samples = [
      ["openrouter", "sk-or-v1-" + "a1b2c3d4".repeat(8), "https://openrouter.ai/settings/keys"],
      ["cloudflare", "cfut_ModernScopedCloudflareToken1234567890", "https://dash.cloudflare.com/abc/ai/workers-ai"],
      ["cloudflare", "cfat_AccountOwnedCloudflareToken1234567890", "https://dash.cloudflare.com/profile/api-tokens"],
      ["nvidia-nim", "nvapi-AbCdEf1234567890_-AbCdEf1234567890_-", "https://build.nvidia.com/explore/discover"],
      ["cmdcode", "cc_liveTestKey1234567890abcdef-", "https://commandcode.ai/studio"],
      ["claude", "sk-ant-sid01-testCookieValue1234567890abcdef", "https://claude.ai"],
    ];
    for (const [expectedProvider, rawKey, url] of samples) {
      const detected = keyPatterns.detectKeyFromText(`Key: ${rawKey} (copy)`, url);
      expect(detected).not.toBeNull();
      expect(detected?.provider).toBe(expectedProvider);
      expect(detected?.value).toBe(rawKey);
      expect(detected?.masked).not.toBe(rawKey);
      expect(detected?.masked).toContain("...");
    }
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
    // so every reload instruction must name both browser extension pages.
    for (const source of [bg, popupSource]) {
      expect(source).toMatch(/edge:\/\/extensions/);
      expect(source).toMatch(/chrome:\/\/extensions/);
    }

    // The structured cookie array is what lets Go apply RFC 6265 domain filtering.
    expect(bg).toMatch(/cookies:\s*summary\.cookies/);
    expect(bg).toMatch(/summary\.hasSAPISID/);
    expect(bg).toMatch(/summary\.hasSID/);
  });
});
