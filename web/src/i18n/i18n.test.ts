/// <reference types="vite/client" />
import { describe, expect, it } from "vitest";
import { hubVi } from "./vi";
import { hubEn } from "./en";
import { claudeVi, claudeEn } from "../providers/claude/i18n";
import { opencodeVi, opencodeEn } from "../providers/opencode/i18n";
import { cmdcodeVi, cmdcodeEn } from "../providers/cmdcode/i18n";
import { codebuddyVi, codebuddyEn } from "../providers/codebuddy/i18n";
import { chatgptVi, chatgptEn } from "../providers/chatgpt/i18n";
import { freekitVi, freekitEn } from "../providers/_shared/freekit/i18n";
import { geminiVi, geminiEn } from "../providers/gemini/i18n";
import { openrouterVi, openrouterEn } from "../providers/openrouter";
import { cloudflareVi, cloudflareEn } from "../providers/cloudflare";
import { nvidianimVi, nvidianimEn } from "../providers/nvidianim";

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;

function assertBilingualTable(name: string, vi: Record<string, string>, en: Record<string, string>) {
  const viKeys = Object.keys(vi).sort();
  const enKeys = Object.keys(en).sort();
  expect(viKeys, `${name} vi/en keys must match`).toEqual(enKeys);

  for (const k of viKeys) {
    const viVal = vi[k] ?? "";
    const enVal = en[k] ?? "";
    expect(viVal.trim().length, `${name}.vi[${k}] must be non-empty`).toBeGreaterThan(0);
    expect(enVal.trim().length, `${name}.en[${k}] must be non-empty`).toBeGreaterThan(0);
    expect(CJK_RE.test(viVal), `${name}.vi[${k}] contains CJK: ${viVal}`).toBe(false);
    expect(CJK_RE.test(enVal), `${name}.en[${k}] contains CJK: ${enVal}`).toBe(false);
  }
}

describe("i18n parity and zero-CJK guard", () => {
  it("hub translations have exact parity and zero CJK characters", () => {
    assertBilingualTable("hub", hubVi, hubEn);
  });

  it("claude translations have exact parity and zero CJK characters", () => {
    assertBilingualTable("claude", claudeVi, claudeEn);
  });

  it("opencode translations have exact parity and zero CJK characters", () => {
    assertBilingualTable("opencode", opencodeVi, opencodeEn);
  });

  it("cmdcode translations have exact parity and zero CJK characters", () => {
    assertBilingualTable("cmdcode", cmdcodeVi, cmdcodeEn);
  });

  it("codebuddy translations have exact parity, unique prefix, and zero CJK characters", () => {
    assertBilingualTable("codebuddy", codebuddyVi, codebuddyEn);
    for (const k of Object.keys(codebuddyVi)) {
      expect(k.startsWith("codebuddy."), `codebuddy key ${k} must start with codebuddy.`).toBe(true);
    }
  });

  it("chatgpt translations have exact parity, unique prefix, and zero CJK characters", () => {
    assertBilingualTable("chatgpt", chatgptVi, chatgptEn);
    for (const k of Object.keys(chatgptVi)) {
      expect(k.startsWith("chatgpt."), `chatgpt key ${k} must start with chatgpt.`).toBe(true);
    }
  });

  it("freekit shared translations have exact parity and zero CJK characters", () => {
    assertBilingualTable("freekit", freekitVi, freekitEn);
  });

  it("gemini, openrouter, cloudflare, and nvidianim translations have exact parity, unique prefixes, and zero CJK", () => {
    const providerTables = [
      { name: "gemini", prefix: "gemini.", vi: geminiVi, en: geminiEn },
      { name: "openrouter", prefix: "openrouter.", vi: openrouterVi, en: openrouterEn },
      { name: "cloudflare", prefix: "cloudflare.", vi: cloudflareVi, en: cloudflareEn },
      { name: "nvidianim", prefix: "nvidianim.", vi: nvidianimVi, en: nvidianimEn },
    ] as const;

    const seenKeys = new Set<string>();
    for (const table of providerTables) {
      assertBilingualTable(table.name, table.vi, table.en);
      for (const k of Object.keys(table.vi)) {
        expect(k.startsWith(table.prefix), `${table.name} key ${k} must start with ${table.prefix}`).toBe(true);
        expect(seenKeys.has(k), `duplicate key across modules: ${k}`).toBe(false);
        seenKeys.add(k);
      }
    }
  });

  it("every static t(\"...\") and labelKey reference across web/src exists in both vi and en dictionaries", () => {
    const srcRoot = new URL("..", import.meta.url);
    const sourceFiles = import.meta.glob("../**/*.{ts,tsx}", {
      eager: true,
      query: "?raw",
      import: "default",
    });
    expect(Object.keys(sourceFiles).length).toBeGreaterThan(0);

    const allVi: Record<string, string> = {
      ...hubVi,
      ...claudeVi,
      ...opencodeVi,
      ...cmdcodeVi,
      ...codebuddyVi,
      ...chatgptVi,
      ...freekitVi,
      ...geminiVi,
      ...openrouterVi,
      ...cloudflareVi,
      ...nvidianimVi,
    };
    const allEn: Record<string, string> = {
      ...hubEn,
      ...claudeEn,
      ...opencodeEn,
      ...cmdcodeEn,
      ...codebuddyEn,
      ...chatgptEn,
      ...freekitEn,
      ...geminiEn,
      ...openrouterEn,
      ...cloudflareEn,
      ...nvidianimEn,
    };

    const tCallRe = /(?:^|[^a-zA-Z0-9_$.])t\s*\(\s*(["'`])([a-zA-Z0-9_.-]+)\1/gm;
    const labelKeyRe = /\blabelKey:\s*(["'])([a-zA-Z0-9_.-]+)\1/g;

    const missingVi: string[] = [];
    const missingEn: string[] = [];

    for (const [file, content] of Object.entries(sourceFiles)) {
      if (file.includes("/__tests__/") || /\.test\./.test(file)) continue;
      if (typeof content !== "string") throw new Error(`Invalid source content: ${file}`);
      const rel = new URL(file, import.meta.url).pathname.slice(srcRoot.pathname.length).replace(/^\//, "");
      for (const re of [tCallRe, labelKeyRe]) {
        re.lastIndex = 0;
        let match: RegExpExecArray | null;
        while ((match = re.exec(content)) !== null) {
          const key = match[2];
          if (!key) continue;
          if (!(key in allVi)) missingVi.push(`${rel}: ${key}`);
          if (!(key in allEn)) missingEn.push(`${rel}: ${key}`);
        }
      }
    }

    expect(missingVi, `Missing vi i18n keys:\n${missingVi.join("\n")}`).toEqual([]);
    expect(missingEn, `Missing en i18n keys:\n${missingEn.join("\n")}`).toEqual([]);
  });
});
