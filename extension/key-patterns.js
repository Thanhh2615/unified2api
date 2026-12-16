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
    chatgpt: "ChatGPT",
    codebuddy: "CodeBuddy",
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
      provider: "chatgpt",
      label: "ChatGPT",
      hosts: ["chatgpt.com", "auth.openai.com"],
      portalUrl: "https://chatgpt.com",
      kind: "oauth",
      hint: "Đồng bộ tự động phiên chatgpt.com (accessToken JWT) hoặc dán token / Codex auth.json.",
    },
    {
      provider: "codebuddy",
      label: "CodeBuddy",
      hosts: ["codebuddy.ai", "workbuddy.ai", "copilot.tencent.com", "codebuddy.cn", "workbuddy.cn"],
      portalUrl: "https://www.codebuddy.ai",
      kind: "oauth",
      supportsOAuth: true,
      hint: "WorkBuddy Web dùng cookie phiên riêng. Hãy dùng Đăng nhập CodeBuddy OAuth 1 chạm, hoặc dán tệp ~/.codebuddy/.info / khóa ck_...",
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
    { provider: "codebuddy", kind: "api_key", regex: /(?<![A-Za-z0-9_-])(ck_[0-9A-Za-z_-]{16,})(?![A-Za-z0-9_-])/g },
  ];

  const CLOUDFLARE_LEGACY_TOKEN_RE = /(?<![A-Za-z0-9_-])([A-Za-z0-9_-]{40})(?![A-Za-z0-9_-])/g;
  const JWT_RE = /(?<![A-Za-z0-9_.-])(eyJ[A-Za-z0-9_-]{8,}\.ey[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{3,})(?![A-Za-z0-9_.-])/g;

  function maskKey(secret) {
    const trimmed = String(secret || "").trim();
    if (trimmed.length <= 10) return "***";
    return trimmed.slice(0, 6) + "..." + trimmed.slice(-4);
  }

  function decodeBase64UrlUtf8(segment) {
    const raw = String(segment || "").replace(/-/g, "+").replace(/_/g, "/");
    const padded = raw + "=".repeat((4 - (raw.length % 4)) % 4);
    if (typeof atob === "function") {
      const bin = atob(padded);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) {
        bytes[i] = bin.charCodeAt(i);
      }
      return new TextDecoder().decode(bytes);
    }
    if (typeof Buffer === "function") {
      return Buffer.from(padded, "base64").toString("utf8");
    }
    return "";
  }

  function decodeJwtClaims(token) {
    const parts = String(token || "").trim().split(".");
    if (parts.length !== 3 || !parts[1]) return null;
    try {
      const parsed = JSON.parse(decodeBase64UrlUtf8(parts[1]));
      return parsed && typeof parsed === "object" ? parsed : null;
    } catch {
      return null;
    }
  }

  const EMAIL_RE = /(?<![A-Za-z0-9._%+-])([A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24})(?![A-Za-z0-9._%+-])/g;
  const IGNORED_EMAIL_LOCAL_RE = /^(no-?reply|donotreply|do-not-reply|mailer-daemon|postmaster|support|privacy|security|help|abuse|notifications?)$/i;
  const IGNORED_EMAIL_DOMAIN_RE = /^(example\.(com|org|net)|localhost|invalid|test)$/i;
  const KEYCLOAK_COOKIE_NAME_RE = /^(KEYCLOAK_IDENTITY|KEYCLOAK_SESSION|KC_RESTART)/i;

  function extractPreferredEmail(text) {
    const source = String(text || "");
    if (!source) return "";
    const bounded = source.length > 65536 ? source.slice(0, 65536) : source;
    EMAIL_RE.lastIndex = 0;
    const valid = [];
    const seen = new Set();
    let m;
    while ((m = EMAIL_RE.exec(bounded)) !== null) {
      const candidate = String(m[1] || "").trim().toLowerCase();
      if (!candidate || seen.has(candidate)) continue;
      const atIdx = candidate.indexOf("@");
      if (atIdx <= 0) continue;
      const local = candidate.slice(0, atIdx);
      const domain = candidate.slice(atIdx + 1);
      if (IGNORED_EMAIL_LOCAL_RE.test(local) || IGNORED_EMAIL_DOMAIN_RE.test(domain)) continue;
      seen.add(candidate);
      valid.push(candidate);
      if (valid.length >= 24) break;
    }
    if (valid.length === 0) return "";
    const gmail = valid.find((email) => email.endsWith("@gmail.com") || email.endsWith("@googlemail.com"));
    return gmail || valid[0];
  }

  function isKeycloakIdentityJwt(claims, keyOrCookieName) {
    if (keyOrCookieName && KEYCLOAK_COOKIE_NAME_RE.test(String(keyOrCookieName).trim())) {
      return true;
    }
    if (!claims || typeof claims !== "object") return false;
    const typ = String(claims.typ || "").trim().toLowerCase();
    if (typ === "serialized-id" || typ === "id") {
      return true;
    }
    if (typeof claims.state_checker === "string" && claims.state_checker.trim()) {
      return true;
    }
    const iss = String(claims.iss || "").toLowerCase();
    if (iss.includes("/auth/realms/") && !claims.aud && !claims.azp && !claims.scope) {
      return true;
    }
    return false;
  }

  function isForeignJwtClaims(claims, targetProvider) {
    if (!claims || typeof claims !== "object") return false;
    if (isKeycloakIdentityJwt(claims, "")) {
      return true;
    }
    const iss = String(claims.iss || "").toLowerCase();
    const isOpenAI = Boolean(
      claims["https://api.openai.com/auth"] ||
        claims["https://api.openai.com/profile"] ||
        iss.includes("openai.com") ||
        iss.includes("chatgpt.com"),
    );
    if (targetProvider !== "chatgpt" && isOpenAI) {
      return true;
    }
    const isGoogle = iss.includes("accounts.google.com") || iss.includes("google.com");
    if (isGoogle) {
      return true;
    }
    const isAnthropic = iss.includes("anthropic.com") || iss.includes("claude.ai");
    if (isAnthropic) {
      return true;
    }
    const isGitHub = iss.includes("github.com");
    if (isGitHub) {
      return true;
    }
    return false;
  }

  function classifyJwtProvider(token, contextProvider) {
    const claims = decodeJwtClaims(token);
    if (!claims) return "";
    if (isKeycloakIdentityJwt(claims, "")) {
      return "";
    }
    if (claims["https://api.openai.com/auth"] || claims["https://api.openai.com/profile"]) {
      return "chatgpt";
    }
    const iss = String(claims.iss || "").toLowerCase();
    if (iss.includes("openai.com") || iss.includes("chatgpt.com")) {
      return "chatgpt";
    }
    if (
      iss.includes("codebuddy.ai") ||
      iss.includes("codebuddy.cn") ||
      iss.includes("workbuddy") ||
      iss.includes("copilot.tencent.com")
    ) {
      return "codebuddy";
    }
    if (isForeignJwtClaims(claims, "")) {
      return "";
    }
    if (contextProvider === "chatgpt" || contextProvider === "codebuddy") {
      return contextProvider;
    }
    return "";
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

  function detectStructuredJsonCredential(source, contextProvider) {
    const trimmed = String(source || "").trim();
    if (!trimmed.startsWith("{")) return null;
    let obj;
    try {
      obj = JSON.parse(trimmed);
    } catch {
      return null;
    }
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return null;

    const authObj = obj.auth && typeof obj.auth === "object" ? obj.auth : null;
    const tokensObj = obj.tokens && typeof obj.tokens === "object" ? obj.tokens : null;

    // CodeBuddy .info / OAuth JSON (top-level or conservative nested SPA envelopes)
    const cbApiKey = String(obj.api_key || obj.apiKey || "").trim();
    if (cbApiKey.startsWith("ck_")) {
      return {
        provider: "codebuddy",
        providerLabel: PROVIDER_LABELS.codebuddy,
        kind: "api_key",
        value: cbApiKey,
        masked: maskKey(cbApiKey),
        accountId: "",
      };
    }

    const cbHintUrl = contextProvider === "codebuddy" ? "https://www.codebuddy.ai" : "";
    const hasCbContainer = Boolean(authObj || obj.data || obj.state || obj.session || obj.credentials || obj.tokenInfo);
    if (!tokensObj && hasCbContainer) {
      const cbNorm = normalizeCodeBuddyObject(obj, cbHintUrl);
      if (cbNorm && cbNorm.kind === "oauth") {
        return {
          provider: "codebuddy",
          providerLabel: PROVIDER_LABELS.codebuddy,
          kind: "oauth",
          value: authObj ? JSON.stringify(obj) : cbNorm.value,
          masked: cbNorm.masked,
          accountId: "",
        };
      }
    }

    // Codex auth.json / ChatGPT JSON
    const codexAccess = tokensObj
      ? String(tokensObj.access_token || tokensObj.accessToken || tokensObj.token || "").trim()
      : "";
    if (codexAccess && decodeJwtClaims(codexAccess)) {
      return {
        provider: "chatgpt",
        providerLabel: PROVIDER_LABELS.chatgpt,
        kind: "oauth",
        value: JSON.stringify(obj),
        masked: maskKey(codexAccess),
        accountId: String(tokensObj.account_id || obj.account_id || "").trim(),
      };
    }

    const flatAccess = String(
      obj.access_token || obj.accessToken || obj.bearer_token || obj.token || "",
    ).trim();
    if (flatAccess) {
      const jwtProv = classifyJwtProvider(flatAccess, contextProvider);
      const prov = jwtProv || (contextProvider === "chatgpt" || contextProvider === "codebuddy" ? contextProvider : "");
      if (prov) {
        return {
          provider: prov,
          providerLabel: PROVIDER_LABELS[prov] || prov,
          kind: "oauth",
          value: JSON.stringify(obj),
          masked: maskKey(flatAccess),
          accountId: String(obj.account_id || obj.chatgpt_account_id || "").trim(),
        };
      }
    }
    return null;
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

    const pushMatch = (provider, kind, value, customMasked, customAccountId) => {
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
        masked: customMasked || maskKey(trimmed),
        accountId:
          customAccountId ||
          (provider === "cloudflare" && accountId ? accountId : ""),
      });
    };

    const structured = detectStructuredJsonCredential(bounded, contextProvider);
    if (structured) {
      pushMatch(
        structured.provider,
        structured.kind,
        structured.value,
        structured.masked,
        structured.accountId,
      );
    }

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

    JWT_RE.lastIndex = 0;
    let jm;
    while ((jm = JWT_RE.exec(bounded)) !== null) {
      if (jm[1]) {
        const jwtProv = classifyJwtProvider(jm[1], contextProvider);
        if (jwtProv) {
          pushMatch(jwtProv, "oauth", jm[1]);
        }
      }
      if (matches.length >= 16) break;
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
  const CHATGPT_WATCH_COOKIE_NAMES = [
    "__Secure-next-auth.session-token",
    "__Secure-next-auth.session-token.0",
    "__Secure-next-auth.session-token.1",
    "_puid",
  ];
  const CODEBUDDY_WATCH_COOKIE_RE = /(token|session|auth|jwt|uid|uin|skey|codebuddy|workbuddy)/i;

  function isGoogleCookieDomain(domain) {
    const clean = String(domain || "").trim().toLowerCase();
    return clean === "google.com" || clean.endsWith(".google.com");
  }

  function isGeminiWatchedCookie(cookie) {
    if (!cookie || typeof cookie !== "object") return false;
    return GEMINI_WATCH_COOKIE_NAMES.includes(cookie.name) && isGoogleCookieDomain(cookie.domain);
  }

  function isChatGPTCookieDomain(domain) {
    const clean = String(domain || "").trim().toLowerCase().replace(/^\./, "");
    return clean === "chatgpt.com" || clean.endsWith(".chatgpt.com") || clean === "auth.openai.com";
  }

  function isChatGPTWatchedCookie(cookie) {
    if (!cookie || typeof cookie !== "object") return false;
    return CHATGPT_WATCH_COOKIE_NAMES.includes(cookie.name) && isChatGPTCookieDomain(cookie.domain);
  }

  function hasChatGPTSessionCookie(rawCookies) {
    const list = Array.isArray(rawCookies) ? rawCookies : [];
    for (let i = 0; i < list.length; i++) {
      const item = list[i];
      if (!item || typeof item !== "object") continue;
      const name = String(item.name || "").trim();
      const val = String(item.value || "").trim();
      if (!val) continue;
      if (
        name === "__Secure-next-auth.session-token" ||
        name === "__Secure-next-auth.session-token.0"
      ) {
        return true;
      }
    }
    return false;
  }

  function isCodeBuddyCookieDomain(domain) {
    const clean = String(domain || "").trim().toLowerCase().replace(/^\./, "");
    return (
      clean === "codebuddy.ai" ||
      clean.endsWith(".codebuddy.ai") ||
      clean === "workbuddy.ai" ||
      clean.endsWith(".workbuddy.ai") ||
      clean === "copilot.tencent.com" ||
      clean === "codebuddy.cn" ||
      clean.endsWith(".codebuddy.cn") ||
      clean === "workbuddy.cn" ||
      clean.endsWith(".workbuddy.cn")
    );
  }

  function isCodeBuddyWatchedCookie(cookie) {
    if (!cookie || typeof cookie !== "object") return false;
    if (!isCodeBuddyCookieDomain(cookie.domain)) return false;
    const name = String(cookie.name || "").trim();
    const val = String(cookie.value || "").trim();
    if (!name) return false;
    if (val.startsWith("ck_") || val.startsWith("eyJ")) return true;
    return CODEBUDDY_WATCH_COOKIE_RE.test(name);
  }

  function detectCodeBuddyRegion(domainOrUrl, accessToken) {
    const lowerHost = String(domainOrUrl || "").toLowerCase();
    if (
      lowerHost.includes("codebuddy.cn") ||
      lowerHost.includes("workbuddy.cn") ||
      lowerHost.includes("copilot.tencent.com")
    ) {
      return "cn";
    }
    if (lowerHost.includes("codebuddy.ai") || lowerHost.includes("workbuddy.ai")) {
      return "intl";
    }
    const claims = decodeJwtClaims(accessToken);
    if (claims) {
      const iss = String(claims.iss || "").toLowerCase();
      if (iss.includes("codebuddy.cn") || iss.includes("workbuddy.cn") || iss.includes("copilot.tencent.com")) {
        return "cn";
      }
      if (iss.includes("codebuddy.ai") || iss.includes("workbuddy.ai")) {
        return "intl";
      }
    }
    return "intl";
  }

  function parseJsonObjectSafe(raw) {
    let cur = String(raw || "").trim();
    for (let step = 0; step < 2; step++) {
      if (!cur) return null;
      if (cur.startsWith("{")) {
        try {
          const parsed = JSON.parse(cur);
          return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : null;
        } catch {
          return null;
        }
      }
      if (cur.startsWith("\"") && cur.endsWith("\"")) {
        try {
          const unwrapped = JSON.parse(cur);
          if (typeof unwrapped === "string") {
            cur = unwrapped.trim();
            continue;
          }
          return unwrapped && typeof unwrapped === "object" && !Array.isArray(unwrapped)
            ? unwrapped
            : null;
        } catch {
          return null;
        }
      }
      return null;
    }
    return null;
  }

  function isCodeBuddyCliCallbackUrl(pageUrl) {
    try {
      const portal = identifyPortalFromUrl(pageUrl);
      if (!portal || portal.provider !== "codebuddy") return false;
      const u = new URL(String(pageUrl || ""));
      const lowerPath = u.pathname.toLowerCase();
      if (lowerPath.includes("/started")) return true;
      const platform = String(u.searchParams.get("platform") || "").toLowerCase();
      const state = String(u.searchParams.get("state") || "").trim();
      return Boolean(state && (platform === "cli" || lowerPath.includes("auth")));
    } catch {
      return false;
    }
  }

  const CODEBUDDY_CONTAINER_KEYS = ["auth", "data", "state", "session", "credentials", "tokenInfo", "result"];
  const CODEBUDDY_EXPLICIT_AUTH_KEYS = new Set(["auth", "credentials", "tokenInfo"]);

  function findCodeBuddyEnvelope(root, depth, explicitAuthContext, inheritedMeta) {
    if (!root || typeof root !== "object" || Array.isArray(root) || depth > 3) {
      return null;
    }
    const acctCandidate =
      (root.account && typeof root.account === "object" && !Array.isArray(root.account) && root.account) ||
      (Array.isArray(root.accounts) && root.accounts[0] && typeof root.accounts[0] === "object" && root.accounts[0]) ||
      (root.userInfo && typeof root.userInfo === "object" && !Array.isArray(root.userInfo) && root.userInfo) ||
      (root.user_info && typeof root.user_info === "object" && !Array.isArray(root.user_info) && root.user_info) ||
      (root.user && typeof root.user === "object" && !Array.isArray(root.user) && root.user) ||
      null;

    const meta = {
      email: String(
        (acctCandidate && acctCandidate.email) || root.email || inheritedMeta.email || "",
      ).trim(),
      uid: String(
        (acctCandidate && (acctCandidate.uid || acctCandidate.id || acctCandidate.userId || acctCandidate.user_id)) ||
          root.uid ||
          root.userId ||
          root.user_id ||
          inheritedMeta.uid ||
          "",
      ).trim(),
      label: String(
        (acctCandidate && (acctCandidate.nickname || acctCandidate.label || acctCandidate.name)) ||
          root.name ||
          inheritedMeta.label ||
          "",
      ).trim(),
      domain: String(root.domain || root.issuer || inheritedMeta.domain || "").trim(),
      enterpriseId: String(
        root.enterpriseId || root.enterprise_id || inheritedMeta.enterpriseId || "",
      ).trim(),
      tenantId: String(root.tenantId || root.tenant_id || inheritedMeta.tenantId || "").trim(),
    };

    const rawApiKey = String(root.api_key || root.apiKey || "").trim();
    if (rawApiKey.startsWith("ck_") && rawApiKey.length >= 16) {
      return { kind: "api_key", apiKey: rawApiKey, meta };
    }

    const directAccess = String(
      root.accessToken || root.access_token || root.bearer_token || root.token || "",
    ).trim();
    const directRefresh = String(root.refreshToken || root.refresh_token || "").trim();
    if (directAccess && !/\s/.test(directAccess)) {
      const isJwt = directAccess.startsWith("eyJ") && directAccess.split(".").length === 3 && directAccess.length > 30;
      if (isJwt) {
        const claims = decodeJwtClaims(directAccess);
        if (claims && !isForeignJwtClaims(claims, "codebuddy")) {
          return { kind: "oauth", authNode: root, accessToken: directAccess, refreshToken: directRefresh, meta };
        }
      } else if (directAccess.length >= 16 && (directRefresh || explicitAuthContext)) {
        return { kind: "oauth", authNode: root, accessToken: directAccess, refreshToken: directRefresh, meta };
      }
    }

    for (let i = 0; i < CODEBUDDY_CONTAINER_KEYS.length; i++) {
      const key = CODEBUDDY_CONTAINER_KEYS[i];
      const child = root[key];
      if (!child || typeof child !== "object" || Array.isArray(child)) continue;
      const found = findCodeBuddyEnvelope(
        child,
        depth + 1,
        explicitAuthContext || CODEBUDDY_EXPLICIT_AUTH_KEYS.has(key),
        meta,
      );
      if (found) return found;
    }
    return null;
  }

  function defaultCodeBuddyDomain(domainOrUrl, region) {
    const lower = String(domainOrUrl || "").toLowerCase();
    if (lower.includes("workbuddy.cn")) return "www.workbuddy.cn";
    if (lower.includes("workbuddy.ai")) return "www.workbuddy.ai";
    if (lower.includes("codebuddy.cn") || lower.includes("copilot.tencent.com")) return "www.codebuddy.cn";
    if (lower.includes("codebuddy.ai")) return "www.codebuddy.ai";
    return region === "cn" ? "www.codebuddy.cn" : "www.codebuddy.ai";
  }

  function normalizeCodeBuddyObject(obj, hintUrl) {
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return null;
    const found = findCodeBuddyEnvelope(obj, 0, false, {});
    if (!found) return null;

    if (found.kind === "api_key") {
      const domainHint = found.meta.domain || hintUrl;
      const region = detectCodeBuddyRegion(domainHint, "");
      return {
        kind: "api_key",
        value: found.apiKey,
        masked: maskKey(found.apiKey),
        label: found.meta.label || `codebuddy-${region}`,
        region: region,
        domain: defaultCodeBuddyDomain(domainHint, region),
      };
    }

    const authObj = found.authNode;
    const accessToken = found.accessToken;
    const refreshToken = found.refreshToken;
    const domain = String(authObj.domain || authObj.issuer || found.meta.domain || hintUrl || "").trim();
    const region = detectCodeBuddyRegion(domain, accessToken);
    const claims = decodeJwtClaims(accessToken) || {};
    if (Object.keys(claims).length > 0 && isForeignJwtClaims(claims, "codebuddy")) {
      return null;
    }
    const email = String(found.meta.email || claims.email || "").trim();
    const uid = String(found.meta.uid || claims.uid || claims.sub || "").trim();
    const label = String(found.meta.label || email || claims.preferred_username || uid || "").trim();

    const normalized = {
      auth: {
        accessToken: accessToken,
        refreshToken: refreshToken,
        domain: defaultCodeBuddyDomain(domain, region),
      },
      account: {
        uid: uid,
        email: email,
        nickname: label,
      },
      region: region,
    };
    const enterpriseId = String(authObj.enterpriseId || authObj.enterprise_id || found.meta.enterpriseId || "").trim();
    const tenantId = String(authObj.tenantId || authObj.tenant_id || found.meta.tenantId || "").trim();
    if (enterpriseId) normalized.auth.enterpriseId = enterpriseId;
    if (tenantId) normalized.auth.tenantId = tenantId;
    if (typeof authObj.expiresAt === "number" && authObj.expiresAt > 0) {
      normalized.auth.expiresAt = authObj.expiresAt;
    }
    if (typeof authObj.expiresIn === "number" && authObj.expiresIn > 0) {
      normalized.auth.expiresIn = authObj.expiresIn;
    }

    return {
      kind: "oauth",
      value: JSON.stringify(normalized),
      masked: maskKey(accessToken),
      label: label || `codebuddy-${region}`,
      region: region,
      domain: normalized.auth.domain,
    };
  }

  function extractCodeBuddyCredentialFromRecords(input) {
    const opts = input && typeof input === "object" ? input : {};
    const pageUrl = String(opts.pageUrl || "");
    const portal = pageUrl ? identifyPortalFromUrl(pageUrl) : null;
    const isVerifiedPortal = Boolean(portal && portal.provider === "codebuddy");
    const storageItems = Array.isArray(opts.storageItems) ? opts.storageItems : [];
    const cookies = Array.isArray(opts.cookies) ? opts.cookies : [];
    const textSnippets = Array.isArray(opts.textSnippets) ? opts.textSnippets : [];

    // 1. Inspect storage JSON objects first (richest metadata: refreshToken, uid, email, domain).
    for (let i = 0; i < storageItems.length; i++) {
      const entry = storageItems[i];
      if (!entry) continue;
      const key = String(entry.key || entry[0] || "").trim();
      const raw = String(entry.value || entry[1] || "").trim();
      if (!raw) continue;
      const parsed = parseJsonObjectSafe(raw);
      if (parsed) {
        const candidate = normalizeCodeBuddyObject(parsed, pageUrl);
        if (candidate) return candidate;
      }
      if (raw.startsWith("ck_") && raw.length >= 16) {
        return normalizeCodeBuddyObject({ api_key: raw }, pageUrl);
      }
      if (raw.startsWith("eyJ") && raw.split(".").length === 3 && raw.length > 30) {
        const claims = decodeJwtClaims(raw);
        if (
          claims &&
          !isForeignJwtClaims(claims, "codebuddy") &&
          (classifyJwtProvider(raw, "") === "codebuddy" ||
            CODEBUDDY_WATCH_COOKIE_RE.test(key) ||
            isVerifiedPortal)
        ) {
          return normalizeCodeBuddyObject({ accessToken: raw }, pageUrl);
        }
      }
    }

    // 2. Inspect cookies on CodeBuddy domains.
    for (let i = 0; i < cookies.length; i++) {
      const c = cookies[i];
      if (!c || typeof c !== "object") continue;
      if (c.domain && !isCodeBuddyCookieDomain(c.domain)) continue;
      const name = String(c.name || "").trim();
      if (KEYCLOAK_COOKIE_NAME_RE.test(name)) continue;
      const raw = String(c.value || "").trim();
      if (!raw) continue;
      let decoded = raw;
      if (raw.includes("%")) {
        try {
          decoded = decodeURIComponent(raw);
        } catch {
          decoded = raw;
        }
      }
      const parsed = parseJsonObjectSafe(decoded);
      if (parsed) {
        const candidate = normalizeCodeBuddyObject(parsed, c.domain || pageUrl);
        if (candidate) return candidate;
      }
      if (decoded.startsWith("ck_") && decoded.length >= 16) {
        return normalizeCodeBuddyObject({ api_key: decoded }, c.domain || pageUrl);
      }
      if (decoded.startsWith("eyJ") && decoded.split(".").length === 3 && decoded.length > 30) {
        const claims = decodeJwtClaims(decoded);
        if (
          claims &&
          !isKeycloakIdentityJwt(claims, name) &&
          !isForeignJwtClaims(claims, "codebuddy") &&
          (classifyJwtProvider(decoded, "") === "codebuddy" || CODEBUDDY_WATCH_COOKIE_RE.test(name))
        ) {
          return normalizeCodeBuddyObject({ accessToken: decoded }, c.domain || pageUrl);
        }
      }
    }

    // 3. Fallback: scan text snippets for ck_ API keys or CodeBuddy JWTs.
    if (textSnippets.length > 0) {
      const keys = extractAllKeysFromText(textSnippets.join("\n"), {
        pageUrl: pageUrl || "https://www.codebuddy.ai",
        contextProvider: "codebuddy",
      });
      for (let i = 0; i < keys.length; i++) {
        if (keys[i].provider === "codebuddy") {
          const region = detectCodeBuddyRegion(pageUrl, keys[i].kind === "oauth" ? keys[i].value : "");
          return {
            kind: keys[i].kind,
            value: keys[i].value,
            masked: keys[i].masked,
            label: `codebuddy-${region}`,
            region: region,
            domain: defaultCodeBuddyDomain(pageUrl, region),
          };
        }
      }
    }

    return null;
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
    CHATGPT_WATCH_COOKIE_NAMES: CHATGPT_WATCH_COOKIE_NAMES,
    maskKey: maskKey,
    extractPreferredEmail: extractPreferredEmail,
    isKeycloakIdentityJwt: isKeycloakIdentityJwt,
    decodeJwtClaims: decodeJwtClaims,
    classifyJwtProvider: classifyJwtProvider,
    isLikelyCloudflareLegacyToken: isLikelyCloudflareLegacyToken,
    extractCloudflareAccountIdFromUrl: extractCloudflareAccountIdFromUrl,
    identifyPortalFromUrl: identifyPortalFromUrl,
    extractAllKeysFromText: extractAllKeysFromText,
    detectKeyFromText: detectKeyFromText,
    normalizeLoopbackBridgeUrl: normalizeLoopbackBridgeUrl,
    isGoogleCookieDomain: isGoogleCookieDomain,
    cookieDomainMatchesGemini: cookieDomainMatchesGemini,
    isGeminiWatchedCookie: isGeminiWatchedCookie,
    isChatGPTCookieDomain: isChatGPTCookieDomain,
    isChatGPTWatchedCookie: isChatGPTWatchedCookie,
    hasChatGPTSessionCookie: hasChatGPTSessionCookie,
    isCodeBuddyCookieDomain: isCodeBuddyCookieDomain,
    isCodeBuddyWatchedCookie: isCodeBuddyWatchedCookie,
    isCodeBuddyCliCallbackUrl: isCodeBuddyCliCallbackUrl,
    extractCodeBuddyCredentialFromRecords: extractCodeBuddyCredentialFromRecords,
    extractGeminiAuthuserFromUrl: extractGeminiAuthuserFromUrl,
    summarizeGeminiCookies: summarizeGeminiCookies,
  };
});
