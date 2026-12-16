import type { BadgeTone } from "../components/Badge";
import { formatDurationMs } from "./format";

export type ProxyIPVersion = "ipv4" | "ipv6" | "dual";
export type ProxyCleanLevel = "clean" | "moderate" | "risky";
export type ProxySpeedTier = "fast" | "medium" | "slow";
export type ProxyIPType = "residential" | "mobile" | "datacenter" | "vpn" | "proxy" | "tor";

export interface ProxyIntel {
  exit_ip?: string;
  exit_ipv4?: string;
  exit_ipv6?: string;
  ip_version?: ProxyIPVersion | (string & {});
  country_code?: string;
  country?: string;
  region?: string;
  city?: string;
  timezone?: string;
  isp?: string;
  org?: string;
  asn?: string;
  ip_type?: ProxyIPType | (string & {});
  clean_score?: number;
  clean_level?: ProxyCleanLevel | (string & {});
  risk_flags?: string[];
  latency_ms?: number;
  ipv4_latency_ms?: number;
  ipv6_latency_ms?: number;
  speed_tier?: ProxySpeedTier | (string & {});
  intel_source?: string;
  intel_checked_at?: string;
  error?: string;
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function strOrUndef(obj: Record<string, unknown>, key: string): string | undefined {
  const v = obj[key];
  if (typeof v !== "string") return undefined;
  const trimmed = v.trim();
  return trimmed ? trimmed : undefined;
}

function numOrUndef(obj: Record<string, unknown>, key: string): number | undefined {
  const v = obj[key];
  if (typeof v !== "number" || !Number.isFinite(v)) return undefined;
  return v;
}

function strArrayOrUndef(obj: Record<string, unknown>, key: string): string[] | undefined {
  const v = obj[key];
  if (!Array.isArray(v)) return undefined;
  const items = v.filter((x): x is string => typeof x === "string" && x.trim() !== "").map((x) => x.trim());
  return items.length > 0 ? items : undefined;
}

export function normalizeProxyIntel(raw: unknown): ProxyIntel | undefined {
  if (!isRecord(raw)) return undefined;
  const out: ProxyIntel = {
    exit_ip: strOrUndef(raw, "exit_ip"),
    exit_ipv4: strOrUndef(raw, "exit_ipv4"),
    exit_ipv6: strOrUndef(raw, "exit_ipv6"),
    ip_version: strOrUndef(raw, "ip_version"),
    country_code: strOrUndef(raw, "country_code"),
    country: strOrUndef(raw, "country"),
    region: strOrUndef(raw, "region"),
    city: strOrUndef(raw, "city"),
    timezone: strOrUndef(raw, "timezone"),
    isp: strOrUndef(raw, "isp"),
    org: strOrUndef(raw, "org"),
    asn: strOrUndef(raw, "asn"),
    ip_type: strOrUndef(raw, "ip_type"),
    clean_score: numOrUndef(raw, "clean_score"),
    clean_level: strOrUndef(raw, "clean_level"),
    risk_flags: strArrayOrUndef(raw, "risk_flags"),
    latency_ms: numOrUndef(raw, "latency_ms"),
    ipv4_latency_ms: numOrUndef(raw, "ipv4_latency_ms"),
    ipv6_latency_ms: numOrUndef(raw, "ipv6_latency_ms"),
    speed_tier: strOrUndef(raw, "speed_tier"),
    intel_source: strOrUndef(raw, "intel_source"),
    intel_checked_at: strOrUndef(raw, "intel_checked_at"),
    error: strOrUndef(raw, "error"),
  };
  const hasAny = Object.values(out).some((val) => val !== undefined);
  return hasAny ? out : undefined;
}

export function classifySpeedTier(latencyMs?: number, explicitTier?: string): ProxySpeedTier | "" {
  const norm = (explicitTier ?? "").toLowerCase();
  if (norm === "fast" || norm === "medium" || norm === "slow") return norm;
  if (typeof latencyMs !== "number" || !Number.isFinite(latencyMs) || latencyMs <= 0) return "";
  if (latencyMs <= 300) return "fast";
  if (latencyMs <= 900) return "medium";
  return "slow";
}

export function speedTone(tier: ProxySpeedTier | ""): BadgeTone {
  if (tier === "fast") return "ok";
  if (tier === "medium") return "warn";
  if (tier === "slow") return "bad";
  return "neutral";
}

export function speedTextClass(tier: ProxySpeedTier | ""): string {
  if (tier === "fast") return "text-[var(--ok)]";
  if (tier === "medium") return "text-[var(--warn)]";
  if (tier === "slow") return "text-[var(--bad)]";
  return "text-[var(--text-2)]";
}

export function cleanLevelTone(level?: string, score?: number): BadgeTone {
  const norm = (level ?? "").toLowerCase();
  if (norm === "clean") return "ok";
  if (norm === "moderate") return "warn";
  if (norm === "risky") return "bad";
  if (typeof score === "number" && Number.isFinite(score)) {
    if (score >= 80) return "ok";
    if (score >= 50) return "warn";
    return "bad";
  }
  return "neutral";
}

export function ipVersionBadge(version?: string): { label: string; tone: BadgeTone } | null {
  const norm = (version ?? "").toLowerCase();
  if (norm === "dual") return { label: "Dual", tone: "ok" };
  if (norm === "ipv4") return { label: "IPv4", tone: "accent" };
  if (norm === "ipv6") return { label: "IPv6", tone: "warn" };
  return null;
}

export function formatIpTypeLabel(ipType: string | undefined, lang: string): string {
  const isEn = lang === "en";
  switch ((ipType ?? "").toLowerCase()) {
    case "residential":
      return isEn ? "Residential" : "Dân cư";
    case "mobile":
      return isEn ? "Mobile" : "Di động";
    case "datacenter":
      return "Datacenter";
    case "vpn":
      return "VPN";
    case "proxy":
      return "Proxy";
    case "tor":
      return "Tor";
    default:
      return ipType ? ipType : "";
  }
}

export function formatCleanBadgeLabel(intel: ProxyIntel | undefined, lang: string): string {
  if (!intel) return "";
  const isEn = lang === "en";
  const score = intel.clean_score;
  const hasScore = typeof score === "number" && Number.isFinite(score);
  const level = (intel.clean_level ?? "").toLowerCase();
  let prefix = "";
  if (level === "clean" || (!level && hasScore && score >= 80)) {
    prefix = isEn ? "Clean" : "Sạch";
  } else if (level === "moderate" || (!level && hasScore && score >= 50)) {
    prefix = isEn ? "Med" : "TB";
  } else if (level === "risky" || (!level && hasScore)) {
    prefix = isEn ? "Risky" : "Rủi ro";
  }
  if (!prefix) return "";
  return hasScore ? `${prefix} ${Math.round(score)}` : prefix;
}

export function formatIPv6CompatibilityWarning(lang: string): string {
  return lang === "en"
    ? "IPv6-only proxy: cannot connect to IPv4-only upstreams (such as CodeBuddy). Pick an IPv4 or Dual-stack proxy."
    : "Proxy chỉ hỗ trợ IPv6: không thể kết nối tới upstream IPv4-only (như CodeBuddy). Hãy chọn proxy IPv4 hoặc Dual-stack.";
}

export function formatRegionPrimary(intel?: ProxyIntel): string {
  if (!intel) return "";
  const cc = (intel.country_code ?? "").toUpperCase();
  const place = intel.city || intel.region || intel.country || "";
  if (cc && place) return `${cc} · ${place}`;
  return cc || place;
}

export function formatIspSecondary(intel?: ProxyIntel): string {
  if (!intel) return "";
  const isp = intel.isp || intel.org || "";
  const asn = intel.asn || "";
  if (isp && asn && !isp.toUpperCase().includes(asn.toUpperCase())) {
    return `${isp} · ${asn}`;
  }
  return isp || asn;
}

export function formatProxyIntelCompact(intel: ProxyIntel | undefined, lang: string): string {
  if (!intel) return "";
  const parts: string[] = [];
  if (intel.country_code) {
    parts.push(intel.country_code.toUpperCase());
  }
  const v = ipVersionBadge(intel.ip_version);
  if (v) {
    parts.push(v.label === "IPv6" ? "IPv6-only" : v.label);
  }
  const clean = formatCleanBadgeLabel(intel, lang);
  if (clean) {
    parts.push(clean);
  } else if (intel.ip_type) {
    parts.push(formatIpTypeLabel(intel.ip_type, lang));
  }
  if (typeof intel.latency_ms === "number" && intel.latency_ms > 0) {
    parts.push(formatDurationMs(intel.latency_ms));
  }
  const isp = intel.isp || intel.org || "";
  if (isp) {
    parts.push(isp.length > 22 ? `${isp.slice(0, 21)}…` : isp);
  }
  return parts.join(" · ");
}

export function proxyIntelSearchText(intel?: ProxyIntel): string {
  if (!intel) return "";
  return [
    intel.exit_ip,
    intel.exit_ipv4,
    intel.exit_ipv6,
    intel.ip_version,
    intel.country_code,
    intel.country,
    intel.region,
    intel.city,
    intel.isp,
    intel.org,
    intel.asn,
    intel.ip_type,
    intel.clean_level,
    intel.speed_tier,
    ...(intel.risk_flags ?? []),
  ]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
}
