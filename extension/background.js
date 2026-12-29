"use strict";

if (typeof importScripts === "function" && typeof U2AI18n === "undefined") {
  importScripts("i18n.js");
}
if (typeof importScripts === "function" && typeof U2AKeyPatterns === "undefined") {
  importScripts("key-patterns.js");
}

const DEFAULT_BRIDGE_URL = "http://127.0.0.1:8081";
const ALARM_CLAUDE_SYNC = "u2a_claude_cookie_sync";
const ALARM_GEMINI_SYNC_SOON = "gemini-sync-soon";
const ALARM_GEMINI_PERIODIC = "gemini-periodic-sync";
const ALARM_CHATGPT_SYNC_SOON = "chatgpt-sync-soon";
const ALARM_CHATGPT_PERIODIC = "chatgpt-periodic-sync";
const ALARM_CODEBUDDY_SYNC_SOON = "codebuddy-sync-soon";
const ALARM_CODEBUDDY_PERIODIC = "codebuddy-periodic-sync";
const MAX_RECENT_SYNCS = 12;
const FETCH_TIMEOUT_MS = 15000;
const REVOKE_TIMEOUT_MS = 5000;

// Bump together with EXPECTED_PROTOCOL_VERSION in popup.js whenever the popup/background
// message contract changes. Chrome keeps the previously registered service worker alive
// while popup.html/popup.js are re-read from disk, so without this handshake a new popup
// talking to an old worker only surfaces as "Unknown message type."
const PROTOCOL_VERSION = 5;

function getI18n() {
  return typeof U2AI18n !== "undefined" ? U2AI18n : null;
}

function resolveLang(raw) {
  const i18n = getI18n();
  if (i18n) {
    if (raw === "en" || raw === "vi") return raw;
    return i18n.detectDefaultLang();
  }
  return raw === "en" ? "en" : "vi";
}

function tr(lang, key, args) {
  const i18n = getI18n();
  return i18n ? i18n.t(lang, key, args) : key;
}

async function getCurrentLang() {
  try {
    const data = await chrome.storage.local.get(["lang"]);
    return resolveLang(data.lang);
  } catch {
    return resolveLang("");
  }
}

let sessionGen = 0;
let claudeSyncInFlight = null;
let geminiSyncInFlight = null;
let chatgptSyncInFlight = null;
let codebuddySyncInFlight = null;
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
    const periodicAlarms = [
      [ALARM_CLAUDE_SYNC, 1],
      [ALARM_GEMINI_PERIODIC, 10],
      [ALARM_CHATGPT_PERIODIC, 10],
      [ALARM_CODEBUDDY_PERIODIC, 10],
    ];
    for (let i = 0; i < periodicAlarms.length; i++) {
      const [name, periodInMinutes] = periodicAlarms[i];
      const existing = await chrome.alarms.get(name);
      if (!existing) {
        await chrome.alarms.create(name, { periodInMinutes });
      }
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
    "chatgptStatus",
    "chatgptLabel",
    "lastChatGPTHash",
    "lastChatGPTSyncAt",
    "codebuddyStatus",
    "codebuddyLabel",
    "codebuddyRegion",
    "lastCodeBuddyHash",
    "lastCodeBuddySyncAt",
    "lastError",
    "recentSyncs",
    "theme",
    "lang",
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
    chatgptStatus: typeof data.chatgptStatus === "string" ? data.chatgptStatus : "unknown",
    chatgptLabel: typeof data.chatgptLabel === "string" ? data.chatgptLabel : "",
    lastChatGPTHash: typeof data.lastChatGPTHash === "string" ? data.lastChatGPTHash : "",
    lastChatGPTSyncAt: typeof data.lastChatGPTSyncAt === "string" ? data.lastChatGPTSyncAt : "",
    codebuddyStatus: typeof data.codebuddyStatus === "string" ? data.codebuddyStatus : "unknown",
    codebuddyLabel: typeof data.codebuddyLabel === "string" ? data.codebuddyLabel : "",
    codebuddyRegion: typeof data.codebuddyRegion === "string" ? data.codebuddyRegion : "",
    lastCodeBuddyHash: typeof data.lastCodeBuddyHash === "string" ? data.lastCodeBuddyHash : "",
    lastCodeBuddySyncAt: typeof data.lastCodeBuddySyncAt === "string" ? data.lastCodeBuddySyncAt : "",
    lastError: typeof data.lastError === "string" ? data.lastError : "",
    recentSyncs: Array.isArray(data.recentSyncs) ? data.recentSyncs : [],
    theme: data.theme === "light" || data.theme === "dark" ? data.theme : "system",
    lang: resolveLang(data.lang),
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
    chatgptStatus: state.chatgptStatus,
    chatgptLabel: state.chatgptLabel,
    lastChatGPTSyncAt: state.lastChatGPTSyncAt,
    codebuddyStatus: state.codebuddyStatus,
    codebuddyLabel: state.codebuddyLabel,
    codebuddyRegion: state.codebuddyRegion,
    lastCodeBuddySyncAt: state.lastCodeBuddySyncAt,
    lastError: state.lastError,
    recentSyncs: state.recentSyncs,
    theme: state.theme,
    lang: state.lang,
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

async function handleRevokedOnServer(gen, lang) {
  if (gen !== sessionGen) return;
  sessionGen++;
  const activeLang = lang || (await getCurrentLang());
  await chrome.storage.local.remove([
    "token",
    "pairedAt",
    "lastClaudeHash",
    "lastGeminiHash",
    "lastChatGPTHash",
    "lastCodeBuddyHash",
  ]);
  await chrome.storage.local.set({
    connectionState: "revoked",
    geminiStatus: "unknown",
    chatgptStatus: "unknown",
    codebuddyStatus: "unknown",
    lastError: tr(activeLang, "msg.revoked"),
  });
  await updateBadge(true);
}

async function checkHealthInternal() {
  const gen = sessionGen;
  const state = await loadState();
  const lang = state.lang;
  if (!state.token) {
    return publicStateView(state);
  }
  const healthUrl = `${state.bridgeUrl}/api/hub/bridge/health`;
  const headers = { Authorization: `Bearer ${state.token}` };
  let res;
  try {
    // Prefer POST so Chromium MV3 service workers always attach the Origin header
    // (GET to host-permission loopback URLs omits Origin). Fall back to GET for older servers.
    res = await bridgeFetch(healthUrl, { method: "POST", headers }, REVOKE_TIMEOUT_MS);
    if (res.status === 404 || res.status === 405) {
      res = await bridgeFetch(healthUrl, { method: "GET", headers }, REVOKE_TIMEOUT_MS);
    }
  } catch {
    if (gen === sessionGen) {
      await chrome.storage.local.set({
        connectionState: "offline",
        lastError: tr(lang, "msg.offline", [state.bridgeUrl]),
      });
    }
    return publicStateView(await loadState());
  }

  if (gen !== sessionGen) {
    return publicStateView(await loadState());
  }

  if (res.status === 401) {
    await handleRevokedOnServer(gen, lang);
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
    const errCode = data && data.error && typeof data.error.code === "string" ? data.error.code : "";
    const detail = errCode || (data && data.error && typeof data.error.message === "string" ? data.error.message : "");
    await chrome.storage.local.set({
      connectionState: "offline",
      lastError: detail
        ? tr(lang, "msg.healthHttpDetail", [res.status, detail])
        : tr(lang, "msg.healthHttpError", [res.status]),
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
  const lang = state.lang;
  if (!state.token) {
    return {
      ok: false,
      status: "unpaired",
      message: tr(lang, "msg.unpaired"),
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
    const msg = tr(lang, "msg.offline", [state.bridgeUrl]);
    if (gen === sessionGen) {
      await chrome.storage.local.set({ connectionState: "offline", lastError: msg });
    }
    return { ok: false, status: "offline", message: msg };
  }

  if (gen !== sessionGen) {
    return { ok: false, status: "stale", message: tr(lang, "msg.sessionChanged") };
  }

  let data = {};
  try {
    data = await res.json();
  } catch {
    data = {};
  }

  if (res.status === 401) {
    await handleRevokedOnServer(gen, lang);
    return {
      ok: false,
      status: "revoked",
      message: tr(lang, "msg.revoked"),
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
      tr(lang, "msg.syncFailed", [res.status]);
    await chrome.storage.local.set({ lastError: msg });
    return { ok: false, status: data.status || "failed", message: msg };
  }

  await recordSyncItem(data);
  return data;
}

async function syncClaudeCookieInternal(force) {
  const gen = sessionGen;
  const state = await loadState();
  const lang = state.lang;
  if (!state.token) {
    return { ok: false, status: "unpaired", message: tr(lang, "msg.unpairedShort") };
  }
  let cookie = null;
  try {
    cookie = await chrome.cookies.get({
      url: "https://claude.ai",
      name: "sessionKey",
    });
  } catch {
    return { ok: false, status: "failed", message: tr(lang, "msg.claudeCookieErr") };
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
      message: tr(lang, "msg.claudeNeedsLogin"),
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

// Executed inside a live gemini.google.com tab to read the signed-in Google email.
function extractGeminiAccountEmailInPage() {
  const hints = [];
  try {
    const wiz = typeof window !== "undefined" ? window.WIZ_global_data : null;
    if (wiz && typeof wiz === "object") {
      const values = Object.values(wiz);
      for (let i = 0; i < Math.min(values.length, 200); i++) {
        if (typeof values[i] === "string" && values[i].includes("@") && values[i].length <= 256) {
          hints.push(values[i]);
        }
      }
    }
  } catch {
    // ignore WIZ_global_data read errors
  }
  try {
    if (typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
      const nodes = document.querySelectorAll('[aria-label*="@"], [data-email*="@"], [title*="@"]');
      const cap = Math.min(nodes.length || 0, 40);
      for (let i = 0; i < cap; i++) {
        const el = nodes[i];
        if (!el || typeof el.getAttribute !== "function") continue;
        for (const attr of ["data-email", "aria-label", "title"]) {
          const v = el.getAttribute(attr);
          if (typeof v === "string" && v.includes("@") && v.length <= 256) {
            hints.push(v);
          }
        }
      }
    }
  } catch {
    // ignore DOM query errors
  }
  return hints.join("\n");
}

async function detectGeminiAccountEmail(authuser) {
  try {
    const tabs = await chrome.tabs.query({ url: "https://gemini.google.com/*" });
    if (!Array.isArray(tabs) || tabs.length === 0) return "";
    const targetPrefix = `/u/${authuser}/`;
    const sorted = [...tabs].sort((a, b) => {
      const aMatch = a && typeof a.url === "string" && a.url.includes(targetPrefix) ? 1 : 0;
      const bMatch = b && typeof b.url === "string" && b.url.includes(targetPrefix) ? 1 : 0;
      if (aMatch !== bMatch) return bMatch - aMatch;
      return (b && b.active ? 1 : 0) - (a && a.active ? 1 : 0);
    });
    for (let i = 0; i < sorted.length; i++) {
      const tab = sorted[i];
      if (!tab || typeof tab.id !== "number") continue;
      try {
        const res = await chrome.scripting.executeScript({
          target: { tabId: tab.id },
          func: extractGeminiAccountEmailInPage,
        });
        const text = res && res[0] && typeof res[0].result === "string" ? res[0].result : "";
        const email = U2AKeyPatterns.extractPreferredEmail(text);
        if (email) return email;
      } catch {
        // ignore restricted or discarded tabs
      }
    }
  } catch {
    // ignore tab query errors
  }
  return "";
}

function isGenericGeminiLabel(label) {
  const trimmed = String(label || "").trim();
  return !trimmed || /^gemini-u\d+$/i.test(trimmed);
}

async function syncGeminiCookieInternal(force, overrides) {
  const gen = sessionGen;
  const state = await loadState();
  const lang = state.lang;
  if (!state.token) {
    return { ok: false, status: "unpaired", message: tr(lang, "msg.unpairedShort") };
  }

  let rawCookies = [];
  try {
    rawCookies = await chrome.cookies.getAll({ url: "https://gemini.google.com/" });
  } catch {
    return { ok: false, status: "failed", message: tr(lang, "msg.geminiCookieErr") };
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
      message: tr(lang, "msg.geminiNeedsLogin", [missingSession.join(lang === "en" ? " and " : " và ")]),
    };
  }

  const warnings = [];
  if (!summary.hasOSID) {
    warnings.push(tr(lang, "msg.geminiWarnOsid"));
  }
  if (!summary.hasSID) {
    // Google marks SID/HSID/APISID/SIDCC as non-Secure; Chrome only hands them to an
    // extension that also holds http:// host permissions.
    warnings.push(tr(lang, "msg.geminiWarnSid"));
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
  const detectedEmail = await detectGeminiAccountEmail(authuser);
  const customOverride = isGenericGeminiLabel(labelOverride) ? "" : labelOverride;
  const savedCustom = isGenericGeminiLabel(state.geminiLabel) ? "" : state.geminiLabel;
  const label =
    detectedEmail || customOverride || savedCustom || labelOverride || state.geminiLabel || `gemini-u${authuser}`;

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
        tr(lang, "msg.geminiSavedNoOsid"),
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

// Executed inside a live chatgpt.com tab via chrome.scripting.executeScript when invoked.
async function extractChatGPTSessionInPage() {
  const readToken = (data) => {
    if (!data || typeof data !== "object") return "";
    const raw =
      (typeof data.accessToken === "string" && data.accessToken) ||
      (data.session && typeof data.session.accessToken === "string" && data.session.accessToken) ||
      (data.data && typeof data.data.accessToken === "string" && data.data.accessToken) ||
      "";
    const trimmed = raw.trim();
    return trimmed.split(".").length === 3 ? trimmed : "";
  };
  try {
    const res = await fetch("/api/auth/session", {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json" },
    });
    if (res.ok) {
      const data = await res.json();
      const accessToken = readToken(data);
      if (accessToken) {
        return {
          ok: true,
          accessToken,
          email: (data.user && data.user.email) || "",
          name: (data.user && data.user.name) || "",
          accountId: (data.account && data.account.id) || "",
        };
      }
      return { ok: false, status: res.status, reason: "no_access_token" };
    }
    return { ok: false, status: res.status, reason: "http_error" };
  } catch {
    return { ok: false, status: 0, reason: "fetch_failed" };
  }
}

// Executed inside a live CodeBuddy tab via chrome.scripting.executeScript when invoked.
function extractCodeBuddyStorageInPage() {
  const storageItems = [];
  const collectStorage = (store, prefix) => {
    if (!store) return;
    try {
      const len = Math.min(store.length || 0, 120);
      for (let i = 0; i < len; i++) {
        const key = store.key(i);
        if (!key) continue;
        const val = store.getItem(key);
        if (typeof val === "string" && val.length >= 16 && val.length <= 16384) {
          storageItems.push({ key: prefix + ":" + key, value: val });
        }
      }
    } catch {
      // ignore storage access errors
    }
  };
  collectStorage(window.localStorage, "local");
  collectStorage(window.sessionStorage, "session");

  const textSnippets = [];
  try {
    const fields = document.querySelectorAll("input, textarea, code, pre");
    const cap = Math.min(fields.length, 120);
    for (let i = 0; i < cap; i++) {
      const el = fields[i];
      const raw = el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement
        ? el.value
        : el.textContent;
      if (typeof raw === "string") {
        const trimmed = raw.trim();
        if (trimmed.length >= 16 && trimmed.length <= 8192) {
          textSnippets.push(trimmed);
        }
      }
    }
  } catch {
    // ignore DOM scan errors
  }
  return {
    url: window.location.href,
    storageItems,
    textSnippets,
  };
}

async function queryTabsMatching(urlPatterns, preferredTabId) {
  let tabs = [];
  try {
    tabs = await chrome.tabs.query({ url: urlPatterns });
  } catch {
    return [];
  }
  if (!Array.isArray(tabs)) return [];
  return [...tabs].sort((a, b) => {
    if (preferredTabId && a && a.id === preferredTabId) return -1;
    if (preferredTabId && b && b.id === preferredTabId) return 1;
    return (b && b.active ? 1 : 0) - (a && a.active ? 1 : 0);
  });
}

async function collectCookiesBySpecs(specs) {
  const seen = new Set();
  const out = [];
  for (let i = 0; i < specs.length; i++) {
    try {
      const chunk = await chrome.cookies.getAll(specs[i]);
      if (!Array.isArray(chunk)) continue;
      for (let j = 0; j < chunk.length; j++) {
        const c = chunk[j];
        if (!c || !c.name) continue;
        const dedup = `${c.domain || ""}|${c.path || ""}|${c.name}`;
        if (seen.has(dedup)) continue;
        seen.add(dedup);
        out.push(c);
      }
    } catch {
      // ignore cookie read errors
    }
  }
  return out;
}

function readChatGPTAccessTokenFromPayload(parsed) {
  if (!parsed || typeof parsed !== "object") return "";
  const raw =
    (typeof parsed.accessToken === "string" && parsed.accessToken) ||
    (parsed.session && typeof parsed.session.accessToken === "string" && parsed.session.accessToken) ||
    (parsed.data && typeof parsed.data.accessToken === "string" && parsed.data.accessToken) ||
    "";
  const trimmed = raw.trim();
  return trimmed.split(".").length === 3 ? trimmed : "";
}

async function syncChatGPTSessionInternal(force, opts) {
  const gen = sessionGen;
  const state = await loadState();
  const lang = state.lang;
  if (!state.token) {
    return { ok: false, status: "unpaired", message: tr(lang, "msg.unpairedShort") };
  }

  const cookies = await collectCookiesBySpecs([
    { domain: "chatgpt.com" },
    { url: "https://chatgpt.com/" },
  ]);
  const hasSessionCookie = U2AKeyPatterns.hasChatGPTSessionCookie(cookies);

  let sessionData = null;
  let lastHttpStatus = 0;
  const preferredTabId = opts && typeof opts.tabId === "number" ? opts.tabId : null;
  const openTabs = await queryTabsMatching(
    ["https://chatgpt.com/*", "https://*.chatgpt.com/*"],
    preferredTabId,
  );
  for (let i = 0; i < openTabs.length && !sessionData; i++) {
    const tab = openTabs[i];
    if (!tab || typeof tab.id !== "number") continue;
    try {
      const execResults = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        func: extractChatGPTSessionInPage,
      });
      const first = execResults && execResults[0] && execResults[0].result;
      if (first && first.ok && first.accessToken) {
        sessionData = first;
      } else if (first && typeof first.status === "number" && first.status > 0) {
        lastHttpStatus = first.status;
      }
    } catch {
      // ignore scripting errors on discarded or restricted tabs
    }
  }

  if (!sessionData && hasSessionCookie) {
    try {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), 8000);
      try {
        const resp = await fetch("https://chatgpt.com/api/auth/session", {
          method: "GET",
          credentials: "include",
          headers: { Accept: "application/json" },
          signal: controller.signal,
        });
        if (resp.ok) {
          const parsed = await resp.json();
          const accessToken = readChatGPTAccessTokenFromPayload(parsed);
          if (accessToken) {
            sessionData = {
              ok: true,
              accessToken,
              email: (parsed.user && parsed.user.email) || "",
              name: (parsed.user && parsed.user.name) || "",
              accountId: (parsed.account && parsed.account.id) || "",
            };
          }
        } else if (resp.status > 0) {
          lastHttpStatus = resp.status;
        }
      } finally {
        clearTimeout(timer);
      }
    } catch {
      // Cloudflare or network error on background fetch
    }
  }

  if (!sessionData || !sessionData.accessToken) {
    if (gen === sessionGen) {
      await chrome.storage.local.set({ chatgptStatus: "needs_login", lastChatGPTHash: "" });
    }
    const msg =
      lastHttpStatus === 403
        ? tr(lang, "msg.chatgpt403")
        : hasSessionCookie
          ? tr(lang, "msg.chatgptNoToken")
          : tr(lang, "msg.chatgptNeedsLogin");
    return { ok: false, status: "needs_login", message: msg };
  }

  const hash = await sha256Hex(sessionData.accessToken);
  if (!force && hash === state.lastChatGPTHash) {
    return { ok: true, status: "unchanged", provider: "chatgpt", label: state.chatgptLabel };
  }

  const payloadObj = {
    access_token: sessionData.accessToken,
  };
  if (sessionData.email) payloadObj.email = sessionData.email;
  if (sessionData.name) payloadObj.name = sessionData.name;
  if (sessionData.accountId) payloadObj.account_id = sessionData.accountId;

  const res = await postBridgeSync({
    provider: "chatgpt",
    kind: "oauth",
    value: JSON.stringify(payloadObj),
    label: sessionData.email || sessionData.name || "",
    name: sessionData.email || sessionData.name || "",
    account_id: sessionData.accountId || "",
    auto_enable: true,
    verify: true,
  });

  if (gen !== sessionGen) {
    return res;
  }

  if (res.ok) {
    await chrome.storage.local.set({
      chatgptStatus: "synced",
      chatgptLabel: res.label || sessionData.email || sessionData.name || "ChatGPT",
      lastChatGPTHash: hash,
      lastChatGPTSyncAt: new Date().toISOString(),
    });
  } else if (res.status === "failed") {
    await chrome.storage.local.set({ chatgptStatus: "failed" });
  }
  return res;
}

function syncChatGPTSession(force, opts) {
  if (chatgptSyncInFlight) return chatgptSyncInFlight;
  chatgptSyncInFlight = syncChatGPTSessionInternal(Boolean(force), opts).finally(() => {
    chatgptSyncInFlight = null;
  });
  return chatgptSyncInFlight;
}

function scheduleChatGPTSyncSoon() {
  try {
    chrome.alarms.create(ALARM_CHATGPT_SYNC_SOON, { delayInMinutes: 0.5 });
  } catch {
    // ignore alarm errors in restricted environments
  }
}

async function syncCodeBuddySessionInternal(force, opts) {
  const gen = sessionGen;
  const state = await loadState();
  const lang = state.lang;
  if (!state.token) {
    return { ok: false, status: "unpaired", message: tr(lang, "msg.unpairedShort") };
  }

  const allCookies = await collectCookiesBySpecs([
    { domain: "codebuddy.ai" },
    { domain: "workbuddy.ai" },
    { domain: "codebuddy.cn" },
    { domain: "workbuddy.cn" },
    { domain: "copilot.tencent.com" },
    { url: "https://www.codebuddy.ai/" },
    { url: "https://www.workbuddy.ai/" },
    { url: "https://copilot.tencent.com/" },
    { url: "https://www.codebuddy.cn/" },
    { url: "https://www.workbuddy.cn/" },
  ]);

  const preferredTabId = opts && typeof opts.tabId === "number" ? opts.tabId : null;
  const openTabs = await queryTabsMatching(
    [
      "https://www.codebuddy.ai/*",
      "https://*.codebuddy.ai/*",
      "https://www.workbuddy.ai/*",
      "https://*.workbuddy.ai/*",
      "https://copilot.tencent.com/*",
      "https://*.codebuddy.cn/*",
      "https://www.workbuddy.cn/*",
      "https://*.workbuddy.cn/*",
    ],
    preferredTabId,
  );

  let foundCred = null;
  for (let i = 0; i < openTabs.length && !foundCred; i++) {
    const tab = openTabs[i];
    if (!tab || typeof tab.id !== "number") continue;
    try {
      const execResults = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        func: extractCodeBuddyStorageInPage,
      });
      const pageData = execResults && execResults[0] && execResults[0].result;
      if (pageData) {
        foundCred = U2AKeyPatterns.extractCodeBuddyCredentialFromRecords({
          pageUrl: pageData.url || tab.url || "",
          storageItems: pageData.storageItems || [],
          cookies: allCookies,
          textSnippets: pageData.textSnippets || [],
        });
      }
    } catch {
      // ignore scripting errors on restricted/discarded tabs
    }
  }

  if (!foundCred) {
    foundCred = U2AKeyPatterns.extractCodeBuddyCredentialFromRecords({
      pageUrl: "https://www.codebuddy.ai",
      cookies: allCookies,
    });
  }

  if (!foundCred) {
    if (gen === sessionGen) {
      await chrome.storage.local.set({ codebuddyStatus: "needs_login", lastCodeBuddyHash: "" });
    }
    let currentView = state;
    if (force) {
      currentView = await checkHealth();
    }
    const isCliCallback = openTabs.some(
      (t) => t && t.url && U2AKeyPatterns.isCodeBuddyCliCallbackUrl(t.url),
    );
    const hasWebSessionOnly = allCookies.some(
      (c) =>
        c &&
        (c.name === "KEYCLOAK_IDENTITY" || c.name === "session" || c.name === "session_2") &&
        U2AKeyPatterns.isCodeBuddyCookieDomain(c.domain),
    );
    const offlineSuffix =
      currentView && currentView.connectionState === "offline"
        ? tr(lang, "msg.cbOfflineSuffix", [state.bridgeUrl])
        : "";
    const baseMsg = isCliCallback
      ? tr(lang, "msg.cbCliCallback")
      : hasWebSessionOnly
        ? tr(lang, "msg.cbWebSessionOnly")
        : tr(lang, "msg.cbNotFound");
    return {
      ok: false,
      status: "needs_login",
      message: baseMsg + offlineSuffix,
    };
  }

  const hash = await sha256Hex(foundCred.value);
  if (!force && hash === state.lastCodeBuddyHash) {
    return {
      ok: true,
      status: "unchanged",
      provider: "codebuddy",
      label: state.codebuddyLabel,
      region: state.codebuddyRegion,
    };
  }

  const res = await postBridgeSync({
    provider: "codebuddy",
    kind: foundCred.kind,
    value: foundCred.value,
    label: foundCred.label || "",
    name: foundCred.label || "",
    auto_enable: true,
    verify: true,
  });

  if (gen !== sessionGen) {
    return res;
  }

  if (res.ok) {
    await chrome.storage.local.set({
      codebuddyStatus: "synced",
      codebuddyLabel: res.label || foundCred.label || "CodeBuddy",
      codebuddyRegion: foundCred.region || "",
      lastCodeBuddyHash: hash,
      lastCodeBuddySyncAt: new Date().toISOString(),
    });
  } else if (res.status === "failed") {
    await chrome.storage.local.set({ codebuddyStatus: "failed" });
  }
  return { ...res, region: foundCred.region || "" };
}

function syncCodeBuddySession(force, opts) {
  if (codebuddySyncInFlight) return codebuddySyncInFlight;
  codebuddySyncInFlight = syncCodeBuddySessionInternal(Boolean(force), opts).finally(() => {
    codebuddySyncInFlight = null;
  });
  return codebuddySyncInFlight;
}

function scheduleCodeBuddySyncSoon() {
  try {
    chrome.alarms.create(ALARM_CODEBUDDY_SYNC_SOON, { delayInMinutes: 0.5 });
  } catch {
    // ignore alarm errors in restricted environments
  }
}

async function handlePair(bridgeUrlInput, codeInput) {
  const lang = await getCurrentLang();
  const bridgeUrl = normalizeBridgeUrl(bridgeUrlInput);
  if (!bridgeUrl) {
    return {
      ok: false,
      message: tr(lang, "pair.errUrl"),
    };
  }
  const code = String(codeInput || "").trim().toLowerCase();
  if (!/^[a-f0-9]{64}$/.test(code)) {
    return { ok: false, message: tr(lang, "pair.errCode") };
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
      message: tr(lang, "msg.offline", [bridgeUrl]),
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
      tr(lang, "pair.errInvalid");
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
    lastChatGPTHash: "",
    lastCodeBuddyHash: "",
    lastError: "",
  });
  await updateBadge(false);
  await ensureAlarm();

  // Best-effort initial pull across auto-synced providers without failing pairing result.
  const claudeResult = await syncClaudeCookie(true);
  await syncGeminiCookie(true);
  await syncChatGPTSession(true);
  await syncCodeBuddySession(true);
  const currentState = await loadState();
  if (!currentState.token) {
    return { ok: false, message: currentState.lastError || tr(lang, "pair.errRevoked") };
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
  const lang = state.lang;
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
            message: tr(lang, "msg.disconnectHttp", [res.status]),
          };
        }
        warning = tr(lang, "msg.disconnectHttpLocal", [res.status]);
      }
    } catch {
      serverRevoked = false;
      warning = tr(lang, "msg.disconnectOffline");
    }
  }

  sessionGen++;
  await chrome.storage.local.remove([
    "token",
    "pairedAt",
    "lastClaudeHash",
    "lastGeminiHash",
    "lastChatGPTHash",
    "lastCodeBuddyHash",
    "lastError",
    "claudeLabel",
    "geminiWarning",
    "chatgptLabel",
    "codebuddyLabel",
    "codebuddyRegion",
  ]);
  await chrome.storage.local.set({
    connectionState: "unpaired",
    claudeStatus: "unknown",
    geminiStatus: "unknown",
    chatgptStatus: "unknown",
    codebuddyStatus: "unknown",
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
      void syncChatGPTSession(false);
      void syncCodeBuddySession(false);
    }
  });
});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (!alarm) return;
  if (
    alarm.name === ALARM_CLAUDE_SYNC ||
    alarm.name === ALARM_GEMINI_SYNC_SOON ||
    alarm.name === ALARM_GEMINI_PERIODIC ||
    alarm.name === ALARM_CHATGPT_SYNC_SOON ||
    alarm.name === ALARM_CHATGPT_PERIODIC ||
    alarm.name === ALARM_CODEBUDDY_SYNC_SOON ||
    alarm.name === ALARM_CODEBUDDY_PERIODIC
  ) {
    void checkHealth().then((st) => {
      if (st.connectionState !== "connected") return;
      if (alarm.name === ALARM_CLAUDE_SYNC) {
        void syncClaudeCookie(false);
      } else if (alarm.name === ALARM_GEMINI_SYNC_SOON || alarm.name === ALARM_GEMINI_PERIODIC) {
        void syncGeminiCookie(false);
      } else if (alarm.name === ALARM_CHATGPT_SYNC_SOON || alarm.name === ALARM_CHATGPT_PERIODIC) {
        void syncChatGPTSession(false);
      } else {
        void syncCodeBuddySession(false);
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
    return;
  }

  if (U2AKeyPatterns.isChatGPTWatchedCookie(changeInfo.cookie)) {
    if (changeInfo.removed) {
      void chrome.storage.local.set({ chatgptStatus: "needs_login", lastChatGPTHash: "" });
      return;
    }
    scheduleChatGPTSyncSoon();
    return;
  }

  if (U2AKeyPatterns.isCodeBuddyWatchedCookie(changeInfo.cookie)) {
    scheduleCodeBuddySyncSoon();
  }
});

if (chrome.tabs && chrome.tabs.onUpdated && typeof chrome.tabs.onUpdated.addListener === "function") {
  chrome.tabs.onUpdated.addListener((_tabId, changeInfo, tab) => {
    if (!changeInfo || changeInfo.status !== "complete") return;
    const tabUrl = (tab && tab.url) || "";
    const portal = tabUrl ? U2AKeyPatterns.identifyPortalFromUrl(tabUrl) : null;
    if (!portal) return;
    if (portal.provider === "chatgpt") {
      scheduleChatGPTSyncSoon();
    } else if (portal.provider === "codebuddy") {
      scheduleCodeBuddySyncSoon();
    }
  });
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || typeof message.type !== "string") return false;
  const expectedPopupUrl = chrome.runtime.getURL("popup.html");
  if (!sender || sender.id !== chrome.runtime.id || sender.url !== expectedPopupUrl) {
    sendResponse({ ok: false, message: "Unauthorized sender." });
    return false;
  }

  (async () => {
    const lang = await getCurrentLang();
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
      case "SET_LANG": {
        const nextLang = message.lang === "en" ? "en" : "vi";
        await chrome.storage.local.set({ lang: nextLang });
        sendResponse({ ok: true, lang: nextLang });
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
      case "SYNC_CHATGPT_NOW": {
        const result = await syncChatGPTSession(true, { tabId: message.tabId });
        sendResponse(result);
        return;
      }
      case "SYNC_CODEBUDDY_NOW": {
        const result = await syncCodeBuddySession(true, { tabId: message.tabId });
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
          message: tr(lang, "msg.unknownType", [message.type]),
        });
    }
  })().catch(async () => {
    const lang = await getCurrentLang();
    sendResponse({ ok: false, message: tr(lang, "msg.internalError") });
  });

  return true;
});
