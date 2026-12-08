import { describe, expect, it } from "vitest";
import { hubVi } from "./vi";
import { hubEn } from "./en";
import { claudeVi, claudeEn } from "../providers/claude/i18n";
import { opencodeVi, opencodeEn } from "../providers/opencode/i18n";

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
});
