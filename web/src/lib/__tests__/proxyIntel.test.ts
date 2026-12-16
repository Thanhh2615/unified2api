import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import {
  ProxyCleanCell,
  ProxyExitCell,
  ProxyIntelInlineBadges,
  ProxyRegionCell,
  ProxySpeedCell,
} from "../../components/ProxyIntelCells";
import {
  classifySpeedTier,
  cleanLevelTone,
  formatCleanBadgeLabel,
  formatIPv6CompatibilityWarning,
  formatProxyIntelCompact,
  formatRegionPrimary,
  normalizeProxyIntel,
  proxyIntelSearchText,
} from "../proxyIntel";

describe("proxyIntel helpers", () => {
  it("normalizes rich proxy intel and omits empty objects", () => {
    expect(normalizeProxyIntel(null)).toBeUndefined();
    expect(normalizeProxyIntel({})).toBeUndefined();

    const parsed = normalizeProxyIntel({
      exit_ip: "113.177.106.96",
      exit_ipv4: "113.177.106.96",
      ip_version: "ipv4",
      country_code: "VN",
      city: "Ho Chi Minh City",
      isp: "VNPT Corp",
      asn: "AS45899",
      ip_type: "residential",
      clean_score: 100,
      clean_level: "clean",
      latency_ms: 142,
      speed_tier: "fast",
    });
    expect(parsed).toMatchObject({
      exit_ip: "113.177.106.96",
      ip_version: "ipv4",
      country_code: "VN",
      clean_score: 100,
      clean_level: "clean",
    });
  });

  it("formats compact summaries, regions, speed tiers, IPv6-only labels, and search tokens without fabricating missing cleanliness", () => {
    const cleanResidential = {
      exit_ip: "113.177.106.96",
      ip_version: "ipv4",
      country_code: "VN",
      city: "Ho Chi Minh City",
      isp: "VNPT Corp",
      asn: "AS45899",
      ip_type: "residential",
      clean_score: 100,
      clean_level: "clean",
      latency_ms: 142,
    };
    expect(formatRegionPrimary(cleanResidential)).toBe("VN · Ho Chi Minh City");
    expect(formatCleanBadgeLabel(cleanResidential, "vi")).toBe("Sạch 100");
    expect(formatCleanBadgeLabel(cleanResidential, "en")).toBe("Clean 100");
    expect(formatProxyIntelCompact(cleanResidential, "vi")).toContain("VN · IPv4 · Sạch 100");
    expect(classifySpeedTier(142)).toBe("fast");
    expect(classifySpeedTier(520)).toBe("medium");
    expect(classifySpeedTier(1350)).toBe("slow");
    expect(cleanLevelTone("risky", 20)).toBe("bad");
    expect(proxyIntelSearchText(cleanResidential)).toContain("vnpt corp");
    expect(proxyIntelSearchText(cleanResidential)).toContain("as45899");

    // When clean_score/clean_level are absent (e.g. ipwho.is fallback), do not fabricate a cleanliness label.
    const noRisk = { country_code: "DE", city: "Falkenstein", ip_version: "ipv6" };
    expect(formatCleanBadgeLabel(noRisk, "vi")).toBe("");
    expect(formatProxyIntelCompact(noRisk, "vi")).toContain("IPv6-only");
    expect(formatIPv6CompatibilityWarning("vi")).toContain("CodeBuddy");
    expect(formatIPv6CompatibilityWarning("en")).toContain("IPv6-only");
  });

  it("renders ProxyIntelCells components cleanly for IPv4/IPv6, region, cleanliness, speed, and inline badges", () => {
    const intel = {
      exit_ip: "2403:6a40:0:30::2",
      exit_ipv6: "2403:6a40:0:30::2",
      ip_version: "ipv6",
      country_code: "VN",
      city: "Hanoi",
      isp: "Bach Kim Network",
      asn: "AS135967",
      ip_type: "datacenter",
      clean_score: 78,
      clean_level: "moderate",
      risk_flags: ["datacenter"],
      latency_ms: 420,
      speed_tier: "medium",
    };
    const exitHtml = renderToStaticMarkup(createElement(ProxyExitCell, { intel, lang: "vi" }));
    expect(exitHtml).toContain("IPv6");
    expect(exitHtml).toContain("2403:6a40:0:30::2");
    expect(exitHtml).toContain("tabular-nums");
    expect(exitHtml).not.toContain("h-1.5 w-1.5");

    const regionHtml = renderToStaticMarkup(createElement(ProxyRegionCell, { intel }));
    expect(regionHtml).toContain("VN");
    expect(regionHtml).toContain("Hanoi");
    expect(regionHtml).toContain("AS135967");
    expect(regionHtml).not.toContain("h-1.5 w-1.5");

    const cleanHtml = renderToStaticMarkup(createElement(ProxyCleanCell, { intel, lang: "vi" }));
    expect(cleanHtml).toContain("TB 78");
    expect(cleanHtml).toContain("Datacenter");
    expect(cleanHtml).not.toContain("h-1.5 w-1.5");

    const speedHtml = renderToStaticMarkup(createElement(ProxySpeedCell, { intel, lang: "vi" }));
    expect(speedHtml).toContain("420 ms");
    expect(speedHtml).toContain("Trung bình");

    const inlineHtml = renderToStaticMarkup(createElement(ProxyIntelInlineBadges, { intel, lang: "en" }));
    expect(inlineHtml).toContain("VN");
    expect(inlineHtml).toContain("IPv6");
    expect(inlineHtml).toContain("Med 78");
    expect(inlineHtml).not.toContain("h-1.5 w-1.5");
  });
});
