(function (root, factory) {
  const api = factory();
  if (typeof module === "object" && module.exports) {
    module.exports = api;
  }
  if (root && typeof root === "object") {
    root.U2AKeyPatterns = api;
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  const PROVIDER_LABELS = {
    claude: "Claude",
    gemini: "Gemini",
    openrouter: "OpenRouter",
    cloudflare: "Cloudflare Workers AI",
    "nvidia-nim": "NVIDIA NIM",
    cmdcode: "Command Code",
  };

  const PORTAL_CATALOG = [
    {
      provider: "claude",
      label: "Claude.ai",
      hosts: ["claude.ai"],
      portalUrl: "https://claude.ai",
      kind: "cookie",
      hint: "Tự động đồng bộ cookie sessionKey khi bạn đăng nhập trên trình duyệt này.",
    },
    {
      provider: "gemini",
      label: "Gemini",
      hosts: ["gemini.google.com"],
      portalUrl: "https://gemini.google.com",
      kind: "cookie",
      hint: "Tự động đồng bộ cookie phiên gemini.google.com (__Secure-1PSID, __Secure-1PSIDTS, OSID) theo khe /u/N/.",
    },
    {
      provider: "openrouter",
      label: "OpenRouter",
      hosts: ["openrouter.ai"],
      portalUrl: "https://openrouter.ai/settings/keys",
      kind: "api_key",
      supportsOAuth: true,
      hint: "Khuyến nghị dùng đăng nhập 1 chạm OAuth PKCE trên Unified2API, hoặc copy khóa sk-or-v1-...",
    },
    {
      provider: "cloudflare",
      label: "Cloudflare Workers AI",
      hosts: ["dash.cloudflare.com"],
      portalUrl: "https://dash.cloudflare.com/profile/api-tokens",
      kind: "api_key",
      requiresAccountId: true,
      hint: "Hỗ trợ token mới cfut_/cfat_ và token 40 ký tự; tự đọc Account ID từ URL hoặc dò qua API.",
    },
    {
      provider: "nvidia-nim",
      label: "NVIDIA NIM",
      hosts: ["build.nvidia.com"],
      portalUrl: "https://build.nvidia.com/explore/discover",
      kind: "api_key",
      hint: "Mở một model bất kỳ -> chọn Get API Key (nvapi-...) rồi bấm Quét tab hoặc Dán từ Clipboard.",
    },
    {
      provider: "cmdcode",
      label: "Command Code",
      hosts: ["commandcode.ai"],
      portalUrl: "https://commandcode.ai/studio",
      kind: "api_key",
      hint: "Tạo khóa cc_... trong Command Code Studio -> lưu trực tiếp vào mục Command Code.",
    },
  ];

  // Lookbehind/lookahead excludes token chars so keys ending with `-` or `_` are never truncated.
  const STRICT_PATTERNS = [
    { provider: "claude", kind: "cookie", regex: /(?<![A-Za-z0-9_-])(sk-ant-sid[0-9A-Za-z_-]{20,})(?![A-Za-z0-9_-])/g },
    { provider: "openrouter", kind: "api_key", regex: /(?<![A-Za-z0-9_-])(sk-or-v1-[a-fA-F0-9]{64})(?![A-Za-z0-9_-])/g },
    { provider: "cloudflare", kind: "api_key", regex: /(?<![A-Za-z0-9_-])(cf[ua]t_[0-9A-Za-z_-]{20,})(?![A-Za-z0-9_-])/g },
    { provider: "nvidia-nim", kind: "api_key", regex: /(?<![A-Za-z0-9_-])(nvapi-[0-9A-Za-z_-]{20,})(?![A-Za-z0-9_-])/g },
    { provider: "cmdcode", kind: "api_key", regex: /(?<![A-Za-z0-9_-])(cc_[0-9A-Za-z_-]{20,})(?![A-Za-z0-9_-])/g },
  ];

  const CLOUDFLARE_LEGACY_TOKEN_RE = /(?<![A-Za-z0-9_-])([A-Za-z0-9_-]{40})(?![A-Za-z0-9_-])/g;

  function maskKey(secret) {
    const trimmed = String(secret || "").trim();
    if (trimmed.length <= 10) return "***";
    return trimmed.slice(0, 6) + "..." + trimmed.slice(-4);
  }

  function isLikelyCloudflareLegacyToken(candidate) {
    if (!candidate || candidate.length !== 40) return false;
    if (/^[0-9a-fA-F]{40}$/.test(candidate)) return false; // pure hex SHA-1/ID
    const classes =
      Number(/[A-Z]/.test(candidate)) +
      Number(/[a-z]/.test(candidate)) +
      Number(/[0-9]/.test(candidate)) +
      Number(/[_-]/.test(candidate));
    return classes >= 2 && /[A-Za-z]/.test(candidate);
  }

  function extractCloudflareAccountIdFromUrl(pageUrl) {
    try {
      const u = new URL(String(pageUrl || ""));
      if (u.hostname !== "dash.cloudflare.com") return "";
      const match = u.pathname.match(/^\/([a-f0-9]{32})(?:\/|$)/i);
      return match && match[1] ? match[1].toLowerCase() : "";
    } catch {
      return "";
    }
  }

  function identifyPortalFromUrl(pageUrl) {
    try {
      const u = new URL(String(pageUrl || ""));
      if (u.protocol !== "https:" && u.protocol !== "http:") return null;
      const host = u.hostname.toLowerCase();
      for (let i = 0; i < PORTAL_CATALOG.length; i++) {
        const entry = PORTAL_CATALOG[i];
        if (entry.hosts.some((h) => host === h || host.endsWith("." + h))) {
          const accountId =
            entry.provider === "cloudflare" ? extractCloudflareAccountIdFromUrl(pageUrl) : "";
          return {
            provider: entry.provider,
            label: entry.label,
            kind: entry.kind,
            portalUrl: entry.portalUrl,
            hint: entry.hint,
            supportsOAuth: Boolean(entry.supportsOAuth),
            requiresAccountId: Boolean(entry.requiresAccountId),
            accountId: accountId,
          };
        }
      }
      return null;
    } catch {
      return null;
    }
  }

  function extractAllKeysFromText(text, options) {
    const source = String(text || "");
    if (!source) return [];
    const bounded = source.length > 65536 ? source.slice(0, 65536) : source;
    const opts = options && typeof options === "object" ? options : {};
    const pageUrl = typeof opts.pageUrl === "string" ? opts.pageUrl : "";
    const portal = pageUrl ? identifyPortalFromUrl(pageUrl) : null;
    const contextProvider = opts.contextProvider || (portal ? portal.provider : "");
    const accountId =
      opts.accountId || (portal && portal.accountId ? portal.accountId : "");

    const seen = new Set();
    const matches = [];

    const pushMatch = (provider, kind, value) => {
      const trimmed = String(value || "").trim();
      if (!trimmed) return;
      const dedupKey = provider + "\0" + trimmed;
      if (seen.has(dedupKey)) return;
      seen.add(dedupKey);
      matches.push({
        provider: provider,
        providerLabel: PROVIDER_LABELS[provider] || provider,
        kind: kind || (provider === "claude" ? "cookie" : "api_key"),
        value: trimmed,
        masked: maskKey(trimmed),
        accountId: provider === "cloudflare" && accountId ? accountId : "",
      });
    };

    for (let i = 0; i < STRICT_PATTERNS.length; i++) {
      const rule = STRICT_PATTERNS[i];
      rule.regex.lastIndex = 0;
      let m;
      while ((m = rule.regex.exec(bounded)) !== null) {
        if (m[1]) {
          pushMatch(rule.provider, rule.kind, m[1]);
        }
        if (matches.length >= 16) break;
      }
    }

    if (contextProvider === "cloudflare") {
      CLOUDFLARE_LEGACY_TOKEN_RE.lastIndex = 0;
      let m;
      while ((m = CLOUDFLARE_LEGACY_TOKEN_RE.exec(bounded)) !== null) {
        if (m[1] && isLikelyCloudflareLegacyToken(m[1])) {
          pushMatch("cloudflare", "api_key", m[1]);
        }
        if (matches.length >= 16) break;
      }
    }

    // Prioritize candidates matching the active tab's verified provider first.
    if (contextProvider) {
      matches.sort((a, b) => {
        const aMatch = a.provider === contextProvider ? 0 : 1;
        const bMatch = b.provider === contextProvider ? 0 : 1;
        return aMatch - bMatch;
      });
    }

    return matches;
  }

  function detectKeyFromText(text, pageUrl, contextProvider) {
    const list = extractAllKeysFromText(text, { pageUrl, contextProvider });
    return list.length > 0 ? list[0] : null;
  }

  function normalizeLoopbackBridgeUrl(raw) {
    const fallback = "http://127.0.0.1:8081";
    const trimmed = String(raw || "").trim();
    if (!trimmed) return fallback;
    try {
      const u = new URL(trimmed);
      if (u.protocol !== "http:") return null;
      if (u.hostname !== "127.0.0.1" && u.hostname !== "localhost" && u.hostname !== "[::1]" && u.hostname !== "::1") {
        return null;
      }
      return u.origin;
    } catch {
      return null;
    }
  }

  const GEMINI_WATCH_COOKIE_NAMES = ["__Secure-1PSIDTS", "__Secure-1PSID", "OSID", "SAPISID"];
  const GEMINI_COOKIE_HOST = "gemini.google.com";

  function isGoogleCookieDomain(domain) {
    const clean = String(domain || "").trim().toLowerCase();
    return clean === "google.com" || clean.endsWith(".google.com");
  }

  function isGeminiWatchedCookie(cookie) {
    if (!cookie || typeof cookie !== "object") return false;
    return GEMINI_WATCH_COOKIE_NAMES.includes(cookie.name) && isGoogleCookieDomain(cookie.domain);
  }

  function extractGeminiAuthuserFromUrl(rawUrl) {
    try {
      const u = new URL(String(rawUrl || ""));
      if (u.hostname.toLowerCase() !== "gemini.google.com") return null;
      const m = u.pathname.match(/\/u\/(\d+)(?:\/|$)/);
      if (!m) return null;
      const idx = Number(m[1]);
      return Number.isInteger(idx) && idx >= 0 && idx <= 9 ? idx : null;
    } catch {
      return null;
    }
  }

  // RFC 6265 domain-match against gemini.google.com: the cookie's Domain must equal the host
  // or be a dot-suffix of it. An "export all cookies" dump also carries accounts.google.com and
  // youtube.com; accounts.google.com owns its own OSID, so an unfiltered jar silently
  // overwrites the real Gemini one (upstream: gemini-web2api-go cookieDomainMatches).
  // A missing domain means the export never carried one (older builds, unit tests) and is kept.
  function cookieDomainMatchesGemini(domain) {
    const clean = String(domain || "")
      .trim()
      .toLowerCase()
      .replace(/^\./, "");
    if (!clean) return true;
    return clean === GEMINI_COOKIE_HOST || GEMINI_COOKIE_HOST.endsWith("." + clean);
  }

  function summarizeGeminiCookies(rawCookies) {
    const list = Array.isArray(rawCookies) ? rawCookies : [];
    const order = [];
    const byName = new Map();
    for (let i = 0; i < list.length; i++) {
      const item = list[i];
      if (!item || typeof item !== "object") continue;
      const name = String(item.name || "").trim();
      const value = String(item.value || "").trim();
      if (!name || !value) continue;
      if (!cookieDomainMatchesGemini(item.domain)) continue;
      const domain = String(item.domain || "").trim();
      const path = String(item.path || "").trim();
      const specificity = domain.replace(/^\./, "").length;
      const prev = byName.get(name);
      if (!prev) {
        order.push(name);
        byName.set(name, { name: name, value: value, domain: domain, path: path, specificity: specificity });
        continue;
      }
      // Longest domain wins regardless of export order, matching gemini-web2api-go
      // joinCookieEntries: gemini.google.com (23) beats .google.com (10).
      if (specificity > prev.specificity) {
        byName.set(name, { name: name, value: value, domain: domain, path: path, specificity: specificity });
      }
    }
    const cookies = [];
    const pairs = [];
    for (let i = 0; i < order.length; i++) {
      const entry = byName.get(order[i]);
      if (!entry) continue;
      cookies.push({ name: entry.name, value: entry.value, domain: entry.domain, path: entry.path });
      pairs.push(entry.name + "=" + entry.value);
    }
    return {
      cookieHeader: pairs.join("; "),
      cookies: cookies,
      count: cookies.length,
      has1PSID: byName.has("__Secure-1PSID"),
      has1PSIDTS: byName.has("__Secure-1PSIDTS"),
      hasOSID: byName.has("OSID"),
      hasSAPISID: byName.has("SAPISID"),
      hasSID: byName.has("SID"),
    };
  }

  return {
    PROVIDER_LABELS: PROVIDER_LABELS,
    PORTAL_CATALOG: PORTAL_CATALOG,
    GEMINI_WATCH_COOKIE_NAMES: GEMINI_WATCH_COOKIE_NAMES,
    maskKey: maskKey,
    isLikelyCloudflareLegacyToken: isLikelyCloudflareLegacyToken,
    extractCloudflareAccountIdFromUrl: extractCloudflareAccountIdFromUrl,
    identifyPortalFromUrl: identifyPortalFromUrl,
    extractAllKeysFromText: extractAllKeysFromText,
    detectKeyFromText: detectKeyFromText,
    normalizeLoopbackBridgeUrl: normalizeLoopbackBridgeUrl,
    isGoogleCookieDomain: isGoogleCookieDomain,
    cookieDomainMatchesGemini: cookieDomainMatchesGemini,
    isGeminiWatchedCookie: isGeminiWatchedCookie,
    extractGeminiAuthuserFromUrl: extractGeminiAuthuserFromUrl,
    summarizeGeminiCookies: summarizeGeminiCookies,
  };
});
