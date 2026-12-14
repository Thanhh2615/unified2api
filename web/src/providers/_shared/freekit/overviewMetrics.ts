import type { ClaudeAccount, ClaudeUsageWindow } from "../../claude/types";
import type { GeminiCookieAccount } from "../../gemini/types";
import type { CodeBuddyAccount } from "../../codebuddy/types";
import type { ChatGPTAccount } from "../../chatgpt/types";
import { FREE_PROVIDER_IDS } from "./helpers";
import type { FreeKitOverviewSnapshot, FreeProviderId, SharedProxyProfile } from "./types";

export interface FormattedClaudeQuotaWindow {
  hasData: boolean;
  barRatio: number;
  rawUtilization: number | null;
  isCapped: boolean;
  tone: "primary" | "warn" | "bad" | "pending";
}

/**
 * Clamp ONLY the visual progress bar to [0, 1] while preserving the true utilization
 * value so readings >100% remain truthful to the operator.
 */
export function formatClaudeQuotaWindow(
  win: ClaudeUsageWindow | undefined | null,
): FormattedClaudeQuotaWindow {
  if (!win || !Number.isFinite(win.utilization)) {
    return {
      hasData: false,
      barRatio: 0,
      rawUtilization: null,
      isCapped: false,
      tone: "pending",
    };
  }
  const raw = Math.max(0, win.utilization);
  const barRatio = Math.min(1, raw);
  const isCapped = raw >= 1;
  const tone = isCapped ? "bad" : raw >= 0.8 ? "warn" : "primary";
  return {
    hasData: true,
    barRatio,
    rawUtilization: raw,
    isCapped,
    tone,
  };
}

function parseResetAtMs(raw: number | string | undefined | null): number | null {
  if (typeof raw === "number" && Number.isFinite(raw) && raw > 0) {
    return raw < 1e12 ? raw * 1000 : raw;
  }
  if (typeof raw === "string" && raw.trim() !== "") {
    const parsed = Date.parse(raw);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}

export function isClaudeAccountCooling(acc: ClaudeAccount, nowMs: number): boolean {
  const status = (acc.status ?? "").toLowerCase();
  if (status === "cooldown" || status === "cooling" || status === "rate_limited") {
    return true;
  }
  if (status === "disabled" || status === "invalid" || status === "expired") {
    return false;
  }
  const w5 = acc.usage?.windows?.["5h"];
  const w7 = acc.usage?.windows?.["7d"];
  for (const w of [w5, w7]) {
    if (!w || !Number.isFinite(w.utilization) || w.utilization < 1) continue;
    const resetMs = parseResetAtMs(w.resets_at);
    if (resetMs === null || resetMs > nowMs) {
      return true;
    }
  }
  return false;
}

export function isGeminiAccountCooling(acc: GeminiCookieAccount, nowMs: number): boolean {
  return acc.status === "enabled" && acc.health !== "dead" &&
    (parseResetAtMs(acc.cooldown_until) ?? 0) > nowMs;
}

export interface PoolsOverviewMetricsInput {
  nowMs?: number;
  claudeLoaded: boolean;
  claudeAccounts: readonly ClaudeAccount[];
  geminiLoaded: boolean;
  geminiCookies: readonly GeminiCookieAccount[];
  codebuddyLoaded?: boolean;
  codebuddyAccounts?: readonly CodeBuddyAccount[];
  chatgptLoaded?: boolean;
  chatgptAccounts?: readonly ChatGPTAccount[];
  proxiesLoaded: boolean;
  proxies: readonly SharedProxyProfile[];
  snapshots: Partial<Record<string, FreeKitOverviewSnapshot>>;
}

export interface PoolsOverviewMetrics {
  claudeCooling: number;
  geminiCooling: number;
  codebuddyCooling: number;
  chatgptCooling: number;
  apiCooling: number;
  totalCooling: number;
  healthyProxies: number;
  totalProxies: number;
  avgLatencyMs: number | null;
  trafficSourcesLoaded: number;
  trafficSourcesTotal: number;
  missingApiProviders: FreeProviderId[];
  req60m: number;
  failovers60m: number;
  errors60m: number;
}

export function computePoolsOverviewMetrics(
  input: PoolsOverviewMetricsInput,
): PoolsOverviewMetrics {
  const nowMs = input.nowMs ?? Date.now();

  const claudeCooling = input.claudeLoaded
    ? input.claudeAccounts.filter((acc) => isClaudeAccountCooling(acc, nowMs)).length
    : 0;

  const geminiCooling = input.geminiLoaded
    ? input.geminiCookies.filter((acc) => isGeminiAccountCooling(acc, nowMs)).length
    : 0;

  const codebuddyCooling = input.codebuddyLoaded
    ? (input.codebuddyAccounts ?? []).filter((acc) => acc.status === "cooldown").length
    : 0;

  const chatgptCooling = input.chatgptLoaded
    ? (input.chatgptAccounts ?? []).filter((acc) => {
        const st = acc.status.toLowerCase();
        return st === "rate_limited" || st === "cooldown";
      }).length
    : 0;

  let apiCooling = 0;
  let trafficSourcesLoaded = 0;
  let req60m = 0;
  let failovers60m = 0;
  let errors60m = 0;
  const missingApiProviders: FreeProviderId[] = [];

  for (const pid of FREE_PROVIDER_IDS) {
    const snap = input.snapshots[pid];
    if (!snap) {
      missingApiProviders.push(pid);
      continue;
    }
    trafficSourcesLoaded += 1;
    apiCooling += Math.max(0, snap.keys_cooling ?? 0);
    req60m += Math.max(0, snap.requests_60m ?? 0);
    failovers60m += Math.max(0, snap.failovers_60m ?? 0);
    errors60m += Math.max(0, snap.errors_60m ?? 0);
  }

  // Match FreePoolPage health semantics: enabled, not paused, and no last_error.
  const healthyProxyList = input.proxiesLoaded
    ? input.proxies.filter((p) => p.enabled && !p.paused && !p.last_error)
    : [];
  const latSamples = healthyProxyList
    .map((p) => p.latency_ms)
    .filter((v): v is number => typeof v === "number" && Number.isFinite(v) && v > 0);
  const avgLatencyMs =
    latSamples.length > 0
      ? Math.round(latSamples.reduce((sum, val) => sum + val, 0) / latSamples.length)
      : null;

  return {
    claudeCooling,
    geminiCooling,
    codebuddyCooling,
    chatgptCooling,
    apiCooling,
    totalCooling: claudeCooling + geminiCooling + codebuddyCooling + chatgptCooling + apiCooling,
    healthyProxies: healthyProxyList.length,
    totalProxies: input.proxiesLoaded ? input.proxies.length : 0,
    avgLatencyMs,
    trafficSourcesLoaded,
    trafficSourcesTotal: FREE_PROVIDER_IDS.length,
    missingApiProviders,
    req60m,
    failovers60m,
    errors60m,
  };
}
