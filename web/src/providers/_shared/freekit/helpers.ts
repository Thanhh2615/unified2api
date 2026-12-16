import { useCallback, useState } from "react";
import {
  buildHash,
  FREE_MIRROR_PROVIDER_IDS,
  isFreeMirrorProviderId,
} from "../../../lib/routing";
import { normalizeProxyIntel } from "../../../lib/proxyIntel";
import type {
  FreeKitConfigView,
  FreeKitKeyView,
  FreeKitLogEntry,
  FreeKitModelEntry,
  FreeKitOverviewSnapshot,
  FreeKitProviderMeta,
  FreeMirrorProviderId,
  FreeProviderId,
  FreeTabId,
  ParsedBatchKeyEntry,
  SharedCooldownEntry,
  SharedProxyInput,
  SharedProxyProfile,
  SharedResilienceConfig,
} from "./types";

export const FREE_PROVIDER_IDS: readonly FreeProviderId[] = [
  "openrouter",
  "cloudflare",
  "nvidia-nim",
];

const CLAUDE_PROVIDER_META: FreeKitProviderMeta = {
  id: "claude",
  name: "Claude",
  shortName: "Claude",
  endpoint: "/claude/v1",
  defaultBaseUrl: "https://claude.ai",
  portalUrl: "https://claude.ai/chats",
  getKeyUrl: "https://claude.ai",
  docsUrl: "https://docs.anthropic.com",
  keyPrefix: "sk-ant-",
  rateLimitSummary: "5h / 7d windows",
  requiresAccountId: false,
  supportsOAuthPKCE: false,
  routes: ["/claude/v1/messages", "/claude/v1/chat/completions", "/claude/v1/responses"],
  quotaNoteKey: "freekit.keys.quotaNote.claude",
  portalNoteKey: "freekit.mirror.portalNote.claude",
};

const OPENROUTER_PROVIDER_META: FreeKitProviderMeta = {
  id: "openrouter",
  name: "OpenRouter",
  shortName: "OpenRouter",
  endpoint: "/openrouter/v1",
  defaultBaseUrl: "https://openrouter.ai/api/v1",
  portalUrl: "https://openrouter.ai/settings/keys",
  getKeyUrl: "https://openrouter.ai/settings/keys",
  docsUrl: "https://openrouter.ai/docs/api/reference/limits",
  keyPrefix: "sk-or-v1-",
  rateLimitSummary: "20 RPM · 50/1k RPD :free",
  requiresAccountId: false,
  supportsOAuthPKCE: true,
  routes: [
    "/openrouter/v1/chat/completions",
    "/openrouter/v1/responses",
    "/openrouter/v1/messages",
    "/openrouter/v1/models",
  ],
  quotaNoteKey: "freekit.keys.quotaNote.openrouter",
  portalNoteKey: "freekit.mirror.portalNote.openrouter",
};

const CLOUDFLARE_PROVIDER_META: FreeKitProviderMeta = {
  id: "cloudflare",
  name: "Cloudflare Workers AI",
  shortName: "Cloudflare",
  endpoint: "/cloudflare/v1",
  defaultBaseUrl: "https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1",
  portalUrl: "https://dash.cloudflare.com/profile/api-tokens",
  getKeyUrl: "https://dash.cloudflare.com/profile/api-tokens",
  docsUrl: "https://developers.cloudflare.com/workers-ai/platform/pricing/",
  keyPrefix: "cfat_",
  rateLimitSummary: "10k Neurons / day",
  requiresAccountId: true,
  supportsOAuthPKCE: false,
  routes: [
    "/cloudflare/v1/chat/completions",
    "/cloudflare/v1/responses",
    "/cloudflare/v1/messages",
    "/cloudflare/v1/models",
  ],
  quotaNoteKey: "freekit.keys.quotaNote.cloudflare",
  portalNoteKey: "freekit.mirror.portalNote.cloudflare",
};

const NVIDIA_NIM_PROVIDER_META: FreeKitProviderMeta = {
  id: "nvidia-nim",
  name: "NVIDIA NIM",
  shortName: "NVIDIA NIM",
  endpoint: "/nvidia-nim/v1",
  defaultBaseUrl: "https://integrate.api.nvidia.com/v1",
  portalUrl: "https://build.nvidia.com/settings/api-keys",
  getKeyUrl: "https://build.nvidia.com/settings/api-keys",
  docsUrl: "https://docs.api.nvidia.com/nim/reference/llm-apis",
  keyPrefix: "nvapi-",
  rateLimitSummary: "40 RPM · 6 slots",
  requiresAccountId: false,
  supportsOAuthPKCE: false,
  routes: [
    "/nvidia-nim/v1/chat/completions",
    "/nvidia-nim/v1/responses",
    "/nvidia-nim/v1/messages",
    "/nvidia-nim/v1/models",
  ],
  quotaNoteKey: "freekit.keys.quotaNote.nvidianim",
  portalNoteKey: "freekit.mirror.portalNote.nvidianim",
};

// Gemini joins the shared group as a cookie-session provider: it has accounts,
// models, logs and a chat surface, but no API keys, so key import/sync paths skip it.
const GEMINI_PROVIDER_META: FreeKitProviderMeta = {
  id: "gemini",
  name: "Gemini",
  shortName: "Gemini",
  endpoint: "/gemini/v1",
  defaultBaseUrl: "https://gemini.google.com",
  portalUrl: "https://gemini.google.com/app",
  getKeyUrl: "https://gemini.google.com/app",
  docsUrl: "https://ai.google.dev/gemini-api/docs",
  keyPrefix: "",
  rateLimitSummary: "Web session",
  requiresAccountId: false,
  supportsOAuthPKCE: false,
  routes: ["/gemini/v1/chat/completions", "/gemini/v1/responses", "/gemini/v1/messages"],
  quotaNoteKey: "freekit.keys.quotaNote.gemini",
  portalNoteKey: "freekit.mirror.portalNote.gemini",
};

const CODEBUDDY_PROVIDER_META: FreeKitProviderMeta = {
  id: "codebuddy",
  name: "CodeBuddy",
  shortName: "CodeBuddy",
  endpoint: "/codebuddy/v1",
  defaultBaseUrl: "https://copilot.tencent.com",
  portalUrl: "https://www.codebuddy.ai",
  getKeyUrl: "https://www.codebuddy.ai",
  docsUrl: "https://www.codebuddy.ai/docs",
  keyPrefix: "ck_",
  rateLimitSummary: "INTL / CN Quota",
  requiresAccountId: false,
  supportsOAuthPKCE: false,
  routes: [
    "/codebuddy/v1/chat/completions",
    "/codebuddy/v1/responses",
    "/codebuddy/v1/messages",
    "/codebuddy/v1/models",
  ],
  quotaNoteKey: "freekit.keys.quotaNote.codebuddy",
  portalNoteKey: "freekit.mirror.portalNote.codebuddy",
};

const CHATGPT_PROVIDER_META: FreeKitProviderMeta = {
  id: "chatgpt",
  name: "ChatGPT",
  shortName: "ChatGPT",
  endpoint: "/chatgpt/v1",
  defaultBaseUrl: "https://chatgpt.com/backend-api",
  portalUrl: "https://chatgpt.com",
  getKeyUrl: "https://chatgpt.com",
  docsUrl: "https://platform.openai.com/docs",
  keyPrefix: "eyJ",
  rateLimitSummary: "Free / Plus / Team / Pro",
  requiresAccountId: false,
  supportsOAuthPKCE: false,
  routes: [
    "/chatgpt/v1/chat/completions",
    "/chatgpt/v1/responses",
    "/chatgpt/v1/messages",
    "/chatgpt/v1/models",
  ],
  quotaNoteKey: "freekit.keys.quotaNote.chatgpt",
  portalNoteKey: "freekit.mirror.portalNote.chatgpt",
};

export const FREE_MIRROR_PROVIDERS: readonly FreeKitProviderMeta[] = [
  CLAUDE_PROVIDER_META,
  OPENROUTER_PROVIDER_META,
  CLOUDFLARE_PROVIDER_META,
  NVIDIA_NIM_PROVIDER_META,
  GEMINI_PROVIDER_META,
  CODEBUDDY_PROVIDER_META,
  CHATGPT_PROVIDER_META,
];

export const FREE_MIRROR_PROVIDER_MAP: Record<FreeMirrorProviderId, FreeKitProviderMeta> = {
  claude: CLAUDE_PROVIDER_META,
  openrouter: OPENROUTER_PROVIDER_META,
  cloudflare: CLOUDFLARE_PROVIDER_META,
  "nvidia-nim": NVIDIA_NIM_PROVIDER_META,
  gemini: GEMINI_PROVIDER_META,
  codebuddy: CODEBUDDY_PROVIDER_META,
  chatgpt: CHATGPT_PROVIDER_META,
};

export function getFreeProviderMeta(id: string): FreeKitProviderMeta {
  switch (id) {
    case "claude":
      return CLAUDE_PROVIDER_META;
    case "openrouter":
      return OPENROUTER_PROVIDER_META;
    case "cloudflare":
      return CLOUDFLARE_PROVIDER_META;
    case "nvidia-nim":
      return NVIDIA_NIM_PROVIDER_META;
    case "gemini":
      return GEMINI_PROVIDER_META;
    case "codebuddy":
      return CODEBUDDY_PROVIDER_META;
    case "chatgpt":
      return CHATGPT_PROVIDER_META;
    default:
      return OPENROUTER_PROVIDER_META;
  }
}

export function isManagedPeerProviderId(
  id: string,
): id is "claude" | "gemini" | "codebuddy" | "chatgpt" {
  return id === "claude" || id === "gemini" || id === "codebuddy" || id === "chatgpt";
}

export function isPerAccountProxyProviderId(id: string): boolean {
  return Boolean(id.trim());
}

export function formatPortalHost(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, "");
  } catch {
    return url;
  }
}

export function isFreeProviderId(id: string): id is FreeProviderId {
  return (
    id === "openrouter" ||
    id === "cloudflare" ||
    id === "nvidia-nim"
  );
}

const ACTIVE_PROVIDER_STORAGE_KEY = "unified2api.ui.free.activeProvider";

export function readActiveFreeProvider(fallback: FreeMirrorProviderId = "claude"): FreeMirrorProviderId {
  try {
    const saved = window.localStorage.getItem(ACTIVE_PROVIDER_STORAGE_KEY);
    if (saved && isFreeMirrorProviderId(saved)) {
      return saved as FreeMirrorProviderId;
    }
  } catch {
    // ignore storage errors
  }
  return fallback;
}

export function persistActiveFreeProvider(id: FreeMirrorProviderId): void {
  try {
    window.localStorage.setItem(ACTIVE_PROVIDER_STORAGE_KEY, id);
  } catch {
    // ignore storage errors
  }
}

export function useActiveFreeProvider(initial?: string) {
  const resolveInitial = (): FreeMirrorProviderId => {
    if (initial && isFreeMirrorProviderId(initial)) {
      return initial as FreeMirrorProviderId;
    }
    return readActiveFreeProvider("claude");
  };

  const [provider, setProviderState] = useState<FreeMirrorProviderId>(resolveInitial);

  const setProvider = useCallback((next: FreeMirrorProviderId) => {
    setProviderState(next);
    persistActiveFreeProvider(next);
  }, []);

  return [provider, setProvider] as const;
}

export function detectProviderByKeyPrefix(raw: string): FreeMirrorProviderId | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("sk-ant-")) return "claude";
  if (trimmed.startsWith("sk-or-v1-")) return "openrouter";
  if (trimmed.startsWith("nvapi-")) return "nvidia-nim";
  if (trimmed.startsWith("cfat_") || trimmed.startsWith("cfut_")) return "cloudflare";
  if (trimmed.startsWith("ck_")) return "codebuddy";
  return null;
}

function isLikelyCloudflareAccountId(segment: string): boolean {
  const clean = segment.trim();
  if (/^[a-f0-9]{32}$/i.test(clean)) return true;
  if (/^[a-f0-9]{16,40}$/i.test(clean)) return true;
  return false;
}

export function parseBatchKeyLines(
  raw: string,
  defaultProvider?: FreeMirrorProviderId,
): ParsedBatchKeyEntry[] {
  const cleaned = raw.replace(/^\uFEFF/, "").trim();
  if (!cleaned) return [];

  if (cleaned.startsWith("[")) {
    try {
      const parsed: unknown = JSON.parse(cleaned);
      if (Array.isArray(parsed)) {
        const out: ParsedBatchKeyEntry[] = [];
        for (let i = 0; i < parsed.length; i++) {
          const item = parsed[i];
          if (typeof item === "string") {
            const key = item.trim();
            if (!key) continue;
            const detected = detectProviderByKeyPrefix(key) ?? defaultProvider;
            out.push({
              provider_id: detected,
              name: `${detected ?? "key"}-${out.length + 1}`,
              api_key: key,
            });
            continue;
          }
          if (typeof item === "object" && item !== null && !Array.isArray(item)) {
            const rec = Object.fromEntries(Object.entries(item));
            const apiKey = String(rec["api_key"] ?? rec["session_key"] ?? rec["key"] ?? "").trim();
            if (!apiKey) continue;
            const rawPid = typeof rec["provider_id"] === "string" ? rec["provider_id"].trim() : "";
            const detected =
              (rawPid && isFreeMirrorProviderId(rawPid)
                ? (rawPid as FreeMirrorProviderId)
                : detectProviderByKeyPrefix(apiKey)) ?? defaultProvider;
            const nameVal = String(rec["name"] ?? rec["email"] ?? `${detected ?? "key"}-${out.length + 1}`).trim();
            const accountId = typeof rec["account_id"] === "string" ? rec["account_id"].trim() : undefined;
            const note = typeof rec["note"] === "string" ? rec["note"].trim() : undefined;
            const quotaGroup = typeof rec["quota_group"] === "string" ? rec["quota_group"].trim() : undefined;
            out.push({
              provider_id: detected,
              name: nameVal,
              api_key: apiKey,
              ...(accountId ? { account_id: accountId } : {}),
              ...(note ? { note } : {}),
              ...(quotaGroup ? { quota_group: quotaGroup } : {}),
            });
          }
        }
        return out;
      }
    } catch {
      // fall through to line-by-line parser if JSON was invalid
    }
  }

  const lines = cleaned.split(/\r?\n/);
  const entries: ParsedBatchKeyEntry[] = [];

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#") || line.startsWith("//")) continue;

    if (!line.includes("|")) {
      const tokens = line.split(/\s+/).filter(Boolean);
      for (const tok of tokens) {
        const detected = detectProviderByKeyPrefix(tok) ?? defaultProvider;
        entries.push({
          provider_id: detected,
          name: `${detected ?? "key"}-${entries.length + 1}`,
          api_key: tok,
        });
      }
      continue;
    }

    const parts = line.split("|").map((p) => p.trim());
    if (parts.length === 2) {
      const p0 = parts[0] ?? "";
      const p1 = parts[1] ?? "";
      if (!p1) continue;
      const p1Detected = detectProviderByKeyPrefix(p1);
      const pid = p1Detected ?? defaultProvider;
      if (
        (pid === "cloudflare" || defaultProvider === "cloudflare") &&
        isLikelyCloudflareAccountId(p0)
      ) {
        entries.push({
          provider_id: "cloudflare",
          name: `cf-${p0.slice(0, 8)}`,
          account_id: p0,
          api_key: p1,
        });
      } else {
        entries.push({
          provider_id: pid,
          name: p0 || `${pid ?? "key"}-${entries.length + 1}`,
          api_key: p1,
        });
      }
      continue;
    }

    const p0 = parts[0] ?? "";
    const p1 = parts[1] ?? "";
    const p2 = parts[2] ?? "";
    const p3 = parts[3] ?? "";

    const p1Prefix = detectProviderByKeyPrefix(p1);
    const p2Prefix = detectProviderByKeyPrefix(p2);

    const isCloudflareAccountTriplet =
      p2 !== "" &&
      !p1Prefix &&
      (p2Prefix === "cloudflare" ||
        defaultProvider === "cloudflare" ||
        isLikelyCloudflareAccountId(p1));

    if (isCloudflareAccountTriplet) {
      const pid = p2Prefix ?? defaultProvider ?? "cloudflare";
      entries.push({
        provider_id: pid,
        name: p0 || `cf-${p1.slice(0, 8)}`,
        account_id: p1,
        api_key: p2,
        ...(p3 ? { note: p3 } : {}),
      });
      continue;
    }

    const apiKey = p1 || p2;
    if (!apiKey) continue;
    const pid = detectProviderByKeyPrefix(apiKey) ?? defaultProvider;
    entries.push({
      provider_id: pid,
      name: p0 || `${pid ?? "key"}-${entries.length + 1}`,
      api_key: apiKey,
      ...(p2 && p1 ? { note: p2 } : {}),
    });
  }

  return entries;
}

export function formatCooldownCountdown(
  secondsOrIso: number | string | undefined | null,
  nowMs = Date.now(),
): string {
  if (secondsOrIso === undefined || secondsOrIso === null) return "—";
  let sec = 0;
  if (typeof secondsOrIso === "number") {
    if (!Number.isFinite(secondsOrIso) || secondsOrIso <= 0) return "—";
    sec = Math.floor(secondsOrIso);
  } else {
    const trimmed = secondsOrIso.trim();
    if (!trimmed || trimmed.startsWith("0001-01-01") || trimmed.startsWith("0000-00-00")) {
      return "—";
    }
    const targetMs = Date.parse(trimmed);
    if (!Number.isFinite(targetMs)) return "—";
    sec = Math.floor((targetMs - nowMs) / 1000);
    if (sec <= 0) return "—";
  }

  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export type FreeModelCapabilityFilter = "all" | "free" | "reasoning" | "vision" | "tools";

export function filterFreeKitModels(
  models: readonly FreeKitModelEntry[],
  criteria: {
    provider?: string;
    capability?: FreeModelCapabilityFilter;
    query?: string;
  },
): FreeKitModelEntry[] {
  const provider = (criteria.provider ?? "all").trim();
  const cap = criteria.capability ?? "all";
  const q = (criteria.query ?? "").trim().toLowerCase();

  return models.filter((m) => {
    if (provider !== "all" && m.provider_id !== provider) return false;
    if (cap === "free" && m.free !== true && !m.id.endsWith(":free")) return false;
    if (cap === "reasoning" && m.supports_reasoning !== true) return false;
    if (cap === "tools" && m.supports_tools !== true) return false;
    if (cap === "vision") {
      const mods = (m.modalities ?? []).map((x) => x.toLowerCase());
      if (!mods.some((x) => x.includes("image") || x.includes("vision"))) return false;
    }
    if (!q) return true;
    const hay = [m.id, m.name ?? "", m.alias ?? "", m.provider_id, m.rate_limit_hint ?? ""]
      .join(" ")
      .toLowerCase();
    return hay.includes(q);
  });
}

export function parseOpenRouterCallbackInput(
  rawInput: string,
): { ok: true; code: string; state: string } | { ok: false; error: string } {
  const trimmed = rawInput.trim();
  if (!trimmed) {
    return { ok: false, error: "empty" };
  }

  try {
    let queryStr = "";
    if (/^https?:\/\//i.test(trimmed)) {
      const url = new URL(trimmed);
      queryStr = url.search || (url.hash.includes("?") ? url.hash.slice(url.hash.indexOf("?")) : "");
    } else if (trimmed.includes("code=") || trimmed.includes("?")) {
      const qIdx = trimmed.indexOf("?");
      queryStr = qIdx >= 0 ? trimmed.slice(qIdx) : `?${trimmed.replace(/^[?&]+/, "")}`;
    } else {
      return { ok: false, error: "missing_code_or_state" };
    }
    const params = new URLSearchParams(queryStr);
    const code = (params.get("code") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    if (!code) {
      return { ok: false, error: "missing_code" };
    }
    return { ok: true, code, state };
  } catch {
    return { ok: false, error: "invalid_url" };
  }
}

export function parseProxyLines(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    if (!seen.has(trimmed)) {
      seen.add(trimmed);
      out.push(trimmed);
    }
  }
  return out;
}

export function maskSecretPreview(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.length <= 10) return "••••";
  return `${trimmed.slice(0, 6)}••••${trimmed.slice(-4)}`;
}

export function normalizeFreeProviderTab(
  section: string,
  tab: string,
): { tab: FreeTabId; provider?: FreeMirrorProviderId } {
  const mappedTab: FreeTabId =
    tab === "accounts"
      ? "keys"
      : tab === "overview" ||
          tab === "keys" ||
          tab === "mirror" ||
          tab === "models" ||
          tab === "pool" ||
          tab === "logs" ||
          tab === "config"
        ? tab
        : "overview";

  if (isFreeMirrorProviderId(section)) {
    return { tab: mappedTab, provider: section as FreeMirrorProviderId };
  }
  return { tab: mappedTab };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function numVal(obj: Record<string, unknown>, key: string, fallback = 0): number {
  const v = obj[key];
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}

function strVal(obj: Record<string, unknown>, key: string, fallback = ""): string {
  const v = obj[key];
  return typeof v === "string" ? v : fallback;
}

function strArrayVal(obj: Record<string, unknown>, key: string): string[] {
  const v = obj[key];
  return Array.isArray(v) ? v.filter((item): item is string => typeof item === "string") : [];
}

export function normalizeOverviewSnapshot(raw: unknown, providerId: string): FreeKitOverviewSnapshot {
  const src = isRecord(raw) && isRecord(raw["overview"]) ? raw["overview"] : isRecord(raw) ? raw : {};
  const bucketsRaw = Array.isArray(src["buckets"]) ? src["buckets"] : [];
  const buckets = bucketsRaw
    .filter(isRecord)
    .map((b) => ({
      time: strVal(b, "time"),
      label: strVal(b, "label") || strVal(b, "time"),
      requests: numVal(b, "requests"),
      failovers: numVal(b, "failovers"),
      errors: numVal(b, "errors"),
    }));

  return {
    provider_id: strVal(src, "provider_id", providerId),
    display_name: strVal(src, "display_name") || undefined,
    enabled: src["enabled"] === true,
    status: strVal(src, "status", "disabled"),
    keys_total: numVal(src, "keys_total"),
    keys_active: numVal(src, "keys_active"),
    keys_cooling: numVal(src, "keys_cooling"),
    models_count: numVal(src, "models_count"),
    requests_60m: numVal(src, "requests_60m"),
    failovers_60m: numVal(src, "failovers_60m"),
    errors_60m: numVal(src, "errors_60m"),
    daily_used: typeof src["daily_used"] === "number" ? src["daily_used"] : undefined,
    daily_limit: typeof src["daily_limit"] === "number" ? src["daily_limit"] : undefined,
    quota_summary: strVal(src, "quota_summary") || undefined,
    avg_latency_ms: typeof src["avg_latency_ms"] === "number" ? src["avg_latency_ms"] : undefined,
    buckets,
  };
}

export function normalizeKeyList(raw: unknown, providerId: string): FreeKitKeyView[] {
  const arr = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw["keys"])
      ? raw["keys"]
      : [];
  return arr.filter(isRecord).map((k) => normalizeKeyItem(k, providerId));
}

export function normalizeKeyItem(raw: unknown, providerId: string): FreeKitKeyView {
  const src = isRecord(raw) && isRecord(raw["key"]) ? raw["key"] : isRecord(raw) ? raw : {};
  const enabled = src["enabled"] !== false;
  const cdSec = numVal(src, "cooldown_remaining_sec");
  const statusFallback = !enabled ? "disabled" : cdSec > 0 ? "cooling" : "ok";
  return {
    id: strVal(src, "id"),
    provider_id: strVal(src, "provider_id", providerId),
    name: strVal(src, "name"),
    masked_key: strVal(src, "masked_key"),
    account_id: strVal(src, "account_id") || undefined,
    quota_group: strVal(src, "quota_group") || undefined,
    auth_type: strVal(src, "auth_type") || undefined,
    email: strVal(src, "email") || undefined,
    note: strVal(src, "note") || undefined,
    weight: numVal(src, "weight", 1),
    enabled,
    proxy_id: strVal(src, "proxy_id") || undefined,
    status: strVal(src, "status", statusFallback),
    cooldown_until: strVal(src, "cooldown_until") || undefined,
    cooldown_remaining_sec: cdSec > 0 ? cdSec : undefined,
    cooldown_reason: strVal(src, "cooldown_reason") || undefined,
    rpm_used: typeof src["rpm_used"] === "number" ? src["rpm_used"] : undefined,
    rpm_limit: typeof src["rpm_limit"] === "number" ? src["rpm_limit"] : undefined,
    daily_used: typeof src["daily_used"] === "number" ? src["daily_used"] : undefined,
    daily_limit: typeof src["daily_limit"] === "number" ? src["daily_limit"] : undefined,
    active_slots: typeof src["active_slots"] === "number" ? src["active_slots"] : undefined,
    max_concurrency: typeof src["max_concurrency"] === "number" ? src["max_concurrency"] : undefined,
    requests: numVal(src, "requests"),
    errors: numVal(src, "errors"),
    auth_failures: numVal(src, "auth_failures"),
    last_error: strVal(src, "last_error") || undefined,
    last_used_at: strVal(src, "last_used_at") || undefined,
    tier_info: strVal(src, "tier_info") || undefined,
    credits_usd: typeof src["credits_usd"] === "number" ? src["credits_usd"] : undefined,
  };
}

export function normalizeConfigView(raw: unknown, meta: FreeKitProviderMeta): FreeKitConfigView {
  const src = isRecord(raw) && isRecord(raw["config"]) ? raw["config"] : isRecord(raw) ? raw : {};
  const aliasesRaw = isRecord(src["aliases"]) ? src["aliases"] : undefined;
  const aliases: Record<string, string> = {};
  if (aliasesRaw) {
    for (const [k, v] of Object.entries(aliasesRaw)) {
      if (typeof v === "string") aliases[k] = v;
    }
  }
  return {
    enabled: typeof src["enabled"] === "boolean" ? src["enabled"] : undefined,
    base_url: strVal(src, "base_url", meta.defaultBaseUrl),
    strategy: strVal(src, "strategy", "round_robin"),
    proxy_mode: strVal(src, "proxy_mode", "direct"),
    free_only: typeof src["free_only"] === "boolean" ? src["free_only"] : meta.id === "openrouter",
    referer: strVal(src, "referer") || undefined,
    title: strVal(src, "title") || undefined,
    default_rpm: numVal(src, "default_rpm", meta.id === "nvidia-nim" ? 40 : 30),
    max_concurrency: numVal(src, "max_concurrency", meta.id === "nvidia-nim" ? 6 : 8),
    max_body_bytes: numVal(src, "max_body_bytes", 8 * 1024 * 1024),
    exposed_models: strArrayVal(src, "exposed_models"),
    hidden_models: strArrayVal(src, "hidden_models"),
    aliases,
    extra: isRecord(src["extra"]) ? src["extra"] : undefined,
  };
}

export function normalizeModelList(raw: unknown, providerId: string): FreeKitModelEntry[] {
  const arr = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw["models"])
      ? raw["models"]
      : [];
  return arr.filter(isRecord).map((m) => {
    const visible = typeof m["visible"] === "boolean" ? m["visible"] : m["exposed"] !== false;
    return {
      id: strVal(m, "id"),
      provider_id: strVal(m, "provider_id", providerId),
      name: strVal(m, "name") || undefined,
      context_window: typeof m["context_window"] === "number" ? m["context_window"] : undefined,
      max_output: typeof m["max_output"] === "number" ? m["max_output"] : undefined,
      modalities: strArrayVal(m, "modalities"),
      free: m["free"] === true || strVal(m, "id").endsWith(":free"),
      rate_limit_hint: strVal(m, "rate_limit_hint") || undefined,
      supports_reasoning: m["supports_reasoning"] === true,
      supports_tools: m["supports_tools"] === true,
      source: strVal(m, "source") || undefined,
      visible,
      exposed: visible,
      alias: strVal(m, "alias") || undefined,
    };
  });
}

export function normalizeLogList(raw: unknown, providerId: string): FreeKitLogEntry[] {
  const arr = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw["logs"])
      ? raw["logs"]
      : isRecord(raw) && Array.isArray(raw["entries"])
        ? raw["entries"]
        : [];
  return arr.filter(isRecord).map((entry, idx) => ({
    id: typeof entry["id"] === "string" || typeof entry["id"] === "number" ? entry["id"] : `${providerId}-${idx}`,
    seq: typeof entry["seq"] === "number" ? entry["seq"] : typeof entry["sequence"] === "number" ? entry["sequence"] : undefined,
    sequence: typeof entry["sequence"] === "number" ? entry["sequence"] : undefined,
    time: strVal(entry, "time") || strVal(entry, "created_at"),
    provider_id: strVal(entry, "provider_id", providerId),
    protocol: strVal(entry, "protocol") || strVal(entry, "endpoint") || undefined,
    model: strVal(entry, "model"),
    status: numVal(entry, "status", numVal(entry, "status_code", 200)),
    latency_ms: numVal(entry, "latency_ms", numVal(entry, "duration_ms")),
    hops: typeof entry["hops"] === "number" ? entry["hops"] : 1,
    key_name: strVal(entry, "key_name") || undefined,
    quota_group: strVal(entry, "quota_group") || undefined,
    error: strVal(entry, "error") || undefined,
    detail: strVal(entry, "detail") || strVal(entry, "message") || strVal(entry, "error") || undefined,
    trace: strArrayVal(entry, "trace"),
  }));
}

export function normalizeProxyList(raw: unknown): SharedProxyProfile[] {
  const arr = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw["proxies"])
      ? raw["proxies"]
      : [];
  return arr.filter(isRecord).map((p, idx) => {
    const rawByProvider = isRecord(p["assigned_by_provider"]) ? p["assigned_by_provider"] : undefined;
    let assignedByProvider: Record<string, number> | undefined;
    if (rawByProvider) {
      const next: Record<string, number> = {};
      for (const [k, v] of Object.entries(rawByProvider)) {
        if (typeof v === "number" && Number.isFinite(v) && v > 0) {
          next[k] = v;
        }
      }
      if (Object.keys(next).length > 0) {
        assignedByProvider = next;
      }
    }
    const intel = normalizeProxyIntel(p);
    return {
      ...(intel ?? {}),
      id: strVal(p, "id", `proxy-${idx}`),
      name: strVal(p, "name") || strVal(p, "url"),
      url: strVal(p, "url"),
      masked_url: strVal(p, "masked_url") || strVal(p, "url"),
      type: strVal(p, "type") || undefined,
      enabled: p["enabled"] !== false,
      paused: p["paused"] === true,
      trashed: p["trashed"] === true,
      trashed_at: strVal(p, "trashed_at") || undefined,
      consecutive_failures: numVal(p, "consecutive_failures"),
      latency_ms: typeof p["latency_ms"] === "number" ? p["latency_ms"] : intel?.latency_ms,
      exit_ip: strVal(p, "exit_ip") || intel?.exit_ip || undefined,
      last_error: strVal(p, "last_error") || undefined,
      last_checked_at: strVal(p, "last_checked_at") || intel?.intel_checked_at || undefined,
      assigned_count: typeof p["assigned_count"] === "number" ? p["assigned_count"] : 0,
      assigned_by_provider: assignedByProvider,
    };
  });
}

function canonicalProxyEndpointKey(raw: string): string {
  let clean = raw.trim();
  if (!clean) return "";
  const pooled = /^pool\+/i.test(clean) || /#pool$/i.test(clean);
  clean = clean.replace(/^pool\+/i, "").replace(/#pool$/i, "").trim();
  try {
    const u = new URL(clean);
    if (!u.protocol || !u.host) return "";
    return `${u.protocol.toLowerCase()}//${u.host.toLowerCase()}${pooled ? "#pool" : ""}`;
  } catch {
    return "";
  }
}

// MENTOR: PUT /api/hub/pool/proxies replaces the whole pool, so a bulk save must
// carry the operator-owned fields of every URL the pool already knows.
export function buildProxySavePayload(
  lines: readonly string[],
  existing: readonly SharedProxyProfile[],
): SharedProxyInput[] {
  const byUrl = new Map<string, SharedProxyProfile>();
  const byEndpoint = new Map<string, SharedProxyProfile | null>();
  for (const profile of existing) {
    const seenEndpointForProfile = new Set<string>();
    for (const candidate of [profile.url, profile.masked_url]) {
      const trimmed = (candidate ?? "").trim();
      if (!trimmed) continue;
      if (!byUrl.has(trimmed)) {
        byUrl.set(trimmed, profile);
      }
      const endpointKey = canonicalProxyEndpointKey(trimmed);
      if (endpointKey && !seenEndpointForProfile.has(endpointKey)) {
        seenEndpointForProfile.add(endpointKey);
        byEndpoint.set(endpointKey, byEndpoint.has(endpointKey) ? null : profile);
      }
    }
  }
  const activePayload: SharedProxyInput[] = lines.map((url, idx) => {
    const endpointKey = canonicalProxyEndpointKey(url);
    const match = byUrl.get(url) ?? (endpointKey ? (byEndpoint.get(endpointKey) ?? undefined) : undefined);
    if (!match) {
      return { name: `proxy-${idx + 1}`, url, enabled: true, paused: false };
    }
    return {
      id: match.id,
      name: match.name || `proxy-${idx + 1}`,
      url,
      enabled: match.trashed ? true : match.enabled,
      paused: match.trashed ? false : match.paused,
    };
  });
  // Preserve existing trashed proxies that were not re-added via active bulk paste.
  const activeIds = new Set(activePayload.map((item) => item.id).filter(Boolean));
  for (const profile of existing) {
    if (!profile.trashed || activeIds.has(profile.id)) continue;
    activePayload.push({
      id: profile.id,
      name: profile.name,
      url: profile.url,
      enabled: false,
      paused: profile.paused,
      trashed: true,
      trashed_at: profile.trashed_at,
    });
  }
  return activePayload;
}

export function normalizeResilienceConfig(raw: unknown): SharedResilienceConfig {
  const src = isRecord(raw) && isRecord(raw["resilience"]) ? raw["resilience"] : isRecord(raw) ? raw : {};
  return {
    base_cooldown_sec: numVal(src, "base_cooldown_sec", 30),
    max_backoff_steps: numVal(src, "max_backoff_steps", 4),
    retry_after_max_sec: numVal(src, "retry_after_max_sec", 120),
    auth_failure_threshold: numVal(src, "auth_failure_threshold", 2),
    cb_failure_threshold: numVal(src, "cb_failure_threshold", 5),
    cb_reset_sec: numVal(src, "cb_reset_sec", 60),
    recovery_probe_sec: numVal(src, "recovery_probe_sec", 45),
    auto_pause_proxy: src["auto_pause_proxy"] !== false,
    single_flight_recovery: src["single_flight_recovery"] !== false,
  };
}

export function normalizeCooldownList(raw: unknown): SharedCooldownEntry[] {
  const arr = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw["cooldowns"])
      ? raw["cooldowns"]
      : [];
  return arr.filter(isRecord).map((c, idx) => ({
    id: strVal(c, "id", `cd-${idx}`),
    provider_id: strVal(c, "provider_id"),
    provider_name: strVal(c, "provider_name") || undefined,
    key_id: strVal(c, "key_id") || undefined,
    key_name: strVal(c, "key_name") || undefined,
    quota_group: strVal(c, "quota_group") || undefined,
    model: strVal(c, "model") || undefined,
    scope: strVal(c, "scope", "key"),
    reason: strVal(c, "reason") || undefined,
    remaining_text: strVal(c, "remaining_text") || undefined,
    used: typeof c["used"] === "number" ? c["used"] : undefined,
    limit: typeof c["limit"] === "number" ? c["limit"] : undefined,
    remaining_sec: numVal(c, "remaining_sec"),
    resets_at: strVal(c, "resets_at") || undefined,
  }));
}

export function navigateFreeRoute(
  section: string,
  tab: string,
  query?: Record<string, string | undefined>,
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void,
): void {
  if (onNavigate) {
    onNavigate(section, tab, query);
    return;
  }
  if (typeof window !== "undefined") {
    const nextHash = buildHash(section, tab, query);
    if (window.location.hash !== nextHash) {
      window.location.hash = nextHash;
    }
  }
}

export interface FreeConfigEntryState {
  provider: FreeProviderId;
  value: FreeKitConfigView | null;
  error: string;
}

export function resolveFreeConfigEntryAfterLoad(
  currentProvider: string,
  requestedProvider: FreeProviderId,
  next: { value: FreeKitConfigView | null; error: string },
  prev: FreeConfigEntryState | null,
): FreeConfigEntryState | null {
  if (currentProvider !== requestedProvider) {
    return prev;
  }
  return {
    provider: requestedProvider,
    value: next.value,
    error: next.error,
  };
}

export function resolveFreeConfigEntryAfterSave(
  currentProvider: string,
  savedProvider: FreeProviderId,
  savedConfig: FreeKitConfigView,
  prev: FreeConfigEntryState | null,
): FreeConfigEntryState | null {
  if (currentProvider !== savedProvider) {
    return prev;
  }
  return {
    provider: savedProvider,
    value: savedConfig,
    error: "",
  };
}

export { FREE_MIRROR_PROVIDER_IDS };
