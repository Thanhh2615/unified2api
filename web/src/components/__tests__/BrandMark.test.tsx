import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import {
  ChatGPTMark,
  ClaudeMark,
  CloudflareMark,
  CodeBuddyMark,
  CommandCodeMark,
  GeminiMark,
  getProviderBrandTileClass,
  NvidiaMark,
  OpenCodeMark,
  OpenRouterMark,
} from "../BrandMark";

describe("BrandMark crisp official icons", () => {
  const marks = [
    ["OpenCode", OpenCodeMark],
    ["Claude", ClaudeMark],
    ["CommandCode", CommandCodeMark],
    ["Gemini", GeminiMark],
    ["OpenRouter", OpenRouterMark],
    ["Cloudflare", CloudflareMark],
    ["Nvidia", NvidiaMark],
    ["CodeBuddy", CodeBuddyMark],
    ["ChatGPT", ChatGPTMark],
  ] as const;

  it.each(marks)("renders %s as a crisp SVG without forced geometricPrecision blur", (_name, Mark) => {
    const html = renderToStaticMarkup(<Mark className="h-4 w-4" />);
    expect(html).toContain("<svg");
    expect(html).toContain('class="block h-4 w-4"');
    expect(html).toContain("viewBox=");
    expect(html).toContain('preserveAspectRatio="xMidYMid meet"');
    expect(html).toContain('fill="currentColor"');
    expect(html).not.toContain("geometricPrecision");
  });

  it("centers OpenCode and CommandCode vectors within balanced viewBoxes", () => {
    const opencode = renderToStaticMarkup(<OpenCodeMark className="h-[14px] w-[14px]" />);
    const cmdcode = renderToStaticMarkup(<CommandCodeMark className="h-[14px] w-[14px]" />);

    expect(opencode).toContain('viewBox="-2 -2 28 28"');
    expect(cmdcode).toContain('viewBox="0 0 136.128 136.128"');
  });

  it("uses official vector geometry for Cloudflare, NVIDIA, OpenRouter, and CodeBuddy", () => {
    const cf = renderToStaticMarkup(<CloudflareMark className="h-4 w-4" />);
    const nv = renderToStaticMarkup(<NvidiaMark className="h-4 w-4" />);
    const or = renderToStaticMarkup(<OpenRouterMark className="h-4 w-4" />);
    const cb = renderToStaticMarkup(<CodeBuddyMark className="h-4 w-4" />);

    expect(cf).toContain("M16.509 16.845");
    expect(nv).toContain("M8.948 8.798");
    expect(or).toContain("M16.778 1.844");
    expect(cb).toContain('fill-rule="evenodd"');
  });

  it("maps provider IDs to crisp OLED brand tile accent classes with safe fallback", () => {
    expect(getProviderBrandTileClass("claude")).toBe("brand-tile-claude");
    expect(getProviderBrandTileClass("nvidia-nim")).toBe("brand-tile-nvidianim");
    expect(getProviderBrandTileClass("codebuddy")).toBe("brand-tile-codebuddy");
    expect(getProviderBrandTileClass("unknown-provider")).toBe("brand-tile-default");
  });
});
