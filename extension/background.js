"use strict";

if (typeof importScripts === "function" && typeof U2AKeyPatterns === "undefined") {
  importScripts("key-patterns.js");
}

const DEFAULT_BRIDGE_URL = "http://127.0.0.1:8081";
const ALARM_CLAUDE_SYNC = "u2a_claude_cookie_sync";
const ALARM_GEMINI_SYNC_SOON = "gemini-sync-soon";
const ALARM_GEMINI_PERIODIC = "gemini-periodic-sync";
const MAX_RECENT_SYNCS = 12;
const FETCH_TIMEOUT_MS = 15000;
const REVOKE_TIMEOUT_MS = 5000;

// Bump together with EXPECTED_PROTOCOL_VERSION in popup.js whenever the popup/background
// message contract changes. Chrome keeps the previously registered service worker alive
// while popup.html/popup.js are re-read from disk, so without this handshake a new popup
// talking to an old worker only surfaces as "Unknown message type."
const PROTOCOL_VERSION = 3;

let sessionGen = 0;
let claudeSyncInFlight = null;
let geminiSyncInFlight = null;
let healthInFlight = null;

// Restrict local storage strictly to trusted extension pages & service worker.
if (chrome.storage && chrome.storage.local && typeof chrome.storage.local.setAccessLevel === "function") {
  chrome.storage.local.setAccessLevel({ accessLevel: "TRUSTED_CONTEXTS" }).catch(() => {});
}

function normalizeBridgeUrl(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return DEFAULT_BRIDGE_URL;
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

async function ensureAlarm() {
  try {
    const existingClaude = await chrome.alarms.get(ALARM_CLAUDE_SYNC);
    if (!existingClaude) {
      await chrome.alarms.create(ALARM_CLAUDE_SYNC, { periodInMinutes: 1 });
    }
    const existingGemini = await chrome.alarms.get(ALARM_GEMINI_PERIODIC);
    if (!existingGemini) {
      await chrome.alarms.create(ALARM_GEMINI_PERIODIC, { periodInMinutes: 10 });
    }
  } catch {
    // ignore alarm scheduling errors in restricted environments
  }
}

async function ensureClientId() {
  const data = await chrome.storage.local.get(["clientId"]);
  if (typeof data.clientId === "string" && /^[A-Za-z0-9._-]{8,64}$/.test(data.clientId)) {
    return data.clientId;
  }
  const fresh =
    typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
      ? crypto.randomUUID()
      : "u2a-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 10);
  await chrome.storage.local.set({ clientId: fresh });
  return fresh;
}

async function sha256Hex(text) {
  const bytes = new TextEncoder().encode(String(text || ""));
  const digest = await crypto.subtle.digest("SHA-256", bytes);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
}

async function updateBadge(attention) {
  try {
    await chrome.action.setBadgeBackgroundColor({ color: "#f59e0b" });
    await chrome.action.setBadgeText({ text: attention ? "!" : "" });
  } catch {
    // ignore badge errors
  }
}

async function loadState() {
  const data = await chrome.storage.local.get([
    "clientId",
    "bridgeUrl",
    "token",
    "pairedAt",
    "serverVersion",
    "connectionState",
    "claudeStatus",
    "claudeLabel",
    "lastClaudeHash",
    "lastClaudeSyncAt",
    "geminiStatus",
    "geminiLabel",
    "geminiAuthuser",
    "geminiHasOSID",
    "geminiHas1PSIDTS",
    "geminiHas1PSID",
    "geminiHasSID",
    "geminiWarning",
    "lastGeminiHash",
    "lastGeminiSyncAt",
    "lastError",
    "recentSyncs",
    "theme",
  ]);
  const hasToken = typeof data.token === "string" && data.token.length === 64;
  let connectionState = typeof data.connectionState === "string" ? data.connectionState : "";
  if (!hasToken && connectionState !== "revoked") {
    connectionState = "unpaired";
  } else if (hasToken && !connectionState) {
    connectionState = "connected";
  }
  const savedAuthuser = Number(data.geminiAuthuser);
  return {
    clientId: typeof data.clientId === "string" ? data.clientId : "",
    bridgeUrl: normalizeBridgeUrl(data.bridgeUrl) || DEFAULT_BRIDGE_URL,
    token: hasToken ? data.token : "",
    pairedAt: typeof data.pairedAt === "string" ? data.pairedAt : "",
    serverVersion: typeof data.serverVersion === "string" ? data.serverVersion : "",
    connectionState,
    claudeStatus: typeof data.claudeStatus === "string" ? data.claudeStatus : "unknown",
    claudeLabel: typeof data.claudeLabel === "string" ? data.claudeLabel : "",
    lastClaudeHash: typeof data.lastClaudeHash === "string" ? data.lastClaudeHash : "",
    lastClaudeSyncAt: typeof data.lastClaudeSyncAt === "string" ? data.lastClaudeSyncAt : "",
    geminiStatus: typeof data.geminiStatus === "string" ? data.geminiStatus : "unknown",
    geminiLabel: typeof data.geminiLabel === "string" ? data.geminiLabel : "",
    geminiAuthuser:
      Number.isInteger(savedAuthuser) && savedAuthuser >= 0 && savedAuthuser <= 9
        ? savedAuthuser
        : 0,
    geminiHasOSID: Boolean(data.geminiHasOSID),
    geminiHas1PSIDTS: Boolean(data.geminiHas1PSIDTS),
    geminiHas1PSID: Boolean(data.geminiHas1PSID),
    geminiHasSID: Boolean(data.geminiHasSID),
    geminiWarning: typeof data.geminiWarning === "string" ? data.geminiWarning : "",
    lastGeminiHash: typeof data.lastGeminiHash === "string" ? data.lastGeminiHash : "",
    lastGeminiSyncAt: typeof data.lastGeminiSyncAt === "string" ? data.lastGeminiSyncAt : "",
    lastError: typeof data.lastError === "string" ? data.lastError : "",
    recentSyncs: Array.isArray(data.recentSyncs) ? data.recentSyncs : [],
    theme: data.theme === "light" || data.theme === "dark" ? data.theme : "system",
  };
}

function publicStateView(state) {
  return {
    protocolVersion: PROTOCOL_VERSION,
    paired: Boolean(state.token),
    connectionState: state.connectionState,
    bridgeUrl: state.bridgeUrl,
    pairedAt: state.pairedAt,
    serverVersion: state.serverVersion,
    claudeStatus: state.claudeStatus,
    claudeLabel: state.claudeLabel,
    lastClaudeSyncAt: state.lastClaudeSyncAt,
    geminiStatus: state.geminiStatus,
    geminiLabel: state.geminiLabel,
    geminiAuthuser: state.geminiAuthuser,
    geminiHasOSID: state.geminiHasOSID,
    geminiHas1PSIDTS: state.geminiHas1PSIDTS,
    geminiHas1PSID: state.geminiHas1PSID,
    geminiHasSID: state.geminiHasSID,
    geminiWarning: state.geminiWarning,
    lastGeminiSyncAt: state.lastGeminiSyncAt,
    lastError: state.lastError,
    recentSyncs: state.recentSyncs,
    theme: state.theme,
  };
}

async function recordSyncItem(item) {
  const data = await chrome.storage.local.get(["recentSyncs"]);
  const existing = Array.isArray(data.recentSyncs) ? data.recentSyncs : [];
  const next = [
    {
      provider: item.provider || "unknown",
      status: item.status || "added",
      label: item.label || "",
      maskedKey: item.masked_key || item.maskedKey || "",
      accountId: item.account_id || "",
      verified: typeof item.verified === "boolean" ? item.verified : null,
      verifyLatencyMs: item.verify_latency_ms || 0,
      verifyError: item.verify_error || "",
      providerEnabled: Boolean(item.provider_enabled),
      syncedAt: new Date().toISOString(),
    },
    ...existing,
  ].slice(0, MAX_RECENT_SYNCS);
  await chrome.storage.local.set({ recentSyncs: next, lastError: "" });
}

async function bridgeFetch(url, options, timeoutMs) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs || FETCH_TIMEOUT_MS);
  try {
    return await fetch(url, {
      ...options,
      redirect: "error",
      signal: controller.signal,
    });
  } finally {
    clearTimeout(timer);
  }
}

async function handleRevokedOnServer(gen) {
  if (gen !== sessionGen) return;
  sessionGen++;
  await chrome.storage.local.remove(["token", "pairedAt", "lastClaudeHash", "lastGeminiHash"]);
  await chrome.storage.local.set({
    connectionState: "revoked",
    geminiStatus: "unknown",
    lastError: "Phiên ghép nối đã bị thu hồi trên Unified2API. Hãy tạo mã ghép nối mới.",
  });
  await updateBadge(true);
}

async function checkHealthInternal() {
  const gen = sessionGen;
  const state = await loadState();
  if (!state.token) {
    return publicStateView(state);
  }
  let res;
  try {
    res = await bridgeFetch(
      `${state.bridgeUrl}/api/hub/bridge/health`,
      {
        method: "GET",
        headers: { Authorization: `Bearer ${state.token}` },
      },
      REVOKE_TIMEOUT_MS,
    );
  } catch {
    if (gen === sessionGen) {
      await chrome.storage.local.set({
        connectionState: "offline",
        lastError: `Không kết nối được tới ${state.bridgeUrl}. Kiểm tra Unified2API đang chạy.`,
      });
    }
    return publicStateView(await loadState());
  }

  if (gen !== sessionGen) {
    return publicStateView(await loadState());
  }

  if (res.status === 401) {
    await handleRevokedOnServer(gen);
    return publicStateView(await loadState());
  }

  let data = {};
  try {
    data = await res.json();
  } catch {
    data = {};
  }

  // Re-check generation AFTER awaiting res.json() so a concurrent disconnect/pair is never overwritten.
  if (gen !== sessionGen) {
    return publicStateView(await loadState());
  }

  if (!res.ok || !data.ok) {
    await chrome.storage.local.set({
      connectionState: "offline",
      lastError: `Bridge phản hồi HTTP ${res.status}.`,
    });
    return publicStateView(await loadState());
  }

  await chrome.storage.local.set({
    connectionState: "connected",
    serverVersion: typeof data.server_version === "string" ? data.server_version : state.serverVersion,
    lastError: "",
  });
  const latest = await loadState();
  await updateBadge(
    latest.claudeStatus === "needs_login" || latest.geminiStatus === "missing_osid",
  );
  return publicStateView(latest);
}

function checkHealth() {
  if (healthInFlight) return healthInFlight;
  healthInFlight = checkHealthInternal().finally(() => {
    healthInFlight = null;
  });
  return healthInFlight;
}

async function postBridgeSync(payload) {
  const gen = sessionGen;
  const state = await loadState();
  if (!state.token) {
    return {
      ok: false,
      status: "unpaired",
      message: "Extension chưa được ghép nối với Unified2API.",
    };
  }
  let res;
  try {
    res = await bridgeFetch(
      `${state.bridgeUrl}/api/hub/bridge/sync`,
      {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${state.token}`,
        },
        body: JSON.stringify(payload),
      },
      FETCH_TIMEOUT_MS,
    );
  } catch {
    const msg = `Không kết nối được tới ${state.bridgeUrl}. Hãy kiểm tra Unified2API đang chạy.`;
    if (gen === sessionGen) {
      await chrome.storage.local.set({ connectionState: "offline", lastError: msg });
    }
    return { ok: false, status: "offline", message: msg };
  }

  if (gen !== sessionGen) {
    return { ok: false, status: "stale", message: "Phiên đã thay đổi, hãy thử lại." };
  }

  let data = {};
  try {
    data = await res.json();
  } catch {
    data = {};
  }

  if (res.status === 401) {
    await handleRevokedOnServer(gen);
    return {
      ok: false,
      status: "revoked",
      message: "Phiên ghép nối đã bị thu hồi trên Unified2API. Hãy tạo mã ghép nối mới.",
    };
  }

  await chrome.storage.local.set({ connectionState: "connected" });

  // Cloudflare multi-account or manual Account ID disambiguation returns HTTP 200 + status="needs_account".
  if (data && data.status === "needs_account") {
    return data;
  }

  if (!res.ok || !data.ok) {
    const msg =
      (data && data.error && data.error.message) ||
      data.message ||
      `Đồng bộ thất bại (HTTP ${res.status}).`;
    await chrome.storage.local.set({ lastError: msg });
    return { ok: false, status: data.status || "failed", message: msg };
  }

  await recordSyncItem(data);
  return data;
}

async function syncClaudeCookieInternal(force) {
  const gen = sessionGen;
  const state = await loadState();
  if (!state.token) {
    return { ok: false, status: "unpaired", message: "Chưa ghép nối với Unified2API." };
  }
  let cookie = null;
  try {
    cookie = await chrome.cookies.get({
      url: "https://claude.ai",
      name: "sessionKey",
    });
  } catch {
    return { ok: false, status: "failed", message: "Không đọc được cookie của claude.ai." };
  }

  const value = cookie && typeof cookie.value === "string" ? cookie.value.trim() : "";
  if (!value || !value.startsWith("sk-ant-sid")) {
    if (gen === sessionGen) {
      await chrome.storage.local.set({ claudeStatus: "needs_login", lastClaudeHash: "" });
      await updateBadge(false);
    }
    return {
      ok: false,
      status: "needs_login",
      message: "Chưa đăng nhập claude.ai trên trình duyệt này.",
    };
  }

  const hash = await sha256Hex(value);
  if (!force && hash === state.lastClaudeHash) {
    return { ok: true, status: "unchanged", provider: "claude", label: state.claudeLabel };
  }

  const res = await postBridgeSync({
    provider: "claude",
    kind: "cookie",
    value,
    auto_enable: true,
    verify: true,
  });

  if (gen !== sessionGen) {
    return res;
  }

  if (res.ok) {
    await chrome.storage.local.set({
      claudeStatus: "synced",
      claudeLabel: res.label || state.claudeLabel,
      lastClaudeHash: hash,
      lastClaudeSyncAt: new Date().toISOString(),
    });
    await updateBadge(false);
  } else if (res.status === "failed") {
    await chrome.storage.local.set({ claudeStatus: "needs_login" });
    await updateBadge(true);
  }
  return res;
}

function syncClaudeCookie(force) {
  if (claudeSyncInFlight) return claudeSyncInFlight;
  claudeSyncInFlight = syncClaudeCookieInternal(Boolean(force)).finally(() => {
    claudeSyncInFlight = null;
  });
  return claudeSyncInFlight;
}

async function detectGeminiAuthuserSlot(preferredAuthuser) {
  try {
    const tabs = await chrome.tabs.query({ url: "https://gemini.google.com/*" });
    const sorted = Array.isArray(tabs)
      ? [...tabs].sort((a, b) => (b && b.active ? 1 : 0) - (a && a.active ? 1 : 0))
      : [];
    for (let i = 0; i < sorted.length; i++) {
      const slot = U2AKeyPatterns.extractGeminiAuthuserFromUrl(sorted[i] && sorted[i].url);
      if (slot !== null) {
        return slot;
      }
    }
  } catch {
    // Fall back to saved slot preference when tabs cannot be queried.
  }
  const fallback = Number(preferredAuthuser);
  return Number.isInteger(fallback) && fallback >= 0 && fallback <= 9 ? fallback : 0;
}

async function syncGeminiCookieInternal(force, overrides) {
  const gen = sessionGen;
  const state = await loadState();
  if (!state.token) {
    return { ok: false, status: "unpaired", message: "Chưa ghép nối với Unified2API." };
  }

  let rawCookies = [];
  try {
    rawCookies = await chrome.cookies.getAll({ url: "https://gemini.google.com/" });
  } catch {
    return { ok: false, status: "failed", message: "Không đọc được cookie của gemini.google.com." };
  }

  const summary = U2AKeyPatterns.summarizeGeminiCookies(rawCookies);
  // A usable Gemini session needs both the session key and SAPISID (used to build the
  // SAPISIDHASH authorization header). Without the http:// host permissions Chrome drops
  // the non-Secure SAPISID cookie, so the miss is reported as "not signed in" here and as
  // an explicit reload warning below.
  const missingSession = [];
  if (!summary.has1PSID) missingSession.push("__Secure-1PSID");
  if (!summary.hasSAPISID) missingSession.push("SAPISID");
  if (missingSession.length > 0) {
    if (gen === sessionGen) {
      await chrome.storage.local.set({
        geminiStatus: "needs_login",
        geminiHas1PSID: summary.has1PSID,
        geminiHas1PSIDTS: summary.has1PSIDTS,
        geminiHasOSID: summary.hasOSID,
        geminiHasSID: summary.hasSID,
        geminiWarning: "",
        lastGeminiHash: "",
      });
    }
    return {
      ok: false,
      status: "needs_login",
      has1PSIDTS: summary.has1PSIDTS,
      hasOSID: summary.hasOSID,
      hasSID: summary.hasSID,
      message: `Chưa đăng nhập gemini.google.com (thiếu ${missingSession.join(" và ")}). Hãy đăng nhập gemini.google.com trên trình duyệt này rồi đồng bộ lại.`,
    };
  }

  const warnings = [];
  if (!summary.hasOSID) {
    warnings.push("Thiếu cookie OSID trên gemini.google.com — một số tính năng tạo ảnh/media có thể lỗi.");
  }
  if (!summary.hasSID) {
    // Google marks SID/HSID/APISID/SIDCC as non-Secure; Chrome only hands them to an
    // extension that also holds http:// host permissions.
    warnings.push(
      'Thiếu cookie SID (Google chặn cookie không Secure) — mở edge://extensions hoặc chrome://extensions, bấm "Tải lại" cho Unified2API Bridge để cấp quyền cookie http://google.com/*, rồi đồng bộ lại.',
    );
  }
  const geminiWarning = warnings.join(" ");

  const hasAuthOverride =
    overrides &&
    Number.isInteger(Number(overrides.authuser)) &&
    Number(overrides.authuser) >= 0 &&
    Number(overrides.authuser) <= 9;
  const authuser = hasAuthOverride
    ? Number(overrides.authuser)
    : await detectGeminiAuthuserSlot(state.geminiAuthuser);

  const labelOverride =
    overrides && typeof overrides.label === "string" ? overrides.label.trim() : "";
  const label = labelOverride || state.geminiLabel || `gemini-u${authuser}`;

  const hash = await sha256Hex(`${authuser}\0${label}\0${summary.cookieHeader}`);
  if (!force && hash === state.lastGeminiHash) {
    await chrome.storage.local.set({
      geminiHas1PSID: summary.has1PSID,
      geminiHas1PSIDTS: summary.has1PSIDTS,
      geminiHasOSID: summary.hasOSID,
      geminiHasSID: summary.hasSID,
      geminiWarning: geminiWarning,
    });
    return {
      ok: true,
      status: "unchanged",
      provider: "gemini",
      label,
      authuser,
      hasOSID: summary.hasOSID,
      hasSID: summary.hasSID,
      has1PSIDTS: summary.has1PSIDTS,
      warning: geminiWarning,
    };
  }

  const res = await postBridgeSync({
    provider: "gemini",
    kind: "cookie",
    cookies: summary.cookies,
    label,
    authuser,
  });

  if (gen !== sessionGen) {
    return res;
  }

  let effectiveWarning = geminiWarning;
  if (res.ok) {
    if (!summary.hasOSID && res.provider_enabled === false) {
      // The hub only auto-enables a Gemini session carrying both __Secure-1PSID and OSID,
      // so a partial jar is saved (missing_osid) with the provider still off.
      effectiveWarning = [
        geminiWarning,
        "Gemini đã được lưu nhưng chưa thể tự bật provider vì thiếu cookie OSID — hãy mở gemini.google.com khi đã đăng nhập rồi đồng bộ lại để bổ sung OSID.",
      ]
        .filter(Boolean)
        .join(" ");
    }
    await chrome.storage.local.set({
      geminiStatus: summary.hasOSID ? "synced" : "missing_osid",
      geminiLabel: res.label || label,
      geminiAuthuser: authuser,
      geminiHas1PSID: summary.has1PSID,
      geminiHas1PSIDTS: summary.has1PSIDTS,
      geminiHasOSID: summary.hasOSID,
      geminiHasSID: summary.hasSID,
      geminiWarning: effectiveWarning,
      lastGeminiHash: hash,
      lastGeminiSyncAt: new Date().toISOString(),
    });
    await updateBadge(!summary.hasOSID || state.claudeStatus === "needs_login");
  } else {
    await chrome.storage.local.set({
      geminiStatus: "failed",
      geminiHas1PSID: summary.has1PSID,
      geminiHas1PSIDTS: summary.has1PSIDTS,
      geminiHasOSID: summary.hasOSID,
      geminiHasSID: summary.hasSID,
      geminiWarning: geminiWarning,
    });
  }

  return {
    ...res,
    label: res.label || label,
    authuser,
    hasOSID: summary.hasOSID,
    hasSID: summary.hasSID,
    has1PSIDTS: summary.has1PSIDTS,
    warning: effectiveWarning,
  };
}

function syncGeminiCookie(force, overrides) {
  if (geminiSyncInFlight) return geminiSyncInFlight;
  geminiSyncInFlight = syncGeminiCookieInternal(Boolean(force), overrides).finally(() => {
    geminiSyncInFlight = null;
  });
  return geminiSyncInFlight;
}

function scheduleGeminiSyncSoon() {
  try {
    chrome.alarms.create(ALARM_GEMINI_SYNC_SOON, { delayInMinutes: 0.5 });
  } catch {
    // ignore alarm errors in restricted environments
  }
}

async function handlePair(bridgeUrlInput, codeInput) {
  const bridgeUrl = normalizeBridgeUrl(bridgeUrlInput);
  if (!bridgeUrl) {
    return {
      ok: false,
      message: "Địa chỉ Bridge chỉ chấp nhận http://127.0.0.1:<port> hoặc http://localhost:<port>.",
    };
  }
  const code = String(codeInput || "").trim().toLowerCase();
  if (!/^[a-f0-9]{64}$/.test(code)) {
    return { ok: false, message: "Mã ghép nối phải gồm đúng 64 ký tự hex." };
  }
  const clientId = await ensureClientId();

  let res;
  try {
    res = await bridgeFetch(
      `${bridgeUrl}/api/hub/bridge/pair`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          code,
          client_id: clientId,
          extension_version: chrome.runtime.getManifest().version,
        }),
      },
      FETCH_TIMEOUT_MS,
    );
  } catch {
    return {
      ok: false,
      message: `Không kết nối được tới ${bridgeUrl}. Hãy kiểm tra Unified2API đang chạy.`,
    };
  }

  let data = {};
  try {
    data = await res.json();
  } catch {
    data = {};
  }

  if (!res.ok || !data.ok || typeof data.token !== "string") {
    const msg =
      (data && data.error && data.error.message) ||
      data.message ||
      "Mã ghép nối không hợp lệ, đã dùng hoặc hết hạn.";
    return { ok: false, message: msg };
  }

  sessionGen++;
  await chrome.storage.local.set({
    bridgeUrl,
    token: data.token,
    pairedAt: new Date().toISOString(),
    serverVersion: typeof data.server_version === "string" ? data.server_version : "",
    connectionState: "connected",
    lastClaudeHash: "",
    lastGeminiHash: "",
    lastError: "",
  });
  await updateBadge(false);
  await ensureAlarm();

  // Best-effort Claude & Gemini cookie pull without failing or corrupting pairing result.
  const claudeResult = await syncClaudeCookie(true);
  await syncGeminiCookie(true);
  const currentState = await loadState();
  if (!currentState.token) {
    return { ok: false, message: currentState.lastError || "Phiên vừa ghép đã bị thu hồi." };
  }

  return {
    ok: true,
    bridgeUrl,
    claudeSynced: Boolean(claudeResult && claudeResult.ok),
    claudeLabel: claudeResult && claudeResult.label ? claudeResult.label : "",
  };
}

async function handleDisconnect(forceLocal) {
  const state = await loadState();
  let serverRevoked = true;
  let warning = "";

  if (state.token) {
    try {
      const res = await bridgeFetch(
        `${state.bridgeUrl}/api/hub/bridge/revoke`,
        {
          method: "POST",
          headers: { Authorization: `Bearer ${state.token}` },
        },
        REVOKE_TIMEOUT_MS,
      );
      if (res.status !== 200 && res.status !== 401) {
        serverRevoked = false;
        if (!forceLocal) {
          return {
            ok: false,
            serverRevoked: false,
            message: `Máy chủ không thể thu hồi phiên (HTTP ${res.status}). Hãy thử lại hoặc ngắt trực tiếp từ WebUI.`,
          };
        }
        warning = `Máy chủ trả HTTP ${res.status} — đã ngắt cục bộ, hãy ngắt thêm trên WebUI.`;
      }
    } catch {
      serverRevoked = false;
      warning = "Máy chủ đang ngoại tuyến — chỉ mới ngắt cục bộ trên trình duyệt; hãy ngắt thêm trên WebUI khi máy chủ mở lại.";
    }
  }

  sessionGen++;
  await chrome.storage.local.remove([
    "token",
    "pairedAt",
    "lastClaudeHash",
    "lastGeminiHash",
    "lastError",
    "claudeLabel",
    "geminiWarning",
  ]);
  await chrome.storage.local.set({
    connectionState: "unpaired",
    claudeStatus: "unknown",
    geminiStatus: "unknown",
  });
  await updateBadge(false);
  return { ok: true, serverRevoked, message: warning };
}

void ensureAlarm();

chrome.runtime.onInstalled.addListener(() => {
  void ensureAlarm();
});

chrome.runtime.onStartup.addListener(() => {
  void ensureAlarm();
  void checkHealth().then((st) => {
    if (st.connectionState === "connected") {
      void syncClaudeCookie(false);
      void syncGeminiCookie(false);
    }
  });
});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (!alarm) return;
  if (
    alarm.name === ALARM_CLAUDE_SYNC ||
    alarm.name === ALARM_GEMINI_SYNC_SOON ||
    alarm.name === ALARM_GEMINI_PERIODIC
  ) {
    void checkHealth().then((st) => {
      if (st.connectionState !== "connected") return;
      if (alarm.name === ALARM_CLAUDE_SYNC) {
        void syncClaudeCookie(false);
      } else {
        void syncGeminiCookie(false);
      }
    });
  }
});

chrome.cookies.onChanged.addListener((changeInfo) => {
  if (!changeInfo || !changeInfo.cookie) return;
  const { name, domain } = changeInfo.cookie;
  // Cookie rotation removes old value right before writing replacement.
  if (changeInfo.removed && changeInfo.cause === "overwrite") return;

  if (name === "sessionKey" && (domain === "claude.ai" || domain === ".claude.ai")) {
    if (changeInfo.removed) {
      void chrome.storage.local.set({ claudeStatus: "needs_login", lastClaudeHash: "" });
      void loadState().then((st) => {
        if (st.token) void updateBadge(true);
      });
      return;
    }
    void syncClaudeCookie(false);
    return;
  }

  if (U2AKeyPatterns.isGeminiWatchedCookie(changeInfo.cookie)) {
    scheduleGeminiSyncSoon();
  }
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || typeof message.type !== "string") return false;
  const expectedPopupUrl = chrome.runtime.getURL("popup.html");
  if (!sender || sender.id !== chrome.runtime.id || sender.url !== expectedPopupUrl) {
    sendResponse({ ok: false, message: "Unauthorized sender." });
    return false;
  }

  (async () => {
    switch (message.type) {
      case "GET_STATE": {
        const state = await loadState();
        sendResponse(publicStateView(state));
        return;
      }
      case "CHECK_HEALTH": {
        const view = await checkHealth();
        sendResponse(view);
        return;
      }
      case "SET_THEME": {
        const nextTheme =
          message.theme === "light" || message.theme === "dark" ? message.theme : "system";
        await chrome.storage.local.set({ theme: nextTheme });
        sendResponse({ ok: true, theme: nextTheme });
        return;
      }
      case "PAIR": {
        const result = await handlePair(message.bridgeUrl, message.code);
        sendResponse(result);
        return;
      }
      case "DISCONNECT": {
        const result = await handleDisconnect(Boolean(message.forceLocal));
        sendResponse(result);
        return;
      }
      case "SYNC_CLAUDE_NOW": {
        const result = await syncClaudeCookie(true);
        sendResponse(result);
        return;
      }
      case "SYNC_GEMINI_NOW": {
        const result = await syncGeminiCookie(true, {
          label: message.label,
          authuser: message.authuser,
        });
        sendResponse(result);
        return;
      }
      case "SET_GEMINI_PREFS": {
        const updates = {};
        if (typeof message.label === "string") {
          updates.geminiLabel = message.label.trim();
        }
        const parsedSlot = Number(message.authuser);
        if (Number.isInteger(parsedSlot) && parsedSlot >= 0 && parsedSlot <= 9) {
          updates.geminiAuthuser = parsedSlot;
        }
        if (Object.keys(updates).length > 0) {
          await chrome.storage.local.set(updates);
        }
        const nextState = await loadState();
        sendResponse({ ok: true, state: publicStateView(nextState) });
        return;
      }
      case "SYNC_CREDENTIAL": {
        const result = await postBridgeSync({
          provider: message.provider || "auto",
          kind: message.kind || (message.provider === "claude" ? "cookie" : "api_key"),
          value: String(message.value || "").trim(),
          name: message.name ? String(message.name).trim() : "",
          account_id: message.accountId ? String(message.accountId).trim() : "",
          auto_enable: message.autoEnable !== false,
          verify: message.verify !== false,
        });
        sendResponse(result);
        return;
      }
      default:
        sendResponse({
          ok: false,
          code: "unknown_message_type",
          receivedType: message.type,
          message: `Nền tiện ích đang chạy bản cũ nên không hỗ trợ "${message.type}". Hãy mở edge://extensions hoặc chrome://extensions và bấm "Tải lại" cho Unified2API Bridge.`,
        });
    }
  })().catch(() => {
    sendResponse({ ok: false, message: "Lỗi nội bộ của tiện ích." });
  });

  return true;
});
