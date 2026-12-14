import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const styles = readFileSync(new URL("./tokens.css", import.meta.url), "utf8");
const mirrorStage = readFileSync(
  new URL("../components/MirrorStage.tsx", import.meta.url),
  "utf8",
);

// Match the class token, not a longer class name that merely starts with it.
const MIRROR_VIEWPORT_RE = /className="mirror-viewport(?=[" ])/;
const MIRROR_CONTENT_RE = /className="mirror-content(?=[" ])/;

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
