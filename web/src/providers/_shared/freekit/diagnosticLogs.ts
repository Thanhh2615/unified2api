import { formatNumber, formatTimeOnly } from "../../../lib/format";
import type { ClaudeAPILog } from "../../claude/types";
import type { CmdCodeLogEntry } from "../../cmdcode/types";
import type { GeminiRequestLog, GeminiSystemLog } from "../../gemini/types";
import type { OpenCodeLogEvent } from "../../opencode/types";
import type { FreeKitLogEntry, UnifiedLogStatusFilter } from "./types";

interface DiagnosticRow {
  time: string;
  level: string;
  message: string;
}

export type LogBadgeTone = "ok" | "warn" | "bad" | "neutral";

export function normalizeLogLevel(level: string | undefined | null): string {
  return (level ?? "").trim().toLowerCase();
}

function extractFieldToken(text: string, key: string): string {
  const re = new RegExp(`(?:^|\\s|\\[)${key}=(?:"([^"]+)"|([^\\s\\]|,]+))`, "i");
  const match = text.match(re);
  return (match?.[1] ?? match?.[2] ?? "").trim();
}

function extractNumericToken(text: string, patterns: readonly RegExp[]): number {
  for (const re of patterns) {
    const match = text.match(re);
    const num = Number(match?.[1]);
    if (Number.isInteger(num) && num >= 100 && num <= 599) {
      return num;
    }
  }
  return 0;
}

function resolveTimestamp(ts: unknown, fallbackTime?: string): string {
  if (typeof ts === "string") {
    const trimmed = ts.trim();
    if (trimmed && Number.isFinite(Date.parse(trimmed))) {
      return trimmed;
    }
  }
  if (typeof ts === "number" && Number.isFinite(ts) && ts > 0) {
    const ms = ts > 1e12 ? ts : ts * 1000;
    const d = new Date(ms);
    if (Number.isFinite(d.getTime())) {
      return d.toISOString();
    }
  }
  const fb = (fallbackTime ?? "").trim();
  if (fb) return fb;
  return "";
}

function parseGeminiStatusCode(raw: number | string | undefined): number {
  if (typeof raw === "number" && Number.isFinite(raw)) return raw;
  const normalized = String(raw ?? "").trim().toLowerCase();
  if (!normalized) return 0;
  if (normalized === "ok") return 200;
  if (normalized === "fail" || normalized === "error") return 500;
  const parsed = Number(normalized);
  return Number.isFinite(parsed) ? parsed : 0;
}

function inferTextLogLevel(line: string): string {
  const explicit = extractFieldToken(line, "level").toLowerCase();
  if (explicit) return explicit;
  const lower = line.toLowerCase();
  if (
    /\b(error|failed|failure|fatal|panic)\b/.test(lower) ||
    /(^|[^0-9#])(401|403|5\d\d)([^0-9]|$)/.test(line)
  ) {
    return "error";
  }
  if (
    /\b(warn|warning|retry|failing over|rate.?limit|cooldown)\b/.test(lower) ||
    /(^|[^0-9#])429([^0-9]|$)/.test(line)
  ) {
    return "warn";
  }
  if (/\bdebug\b/.test(lower)) {
    return "debug";
  }
  return "info";
}

function inferCmdCodeProtocol(line: string): string {
  const lower = line.toLowerCase();
  if (lower.includes("anthropic")) return "/v1/messages";
  if (lower.includes("responses")) return "/v1/responses";
  if (lower.includes("chat")) return "/v1/chat/completions";
  if (lower.includes("quota")) return "quota";
  if (lower.includes("oauth")) return "oauth";
  if (lower.includes("model")) return "models";
  return "cmdcode";
}

const MAX_INLINE_FIELD_CHARS = 160;
const MAX_LOG_ERROR_CHARS = 1024;
const MAX_LOG_MESSAGE_CHARS = 1024;
const MAX_LOG_DETAIL_CHARS = 1900;
const MAX_LOG_PAYLOAD_CHARS = 8 * 1024;
export const MAX_LOG_SEEN_KEYS = 4096;

function truncateLogText(text: string, maxLength: number): string {
  if (text.length <= maxLength) return text;
  if (maxLength <= 0) return "";
  let suffix = `…[+${text.length - maxLength}]`;
  if (suffix.length >= maxLength) return text.slice(0, maxLength);
  let keep = maxLength - suffix.length;
  suffix = `…[+${text.length - keep}]`;
  if (keep + suffix.length > maxLength) {
    keep = Math.max(0, maxLength - suffix.length);
  }
  return `${text.slice(0, keep)}${suffix}`;
}

function formatInlineFields(fields: Record<string, unknown> | undefined): string {
  if (!fields) return "";
  const entries = Object.entries(fields);
  if (entries.length === 0) return "";
  return entries
    .map(([key, val]) => {
      if (val === null || val === undefined) return `${key}=null`;
      if (typeof val === "string") {
        return `${key}=${truncateLogText(val, MAX_INLINE_FIELD_CHARS)}`;
      }
      if (typeof val === "number" || typeof val === "boolean") return `${key}=${String(val)}`;
      return `${key}=${truncateLogText(JSON.stringify(val) ?? "", MAX_INLINE_FIELD_CHARS)}`;
    })
    .join(" ");
}

function readStringField(fields: Record<string, unknown> | undefined, key: string): string {
  if (!fields) return "";
  const val = fields[key];
  return typeof val === "string" ? val.trim() : "";
}

function readNumberField(fields: Record<string, unknown> | undefined, key: string): number {
  if (!fields) return 0;
  const val = fields[key];
  return typeof val === "number" && Number.isFinite(val) ? val : 0;
}

export function formatLogTime(raw: string | number | undefined | null, locale = "vi-VN"): string {
  if (typeof raw === "number") {
    if (!Number.isFinite(raw) || raw <= 0) return "—";
    return formatTimeOnly(raw > 1e12 ? raw / 1000 : raw, locale);
  }
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return "—";
  if (/^\d{10,13}$/.test(trimmed)) {
    const num = Number(trimmed);
    return formatTimeOnly(num > 1e12 ? num / 1000 : num, locale);
  }
  const formatted = formatTimeOnly(trimmed, locale);
  if (formatted !== "—") return formatted;
  return /^\d{2}:\d{2}:\d{2}/.test(trimmed) ? trimmed.slice(0, 8) : trimmed;
}

export function truncateLogLine(raw: string | undefined | null, maxLength = 160): string {
  const collapsed = (raw ?? "").replace(/\s+/g, " ").trim();
  if (!collapsed) return "—";
  if (maxLength <= 1) return collapsed.slice(0, Math.max(0, maxLength));
  if (collapsed.length <= maxLength) return collapsed;
  return `${collapsed.slice(0, maxLength - 1).trimEnd()}…`;
}

export function formatLogSummary(entry: FreeKitLogEntry, maxLength = 160): string {
  const candidate =
    entry.error ||
    entry.detail ||
    entry.trace?.[0] ||
    entry.payload ||
    (entry.status > 0 ? `HTTP ${entry.status}` : "");
  return truncateLogLine(candidate, maxLength);
}

export function getLogEntryKey(entry: FreeKitLogEntry, fallbackIndex = 0): string {
  const idPart = entry.id ?? entry.seq ?? entry.sequence ?? `${entry.time}:${entry.model}:${fallbackIndex}`;
  return `${entry.provider_id}:${String(idPart)}`;
}

export function getLogEntryBadgeTone(entry: FreeKitLogEntry): LogBadgeTone {
  const lvl = normalizeLogLevel(entry.level);
  if (lvl === "error") return "bad";
  if (lvl === "warn" || lvl === "warning") return "warn";

  if (entry.status > 0) {
    if (entry.status >= 500 || entry.status < 200 || entry.status === 401 || entry.status === 403) {
      return "bad";
    }
    if (entry.status >= 400) {
      return "warn";
    }
    if ((entry.hops ?? 1) > 1) {
      return "warn";
    }
    return "ok";
  }

  if (entry.error) return "bad";
  return "neutral";
}

export function matchesLogStatusFilter(
  entry: FreeKitLogEntry,
  filter: UnifiedLogStatusFilter,
): boolean {
  if (filter === "all") return true;
  const lvl = normalizeLogLevel(entry.level);
  const isFailureOrWarn =
    lvl === "error" ||
    lvl === "warn" ||
    lvl === "warning" ||
    entry.status >= 400 ||
    (entry.status > 0 && entry.status < 200) ||
    Boolean(entry.error);

  if (filter === "errors") {
    return isFailureOrWarn;
  }
  if (entry.status > 0) {
    return entry.status >= 200 && entry.status < 300 && !isFailureOrWarn;
  }
  return !isFailureOrWarn;
}

export function mapDiagnosticLogs(
  providerId: "chatgpt" | "codebuddy",
  rows: readonly DiagnosticRow[],
): FreeKitLogEntry[] {
  const occurrences = new Map<string, number>();
  return rows.map((row) => {
    const level = normalizeLogLevel(row.level) || "info";
    const key = JSON.stringify([row.time, row.level, row.message]);
    const occurrence = occurrences.get(key) ?? 0;
    occurrences.set(key, occurrence + 1);
    const model = extractFieldToken(row.message, "model");
    const account = extractFieldToken(row.message, "account");
    return {
      id: `${key}:${occurrence}`,
      time: row.time,
      provider_id: providerId,
      protocol: providerId,
      model,
      status: 0,
      level,
      latency_ms: 0,
      hops: 1,
      key_name: account || undefined,
      error: level === "error" ? row.message : undefined,
      detail: row.message,
    };
  });
}

export function mapClaudeLogs(
  rows: readonly ClaudeAPILog[],
  locale = "en-US",
): FreeKitLogEntry[] {
  return rows.map((row) => {
    const status = row.status_code || (row.success ? 200 : 500);
    const accountLabel = row.account || "pool";
    const tokSummary = `${formatNumber(row.input_tokens, locale)} in / ${formatNumber(row.output_tokens, locale)} out`;
    const trace = [
      `Endpoint: ${row.endpoint || "—"} (${row.stream ? "stream" : "sync"})`,
      `Model: ${row.model || "—"}`,
      `Account: ${accountLabel}`,
      `Status: HTTP ${status}${row.success ? "" : " (failed)"}`,
      `Tokens: ${tokSummary}${row.thinking_tokens ? ` · ${formatNumber(row.thinking_tokens, locale)} think` : ""}`,
      `Timing: TTFT ${row.first_token_ms} ms · Total ${row.duration_ms} ms · ${Number(row.tps || 0).toFixed(1)} TPS`,
      ...(row.error ? [`Error: ${row.error}`] : []),
    ];
    return {
      id: `cl-${row.id}`,
      time: row.created_at,
      provider_id: "claude",
      protocol: row.endpoint,
      model: row.model,
      status,
      latency_ms: row.duration_ms,
      hops: 1,
      key_name: row.account || undefined,
      error: row.error || undefined,
      detail: row.error || `Account ${accountLabel} · ${row.endpoint} (${tokSummary})`,
      trace,
    };
  });
}

export function mapGeminiSystemLogs(rows: readonly GeminiSystemLog[]): FreeKitLogEntry[] {
  return rows.map((row) => {
    const level = normalizeLogLevel(row.level) || "info";
    const source = (row.source || "gemini").trim();
    const model = extractFieldToken(row.message, "model");
    return {
      id: `gm-sys-${row.id}`,
      time: resolveTimestamp(row.ts, row.time),
      provider_id: "gemini",
      protocol: source,
      model,
      status: 0,
      level,
      latency_ms: 0,
      hops: 1,
      key_name: source,
      error: level === "error" ? row.message : undefined,
      detail: row.message,
      ...(row.raw && row.raw !== row.message ? { payload: row.raw } : {}),
    };
  });
}

export function mapGeminiRequestLogs(
  rows: readonly GeminiRequestLog[],
  locale = "en-US",
): FreeKitLogEntry[] {
  return rows.map((row) => {
    const status = parseGeminiStatusCode(row.status);
    const accountLabel = row.account_label || (row.account_id ? `#${row.account_id}` : "anon");
    const proxyLabel = row.proxy_name || "direct";
    const tokSummary = `${formatNumber(row.prompt_tokens, locale)} in / ${formatNumber(row.output_tokens, locale)} out`;
    const mismatch = Boolean(row.upstream_model && row.upstream_model !== row.model);
    const modelLabel = mismatch ? `${row.model} -> ${row.upstream_model}` : row.model || row.upstream_model || "";
    const trace = [
      `Endpoint: ${row.endpoint || "/v1/chat/completions"} (${row.stream ? "stream" : "sync"})`,
      `Model: ${row.model || "—"}${mismatch ? ` (upstream: ${row.upstream_model})` : ""}`,
      `Account: ${accountLabel} · Proxy: ${proxyLabel}`,
      `Status: HTTP ${status || "—"}`,
      `Timing: TTFB ${row.ttfb_ms} ms · Total ${row.total_ms} ms`,
      `Tokens: ${tokSummary} · Chars: ${formatNumber(row.prompt_chars, locale)} / ${formatNumber(row.response_chars, locale)}`,
      ...(row.error ? [`Error: ${row.error}`] : []),
    ];
    return {
      id: `gm-req-${row.id}`,
      time: resolveTimestamp(row.ts),
      provider_id: "gemini",
      protocol: row.endpoint || "/v1/chat/completions",
      model: modelLabel,
      status,
      latency_ms: row.total_ms || row.ttfb_ms || 0,
      hops: 1,
      key_name: accountLabel,
      quota_group: proxyLabel,
      error: row.error || undefined,
      detail: row.error || `${accountLabel} · ${row.endpoint || "gemini"} (${tokSummary})`,
      trace,
    };
  });
}

export function mapCmdCodeLogs(rows: readonly CmdCodeLogEntry[]): FreeKitLogEntry[] {
  return rows.map((row) => {
    const cleanLine = row.line.replace(/^\[CmdCode\]\s*/i, "").trim();
    const level = inferTextLogLevel(cleanLine);
    const status = extractNumericToken(cleanLine, [
      /\bstatus[=:\s]+(\d{3})\b/i,
      /\bHTTP\s+(\d{3})\b/i,
      /\bunexpected status\s+(\d{3})\b/i,
    ]);
    const model = extractFieldToken(cleanLine, "model");
    const accountMatch = cleanLine.match(/(?:\[Account=([^\]]+)\]|Account\s+"?([^"\s]+)"?)/i);
    const account = (accountMatch?.[1] ?? accountMatch?.[2] ?? "").trim();

    return {
      id: `cc-${row.seq}`,
      seq: row.seq,
      time: row.time,
      provider_id: "cmdcode",
      protocol: inferCmdCodeProtocol(cleanLine),
      model,
      status,
      level,
      latency_ms: 0,
      hops: 1,
      key_name: account || undefined,
      error: level === "error" ? cleanLine : undefined,
      detail: cleanLine || row.line,
      payload: row.line !== cleanLine ? row.line : undefined,
    };
  });
}

export function mapOpenCodeLogs(events: readonly OpenCodeLogEvent[]): FreeKitLogEntry[] {
  return events.map((ev) => {
    const level = normalizeLogLevel(ev.level) || "info";
    const fieldsInline = formatInlineFields(ev.fields);
    const model = readStringField(ev.fields, "model");
    const keyName =
      readStringField(ev.fields, "key_id") ||
      readStringField(ev.fields, "channel") ||
      ev.component ||
      "";
    const tier = readStringField(ev.fields, "tier");
    const status = readNumberField(ev.fields, "status");
    const durationMs = readNumberField(ev.fields, "duration_ms");
    const attempt = readNumberField(ev.fields, "attempt") || 1;
    const fieldError = truncateLogText(readStringField(ev.fields, "error"), MAX_LOG_ERROR_CHARS);
    const message = truncateLogText(ev.message, MAX_LOG_MESSAGE_CHARS);
    const error = level === "error" ? fieldError || message : fieldError || undefined;
    const hasFields = Boolean(ev.fields && Object.keys(ev.fields).length > 0);
    const detail = truncateLogText(
      fieldsInline ? `${message} · ${fieldsInline}` : message,
      MAX_LOG_DETAIL_CHARS,
    );

    return {
      id: `oc-${ev.sequence > 0 ? ev.sequence : `${ev.time}:${ev.message}`}`,
      seq: ev.sequence > 0 ? ev.sequence : undefined,
      sequence: ev.sequence > 0 ? ev.sequence : undefined,
      time: ev.time,
      provider_id: "opencode",
      protocol: ev.component || ev.event || "core",
      model,
      status,
      level,
      latency_ms: durationMs,
      hops: attempt,
      key_name: keyName || undefined,
      quota_group: tier || undefined,
      error,
      detail,
      payload: hasFields
        ? truncateLogText(JSON.stringify(ev.fields, null, 2), MAX_LOG_PAYLOAD_CHARS)
        : undefined,
    };
  });
}

export function getOpenCodeLogEventKey(ev: OpenCodeLogEvent): string {
  if (typeof ev.sequence === "number" && ev.sequence > 0) {
    return `oc-${ev.sequence}:${ev.time}`;
  }
  return `oc-${ev.time}:${ev.message}`;
}

export function filterUnseenOpenCodeEvents(
  events: readonly OpenCodeLogEvent[],
  seenKeys: ReadonlySet<string>,
): OpenCodeLogEvent[] {
  return events.filter((ev) => !seenKeys.has(getOpenCodeLogEventKey(ev)));
}

export function getFreeKitLogEntryKey(entry: FreeKitLogEntry): string {
  return `${getLogEntryKey(entry)}:${entry.time ?? ""}`;
}

export function getFreeKitLogEntrySignature(entry: FreeKitLogEntry): string {
  const detail = entry.detail ?? "";
  const error = entry.error ?? "";
  return [
    entry.status,
    normalizeLogLevel(entry.level),
    entry.latency_ms,
    entry.hops ?? 1,
    entry.time ?? "",
    error.length,
    error.slice(0, 256),
    detail.length,
    detail.slice(0, 256),
  ].join("|");
}

export function filterChangedFreeKitEntries(
  entries: readonly FreeKitLogEntry[],
  seenSignatures: Map<string, string>,
  maxSeenKeys = MAX_LOG_SEEN_KEYS,
): FreeKitLogEntry[] {
  if (entries.length === 0) {
    seenSignatures.clear();
    return [];
  }
  if (seenSignatures.size > maxSeenKeys) seenSignatures.clear();
  const changed = entries.filter((entry) => {
    const key = getFreeKitLogEntryKey(entry);
    const signature = getFreeKitLogEntrySignature(entry);
    if (seenSignatures.get(key) === signature) return false;
    seenSignatures.set(key, signature);
    return true;
  });
  return changed;
}

export function resolveOpenCodeCursorOnRestart(
  cursor: number,
  events: readonly OpenCodeLogEvent[],
): number {
  if (cursor <= 0 || events.length === 0) return cursor;
  for (const event of events) {
    if (event.sequence > 0 && event.sequence <= cursor) return 0;
  }
  return cursor;
}

export function nextOpenCodePollCursor(
  cursor: number,
  events: readonly OpenCodeLogEvent[],
): number {
  if (events.length === 0) return cursor;
  let next = resolveOpenCodeCursorOnRestart(cursor, events);
  for (const event of events) {
    if (event.sequence > next) next = event.sequence;
  }
  return next;
}

export function markOpenCodeEventsSeen(
  events: readonly OpenCodeLogEvent[],
  seenKeys: Set<string>,
  maxSeenKeys = MAX_LOG_SEEN_KEYS,
): void {
  if (events.length === 0) return;
  if (seenKeys.size > maxSeenKeys) seenKeys.clear();
  for (const ev of events) seenKeys.add(getOpenCodeLogEventKey(ev));
}

export function collectUnseenOpenCodeEvents(
  events: readonly OpenCodeLogEvent[],
  seenKeys: Set<string>,
  maxSeenKeys = MAX_LOG_SEEN_KEYS,
): OpenCodeLogEvent[] {
  if (events.length === 0) return [];
  if (seenKeys.size > maxSeenKeys) seenKeys.clear();
  const fresh = filterUnseenOpenCodeEvents(events, seenKeys);
  markOpenCodeEventsSeen(fresh, seenKeys, maxSeenKeys);
  return fresh;
}

export function replaceDiagnosticSnapshot(
  previous: readonly FreeKitLogEntry[],
  incoming: readonly FreeKitLogEntry[],
  refreshedProviders: readonly string[],
): FreeKitLogEntry[] {
  const refreshed = new Set(refreshedProviders);
  return [...previous.filter((entry) => !refreshed.has(entry.provider_id)), ...incoming];
}

export interface LogClearWatermark {
  readonly clearedAtMs: number;
  readonly clearedKeys: ReadonlySet<string>;
}

export function filterEntriesAfterClear(
  entries: readonly FreeKitLogEntry[],
  watermark: LogClearWatermark | null,
): FreeKitLogEntry[] {
  if (!watermark) return [...entries];
  return entries.filter((entry) => {
    if (watermark.clearedKeys.has(getLogEntryKey(entry))) return false;
    const entryMs = Date.parse(entry.time || "");
    if (Number.isFinite(entryMs) && entryMs <= watermark.clearedAtMs) {
      return false;
    }
    return true;
  });
}
