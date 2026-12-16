/// <reference types="vite/client" />
import { describe, expect, it } from "vitest";
import type { DiffSegment, RtkFilterSummary } from "../../../types/compression";
import {
  localizeCavemanRuleDescription,
  localizeCompressionReason,
  localizeLanguagePackName,
  localizeRtkFilterDescription,
} from "../catalogI18n";
import {
  formatSavingsPct,
  groupRtkFiltersByCategory,
  parsePreservePatternsText,
  RTK_CATEGORY_ORDER,
  summarizeDiffSegments,
  toggleDisabledFilter,
  toggleStringListItem,
} from "../helpers";

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;
const STATUS_DOT_RE =
  /\brounded-full\b[^"`'\n]*(?:\bh-1\.5\b|\bh-2\b|\bw-1\.5\b|\bw-2\b)|(?:\bh-1\.5\b|\bh-2\b|\bw-1\.5\b|\bw-2\b)[^"`'\n]*\brounded-full\b/;
const RAW_TAILWIND_PALETTE_RE =
  /\b(?:bg|text|border|ring|from|to|via)-(?:blue|slate|gray|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|indigo|violet|purple|fuchsia|pink|rose)-\d{2,3}\b/;
const FORBIDDEN_SPARKLES_RE = /\bSparkles\b/;
const FORBIDDEN_ROUNDED_RE = /\b(?:rounded-full|rounded-2xl|rounded-3xl)\b/;

describe("compression UI DESIGN.md static compliance guard", () => {
  it("scans every web/src/pages/compression/*.tsx file for zero forbidden patterns and zero CJK", () => {
    const rawFiles = import.meta.glob("../*.tsx", {
      eager: true,
      query: "?raw",
      import: "default",
    });
    const entries = Object.entries(rawFiles).map(([path, content]) => ({
      filename: path.split("/").pop() ?? path,
      content: String(content),
    }));
    const tsxFiles = entries.map((entry) => entry.filename);

    expect(tsxFiles).toContain("HubCompressionPage.tsx");
    expect(tsxFiles).toContain("CompressionSettingsPanel.tsx");
    expect(tsxFiles).toContain("CompressionCombosPanel.tsx");
    expect(tsxFiles).toContain("CavemanPanel.tsx");
    expect(tsxFiles).toContain("RtkPanel.tsx");
    expect(tsxFiles).toContain("CompressionStudioPanel.tsx");

    for (const { filename, content } of entries) {
      expect(
        FORBIDDEN_SPARKLES_RE.test(content),
        `${filename} must not import or render Sparkles`,
      ).toBe(false);
      expect(
        STATUS_DOT_RE.test(content),
        `${filename} must not render circular status dots`,
      ).toBe(false);
      expect(
        FORBIDDEN_ROUNDED_RE.test(content),
        `${filename} must not use rounded-full/rounded-2xl/rounded-3xl`,
      ).toBe(false);
      expect(
        RAW_TAILWIND_PALETTE_RE.test(content),
        `${filename} must not use raw Tailwind palette color classes`,
      ).toBe(false);
      expect(
        CJK_RE.test(content),
        `${filename} must not contain CJK characters`,
      ).toBe(false);
    }
  });
});

describe("RTK filter grouping and toggle helpers", () => {
  it("groups filters immutably across all 9 RTK categories in canonical order", () => {
    const allNine: RtkFilterSummary[] = [
      { id: "shell-ls", name: "ls", description: "", category: "shell", priority: 10, source: "builtin", source_format: "json" },
      { id: "git-diff", name: "git diff", description: "", category: "git", priority: 50, source: "builtin", source_format: "json" },
      { id: "git-status", name: "git status", description: "", category: "git", priority: 80, source: "builtin", source_format: "json" },
      { id: "test-vitest", name: "vitest", description: "", category: "test", priority: 40, source: "builtin", source_format: "json" },
      { id: "build-tsc", name: "tsc", description: "", category: "build", priority: 30, source: "builtin", source_format: "json" },
      { id: "docker-build", name: "docker build", description: "", category: "docker", priority: 35, source: "builtin", source_format: "json" },
      { id: "pkg-npm", name: "npm install", description: "", category: "package", priority: 25, source: "builtin", source_format: "json" },
      { id: "cloud-aws", name: "aws cli", description: "", category: "cloud", priority: 20, source: "builtin", source_format: "json" },
      { id: "infra-tf", name: "terraform", description: "", category: "infra", priority: 15, source: "builtin", source_format: "json" },
      { id: "gen-log", name: "generic log", description: "", category: "generic", priority: 5, source: "builtin", source_format: "json" },
    ];

    const snapshot = JSON.stringify(allNine);
    const grouped = groupRtkFiltersByCategory(allNine);

    expect(JSON.stringify(allNine)).toBe(snapshot);
    expect(grouped.map((g) => g.category)).toEqual([...RTK_CATEGORY_ORDER]);
    // Within git category, higher priority comes first
    expect(grouped[0]?.filters.map((f) => f.id)).toEqual(["git-status", "git-diff"]);
  });

  it("toggles disabled filters immutably with normalization and deduplication", () => {
    const initial = ["git-diff", "npm-install"];
    const added = toggleDisabledFilter(initial, "Docker-Build");
    expect(added).toEqual(["git-diff", "npm-install", "docker-build"]);
    expect(initial).toEqual(["git-diff", "npm-install"]);

    const removed = toggleDisabledFilter(added, "GIT-DIFF");
    expect(removed).toEqual(["npm-install", "docker-build"]);

    expect(toggleDisabledFilter(undefined, "test-jest")).toEqual(["test-jest"]);
  });
});

describe("diff segment summarization and text list helpers", () => {
  it("counts added, removed, and unchanged segments and characters accurately", () => {
    const segments: DiffSegment[] = [
      { type: "equal", text: "Fix " },
      { type: "removed", text: "the really verbose " },
      { type: "added", text: "auth " },
      { type: "equal", text: "handler" },
      { type: "removed", text: " please" },
    ];

    expect(summarizeDiffSegments(segments)).toEqual({
      added: 1,
      removed: 2,
      unchanged: 2,
      addedChars: 5,
      removedChars: 26,
      unchangedChars: 11,
    });
    expect(summarizeDiffSegments([])).toEqual({
      added: 0,
      removed: 0,
      unchanged: 0,
      addedChars: 0,
      removedChars: 0,
      unchangedChars: 0,
    });
  });

  it("handles preserve patterns case-sensitively, toggles role lists with minLength, and formats savings", () => {
    expect(parsePreservePatternsText("  \\bAPI_KEY\\b \n\n\\bAPI_KEY\\b\n[a-z]+\n")).toEqual([
      "\\bAPI_KEY\\b",
      "[a-z]+",
    ]);
    expect(toggleStringListItem(["user"], "user", 1)).toEqual(["user"]);
    expect(toggleStringListItem(["user"], "assistant", 1)).toEqual(["user", "assistant"]);
    expect(toggleStringListItem(["user", "assistant"], "user", 1)).toEqual(["assistant"]);
    expect(formatSavingsPct(23.456)).toBe("23.5%");
    expect(formatSavingsPct(Number.NaN)).toBe("0.0%");
  });
});

describe("compression catalog VI localization coverage", () => {
  it("translates every embedded Caveman rule (49 EN + 30 VI) and every embedded RTK filter (56) into Vietnamese", () => {
    const rulePacks = import.meta.glob<{
      language: string;
      rules: Array<{ name: string; description: string }>;
    }>("../../../../../internal/compression/rules/*/*.json", {
      eager: true,
      import: "default",
    });

    const missingRules: string[] = [];
    let totalRules = 0;
    for (const [path, pack] of Object.entries(rulePacks)) {
      for (const rule of pack.rules) {
        totalRules += 1;
        const viDesc = localizeCavemanRuleDescription(rule.name, "__MISSING__", "vi");
        if (viDesc === "__MISSING__" || !viDesc.trim()) {
          missingRules.push(`${path}:${rule.name}`);
        }
        expect(localizeCavemanRuleDescription(rule.name, rule.description, "en")).toBe(
          rule.description,
        );
      }
    }

    expect(totalRules).toBe(79);
    expect(missingRules).toEqual([]);

    const rtkFilters = import.meta.glob<{ id: string; description: string }>(
      "../../../../../internal/compression/rtk_filters/*.json",
      { eager: true, import: "default" },
    );

    const missingFilters: string[] = [];
    let totalFilters = 0;
    for (const spec of Object.values(rtkFilters)) {
      totalFilters += 1;
      const viDesc = localizeRtkFilterDescription(spec.id, "__MISSING__", "vi");
      if (viDesc === "__MISSING__" || !viDesc.trim()) {
        missingFilters.push(spec.id);
      }
      expect(localizeRtkFilterDescription(spec.id, spec.description, "en")).toBe(
        spec.description,
      );
    }

    expect(totalFilters).toBe(56);
    expect(missingFilters).toEqual([]);
    expect(localizeLanguagePackName("en", "EN", "vi")).toBe("Tiếng Anh");
    expect(localizeLanguagePackName("vi", "VI", "vi")).toBe("Tiếng Việt");
    expect(localizeCompressionReason("fidelity_gate", "vi")).toBe("Không đạt ngưỡng bảo toàn");
  });
});
