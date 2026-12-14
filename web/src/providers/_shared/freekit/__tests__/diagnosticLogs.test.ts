import { describe, expect, it } from "vitest";
import { mapDiagnosticLogs, replaceDiagnosticSnapshot } from "../diagnosticLogs";

describe("diagnostic log snapshots", () => {
  it("keeps a log identity when earlier rows disappear", () => {
    const first = { time: "2026-01-01T00:00:00Z", level: "info", message: "first" };
    const second = { time: "2026-01-01T00:00:01Z", level: "warn", message: "limited" };
    const before = mapDiagnosticLogs("chatgpt", [first, second]);
    const after = mapDiagnosticLogs("chatgpt", [second]);
    expect(before[1]?.id).toBe(after[0]?.id);
    expect(after[0]?.status).toBe(0);
    expect(after[0]?.level).toBe("warn");
  });

  it("replaces successful provider snapshots without erasing other providers", () => {
    const row = { time: "2026-01-01T00:00:00Z", level: "info", message: "same" };
    const old = [...mapDiagnosticLogs("chatgpt", [row, row]), ...mapDiagnosticLogs("codebuddy", [row])];
    const fresh = mapDiagnosticLogs("chatgpt", [row]);
    const result = replaceDiagnosticSnapshot(old, fresh, ["chatgpt"]);
    expect(result.filter((entry) => entry.provider_id === "chatgpt")).toHaveLength(1);
    expect(result.filter((entry) => entry.provider_id === "codebuddy")).toHaveLength(1);
  });

  it("preserves duplicate rows within one snapshot", () => {
    const row = { time: "2026-01-01T00:00:00Z", level: "info", message: "same" };
    const result = mapDiagnosticLogs("codebuddy", [row, row]);
    expect(result).toHaveLength(2);
    expect(result[0]?.id).not.toBe(result[1]?.id);
  });
});
