import { Badge } from "./Badge";
import { formatDurationMs } from "../lib/format";
import {
  classifySpeedTier,
  cleanLevelTone,
  formatCleanBadgeLabel,
  formatIpTypeLabel,
  formatIspSecondary,
  formatRegionPrimary,
  ipVersionBadge,
  speedTextClass,
  type ProxyIntel,
} from "../lib/proxyIntel";

export function ProxyExitCell({
  intel,
  fallbackExitIp,
  lang,
}: {
  intel?: ProxyIntel | null;
  fallbackExitIp?: string;
  lang: string;
}) {
  const exitIp = intel?.exit_ip || fallbackExitIp || "";
  const stack = ipVersionBadge(intel?.ip_version);
  if (!exitIp && !stack) {
    return <span className="font-mono text-[11px] text-[var(--text-3)]">—</span>;
  }

  const tooltipLines: string[] = [];
  if (intel?.exit_ipv4) tooltipLines.push(`IPv4: ${intel.exit_ipv4}`);
  if (intel?.exit_ipv6) tooltipLines.push(`IPv6: ${intel.exit_ipv6}`);
  if (!tooltipLines.length && exitIp) tooltipLines.push(`Exit IP: ${exitIp}`);
  if (intel?.ip_version === "ipv6") {
    tooltipLines.push(
      lang === "en"
        ? "IPv6-only: cannot reach IPv4-only hosts (e.g. CodeBuddy)"
        : "Chỉ IPv6: không kết nối được host IPv4-only (VD: CodeBuddy)",
    );
  }

  return (
    <div className="flex flex-col gap-0.5 min-w-0" title={tooltipLines.join("\n") || undefined}>
      <div className="flex items-center gap-1 min-w-0">
        {stack && <Badge tone={stack.tone} dot={false}>{stack.label}</Badge>}
        {exitIp && (
          <span className="font-mono text-[11px] text-[var(--text-1)] tabular-nums truncate max-w-[136px]">
            {exitIp}
          </span>
        )}
      </div>
      {intel?.exit_ipv4 && intel?.exit_ipv6 && (
        <span className="font-mono text-[10px] text-[var(--text-3)] tabular-nums truncate max-w-[168px]">
          v6: {intel.exit_ipv6}
        </span>
      )}
    </div>
  );
}

export function ProxyRegionCell({ intel }: { intel?: ProxyIntel | null }) {
  if (!intel) {
    return <span className="text-[11px] text-[var(--text-3)]">—</span>;
  }
  const primary = formatRegionPrimary(intel);
  const secondary = formatIspSecondary(intel);
  if (!primary && !secondary) {
    return <span className="text-[11px] text-[var(--text-3)]">—</span>;
  }

  const tooltipParts = [
    intel.country ? `${intel.country}${intel.country_code ? ` (${intel.country_code})` : ""}` : intel.country_code,
    intel.region && intel.region !== intel.city ? intel.region : "",
    intel.city,
    intel.isp,
    intel.org && intel.org !== intel.isp ? intel.org : "",
    intel.asn,
    intel.timezone,
  ].filter(Boolean);

  return (
    <div className="flex flex-col gap-0.5 min-w-0" title={tooltipParts.join(" · ") || undefined}>
      {primary && (
        <div className="flex items-center gap-1 min-w-0">
          {intel.country_code && (
            <Badge tone="neutral" dot={false}>{intel.country_code.toUpperCase()}</Badge>
          )}
          <span className="text-[11px] font-medium text-[var(--text-1)] truncate max-w-[130px]">
            {intel.city || intel.region || intel.country || ""}
          </span>
        </div>
      )}
      {secondary && (
        <span className="text-[10px] text-[var(--text-3)] truncate max-w-[165px]">
          {secondary}
        </span>
      )}
    </div>
  );
}

export function ProxyCleanCell({
  intel,
  lang,
}: {
  intel?: ProxyIntel | null;
  lang: string;
}) {
  if (!intel) {
    return <span className="text-[11px] text-[var(--text-3)]">—</span>;
  }
  const cleanLabel = formatCleanBadgeLabel(intel, lang);
  const typeLabel = formatIpTypeLabel(intel.ip_type, lang);
  if (!cleanLabel && !typeLabel) {
    return <span className="text-[11px] text-[var(--text-3)]">—</span>;
  }

  const flags = intel.risk_flags ?? [];
  const tooltipParts: string[] = [];
  if (typeof intel.clean_score === "number") {
    tooltipParts.push(`${lang === "en" ? "Clean score" : "Điểm sạch"}: ${intel.clean_score}/100`);
  }
  if (typeLabel) {
    tooltipParts.push(`${lang === "en" ? "Type" : "Loại IP"}: ${typeLabel}`);
  }
  if (flags.length > 0) {
    tooltipParts.push(`${lang === "en" ? "Flags" : "Cờ rủi ro"}: ${flags.join(", ")}`);
  }
  if (intel.intel_source) {
    tooltipParts.push(`${lang === "en" ? "Source" : "Nguồn"}: ${intel.intel_source}`);
  }

  return (
    <div className="flex flex-col items-start gap-0.5 min-w-0" title={tooltipParts.join("\n") || undefined}>
      {cleanLabel && (
        <Badge tone={cleanLevelTone(intel.clean_level, intel.clean_score)} dot={false}>{cleanLabel}</Badge>
      )}
      {typeLabel && (
        <span className="text-[10px] text-[var(--text-3)] truncate max-w-[110px]">
          {typeLabel}
          {flags.length > 0 && intel.ip_type !== flags[0] ? ` · ${flags.join(",")}` : ""}
        </span>
      )}
    </div>
  );
}

export function ProxySpeedCell({
  latencyMs,
  intel,
  lang,
}: {
  latencyMs?: number | null;
  intel?: ProxyIntel | null;
  lang: string;
}) {
  const effectiveMs =
    typeof latencyMs === "number" && latencyMs > 0
      ? latencyMs
      : typeof intel?.latency_ms === "number" && intel.latency_ms > 0
        ? intel.latency_ms
        : 0;
  if (!effectiveMs) {
    return <span className="font-mono text-[11px] text-[var(--text-3)]">—</span>;
  }
  const tier = classifySpeedTier(effectiveMs, intel?.speed_tier);
  const tierLabel =
    tier === "fast"
      ? lang === "en"
        ? "Fast"
        : "Nhanh"
      : tier === "medium"
        ? lang === "en"
          ? "Medium"
          : "Trung bình"
        : tier === "slow"
          ? lang === "en"
            ? "Slow"
            : "Chậm"
          : "";
  const tooltipParts: string[] = [];
  if (tierLabel) tooltipParts.push(tierLabel);
  if (intel?.ipv4_latency_ms && intel.ipv4_latency_ms > 0) {
    tooltipParts.push(`IPv4: ${formatDurationMs(intel.ipv4_latency_ms)}`);
  }
  if (intel?.ipv6_latency_ms && intel.ipv6_latency_ms > 0) {
    tooltipParts.push(`IPv6: ${formatDurationMs(intel.ipv6_latency_ms)}`);
  }

  return (
    <div className="inline-flex flex-col items-end" title={tooltipParts.join(" · ") || undefined}>
      <span className={`font-mono text-[11px] font-medium tabular-nums ${speedTextClass(tier)}`}>
        {formatDurationMs(effectiveMs)}
      </span>
      {tierLabel && (
        <span className="text-[10px] text-[var(--text-3)] leading-tight">{tierLabel}</span>
      )}
    </div>
  );
}

export function ProxyIntelInlineBadges({
  intel,
  lang,
}: {
  intel?: ProxyIntel | null;
  lang: string;
}) {
  if (!intel) return null;
  const stack = ipVersionBadge(intel.ip_version);
  const cleanLabel = formatCleanBadgeLabel(intel, lang);
  const ms = typeof intel.latency_ms === "number" && intel.latency_ms > 0 ? intel.latency_ms : 0;
  const tier = classifySpeedTier(ms, intel.speed_tier);
  if (!stack && !intel.country_code && !cleanLabel && !ms) return null;

  return (
    <span className="inline-flex flex-wrap items-center gap-1 shrink-0">
      {intel.country_code && <Badge tone="neutral" dot={false}>{intel.country_code.toUpperCase()}</Badge>}
      {stack && <Badge tone={stack.tone} dot={false}>{stack.label}</Badge>}
      {cleanLabel && (
        <Badge tone={cleanLevelTone(intel.clean_level, intel.clean_score)} dot={false}>{cleanLabel}</Badge>
      )}
      {ms > 0 && (
        <span className={`font-mono text-[10.5px] tabular-nums ${speedTextClass(tier)}`}>
          {formatDurationMs(ms)}
        </span>
      )}
    </span>
  );
}
