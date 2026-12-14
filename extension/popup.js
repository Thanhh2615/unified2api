"use strict";

const patterns = globalThis.U2AKeyPatterns;

// Must match PROTOCOL_VERSION in background.js. Chrome keeps the old service worker
// registered while popup.html/popup.js are re-read from disk, so the popup verifies the
// handshake on load and reports an explicit reload instruction instead of failing silently.
const EXPECTED_PROTOCOL_VERSION = 3;
const STALE_WORKER_MESSAGE =
  "Nền tiện ích đang chạy bản cũ. Mở edge://extensions hoặc chrome://extensions, bấm \"Tải lại\" cho Unified2API Bridge, rồi mở lại popup.";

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
const tabEyebrow = document.getElementById("tab-eyebrow");
const tabTitle = document.getElementById("tab-title");
const tabProviderBadge = document.getElementById("tab-provider-badge");
const tabHint = document.getElementById("tab-hint");
const scanTabBtn = document.getElementById("scan-tab-btn");
const clipboardBtn = document.getElementById("clipboard-btn");
const syncClaudeBtn = document.getElementById("sync-claude-btn");
const syncGeminiBtn = document.getElementById("sync-gemini-btn");
const openRouterOAuthBtn = document.getElementById("openrouter-oauth-btn");
const candidatesBox = document.getElementById("candidates-box");

const cfAccountBox = document.getElementById("cf-account-box");
const cfAccountSelect = document.getElementById("cf-account-select");
const cfAccountInput = document.getElementById("cf-account-input");
const cfAccountConfirm = document.getElementById("cf-account-confirm");

const quickSendForm = document.getElementById("quick-send-form");
const quickKeyInput = document.getElementById("quick-key-input");
const quickSendBtn = document.getElementById("quick-send-btn");

const claudeStatusBadge = document.getElementById("claude-status-badge");
const claudeMeta = document.getElementById("claude-meta");
const syncClaudeMiniBtn = document.getElementById("sync-claude-mini-btn");
const geminiStatusBadge = document.getElementById("gemini-status-badge");
const geminiOsidBadge = document.getElementById("gemini-osid-badge");
const gemini1psidtsBadge = document.getElementById("gemini-1psidts-badge");
const geminiMeta = document.getElementById("gemini-meta");
const geminiAuthuserSelect = document.getElementById("gemini-authuser-select");
const geminiLabelInput = document.getElementById("gemini-label-input");
const geminiOsidWarning = document.getElementById("gemini-osid-warning");
const syncGeminiMiniBtn = document.getElementById("sync-gemini-mini-btn");
const openWebuiConnectedBtn = document.getElementById("open-webui-connected-btn");
const recentListEl = document.getElementById("recent-list");
const connectedUrlEl = document.getElementById("connected-url");
const checkHealthBtn = document.getElementById("check-health-btn");
const disconnectBtn = document.getElementById("disconnect-btn");

let currentState = null;
let activeTabInfo = { tabId: null, url: "", portal: null };
let pendingCfCandidate = null;
let currentTheme = "system";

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
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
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
      return { ...res, code: "unknown_message_type", message: STALE_WORKER_MESSAGE };
    }
    return res;
  } catch {
    return { ok: false, message: "Không liên lạc được với nền tiện ích. Hãy tải lại tiện ích." };
  }
}

function renderActiveTabCard() {
  const portal = activeTabInfo.portal;
  openRouterOAuthBtn.classList.add("hidden");

  if (!portal) {
    tabEyebrow.textContent = "Nhập nhanh từ mọi trang";
    tabTitle.textContent = "Dán key từ Clipboard hoặc nhập bên dưới";
    tabProviderBadge.classList.add("hidden");
    tabHint.textContent =
      "Mở một cổng hỗ trợ (Gemini, Claude.ai, OpenRouter, Cloudflare, NVIDIA NIM, CmdCode) để bật nút đồng bộ hoặc quét tab.";
    scanTabBtn.classList.add("hidden");
    syncClaudeBtn.classList.add("hidden");
    syncGeminiBtn.classList.add("hidden");
    clipboardBtn.classList.remove("hidden");
    clipboardBtn.className = "btn btn-primary grow";
    return;
  }

  tabEyebrow.textContent = "Đang mở cổng hỗ trợ";
  tabTitle.textContent = portal.label;
  tabProviderBadge.textContent =
    portal.provider === "cloudflare" && portal.accountId
      ? `Account ${portal.accountId.slice(0, 8)}…`
      : portal.provider;
  tabProviderBadge.className = "pill accent";
  tabProviderBadge.classList.remove("hidden");
  tabHint.textContent = portal.hint;

  if (portal.provider === "claude") {
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.add("hidden");
    syncGeminiBtn.classList.add("hidden");
    syncClaudeBtn.classList.remove("hidden");
    return;
  }

  if (portal.provider === "gemini") {
    scanTabBtn.classList.add("hidden");
    clipboardBtn.classList.add("hidden");
    syncClaudeBtn.classList.add("hidden");
    syncGeminiBtn.classList.remove("hidden");
    const detectedSlot = patterns.extractGeminiAuthuserFromUrl(activeTabInfo.url);
    if (detectedSlot !== null && geminiAuthuserSelect) {
      geminiAuthuserSelect.value = String(detectedSlot);
    }
    return;
  }

  syncClaudeBtn.classList.add("hidden");
  syncGeminiBtn.classList.add("hidden");
  scanTabBtn.classList.remove("hidden");
  clipboardBtn.classList.remove("hidden");
  clipboardBtn.className = "btn btn-secondary grow";
  if (portal.supportsOAuth) {
    openRouterOAuthBtn.classList.remove("hidden");
  }
}

function renderState(state) {
  currentState = state;
  if (!state || state.protocolVersion !== EXPECTED_PROTOCOL_VERSION) {
    showAlert(STALE_WORKER_MESSAGE, "warn");
  }
  const paired = Boolean(state && state.paired);
  const conn = (state && state.connectionState) || (paired ? "connected" : "unpaired");

  statusPill.setAttribute("data-state", conn);
  if (conn === "connected") {
    statusText.textContent = state.serverVersion ? `Đã kết nối · ${state.serverVersion}` : "Đã kết nối";
  } else if (conn === "offline") {
    statusText.textContent = "Ngoại tuyến";
  } else if (conn === "revoked") {
    statusText.textContent = "Đã thu hồi";
  } else {
    statusText.textContent = "Chưa kết nối";
  }

  pairView.classList.toggle("hidden", paired);
  connectedView.classList.toggle("hidden", !paired);

  if (state && state.bridgeUrl) {
    bridgeUrlInput.value = state.bridgeUrl;
    connectedUrlEl.textContent = state.bridgeUrl;
  }
  if (state && state.theme) {
    applyTheme(state.theme);
  }

  if (state && state.claudeStatus === "synced") {
    claudeStatusBadge.textContent = "Đã đồng bộ";
    claudeStatusBadge.className = "pill ok";
    const timePart = state.lastClaudeSyncAt ? ` · ${formatTime(state.lastClaudeSyncAt)}` : "";
    claudeMeta.textContent = `${state.claudeLabel || "Tài khoản Claude"}${timePart}`;
  } else if (state && state.claudeStatus === "needs_login") {
    claudeStatusBadge.textContent = "Cần đăng nhập";
    claudeStatusBadge.className = "pill warn";
    claudeMeta.textContent = "Mở claude.ai và đăng nhập để tự đồng bộ";
  } else {
    claudeStatusBadge.textContent = "Tự động";
    claudeStatusBadge.className = "pill";
    claudeMeta.textContent = "Tự theo dõi cookie khi đăng nhập claude.ai";
  }

  if (geminiStatusBadge) {
    if (state && state.geminiStatus === "synced") {
      geminiStatusBadge.textContent = "Đã đồng bộ";
      geminiStatusBadge.className = "pill ok";
      const timePart = state.lastGeminiSyncAt ? ` · ${formatTime(state.lastGeminiSyncAt)}` : "";
      geminiMeta.textContent = `${state.geminiLabel || `gemini-u${state.geminiAuthuser ?? 0}`} (/u/${state.geminiAuthuser ?? 0}/)${timePart}`;
    } else if (state && state.geminiStatus === "missing_osid") {
      geminiStatusBadge.textContent = "Thiếu OSID";
      geminiStatusBadge.className = "pill warn";
      const timePart = state.lastGeminiSyncAt ? ` · ${formatTime(state.lastGeminiSyncAt)}` : "";
      geminiMeta.textContent = `${state.geminiLabel || `gemini-u${state.geminiAuthuser ?? 0}`} (/u/${state.geminiAuthuser ?? 0}/)${timePart}`;
    } else if (state && state.geminiStatus === "needs_login") {
      geminiStatusBadge.textContent = "Cần đăng nhập";
      geminiStatusBadge.className = "pill warn";
      geminiMeta.textContent = "Mở gemini.google.com và đăng nhập để tự đồng bộ";
    } else if (state && state.geminiStatus === "failed") {
      geminiStatusBadge.textContent = "Lỗi";
      geminiStatusBadge.className = "pill bad";
      geminiMeta.textContent = "Đồng bộ cookie Gemini thất bại";
    } else {
      geminiStatusBadge.textContent = "Tự động";
      geminiStatusBadge.className = "pill";
      geminiMeta.textContent = "Tự theo dõi cookie gemini.google.com";
    }

    if (geminiOsidBadge) {
      geminiOsidBadge.className = state && state.geminiHasOSID ? "pill ok" : "pill warn";
      geminiOsidBadge.textContent = state && state.geminiHasOSID ? "OSID OK" : "Thiếu OSID";
    }
    if (gemini1psidtsBadge) {
      gemini1psidtsBadge.className = state && state.geminiHas1PSIDTS ? "pill ok" : "pill";
      gemini1psidtsBadge.textContent = state && state.geminiHas1PSIDTS ? "1PSIDTS OK" : "Thiếu 1PSIDTS";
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

  if (state && state.lastError && !alertBox.textContent) {
    showAlert(state.lastError, conn === "offline" ? "warn" : "bad");
  }

  recentListEl.innerHTML = "";
  const items = Array.isArray(state && state.recentSyncs) ? state.recentSyncs : [];
  if (items.length === 0) {
    const empty = document.createElement("li");
    empty.className = "recent-empty";
    empty.textContent = "Chưa có key hoặc phiên nào được đồng bộ.";
    recentListEl.appendChild(empty);
  } else {
    for (const item of items.slice(0, 5)) {
      const li = document.createElement("li");
      li.className = "recent-item";

      const left = document.createElement("div");
      left.className = "recent-left";

      const label = document.createElement("span");
      label.className = "truncate";
      label.textContent = `${item.provider} · ${item.label || item.maskedKey || ""}`.trim();

      const badge = document.createElement("span");
      if (item.status === "exists") {
        badge.className = "pill";
        badge.textContent = "Đã có";
      } else if (item.verified === false) {
        badge.className = "pill warn";
        badge.textContent = "Lỗi xác thực";
      } else if (item.verified === true) {
        badge.className = "pill ok";
        badge.textContent = "OK";
      } else {
        badge.className = "pill ok";
        badge.textContent = "Đã lưu";
      }

      left.appendChild(label);
      li.appendChild(left);
      li.appendChild(badge);
      recentListEl.appendChild(li);
    }
  }

  renderActiveTabCard();
}

function renderCandidates(list) {
  candidatesBox.innerHTML = "";
  if (!list || list.length === 0) {
    candidatesBox.classList.add("hidden");
    return;
  }
  candidatesBox.classList.remove("hidden");

  for (const cand of list.slice(0, 5)) {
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
      acc.className = "pill";
      acc.textContent = cand.accountId.slice(0, 8) + "…";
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
    btn.textContent = "Lưu & kiểm tra";
    btn.addEventListener("click", async () => {
      btn.disabled = true;
      btn.textContent = "Đang gửi…";
      await submitCandidate(cand);
      btn.disabled = false;
      btn.textContent = "Lưu & kiểm tra";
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
      opt.textContent = `${acc.name || acc.id} (${acc.id.slice(0, 8)}…)`;
      cfAccountSelect.appendChild(opt);
    }
    cfAccountSelect.classList.remove("hidden");
    cfAccountInput.value = accounts[0].id;
  } else {
    cfAccountSelect.classList.add("hidden");
  }
  showAlert(message || "Nhập Cloudflare Account ID để hoàn tất lưu token.", "warn");
}

function hideCloudflareAccountPrompt() {
  pendingCfCandidate = null;
  cfAccountBox.classList.add("hidden");
}

async function submitCandidate(cand) {
  showAlert("");
  const res = await sendBg({
    type: "SYNC_CREDENTIAL",
    provider: cand.provider || "auto",
    kind: cand.kind || (cand.provider === "claude" ? "cookie" : "api_key"),
    value: cand.value,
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
    showAlert((res && res.message) || "Không lưu được khóa.", "bad");
    await refreshState(false);
    return;
  }

  candidatesBox.classList.add("hidden");
  quickKeyInput.value = "";

  const destNote =
    res.provider === "cmdcode" ? " (xem tại mục Command Code → Tài khoản)" : "";

  if (res.status === "exists") {
    showAlert(`Khóa ${res.provider} (${res.masked_key || ""}) đã có sẵn trong Unified2API.${destNote}`, "ok");
  } else if (res.verified === false) {
    showAlert(
      `Đã lưu khóa ${res.provider}, nhưng xác thực upstream thất bại: ${res.verify_error || "kiểm tra lại quyền key"}. Nhà cung cấp chưa được tự bật.${destNote}`,
      "warn",
    );
  } else {
    const latency = res.verify_latency_ms ? ` (${res.verify_latency_ms}ms)` : "";
    const enabledNote = res.provider_enabled ? " · Đã bật nhà cung cấp" : "";
    const verNote = res.verified === true ? ` · Xác thực OK${latency}` : "";
    showAlert(`Đã lưu ${res.provider} (${res.masked_key || res.label || ""})${verNote}${enabledNote}.${destNote}`, "ok");
  }

  await refreshState(false);
}

// Executed inside the active tab ONLY when the user explicitly clicks "Quét key trên tab này".
function extractTextsFromPage() {
  const chunks = [];
  const push = (val) => {
    if (typeof val !== "string") return;
    const t = val.trim();
    if (t.length >= 20 && t.length <= 8192) chunks.push(t);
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

    // Traverse open shadow roots (Angular / Web Components / Radix / Cloudflare UI).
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
    const stride = 3840; // 256-char overlap ensures keys crossing chunk boundaries are never split
    for (let offset = 0; offset < bodyText.length; offset += stride) {
      push(bodyText.slice(offset, offset + chunkSize));
    }
  }
  return chunks;
}

async function scanActiveTab() {
  showAlert("");
  if (!activeTabInfo.tabId) {
    showAlert("Không xác định được tab đang mở.", "bad");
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
    const found = patterns.extractAllKeysFromText(combined.join("\n"), {
      pageUrl: activeTabInfo.url,
      contextProvider: activeTabInfo.portal ? activeTabInfo.portal.provider : "",
      accountId: activeTabInfo.portal ? activeTabInfo.portal.accountId : "",
    });
    if (found.length === 0) {
      renderCandidates([]);
      showAlert(
        "Chưa thấy key hiển thị trên trang. Nếu cổng ẩn key sau nút Copy, hãy bấm Copy trên trang rồi bấm 'Dán từ Clipboard' ngay bên cạnh.",
        "warn",
      );
      return;
    }
    renderCandidates(found);
    showAlert(`Tìm thấy ${found.length} khóa trên tab hiện tại. Bấm 'Lưu & kiểm tra' để gửi về Unified2API.`, "ok");
  } catch {
    showAlert("Không thể đọc nội dung tab này. Hãy copy key trên trang rồi bấm 'Dán từ Clipboard'.", "warn");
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
      showAlert("Clipboard đang trống. Hãy bấm Copy key trên trang cổng trước.", "warn");
      return;
    }
    const found = patterns.extractAllKeysFromText(text, {
      pageUrl: activeTabInfo.url,
      contextProvider: activeTabInfo.portal ? activeTabInfo.portal.provider : "",
      accountId: activeTabInfo.portal ? activeTabInfo.portal.accountId : "",
    });
    if (found.length === 0) {
      // If active tab is a known API key portal and clipboard is a single token without spaces,
      // allow submitting directly under the active portal's provider.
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
        showAlert(`Đã đọc token từ Clipboard cho ${activeTabInfo.portal.label}. Bấm 'Lưu & kiểm tra' để gửi.`, "ok");
        return;
      }
      renderCandidates([]);
      showAlert("Không nhận diện được định dạng API key hợp lệ trong Clipboard.", "warn");
      return;
    }
    renderCandidates(found);
    if (found.length === 1) {
      showAlert(`Đã đọc khóa ${found[0].providerLabel} (${found[0].masked}) từ Clipboard. Bấm 'Lưu & kiểm tra' để gửi.`, "ok");
    } else {
      showAlert(`Tìm thấy ${found.length} khóa trong Clipboard. Chọn khóa cần gửi.`, "ok");
    }
  } catch {
    showAlert("Trình duyệt từ chối đọc Clipboard. Hãy dán trực tiếp (Ctrl+V) vào ô bên dưới.", "warn");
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
      showAlert((res && res.message) || "Ghép nối thất bại.", "bad");
      return;
    }
    pairCodeInput.value = "";
    const extra = res.claudeSynced
      ? ` Đã đồng bộ sẵn phiên Claude${res.claudeLabel ? ` (${res.claudeLabel})` : ""}.`
      : "";
    showAlert(`Đã kết nối với Unified2API.${extra}`, "ok");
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

scanTabBtn.addEventListener("click", () => void scanActiveTab());
clipboardBtn.addEventListener("click", () => void readClipboardAndExtract());

const handleClaudeSyncClick = async (btn) => {
  showAlert("");
  btn.disabled = true;
  try {
    const res = await sendBg({ type: "SYNC_CLAUDE_NOW" });
    if (res && res.ok) {
      const label = res.label ? ` (${res.label})` : "";
      showAlert(`Đã đồng bộ phiên Claude${label}.`, "ok");
    } else {
      showAlert((res && res.message) || "Chưa tìm thấy phiên Claude đang đăng nhập.", "warn");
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
      const label = res.label ? ` (${res.label})` : "";
      if (res.warning) {
        showAlert(`Đã đồng bộ Gemini${label}. ${res.warning}`, "warn");
      } else {
        showAlert(`Đã đồng bộ cookie Gemini${label}.`, "ok");
      }
    } else {
      showAlert((res && res.message) || "Chưa tìm thấy phiên gemini.google.com đang đăng nhập.", "warn");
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
      (detected && detected.kind) || (provider === "claude" ? "cookie" : "api_key");
    const accountId =
      (detected && detected.accountId) ||
      (activeTabInfo.portal && activeTabInfo.portal.accountId) ||
      "";
    await submitCandidate({
      provider,
      providerLabel: patterns.PROVIDER_LABELS[provider] || provider,
      kind,
      value: detected ? detected.value : raw,
      masked: patterns.maskKey(detected ? detected.value : raw),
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
    showAlert("Vui lòng nhập Cloudflare Account ID.", "warn");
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
    showAlert("Kết nối tới Unified2API đang hoạt động bình thường.", "ok");
  }
});

disconnectBtn.addEventListener("click", async () => {
  showAlert("");
  disconnectBtn.disabled = true;
  try {
    const res = await sendBg({ type: "DISCONNECT" });
    if (!res || !res.ok) {
      showAlert(
        (res && res.message) || "Máy chủ từ chối thu hồi phiên. Hãy thử lại.",
        "bad",
      );
      await refreshState(false);
      return;
    }
    hideCloudflareAccountPrompt();
    renderCandidates([]);
    if (res.serverRevoked === false) {
      showAlert(
        res.message || "Chỉ mới ngắt cục bộ trên trình duyệt; hãy ngắt thêm trên WebUI.",
        "warn",
      );
    } else {
      showAlert("Đã ngắt kết nối và thu hồi phiên trên Unified2API.", "ok");
    }
    await refreshState(false);
  } finally {
    disconnectBtn.disabled = false;
  }
});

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
  await loadActiveTab();
  await refreshState(false);
  if (currentState && currentState.paired) {
    await refreshState(true);
  }
})();
