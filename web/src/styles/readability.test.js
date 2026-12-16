import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { getStoredThemeMode } from "../lib/theme";

const styles = readFileSync(new URL("./tokens.css", import.meta.url), "utf8");
const themeInitScript = readFileSync(
  new URL("../../public/theme-init.js", import.meta.url),
  "utf8",
);
const mirrorStage = readFileSync(
  new URL("../components/MirrorStage.tsx", import.meta.url),
  "utf8",
);

// Match the class token, not a longer class name that merely starts with it.
const MIRROR_VIEWPORT_RE = /className="mirror-viewport(?=[" ])/;
const MIRROR_CONTENT_RE = /className="mirror-content(?=[" ])/;

function readCssVar(block, name) {
  const match = block.match(new RegExp(`${name}:\\s*([^;]+);`));
  return match?.[1]?.trim() ?? "";
}

describe("content readability", () => {
  it("keeps a compact, increasing typography scale scoped to main content", () => {
    const content = styles.match(/#main-content\s*\{([^}]+)\}/)?.[1] ?? "";
    const sizes = ["xs", "sm", "base", "lg", "xl"].map((role) =>
      Number(content.match(new RegExp(`--text-${role}:\\s*([\\d.]+)px`))?.[1]),
    );
    expect(sizes[0]).toBeGreaterThanOrEqual(12);
    expect(sizes[0]).toBeLessThanOrEqual(13);
    expect(sizes[4]).toBeGreaterThanOrEqual(20);
    expect(sizes[4]).toBeLessThanOrEqual(22);
    expect(sizes.slice(1).every((size, index) => size > sizes[index])).toBe(true);
    expect(styles).toContain('#main-content [class~="text-[10px]"]');
  });

  it("scales the embedded mirror without scaling its container", () => {
    expect(mirrorStage).toMatch(MIRROR_VIEWPORT_RE);
    expect(mirrorStage).toMatch(MIRROR_CONTENT_RE);
    expect(styles).toContain("transform: scale(0.85)");
    expect(styles).toContain("width: calc(100% / 0.85)");
    expect(styles).toContain("height: calc(100% / 0.85)");
  });
});

function contrastRatio(foreground, background) {
  function luminance(hex) {
    const channels = hex.match(/[\da-f]{2}/gi)?.map((channel) => {
      const value = parseInt(channel, 16) / 255;
      return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    });
    if (!channels || channels.length !== 3) throw new Error(`Expected a six-digit hex color: ${hex}`);
    return channels[0] * 0.2126 + channels[1] * 0.7152 + channels[2] * 0.0722;
  }
  const levels = [luminance(foreground), luminance(background)].sort((a, b) => b - a);
  return (levels[0] + 0.05) / (levels[1] + 0.05);
}

describe("Sapphire OLED design tokens and crisp flat borders", () => {
  it("retains the established non-blue semantic colors in both themes", () => {
    const light = styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? "";
    const dark = styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    expect(["--ok", "--warn", "--bad"].map((name) => readCssVar(light, name)))
      .toEqual(["#15803d", "#a16207", "#dc2626"]);
    expect(["--ok", "--warn", "--bad"].map((name) => readCssVar(dark, name)))
      .toEqual(["#34d399", "#fbbf24", "#f87171"]);
  });

  it.each([":root", ':root[data-theme="dark"]'])("keeps readable key color pairs for %s", (selector) => {
    const block = selector === ":root"
      ? styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? ""
      : styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    const pairs = [
      ["--text-1", "--surface"],
      ["--text-2", "--surface-2"],
      ["--text-3", "--surface-2"],
      ["--btn-primary-text", "--btn-primary-bg"],
      ["--btn-primary-text", "--btn-primary-hover"],
      ["--btn-accent-text", "--accent"],
      ["--btn-accent-text", "--accent-hover"],
      ["--ok-text", "--ok-bg"],
      ["--warn-text", "--warn-bg"],
      ["--bad-text", "--bad-bg"],
    ];
    for (const [foreground, background] of pairs) {
      expect(contrastRatio(readCssVar(block, foreground), readCssVar(block, background)), `${selector}: ${foreground} on ${background}`)
        .toBeGreaterThanOrEqual(4.5);
    }
  });
  it.each([":root", ':root[data-theme="dark"]'])("keeps the focus outline visible for %s", (selector) => {
    const block = selector === ":root"
      ? styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? ""
      : styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    for (const surface of ["--bg", "--surface", "--surface-2", "--surface-3"]) {
      expect(contrastRatio(readCssVar(block, "--focus-outline"), readCssVar(block, surface)), `${selector}: ${surface}`)
        .toBeGreaterThanOrEqual(3);
    }
    expect(styles).toContain("outline: 2px solid var(--focus-outline)");
  });

  it.each([":root", ':root[data-theme="dark"]'])("keeps accent chart elements distinguishable for %s", (selector) => {
    const block = selector === ":root"
      ? styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? ""
      : styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    for (const surface of ["--surface", "--surface-2"]) {
      expect(contrastRatio(readCssVar(block, "--accent"), readCssVar(block, surface)), `${selector}: ${surface}`)
        .toBeGreaterThanOrEqual(3);
    }
  });

  it.each([":root", ':root[data-theme="dark"]'])("keeps the secondary chart series visible for %s", (selector) => {
    const block = selector === ":root"
      ? styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? ""
      : styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    for (const surface of ["--surface", "--surface-2"]) {
      expect(contrastRatio(readCssVar(block, "--chart-bar-secondary"), readCssVar(block, surface)), `${selector}: ${surface}`)
        .toBeGreaterThanOrEqual(3);
    }
  });

  it("keeps keyboard focus outlines above component utility layers", () => {
    expect(styles).toMatch(/}\s*\/\* Keyboard focus remains visible above component utilities\. \*\/\s*:is\(button, a, input, select, textarea, \[tabindex\]:not\(\[tabindex="-1"\]\)\):focus-visible\s*\{\s*outline: 2px solid var\(--focus-outline\);\s*outline-offset: 2px;\s*\}/);
  });

  it("uses pure #000000 OLED ground with distinct surface elevation steps in dark theme", () => {
    const darkBlock = styles.match(/:root\[data-theme="dark"\]\s*\{([^}]+)\}/)?.[1] ?? "";
    const lightBlock = styles.match(/:root\s*\{([^}]+)\}/)?.[1] ?? "";
    const bg = readCssVar(darkBlock, "--bg");
    const sidebar = readCssVar(darkBlock, "--sidebar-bg");
    const surface = readCssVar(darkBlock, "--surface");
    const surface2 = readCssVar(darkBlock, "--surface-2");
    const inputBg = readCssVar(darkBlock, "--input-bg");
    const idleDark = readCssVar(darkBlock, "--card-idle-bg");
    const idleLight = readCssVar(lightBlock, "--card-idle-bg");

    expect(bg.toLowerCase()).toBe("#000000");
    expect(sidebar).not.toBe("");
    expect(surface).not.toBe("");
    expect(surface2).not.toBe("");
    expect(inputBg).not.toBe("");
    expect(new Set([bg.toLowerCase(), sidebar.toLowerCase(), surface.toLowerCase(), surface2.toLowerCase()]).size).toBe(4);
    expect(inputBg.toLowerCase()).not.toBe(surface.toLowerCase());

    expect(styles).toContain(".panel-idle");
    expect(idleDark).toMatch(/^#[\da-f]{6}$/i);
    expect(idleLight).toMatch(/^#[\da-f]{6}$/i);
    // Dark idle card background must be strictly darker than active card --surface (#0c0d12)
    expect(parseInt(idleDark.slice(1, 3), 16)).toBeLessThan(parseInt(surface.slice(1, 3), 16));
    expect(parseInt(idleLight.slice(1, 3), 16)).toBeLessThan(parseInt(readCssVar(lightBlock, "--surface").slice(1, 3), 16));
    for (const [label, block, idle] of [
      [":root", lightBlock, idleLight],
      [':root[data-theme="dark"]', darkBlock, idleDark],
    ]) {
      expect(contrastRatio(readCssVar(block, "--text-1"), idle), `${label}: --text-1 on --card-idle-bg`).toBeGreaterThanOrEqual(4.5);
      expect(contrastRatio(readCssVar(block, "--text-2"), idle), `${label}: --text-2 on --card-idle-bg`).toBeGreaterThanOrEqual(4.5);
      expect(contrastRatio(readCssVar(block, "--text-3"), idle), `${label}: --text-3 on --card-idle-bg`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("defines flat 1px solid button, pill, segmented-tab, and brand-tile utilities without bevel or glow shadows", () => {
    const requiredSelectors = [
      ".btn-primary",
      ".btn-secondary",
      ".btn-soft-blue",
      ".btn-soft-emerald",
      ".btn-danger",
      ".btn-link-tile",
      ".seg-track",
      ".seg-tab",
      ".seg-tab-active",
      ".brand-tile-claude",
      ".brand-tile-gemini",
      ".brand-tile-codebuddy",
    ];
    for (const sel of requiredSelectors) {
      expect(styles).toContain(sel);
    }

    const buttonSection = styles.slice(styles.indexOf(".btn-primary"), styles.indexOf(".u-checkbox"));
    expect(buttonSection).not.toContain("inset 0 1px 0");
    expect(buttonSection).not.toContain("box-shadow:");
  });

  it("defaults first-run theme to dark (OLED) across theme-init.js and theme.ts", () => {
    expect(getStoredThemeMode()).toBe("dark");
    expect(themeInitScript).toContain('var mode = "dark"');
  });
});
