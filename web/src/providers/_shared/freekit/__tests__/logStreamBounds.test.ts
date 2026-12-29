import { describe, expect, it } from "vitest";
import { buildOpenCodeLogsUrl } from "../../../opencode/api";
import type { FreeKitLogEntry } from "../types";
import {
  collectUnseenOpenCodeEvents,
  filterChangedFreeKitEntries,
  filterUnseenOpenCodeEvents,
  getOpenCodeLogEventKey,
  mapOpenCodeLogs,
  markOpenCodeEventsSeen,
  nextOpenCodePollCursor,
  resolveOpenCodeCursorOnRestart,
} from "../diagnosticLogs";

const LARGE_BODY = "x".repeat(64 * 1024);

describe("opencode log payload bounds", () => {
  it("bounds mapped detail and payload when request bodies are huge", () => {
    const events = Array.from({ length: 200 }, (_, index) => ({
      sequence: index + 1,
      time: "2026-12-15T09:10:00Z",
      level: "DEBUG",
      component: "upstream",
      event: "upstream_request_body",
      message: "outbound upstream request body",
      fields: {
        model: "minimax-m2.5-free",
        bytes: 450685,
        truncated: true,
        body: LARGE_BODY,
      },
    }));

    const entries = mapOpenCodeLogs(events);
    const retainedChars = entries.reduce(
      (total, entry) => total + (entry.detail?.length ?? 0) + (entry.payload?.length ?? 0),
      0,
    );

    expect(entries[0]?.detail).toContain("bytes=450685");
    expect(entries[0]?.detail).toContain("truncated=true");
    expect(entries[0]?.detail?.length).toBeLessThan(2048);
    expect(entries[0]?.payload).toContain('"bytes": 450685');
    expect(entries[0]?.payload?.length).toBeLessThan(16 * 1024);
    expect(retainedChars).toBeLessThan(4 * 1024 * 1024);
  });

  it("selects only events that were not mapped yet", () => {
    const events = Array.from({ length: 200 }, (_, index) => ({
      sequence: index + 1,
      time: "2026-12-15T09:10:00Z",
      level: "info",
      message: `event ${index + 1}`,
    }));
    const seen = new Set(events.slice(0, 199).map(getOpenCodeLogEventKey));

    const fresh = filterUnseenOpenCodeEvents(events, seen);

    expect(fresh).toHaveLength(1);
    expect(fresh[0]?.sequence).toBe(200);
  });

  it("treats reused sequences after a restart as new events", () => {
    const beforeRestart = {
      sequence: 7,
      time: "2026-12-15T09:10:00Z",
      level: "info",
      message: "event",
    };
    const afterRestart = {
      sequence: 7,
      time: "2026-12-15T10:00:00Z",
      level: "info",
      message: "event",
    };
    const seen = new Set([getOpenCodeLogEventKey(beforeRestart)]);

    expect(filterUnseenOpenCodeEvents([beforeRestart], seen)).toHaveLength(0);
    expect(filterUnseenOpenCodeEvents([afterRestart], seen)).toHaveLength(1);
  });

  it("builds incremental opencode log urls with an after cursor", () => {
    expect(buildOpenCodeLogsUrl()).toBe("/api/providers/opencode/logs?limit=200");
    expect(buildOpenCodeLogsUrl(50)).toBe("/api/providers/opencode/logs?limit=50");
    expect(buildOpenCodeLogsUrl(200, 42)).toBe(
      "/api/providers/opencode/logs?limit=200&after=42",
    );
    expect(buildOpenCodeLogsUrl(200, 0)).toBe("/api/providers/opencode/logs?limit=200");
  });

  it("keeps the seen-key set bounded and still returns fresh events", () => {
    const seen = new Set<string>();
    for (let index = 0; index < 100; index += 1) seen.add(`old-${index}`);
    const events = [
      { sequence: 1, time: "2026-12-15T10:00:00Z", level: "info", message: "fresh" },
    ];

    const fresh = collectUnseenOpenCodeEvents(events, seen, 50);

    expect(fresh).toHaveLength(1);
    expect(seen.size).toBeLessThan(100);
    expect(seen.has(getOpenCodeLogEventKey(events[0]!))).toBe(true);
    expect(collectUnseenOpenCodeEvents(events, seen, 50)).toHaveLength(0);
  });

  it("caps total detail even when an event carries many fields", () => {
    const fields: Record<string, string> = {};
    for (let index = 0; index < 40; index += 1) {
      fields[`field_${index}`] = "y".repeat(500);
    }

    const [entry] = mapOpenCodeLogs([
      {
        sequence: 1,
        time: "2026-12-15T09:10:00Z",
        level: "info",
        message: "z".repeat(2000),
        fields,
      },
    ]);

    expect(entry?.detail?.length).toBeLessThanOrEqual(1900);
  });

  it("enforces payload hard cap including truncation marker", () => {
    const [entry] = mapOpenCodeLogs([
      {
        sequence: 2,
        time: "2026-12-15T09:10:00Z",
        level: "DEBUG",
        message: "body",
        fields: { body: LARGE_BODY },
      },
    ]);

    expect(entry?.payload?.length).toBeLessThanOrEqual(8 * 1024);
    expect(entry?.payload).toContain("…[+");
  });

  it("marks seen keys only when explicitly committed after mapping", () => {
    const events = [
      { sequence: 9, time: "2026-12-15T10:00:00Z", level: "info", message: "one" },
    ];
    const seen = new Set<string>();
    const fresh = filterUnseenOpenCodeEvents(events, seen);
    expect(fresh).toHaveLength(1);
    expect(seen.size).toBe(0);
    markOpenCodeEventsSeen(fresh, seen);
    expect(filterUnseenOpenCodeEvents(events, seen)).toHaveLength(0);
  });

  it("re-enqueues freekit rows when an upsert changes their state", () => {
    const base: FreeKitLogEntry = {
      id: "req-1",
      time: "2026-12-15T09:10:00Z",
      provider_id: "claude",
      model: "m",
      status: 0,
      level: "info",
      latency_ms: 0,
      detail: "pending",
    };
    const seen = new Map<string, string>();

    expect(filterChangedFreeKitEntries([base], seen)).toHaveLength(1);
    expect(filterChangedFreeKitEntries([{ ...base }], seen)).toHaveLength(0);
    expect(filterChangedFreeKitEntries([{ ...base, status: 200, latency_ms: 42 }], seen)).toHaveLength(1);
    expect(filterChangedFreeKitEntries([], seen)).toHaveLength(0);
    expect(filterChangedFreeKitEntries([{ ...base }], seen)).toHaveLength(1);
  });

  it("resets and advances the poll cursor across a sequence restart", () => {
    const events = [1, 2, 3].map((sequence) => ({
      sequence,
      time: "2026-12-15T10:00:00Z",
      level: "info",
      message: `event ${sequence}`,
    }));

    expect(nextOpenCodePollCursor(0, events)).toBe(3);
    expect(nextOpenCodePollCursor(10, [])).toBe(10);
    expect(nextOpenCodePollCursor(10, [{ ...events[0]!, sequence: 11 }])).toBe(11);
    expect(nextOpenCodePollCursor(1500, events)).toBe(3);
    expect(resolveOpenCodeCursorOnRestart(1500, events)).toBe(0);
    expect(resolveOpenCodeCursorOnRestart(3, events)).toBe(0);
  });
});
