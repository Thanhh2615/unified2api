"use strict";

const patterns = globalThis.U2AKeyPatterns;
const i18n = globalThis.U2AI18n;

// Must match PROTOCOL_VERSION in background.js.
const EXPECTED_PROTOCOL_VERSION = 5;

const langBtn = document.getElementById("lang-btn");
const statusPill = document.getElementById("status-pill");
const statusText = document.getElementById("status-text");
const alertBox = document.getElementById("alert");
const themeBtn = document.getElementById("theme-btn");
const themeIconSun = document.getElementById("theme-icon-sun");
const themeIconMoon = document.getElementById("theme-icon-moon");

const pairView = document.getElementById("pair-view");
const pairForm = document.getElementById("pair-form");
const bridgeUrlInput = document.getElementById("bridge-url");
const pairCodeInput = document.getElementById("pair-code");
const pairBtn = document.getElementById("pair-btn");
const openWebuiBtn = document.getElementById("open-webui-btn");

const connectedView = document.getElementById("connected-view");
const tabStatusBar = document.getElementById("tab-status-bar");
const tabTitle = document.getElementById("tab-title");
const tabProviderBadge = document.getElementById("tab-provider-badge");
const tabHint = document.getElementById("tab-hint");
const scanTabBtn = document.getElementById("scan-tab-btn");
const clipboardBtn = document.getElementById("clipboard-btn");
const syncClaudeBtn = document.getElementById("sync-claude-btn");
const syncGeminiBtn = document.getElementById("sync-gemini-btn");
const syncChatGPTBtn = document.getElementById("sync-chatgpt-btn");
const syncCodeBuddyBtn = document.getElementById("sync-codebuddy-btn");
const openRouterOAuthBtn = document.getElementById("openrouter-oauth-btn");
const codeBuddyOAuthBtn = document.getElementById("codebuddy-oauth-btn");
const candidatesBox = document.getElementById("candidates-box");

const cfAccountBox = document.getElementById("cf-account-box");
const cfAccountSelect = document.getElementById("cf-account-select");
const cfAccountInput = document.getElementById("cf-account-input");
const cfAccountConfirm = document.getElementById("cf-account-confirm");

const quickSendForm = document.getElementById("quick-send-form");
const quickKeyInput = document.getElementById("quick-key-input");
const quickSendBtn = document.getElementById("quick-send-btn");

const viewTabSessions = document.getElementById("view-tab-sessions");
const viewTabPortals = document.getElementById("view-tab-portals");
const viewTabRecent = document.getElementById("view-tab-recent");
const panelSessions = document.getElementById("panel-sessions");
const panelPortals = document.getElementById("panel-portals");
const panelRecent = document.getElementById("panel-recent");
const recentCountEl = document.getElementById("recent-count");

const claudeBar = document.getElementById("claude-bar");
const claudeStatusBadge = document.getElementById("claude-status-badge");
const claudeMeta = document.getElementById("claude-meta");
const syncClaudeMiniBtn = document.getElementById("sync-claude-mini-btn");

const geminiBar = document.getElementById("gemini-bar");
const geminiStatusBadge = document.getElementById("gemini-status-badge");
const geminiOsidBadge = document.getElementById("gemini-osid-badge");
const gemini1psidtsBadge = document.getElementById("gemini-1psidts-badge");
const geminiMeta = document.getElementById("gemini-meta");
const geminiAuthuserSelect = document.getElementById("gemini-authuser-select");
const geminiLabelInput = document.getElementById("gemini-label-input");
const geminiOsidWarning = document.getElementById("gemini-osid-warning");
const syncGeminiMiniBtn = document.getElementById("sync-gemini-mini-btn");

const chatgptBar = document.getElementById("chatgpt-bar");
const chatgptStatusBadge = document.getElementById("chatgpt-status-badge");
const chatgptMeta = document.getElementById("chatgpt-meta");
const syncChatGPTMiniBtn = document.getElementById("sync-chatgpt-mini-btn");

const codebuddyBar = document.getElementById("codebuddy-bar");
const codebuddyStatusBadge = document.getElementById("codebuddy-status-badge");
const codebuddyRegionBadge = document.getElementById("codebuddy-region-badge");
const codebuddyMeta = document.getElementById("codebuddy-meta");
const syncCodeBuddyMiniBtn = document.getElementById("sync-codebuddy-mini-btn");

const openWebuiConnectedBtn = document.getElementById("open-webui-connected-btn");
const recentListEl = document.getElementById("recent-list");
const connectedUrlEl = document.getElementById("connected-url");
const serverVersionEl = document.getElementById("server-version");
const checkHealthBtn = document.getElementById("check-health-btn");
const disconnectBtn = document.getElementById("disconnect-btn");

let currentState = null;
let activeTabInfo = { tabId: null, url: "", portal: null };
let pendingCfCandidate = null;
let currentTheme = "dark";
let currentLang = i18n ? i18n.detectDefaultLang() : "vi";
let lastCandidates = [];

function t(key, args) {
  return i18n ? i18n.t(currentLang, key, args) : key;
}

function applyStaticI18n() {
  document.documentElement.lang = currentLang;
  document.title = t("app.title");
  if (langBtn) {
    langBtn.textContent = currentLang.toUpperCase();
  }
  const textEls = document.querySelectorAll("[data-i18n]");
  for (let i = 0; i < textEls.length; i++) {
    const key = textEls[i].getAttribute("data-i18n");
    if (key) textEls[i].textContent = t(key);
  }
  const placeholderEls = document.querySelectorAll("[data-i18n-placeholder]");
  for (let i = 0; i < placeholderEls.length; i++) {
    const key = placeholderEls[i].getAttribute("data-i18n-placeholder");
    if (key) placeholderEls[i].setAttribute("placeholder", t(key));
  }
  const titleEls = document.querySelectorAll("[data-i18n-title]");
  for (let i = 0; i < titleEls.length; i++) {
    const key = titleEls[i].getAttribute("data-i18n-title");
    if (key) titleEls[i].setAttribute("title", t(key));
  }
  const ariaEls = document.querySelectorAll("[data-i18n-aria]");
  for (let i = 0; i < ariaEls.length; i++) {
    const key = ariaEls[i].getAttribute("data-i18n-aria");
    if (key) ariaEls[i].setAttribute("aria-label", t(key));
  }
}

function setActiveViewTab(viewName) {
  const tabs = [
    { name: "sessions", btn: viewTabSessions, panel: panelSessions },
    { name: "portals", btn: viewTabPortals, panel: panelPortals },
    { name: "recent", btn: viewTabRecent, panel: panelRecent },
  ];
  for (let i = 0; i < tabs.length; i++) {
    const entry = tabs[i];
    const selected = entry.name === viewName;
    if (entry.btn) {
      entry.btn.classList.toggle("active", selected);
      entry.btn.setAttribute("aria-selected", selected ? "true" : "false");
    }
    if (entry.panel) {
      entry.panel.classList.toggle("hidden", !selected);
    }
  }
}

function showAlert(message, tone) {
  if (!message) {
    alertBox.textContent = "";
    alertBox.className = "alert hidden";
    return;
  }
  alertBox.textContent = message;
  alertBox.className = `alert ${tone || ""}`.trim();
}

function formatTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const locale = currentLang === "en" ? "en-US" : "vi-VN";
  return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
}

function applyTheme(theme) {
  currentTheme = theme === "light" || theme === "dark" ? theme : "system";
  if (currentTheme === "system") {
    document.documentElement.removeAttribute("data-theme");
  } else {
    document.documentElement.setAttribute("data-theme", currentTheme);
  }
  const prefersDark =
    window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  const isDark = currentTheme === "dark" || (currentTheme === "system" && prefersDark);
  themeIconSun.classList.toggle("hidden", !isDark);
  themeIconMoon.classList.toggle("hidden", isDark);
}

async function sendBg(payload) {
  try {
    const res = await chrome.runtime.sendMessage(payload);
    if (
      res &&
      res.ok === false &&
      (res.code === "unknown_message_type" || res.message === "Unknown message type.")
    ) {
      return { ...res, code: "unknown_message_type", message: t("msg.staleWorker") };
    }
    return res;
  } catch {
    return { ok: false, message: t("msg.bgUnreachable") };
  }
}

function setStatusRow(barEl, badgeEl, tone, badgeText) {
  if (barEl) {
    barEl.setAttribute("data-tone", tone || "neutral");
  }
  if (badgeEl) {
    badgeEl.textContent = badgeText;
    badgeEl.className = tone && tone !== "neutral" ? `status-tag ${tone}` : "status-tag";
  }
}

function renderActiveTabCard() {
  const portal = activeTabInfo.portal;
  openRouterOAuthBtn.classList.add("hidden");
  if (codeBuddyOAuthBtn) codeBuddyOAuthBtn.classList.add("hidden");
  syncClaudeBtn.classList.add("hidden");
  syncGeminiBtn.classList.add("hidden");
  syncChatGPTBtn.classList.add("hidden");
  syncCodeBuddyBtn.classList.add("hidden");

  if (!portal) {
    tabStatusBar.setAttribute("data-tone", "neutral");
    tabTitle.textContent = t("tab.idleTitle");
    tabProviderBadge.classList.add("hidden");
    tabHint.textContent = t("tab.idleHint");
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.remove("hidden");
    clipboardBtn.className = "btn btn-primary grow";
    return;
  }

  tabStatusBar.setAttribute("data-tone", "accent");
  tabTitle.textContent = portal.label;
  tabProviderBadge.textContent =
    portal.provider === "cloudflare" && portal.accountId
      ? t("tab.portalAccount", [`${portal.accountId.slice(0, 8)}...`])
      : portal.provider;
  tabProviderBadge.className = "status-tag accent";
  tabProviderBadge.classList.remove("hidden");
  const hintKey = `portal.${portal.provider}.hint`;
  const localizedHint = t(hintKey);
  tabHint.textContent = localizedHint !== hintKey ? localizedHint : portal.hint;

  if (portal.provider === "claude") {
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.add("hidden");
    syncClaudeBtn.classList.remove("hidden");
    return;
  }

  if (portal.provider === "gemini") {
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.add("hidden");
    syncGeminiBtn.classList.remove("hidden");
    const detectedSlot = patterns.extractGeminiAuthuserFromUrl(activeTabInfo.url);
    if (detectedSlot !== null && geminiAuthuserSelect) {
      geminiAuthuserSelect.value = String(detectedSlot);
    }
    return;
  }

  if (portal.provider === "chatgpt") {
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.remove("hidden");
    clipboardBtn.className = "btn btn-secondary grow";
    syncChatGPTBtn.classList.remove("hidden");
    return;
  }

  if (portal.provider === "codebuddy") {
    syncCodeBuddyBtn.classList.remove("hidden");
    scanTabBtn.classList.remove("hidden");
    scanTabBtn.className = "btn btn-secondary grow";
    clipboardBtn.classList.add("hidden");
    if (codeBuddyOAuthBtn) {
      codeBuddyOAuthBtn.classList.remove("hidden");
    }
    return;
  }

  scanTabBtn.classList.remove("hidden");
  scanTabBtn.className = "btn btn-primary grow";
  clipboardBtn.classList.remove("hidden");
  clipboardBtn.className = "btn btn-secondary grow";
  if (portal.supportsOAuth) {
    openRouterOAuthBtn.classList.remove("hidden");
  }
}

function renderState(state) {
  currentState = state;
  if (state && (state.lang === "vi" || state.lang === "en") && state.lang !== currentLang) {
    currentLang = state.lang;
    applyStaticI18n();
  }
  if (!state || state.protocolVersion !== EXPECTED_PROTOCOL_VERSION) {
    showAlert(t("msg.staleWorker"), "warn");
  }
  const paired = Boolean(state && state.paired);
  const conn = (state && state.connectionState) || (paired ? "connected" : "unpaired");

  statusPill.setAttribute("data-state", conn);
  if (conn === "connected") {
    statusText.textContent = t("status.connected");
  } else if (conn === "offline") {
    statusText.textContent = t("status.offline");
  } else if (conn === "revoked") {
    statusText.textContent = t("status.revoked");
  } else {
    statusText.textContent = t("status.unpaired");
  }

  pairView.classList.toggle("hidden", paired);
  connectedView.classList.toggle("hidden", !paired);

  if (state && state.bridgeUrl) {
    bridgeUrlInput.value = state.bridgeUrl;
    connectedUrlEl.textContent = state.bridgeUrl;
  }
  if (serverVersionEl) {
    if (state && state.serverVersion && conn === "connected") {
      serverVersionEl.textContent = state.serverVersion;
      serverVersionEl.classList.remove("hidden");
    } else {
      serverVersionEl.textContent = "";
      serverVersionEl.classList.add("hidden");
    }
  }
  if (state && state.theme) {
    applyTheme(state.theme);
  }

  // Claude status
  if (state && state.claudeStatus === "synced") {
    setStatusRow(claudeBar, claudeStatusBadge, "ok", t("provider.synced"));
    const timePart = state.lastClaudeSyncAt ? ` · ${formatTime(state.lastClaudeSyncAt)}` : "";
    claudeMeta.textContent = `${state.claudeLabel || t("provider.claudeAccount")}${timePart}`;
  } else if (state && state.claudeStatus === "needs_login") {
    setStatusRow(claudeBar, claudeStatusBadge, "warn", t("provider.needsLogin"));
    claudeMeta.textContent = t("provider.claudeNeedsLogin");
  } else {
    setStatusRow(claudeBar, claudeStatusBadge, "neutral", t("provider.auto"));
    claudeMeta.textContent = t("provider.claudeMeta");
  }

  // Gemini status
  if (geminiStatusBadge) {
    if (state && state.geminiStatus === "synced") {
      setStatusRow(geminiBar, geminiStatusBadge, "ok", t("provider.synced"));
      const timePart = state.lastGeminiSyncAt ? ` · ${formatTime(state.lastGeminiSyncAt)}` : "";
      geminiMeta.textContent = `${state.geminiLabel || `gemini-u${state.geminiAuthuser ?? 0}`} (/u/${state.geminiAuthuser ?? 0}/)${timePart}`;
    } else if (state && state.geminiStatus === "missing_osid") {
      setStatusRow(geminiBar, geminiStatusBadge, "warn", t("provider.missingOsid"));
      const timePart = state.lastGeminiSyncAt ? ` · ${formatTime(state.lastGeminiSyncAt)}` : "";
      geminiMeta.textContent = `${state.geminiLabel || `gemini-u${state.geminiAuthuser ?? 0}`} (/u/${state.geminiAuthuser ?? 0}/)${timePart}`;
    } else if (state && state.geminiStatus === "needs_login") {
      setStatusRow(geminiBar, geminiStatusBadge, "warn", t("provider.needsLogin"));
      geminiMeta.textContent = t("provider.geminiNeedsLogin");
    } else if (state && state.geminiStatus === "failed") {
      setStatusRow(geminiBar, geminiStatusBadge, "bad", t("provider.error"));
      geminiMeta.textContent = t("provider.geminiFailed");
    } else {
      setStatusRow(geminiBar, geminiStatusBadge, "neutral", t("provider.auto"));
      geminiMeta.textContent = t("provider.geminiMeta");
    }

    if (geminiOsidBadge) {
      geminiOsidBadge.className = state && state.geminiHasOSID ? "status-tag ok" : "status-tag warn";
      geminiOsidBadge.textContent = state && state.geminiHasOSID ? t("provider.geminiOsidOk") : t("provider.geminiOsidMissing");
    }
    if (gemini1psidtsBadge) {
      gemini1psidtsBadge.className = state && state.geminiHas1PSIDTS ? "status-tag ok" : "status-tag";
      gemini1psidtsBadge.textContent = state && state.geminiHas1PSIDTS ? t("provider.gemini1psidtsOk") : t("provider.gemini1psidtsMissing");
    }
    if (geminiOsidWarning) {
      if (state && state.geminiWarning) {
        geminiOsidWarning.textContent = state.geminiWarning;
        geminiOsidWarning.classList.remove("hidden");
      } else {
        geminiOsidWarning.textContent = "";
        geminiOsidWarning.classList.add("hidden");
      }
    }
    if (
      geminiAuthuserSelect &&
      document.activeElement !== geminiAuthuserSelect &&
      state &&
      typeof state.geminiAuthuser === "number"
    ) {
      geminiAuthuserSelect.value = String(state.geminiAuthuser);
    }
    if (
      geminiLabelInput &&
      document.activeElement !== geminiLabelInput &&
      state &&
      typeof state.geminiLabel === "string" &&
      !geminiLabelInput.value
    ) {
      geminiLabelInput.value = state.geminiLabel;
    }
  }

  // ChatGPT status
  if (chatgptStatusBadge) {
    if (state && state.chatgptStatus === "synced") {
      setStatusRow(chatgptBar, chatgptStatusBadge, "ok", t("provider.synced"));
      const timePart = state.lastChatGPTSyncAt ? ` · ${formatTime(state.lastChatGPTSyncAt)}` : "";
      chatgptMeta.textContent = `${state.chatgptLabel || t("provider.chatgptAccount")}${timePart}`;
    } else if (state && state.chatgptStatus === "needs_login") {
      setStatusRow(chatgptBar, chatgptStatusBadge, "warn", t("provider.needsLogin"));
      chatgptMeta.textContent = t("provider.chatgptNeedsLogin");
    } else if (state && state.chatgptStatus === "failed") {
      setStatusRow(chatgptBar, chatgptStatusBadge, "bad", t("provider.error"));
      chatgptMeta.textContent = t("provider.chatgptFailed");
    } else {
      setStatusRow(chatgptBar, chatgptStatusBadge, "neutral", t("provider.auto"));
      chatgptMeta.textContent = t("provider.chatgptMeta");
    }
  }

  // CodeBuddy status
  if (codebuddyStatusBadge) {
    if (state && state.codebuddyStatus === "synced") {
      setStatusRow(codebuddyBar, codebuddyStatusBadge, "ok", t("provider.synced"));
      const timePart = state.lastCodeBuddySyncAt ? ` · ${formatTime(state.lastCodeBuddySyncAt)}` : "";
      codebuddyMeta.textContent = `${state.codebuddyLabel || t("provider.codebuddyAccount")}${timePart}`;
    } else if (state && state.codebuddyStatus === "needs_login") {
      setStatusRow(codebuddyBar, codebuddyStatusBadge, "warn", t("provider.needsLogin"));
      codebuddyMeta.textContent = t("provider.codebuddyNeedsLogin");
    } else if (state && state.codebuddyStatus === "failed") {
      setStatusRow(codebuddyBar, codebuddyStatusBadge, "bad", t("provider.error"));
      codebuddyMeta.textContent = t("provider.codebuddyFailed");
    } else {
      setStatusRow(codebuddyBar, codebuddyStatusBadge, "neutral", t("provider.auto"));
      codebuddyMeta.textContent = t("provider.codebuddyMeta");
    }
    if (codebuddyRegionBadge) {
      if (state && state.codebuddyRegion) {
        codebuddyRegionBadge.textContent = String(state.codebuddyRegion).toUpperCase();
        codebuddyRegionBadge.className = "status-tag accent";
        codebuddyRegionBadge.classList.remove("hidden");
      } else {
        codebuddyRegionBadge.classList.add("hidden");
      }
    }
  }

  if (state && state.lastError && !alertBox.textContent) {
    showAlert(state.lastError, conn === "offline" ? "warn" : "bad");
  }

  recentListEl.innerHTML = "";
  const items = Array.isArray(state && state.recentSyncs) ? state.recentSyncs : [];
  if (recentCountEl) {
    recentCountEl.textContent = String(items.length);
  }
  if (items.length === 0) {
    const empty = document.createElement("li");
    empty.className = "recent-empty";
    empty.textContent = t("recent.empty");
    recentListEl.appendChild(empty);
  } else {
    for (const item of items.slice(0, 8)) {
      const li = document.createElement("li");
      li.className = "recent-item";

      const left = document.createElement("div");
      left.className = "recent-left";

      const label = document.createElement("span");
      label.className = "truncate";
      label.textContent = `${item.provider} · ${item.label || item.maskedKey || ""}`.trim();

      const right = document.createElement("div");
      right.className = "recent-right";

      const badge = document.createElement("span");
      if (item.status === "exists" || item.status === "unchanged") {
        badge.className = "status-tag";
        badge.textContent = item.status === "exists" ? t("recent.exists") : t("recent.unchanged");
      } else if (item.verified === false) {
        badge.className = "status-tag warn";
        badge.textContent = t("recent.verifyFailed");
      } else if (item.verified === true) {
        badge.className = "status-tag ok";
        badge.textContent = t("recent.ok");
      } else {
        badge.className = "status-tag ok";
        badge.textContent = t("recent.saved");
      }

      const ts = formatTime(item.syncedAt);
      if (ts) {
        const timeEl = document.createElement("span");
        timeEl.className = "meta-text mono";
        timeEl.textContent = ts;
        right.appendChild(timeEl);
      }

      left.appendChild(label);
      right.appendChild(badge);
      li.appendChild(left);
      li.appendChild(right);
      recentListEl.appendChild(li);
    }
  }

  renderActiveTabCard();
  if (lastCandidates.length > 0 && !candidatesBox.classList.contains("hidden")) {
    renderCandidates(lastCandidates);
  }
}

function renderCandidates(list) {
  lastCandidates = Array.isArray(list) ? list : [];
  candidatesBox.innerHTML = "";
  if (lastCandidates.length === 0) {
    candidatesBox.classList.add("hidden");
    return;
  }
  candidatesBox.classList.remove("hidden");

  for (const cand of lastCandidates.slice(0, 5)) {
    const row = document.createElement("div");
    row.className = "candidate-row";

    const info = document.createElement("div");
    info.className = "candidate-info";

    const top = document.createElement("div");
    top.className = "row-inline";
    const prov = document.createElement("span");
    prov.className = "label-strong";
    prov.textContent = cand.providerLabel || cand.provider;
    top.appendChild(prov);

    if (cand.accountId) {
      const acc = document.createElement("span");
      acc.className = "status-tag";
      acc.textContent = `${cand.accountId.slice(0, 8)}...`;
      top.appendChild(acc);
    }

    const mask = document.createElement("span");
    mask.className = "mono meta-text";
    mask.textContent = cand.masked;

    info.appendChild(top);
    info.appendChild(mask);

    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn btn-accent-solid";
    btn.textContent = t("tab.saveAndVerify");
    btn.addEventListener("click", async () => {
      btn.disabled = true;
      btn.textContent = t("tab.sending");
      await submitCandidate(cand);
      btn.disabled = false;
      btn.textContent = t("tab.saveAndVerify");
    });

    row.appendChild(info);
    row.appendChild(btn);
    candidatesBox.appendChild(row);
  }
}

function showCloudflareAccountPrompt(candidate, accounts, message) {
  pendingCfCandidate = candidate;
  cfAccountBox.classList.remove("hidden");
  cfAccountInput.value = candidate.accountId || "";

  if (Array.isArray(accounts) && accounts.length > 0) {
    cfAccountSelect.innerHTML = "";
    for (const acc of accounts) {
      const opt = document.createElement("option");
      opt.value = acc.id;
      opt.textContent = `${acc.name || acc.id} (${acc.id.slice(0, 8)}...)`;
      cfAccountSelect.appendChild(opt);
    }
    cfAccountSelect.classList.remove("hidden");
    cfAccountInput.value = accounts[0].id;
  } else {
    cfAccountSelect.classList.add("hidden");
  }
  showAlert(message || t("tab.cfPrompt"), "warn");
}

function hideCloudflareAccountPrompt() {
  pendingCfCandidate = null;
  cfAccountBox.classList.add("hidden");
}

async function detectEmailOnActiveTab() {
  if (!activeTabInfo.tabId) return "";
  try {
    const results = await chrome.scripting.executeScript({
      target: { tabId: activeTabInfo.tabId },
      func: () => {
        const hints = [];
        try {
          const nodes = document.querySelectorAll('[aria-label*="@"], [data-email*="@"], [title*="@"]');
          const cap = Math.min(nodes.length || 0, 30);
          for (let i = 0; i < cap; i++) {
            const el = nodes[i];
            for (const attr of ["data-email", "aria-label", "title"]) {
              const v = el.getAttribute(attr);
              if (typeof v === "string" && v.includes("@") && v.length <= 256) hints.push(v);
            }
          }
          if (document.body && typeof document.body.innerText === "string") {
            hints.push(document.body.innerText.slice(0, 16384));
          }
        } catch {}
        return hints.join("\n");
      },
    });
    const text = results && results[0] && typeof results[0].result === "string" ? results[0].result : "";
    return patterns.extractPreferredEmail ? patterns.extractPreferredEmail(text) : "";
  } catch {
    return "";
  }
}

async function submitCandidate(cand) {
  showAlert("");
  let resolvedName = cand.name ? String(cand.name).trim() : "";
  if (!resolvedName && activeTabInfo.portal && activeTabInfo.portal.provider === cand.provider) {
    resolvedName = await detectEmailOnActiveTab();
  }
  const res = await sendBg({
    type: "SYNC_CREDENTIAL",
    provider: cand.provider || "auto",
    kind: cand.kind || (cand.provider === "claude" ? "cookie" : "api_key"),
    value: cand.value,
    name: resolvedName,
    accountId: cand.accountId || "",
    autoEnable: true,
    verify: true,
  });

  if (res && res.status === "needs_account") {
    showCloudflareAccountPrompt(cand, res.accounts || [], res.message);
    return;
  }

  hideCloudflareAccountPrompt();

  if (!res || !res.ok) {
    showAlert((res && res.message) || t("msg.saveFailed"), "bad");
    await refreshState(false);
    return;
  }

  lastCandidates = [];
  candidatesBox.classList.add("hidden");
  quickKeyInput.value = "";

  const destNote = res.provider === "cmdcode" ? t("msg.cmdcodeNote") : "";

  if (res.status === "exists") {
    showAlert(t("msg.keyExists", [res.provider, res.masked_key || "", destNote]), "ok");
  } else if (res.verified === false) {
    showAlert(
      t("msg.keyVerifyFailed", [
        res.provider,
        res.verify_error || t("msg.defaultVerifyErr"),
        destNote,
      ]),
      "warn",
    );
  } else {
    const latency = res.verify_latency_ms ? ` (${res.verify_latency_ms}ms)` : "";
    const enabledNote = res.provider_enabled ? t("msg.keyEnabled") : "";
    const verNote = res.verified === true ? `${t("msg.keyVerified")}${latency}` : "";
    showAlert(
      t("msg.keySaved", [res.provider, res.masked_key || res.label || "", verNote, enabledNote, destNote]),
      "ok",
    );
  }

  await refreshState(false);
}

// Executed inside the active tab ONLY when the user explicitly clicks scan.
function extractTextsFromPage() {
  const chunks = [];
  const push = (val) => {
    if (typeof val !== "string") return;
    const trimmed = val.trim();
    if (trimmed.length >= 16 && trimmed.length <= 8192) chunks.push(trimmed);
  };

  try {
    const sel = window.getSelection ? String(window.getSelection() || "") : "";
    push(sel);
  } catch {}

  const visited = new Set();
  const walkRoot = (root, depth) => {
    if (!root || depth > 5 || visited.has(root)) return;
    visited.add(root);

    const fields = root.querySelectorAll
      ? root.querySelectorAll("input, textarea, code, pre, [role='dialog'], dialog")
      : [];
    const maxFields = Math.min(fields.length, 200);
    for (let i = 0; i < maxFields; i++) {
      const el = fields[i];
      if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
        push(el.value);
      } else {
        push(el.textContent || "");
      }
    }

    const allEls = root.querySelectorAll ? root.querySelectorAll("*") : [];
    const maxScan = Math.min(allEls.length, 600);
    for (let i = 0; i < maxScan; i++) {
      const el = allEls[i];
      if (el.shadowRoot) {
        walkRoot(el.shadowRoot, depth + 1);
      }
    }
  };

  walkRoot(document, 0);
  if (document.body && typeof document.body.innerText === "string") {
    const bodyText = document.body.innerText.slice(0, 65536);
    const chunkSize = 4096;
    const stride = 3840;
    for (let offset = 0; offset < bodyText.length; offset += stride) {
      push(bodyText.slice(offset, offset + chunkSize));
    }
  }
  return chunks;
}

async function scanActiveTab() {
  showAlert("");
  if (!activeTabInfo.tabId) {
    showAlert(t("msg.tabUnknown"), "bad");
    return;
  }
  scanTabBtn.disabled = true;
  try {
    const results = await chrome.scripting.executeScript({
      target: { tabId: activeTabInfo.tabId, allFrames: true },
      func: extractTextsFromPage,
    });
    const combined = [];
    for (const frame of results || []) {
      if (Array.isArray(frame.result)) {
        combined.push(...frame.result);
      }
    }
    const joinedText = combined.join("\n");
    const detectedEmail = patterns.extractPreferredEmail ? patterns.extractPreferredEmail(joinedText) : "";
    const found = patterns.extractAllKeysFromText(joinedText, {
      pageUrl: activeTabInfo.url,
      contextProvider: activeTabInfo.portal ? activeTabInfo.portal.provider : "",
      accountId: activeTabInfo.portal ? activeTabInfo.portal.accountId : "",
    }).map((item) => (detectedEmail && !item.name ? { ...item, name: detectedEmail } : item));
    if (found.length === 0) {
      renderCandidates([]);
      showAlert(t("msg.tabNoKeys"), "warn");
      return;
    }
    renderCandidates(found);
    showAlert(t("msg.tabFoundKeys", [found.length]), "ok");
  } catch {
    showAlert(t("msg.tabReadError"), "warn");
  } finally {
    scanTabBtn.disabled = false;
  }
}

async function readClipboardAndExtract() {
  showAlert("");
  clipboardBtn.disabled = true;
  try {
    const text = await navigator.clipboard.readText();
    if (!text || !text.trim()) {
      showAlert(t("msg.clipEmpty"), "warn");
      return;
    }
    const found = patterns.extractAllKeysFromText(text, {
      pageUrl: activeTabInfo.url,
      contextProvider: activeTabInfo.portal ? activeTabInfo.portal.provider : "",
      accountId: activeTabInfo.portal ? activeTabInfo.portal.accountId : "",
    });
    if (found.length === 0) {
      const trimmed = text.trim();
      if (
        activeTabInfo.portal &&
        activeTabInfo.portal.kind === "api_key" &&
        trimmed.length >= 20 &&
        !/\s/.test(trimmed)
      ) {
        renderCandidates([
          {
            provider: activeTabInfo.portal.provider,
            providerLabel: activeTabInfo.portal.label,
            kind: "api_key",
            value: trimmed,
            masked: patterns.maskKey(trimmed),
            accountId: activeTabInfo.portal.accountId || "",
          },
        ]);
        showAlert(t("msg.clipToken", [activeTabInfo.portal.label]), "ok");
        return;
      }
      renderCandidates([]);
      showAlert(t("msg.clipInvalid"), "warn");
      return;
    }
    renderCandidates(found);
    if (found.length === 1) {
      showAlert(t("msg.clipFoundOne", [found[0].providerLabel, found[0].masked]), "ok");
    } else {
      showAlert(t("msg.clipFoundMany", [found.length]), "ok");
    }
  } catch {
    showAlert(t("msg.clipDenied"), "warn");
    quickKeyInput.focus();
  } finally {
    clipboardBtn.disabled = false;
  }
}

async function loadActiveTab() {
  try {
    const tabs = await chrome.tabs.query({ active: true, currentWindow: true });
    const tab = tabs && tabs[0];
    const url = tab && typeof tab.url === "string" ? tab.url : "";
    activeTabInfo = {
      tabId: tab && typeof tab.id === "number" ? tab.id : null,
      url,
      portal: patterns.identifyPortalFromUrl(url),
    };
  } catch {
    activeTabInfo = { tabId: null, url: "", portal: null };
  }
}

async function refreshState(verifyHealth) {
  const state = await sendBg({ type: verifyHealth ? "CHECK_HEALTH" : "GET_STATE" });
  renderState(state);
}

pairForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  showAlert("");
  pairBtn.disabled = true;
  try {
    const res = await sendBg({
      type: "PAIR",
      bridgeUrl: bridgeUrlInput.value,
      code: pairCodeInput.value,
    });
    if (!res || !res.ok) {
      showAlert((res && res.message) || t("pair.failed"), "bad");
      return;
    }
    pairCodeInput.value = "";
    const msg = res.claudeSynced
      ? res.claudeLabel
        ? t("pair.connectedClaude", [res.claudeLabel])
        : t("pair.connectedClaudeNoLabel")
      : t("pair.connected");
    showAlert(msg, "ok");
    await refreshState(true);
  } finally {
    pairBtn.disabled = false;
  }
});

const openWebUI = (hashPath, preferInput) => {
  const candidate = preferInput
    ? bridgeUrlInput.value || (currentState && currentState.bridgeUrl)
    : (currentState && currentState.bridgeUrl) || bridgeUrlInput.value;
  const base = patterns.normalizeLoopbackBridgeUrl(candidate) || "http://127.0.0.1:8081";
  const url = hashPath ? `${base}/${hashPath}` : base;
  chrome.tabs.create({ url });
};

openWebuiBtn.addEventListener("click", () => openWebUI("#free/keys", true));
openWebuiConnectedBtn.addEventListener("click", () => openWebUI("#free/keys", false));
openRouterOAuthBtn.addEventListener("click", () =>
  openWebUI("#free/keys?provider=openrouter&oauth=1", false),
);
if (codeBuddyOAuthBtn) {
  codeBuddyOAuthBtn.addEventListener("click", () =>
    openWebUI("#free/keys?provider=codebuddy&oauth=1", false),
  );
}

if (viewTabSessions) viewTabSessions.addEventListener("click", () => setActiveViewTab("sessions"));
if (viewTabPortals) viewTabPortals.addEventListener("click", () => setActiveViewTab("portals"));
if (viewTabRecent) viewTabRecent.addEventListener("click", () => setActiveViewTab("recent"));

scanTabBtn.addEventListener("click", () => void scanActiveTab());
clipboardBtn.addEventListener("click", () => void readClipboardAndExtract());

const handleClaudeSyncClick = async (btn) => {
  showAlert("");
  btn.disabled = true;
  try {
    const res = await sendBg({ type: "SYNC_CLAUDE_NOW" });
    if (res && res.ok) {
      showAlert(
        res.label ? t("msg.syncSuccessClaudeLabel", [res.label]) : t("msg.syncSuccessClaude"),
        "ok",
      );
    } else {
      showAlert((res && res.message) || t("msg.syncMissClaude"), "warn");
    }
    await refreshState(false);
  } finally {
    btn.disabled = false;
  }
};

syncClaudeBtn.addEventListener("click", () => void handleClaudeSyncClick(syncClaudeBtn));
syncClaudeMiniBtn.addEventListener("click", () => void handleClaudeSyncClick(syncClaudeMiniBtn));

const saveGeminiPrefs = async () => {
  await sendBg({
    type: "SET_GEMINI_PREFS",
    authuser: geminiAuthuserSelect ? Number(geminiAuthuserSelect.value) : 0,
    label: geminiLabelInput ? geminiLabelInput.value.trim() : "",
  });
};

const handleGeminiSyncClick = async (btn) => {
  showAlert("");
  btn.disabled = true;
  try {
    await saveGeminiPrefs();
    const res = await sendBg({
      type: "SYNC_GEMINI_NOW",
      authuser: geminiAuthuserSelect ? Number(geminiAuthuserSelect.value) : 0,
      label: geminiLabelInput ? geminiLabelInput.value.trim() : "",
    });
    if (res && res.ok) {
      const base = res.label ? t("msg.syncSuccessGeminiLabel", [res.label]) : t("msg.syncSuccessGemini");
      if (res.warning) {
        showAlert(`${base} ${res.warning}`, "warn");
      } else {
        showAlert(base, "ok");
      }
    } else {
      showAlert((res && res.message) || t("msg.syncMissGemini"), "warn");
    }
    await refreshState(false);
  } finally {
    btn.disabled = false;
  }
};

if (syncGeminiBtn) {
  syncGeminiBtn.addEventListener("click", () => void handleGeminiSyncClick(syncGeminiBtn));
}
if (syncGeminiMiniBtn) {
  syncGeminiMiniBtn.addEventListener("click", () => void handleGeminiSyncClick(syncGeminiMiniBtn));
}
if (geminiAuthuserSelect) {
  geminiAuthuserSelect.addEventListener("change", () => void saveGeminiPrefs());
}
if (geminiLabelInput) {
  geminiLabelInput.addEventListener("blur", () => void saveGeminiPrefs());
}

const handleChatGPTSyncClick = async (btn) => {
  showAlert("");
  btn.disabled = true;
  try {
    const tabId =
      activeTabInfo.portal && activeTabInfo.portal.provider === "chatgpt"
        ? activeTabInfo.tabId
        : null;
    const res = await sendBg({ type: "SYNC_CHATGPT_NOW", tabId });
    if (res && res.ok) {
      if (res.verified === false) {
        showAlert(
          t("msg.syncVerifyFailChatGPT", [res.label || "ChatGPT", res.verify_error || t("msg.defaultVerifyErr")]),
          "warn",
        );
      } else {
        showAlert(
          res.label ? t("msg.syncSuccessChatGPTLabel", [res.label]) : t("msg.syncSuccessChatGPT"),
          "ok",
        );
      }
    } else {
      showAlert((res && res.message) || t("msg.syncMissChatGPT"), "warn");
    }
    await refreshState(false);
  } finally {
    btn.disabled = false;
  }
};

if (syncChatGPTBtn) {
  syncChatGPTBtn.addEventListener("click", () => void handleChatGPTSyncClick(syncChatGPTBtn));
}
if (syncChatGPTMiniBtn) {
  syncChatGPTMiniBtn.addEventListener("click", () => void handleChatGPTSyncClick(syncChatGPTMiniBtn));
}

const handleCodeBuddySyncClick = async (btn) => {
  showAlert("");
  btn.disabled = true;
  try {
    const tabId =
      activeTabInfo.portal && activeTabInfo.portal.provider === "codebuddy"
        ? activeTabInfo.tabId
        : null;
    const res = await sendBg({ type: "SYNC_CODEBUDDY_NOW", tabId });
    if (res && res.ok) {
      if (res.verified === false) {
        showAlert(
          t("msg.syncVerifyFailCodeBuddy", [res.label || "CodeBuddy", res.verify_error || t("msg.defaultVerifyErr")]),
          "warn",
        );
      } else {
        showAlert(
          res.label ? t("msg.syncSuccessCodeBuddyLabel", [res.label]) : t("msg.syncSuccessCodeBuddy"),
          "ok",
        );
      }
    } else {
      showAlert((res && res.message) || t("msg.syncMissCodeBuddy"), "warn");
    }
    await refreshState(false);
  } finally {
    btn.disabled = false;
  }
};

if (syncCodeBuddyBtn) {
  syncCodeBuddyBtn.addEventListener("click", () => void handleCodeBuddySyncClick(syncCodeBuddyBtn));
}
if (syncCodeBuddyMiniBtn) {
  syncCodeBuddyMiniBtn.addEventListener("click", () => void handleCodeBuddySyncClick(syncCodeBuddyMiniBtn));
}

quickSendForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const raw = quickKeyInput.value.trim();
  if (!raw) return;
  quickSendBtn.disabled = true;
  try {
    const detected = patterns.detectKeyFromText(
      raw,
      activeTabInfo.url,
      activeTabInfo.portal ? activeTabInfo.portal.provider : "",
    );
    const provider =
      (detected && detected.provider) ||
      (activeTabInfo.portal ? activeTabInfo.portal.provider : "auto");
    const kind =
      (detected && detected.kind) ||
      (provider === "claude"
        ? "cookie"
        : provider === "chatgpt" || provider === "codebuddy"
          ? raw.startsWith("ck_")
            ? "api_key"
            : "oauth"
          : "api_key");
    const accountId =
      (detected && detected.accountId) ||
      (activeTabInfo.portal && activeTabInfo.portal.accountId) ||
      "";
    const value = detected ? detected.value : raw;
    await submitCandidate({
      provider,
      providerLabel: patterns.PROVIDER_LABELS[provider] || provider,
      kind,
      value,
      masked: (detected && detected.masked) || patterns.maskKey(value),
      accountId,
    });
  } finally {
    quickSendBtn.disabled = false;
  }
});

cfAccountSelect.addEventListener("change", () => {
  cfAccountInput.value = cfAccountSelect.value;
});

cfAccountConfirm.addEventListener("click", async () => {
  if (!pendingCfCandidate) return;
  const acc = cfAccountInput.value.trim();
  if (!acc) {
    showAlert(t("tab.cfRequired"), "warn");
    return;
  }
  cfAccountConfirm.disabled = true;
  try {
    await submitCandidate({ ...pendingCfCandidate, accountId: acc });
  } finally {
    cfAccountConfirm.disabled = false;
  }
});

checkHealthBtn.addEventListener("click", async () => {
  showAlert("");
  await refreshState(true);
  if (currentState && currentState.connectionState === "connected") {
    showAlert(t("msg.healthOk"), "ok");
  }
});

disconnectBtn.addEventListener("click", async () => {
  showAlert("");
  disconnectBtn.disabled = true;
  try {
    const res = await sendBg({ type: "DISCONNECT" });
    if (!res || !res.ok) {
      showAlert((res && res.message) || t("msg.disconnectFailed"), "bad");
      await refreshState(false);
      return;
    }
    hideCloudflareAccountPrompt();
    renderCandidates([]);
    if (res.serverRevoked === false) {
      showAlert(res.message || t("msg.disconnectLocalOnly"), "warn");
    } else {
      showAlert(t("msg.disconnectOk"), "ok");
    }
    await refreshState(false);
  } finally {
    disconnectBtn.disabled = false;
  }
});

if (langBtn) {
  langBtn.addEventListener("click", async () => {
    const next = currentLang === "vi" ? "en" : "vi";
    currentLang = next;
    applyStaticI18n();
    showAlert("");
    if (currentState) {
      renderState({ ...currentState, lang: next });
    }
    await sendBg({ type: "SET_LANG", lang: next });
  });
}

themeBtn.addEventListener("click", async () => {
  const prefersDark =
    window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  const currentlyDark =
    currentTheme === "dark" || (currentTheme === "system" && prefersDark);
  const next = currentlyDark ? "light" : "dark";
  applyTheme(next);
  await sendBg({ type: "SET_THEME", theme: next });
});

(async () => {
  applyStaticI18n();
  setActiveViewTab("sessions");
  await loadActiveTab();
  await refreshState(false);
  if (currentState && currentState.paired) {
    await refreshState(true);
  }
})();
