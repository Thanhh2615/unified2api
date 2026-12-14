import type { FreeKitLogEntry } from "./types";

interface DiagnosticRow {
  time: string;
  level: string;
  message: string;
}

export function mapDiagnosticLogs(providerId: "chatgpt" | "codebuddy", rows: readonly DiagnosticRow[]): FreeKitLogEntry[] {
  const occurrences = new Map<string, number>();
  return rows.map((row) => {
    const key = JSON.stringify([row.time, row.level, row.message]);
    const occurrence = occurrences.get(key) ?? 0;
    occurrences.set(key, occurrence + 1);
    return {
      id: `${key}:${occurrence}`,
      time: row.time,
      provider_id: providerId,
      protocol: providerId,
      model: "",
      status: 0,
      level: row.level.toLowerCase(),
      latency_ms: 0,
      hops: 1,
      key_name: row.level,
      error: row.level.toLowerCase() === "error" ? row.message : undefined,
      detail: row.message,
    };
  });
}

export function replaceDiagnosticSnapshot(
  previous: readonly FreeKitLogEntry[],
  incoming: readonly FreeKitLogEntry[],
  refreshedProviders: readonly string[],
): FreeKitLogEntry[] {
  const refreshed = new Set(refreshedProviders);
  return [...previous.filter((entry) => !refreshed.has(entry.provider_id)), ...incoming];
}
