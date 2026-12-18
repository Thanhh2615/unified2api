import type { StatusTone } from "../../components/StatusIndicator";
import type { SegmentedTone } from "../../components/SegmentedMeter";
import { formatProxyDisplay } from "../../lib/format";
import { formatProxyIntelCompact } from "../../lib/proxyIntel";
import type { SharedProxyProfile } from "../_shared/freekit/types";
import type {
  CodeBuddyAccount,
  CodeBuddyAccountStatus,
  CodeBuddyLogEntry,
  CodeBuddyModelItem,
  CodeBuddyQuotaSnapshot,
  CodeBuddyRegion,
} from "./types";

export const CODEBUDDY_ENDPOINTS: ReadonlyArray<{ id: string; method: "GET" | "POST"; path: string; labelKey: string }> = [
  { id: "chat", method: "POST", path: "/v1/chat/completions", labelKey: "codebuddy.overview.routeChat" },
  { id: "responses", method: "POST", path: "/v1/responses", labelKey: "codebuddy.overview.routeResponses" },
  { id: "messages", method: "POST", path: "/v1/messages", labelKey: "codebuddy.overview.routeMessages" },
  { id: "models", method: "GET", path: "/v1/models", labelKey: "codebuddy.overview.routeModels" },
];

export type CodeBuddyAccountStatusFilter = "all" | "active" | "cooling" | "disabled";
export type CodeBuddyRegionFilter = "all" | CodeBuddyRegion;
export type CodeBuddyModelCapFilter = "all" | "free" | "reasoning" | "vision" | "tools";

export function resolveCodeBuddyStatusTone(
  status: CodeBuddyAccountStatus,
  enabled: boolean,
): StatusTone {
  if (!enabled || status === "disabled") return "neutral";
  if (status === "active") return "ok";
  if (status === "cooldown") return "warn";
  return "bad";
}

export interface CodeBuddyQuotaSummary {
  hasData: boolean;
  remaining: number;
  used: number;
  total: number;
  pct: number;
  meterTone: SegmentedTone;
}

export function summarizeCodeBuddyQuota(quota?: CodeBuddyQuotaSnapshot): CodeBuddyQuotaSummary {
  if (!quota) {
    return { hasData: false, remaining: 0, used: 0, total: 0, pct: 0, meterTone: "secondary" };
  }
  const total = typeof quota.total === "number" && Number.isFinite(quota.total) ? Math.max(0, quota.total) : 0;
  const remaining = typeof quota.remaining === "number" && Number.isFinite(quota.remaining)
    ? Math.max(0, quota.remaining)
    : 0;
  const used = typeof quota.used === "number" && Number.isFinite(quota.used)
    ? Math.max(0, quota.used)
    : total > remaining
      ? total - remaining
      : 0;

  let pct = 0;
  if (typeof quota.used_pct === "number" && Number.isFinite(quota.used_pct)) {
    pct = Math.max(0, Math.min(100, quota.used_pct));
  } else if (total > 0) {
    pct = Math.max(0, Math.min(100, Math.round((used / total) * 100)));
  }

  const meterTone: SegmentedTone =
    pct >= 90 ? "bad" : pct >= 70 ? "warn" : "ok";

  return {
    hasData: total > 0 || remaining > 0 || used > 0 || Boolean(quota.plan || quota.status),
    remaining,
    used,
    total,
    pct,
    meterTone,
  };
}

export function formatCodeBuddyRegionLabel(region: string | undefined): string {
  const norm = (region ?? "").toLowerCase();
  if (norm === "cn") return "CN";
  if (norm === "both") return "INTL / CN";
  return "INTL";
}

export function formatCodeBuddyProxyOption(
  proxy: Pick<
    SharedProxyProfile,
    | "id"
    | "url"
    | "masked_url"
    | "type"
    | "country_code"
    | "ip_version"
    | "clean_score"
    | "clean_level"
    | "ip_type"
    | "latency_ms"
    | "isp"
    | "org"
  >,
  lang = "vi",
): string {
  const suffix = proxy.type ? ` (${proxy.type})` : "";
  const intelMeta = formatProxyIntelCompact(proxy, lang);
  const metaSuffix = intelMeta ? ` · ${intelMeta}` : "";
  try {
    let raw = (proxy.masked_url || proxy.url).trim();
    if (raw.toLowerCase().startsWith("pool+")) raw = raw.slice(5).trim();
    if (raw.toLowerCase().endsWith("#pool")) raw = raw.slice(0, -5).trim();
    const url = new URL(formatProxyDisplay(raw));
    if (!["http:", "https:", "socks:", "socks5:", "socks5h:"].includes(url.protocol) || !url.host) {
      return `${proxy.id}${suffix}${metaSuffix}`;
    }
    // Use only the authority's host/port, never user info, path, or query.
    return `${url.protocol}//${url.host}${suffix}${metaSuffix}`;
  } catch {
    return `${proxy.id}${suffix}${metaSuffix}`;
  }
}

export function classifyCodeBuddySecret(raw: string): "api_key" | "oauth" {
  return raw.trim().startsWith("ck_") ? "api_key" : "oauth";
}

export function extractCodeBuddyRequestId(lastError?: string): string {
  const raw = (lastError ?? "").trim();
  if (!raw) return "";
  if (raw.startsWith("{")) {
    try {
      const parsed = JSON.parse(raw) as Record<string, unknown>;
      const rid = parsed.requestId ?? parsed.request_id;
      if (typeof rid === "string" && rid.trim()) return rid.trim();
    } catch {
      // Fall through to regex extraction for truncated JSON logs.
    }
  }
  const match = raw.match(/"(?:requestId|request_id)"\s*:\s*"([^"]+)"/);
  return match?.[1]?.trim() ?? "";
}

const decodeCharCodes = (codes: readonly number[]) => String.fromCharCode(...codes);
const RESTRICTED_ZH_SIMPLIFIED = decodeCharCodes([
  0x8d26, 0x53f7, 0x5b58, 0x5728, 0x5f02, 0x5e38, 0x884c, 0x4e3a, 0xff0c, 0x5df2, 0x88ab, 0x9650, 0x5236, 0x4f7f, 0x7528,
]);
const RESTRICTED_ZH_TRADITIONAL = decodeCharCodes([
  0x5e33, 0x865f, 0x5b58, 0x5728, 0x7570, 0x5e38, 0x884c, 0x70ba, 0xff0c, 0x5df2, 0x88ab, 0x9650, 0x5236, 0x4f7f, 0x7528,
]);

export function isCodeBuddyRestrictedAccount(
  acc: Pick<CodeBuddyAccount, "status" | "last_error">,
): boolean {
  if (acc.status === "restricted") return true;
  const err = (acc.last_error ?? "").trim();
  if (!err) return false;
  const lower = err.toLowerCase();
  return (
    /"code"\s*:\s*11140\b/.test(err) ||
    lower.includes("restricted due to unusual activity") ||
    err.includes(RESTRICTED_ZH_SIMPLIFIED) ||
    err.includes(RESTRICTED_ZH_TRADITIONAL)
  );
}

export function buildCodeBuddyAppealDraft(
  acc: Pick<CodeBuddyAccount, "name" | "email" | "user_id" | "region" | "last_error">,
): string {
  const requestId = extractCodeBuddyRequestId(acc.last_error);
  const lines = [
    "Hello CodeBuddy / WorkBuddy Support Team,",
    "",
    'My account was restricted with error code 11140 ("Your account has been restricted due to unusual activity"). I kindly request a manual review to restore normal development access.',
    "",
  ];
  if (acc.email?.trim()) {
    lines.push(`Account Email: ${acc.email.trim()}`);
  } else if (acc.name?.trim()) {
    lines.push(`Account Name: ${acc.name.trim()}`);
  }
  if (acc.user_id?.trim()) {
    lines.push(`User ID: ${acc.user_id.trim()}`);
  }
  if (acc.region) {
    lines.push(`Region: ${acc.region.toUpperCase()}`);
  }
  if (requestId) {
    lines.push(`Request ID: ${requestId}`);
  }
  lines.push("Error Code: 11140 (request illegal)");
  lines.push("");
  lines.push("Thank you for your help.");
  return lines.join("\n");
}

export function filterCodeBuddyAccounts(
  accounts: readonly CodeBuddyAccount[],
  opts: {
    search: string;
    statusFilter: CodeBuddyAccountStatusFilter;
    regionFilter: CodeBuddyRegionFilter;
  },
): CodeBuddyAccount[] {
  const q = opts.search.trim().toLowerCase();
  return accounts.filter((acc) => {
    if (opts.regionFilter !== "all" && acc.region !== opts.regionFilter) {
      return false;
    }
    if (opts.statusFilter === "active") {
      if (!acc.enabled || acc.status !== "active") return false;
    } else if (opts.statusFilter === "cooling") {
      if (acc.status !== "cooldown") return false;
    } else if (opts.statusFilter === "disabled") {
      if (acc.enabled && acc.status !== "disabled" && acc.status !== "auth_error" && acc.status !== "restricted") {
        return false;
      }
    }
    if (!q) return true;
    return (
      acc.name.toLowerCase().includes(q) ||
      acc.id.toLowerCase().includes(q) ||
      (acc.email ?? "").toLowerCase().includes(q) ||
      (acc.enterprise_id ?? "").toLowerCase().includes(q) ||
      (acc.quota?.plan ?? "").toLowerCase().includes(q) ||
      acc.region.toLowerCase().includes(q)
    );
  });
}

export function filterCodeBuddyModels(
  models: readonly CodeBuddyModelItem[],
  opts: {
    search: string;
    capFilter: CodeBuddyModelCapFilter;
    regionFilter: CodeBuddyRegionFilter;
  },
): CodeBuddyModelItem[] {
  const q = opts.search.trim().toLowerCase();
  return models.filter((m) => {
    if (opts.regionFilter !== "all") {
      const mRegion = (m.region ?? "").toLowerCase();
      if (mRegion && mRegion !== "all" && mRegion !== "both" && mRegion !== opts.regionFilter) {
        return false;
      }
    }
    if (opts.capFilter === "free" && !m.is_free) return false;
    if (opts.capFilter === "reasoning" && !m.supports_reasoning) return false;
    if (opts.capFilter === "vision" && !m.supports_images) return false;
    if (opts.capFilter === "tools" && !m.supports_tools) return false;
    if (!q) return true;
    return (
      m.id.toLowerCase().includes(q) ||
      m.name.toLowerCase().includes(q) ||
      (m.vendor ?? "").toLowerCase().includes(q)
    );
  });
}

export function filterCodeBuddyLogs(
  logs: readonly CodeBuddyLogEntry[],
  levelFilter: "all" | "info" | "warn" | "error",
  search: string,
): CodeBuddyLogEntry[] {
  const q = search.trim().toLowerCase();
  return logs.filter((entry) => {
    if (levelFilter !== "all" && entry.level.toLowerCase() !== levelFilter) {
      return false;
    }
    if (!q) return true;
    return (
      entry.message.toLowerCase().includes(q) ||
      entry.level.toLowerCase().includes(q) ||
      entry.time.toLowerCase().includes(q)
    );
  });
}
