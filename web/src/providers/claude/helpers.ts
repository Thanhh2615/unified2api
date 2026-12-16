import { formatClaudePlan } from "../../lib/format";
import type { ClaudeAPILog, ClaudeAccount, ClaudeConfigView, ClaudeUsageGroup } from "./types";
export { formatClaudePlan };

function localDateKey(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export interface ZeroFilledTrend {
  dates: string[];
  labels: string[];
  input: number[];
  output: number[];
  thinking: number[];
  requests: number[];
}

export function buildZeroFilledTrend(
  rows: readonly ClaudeUsageGroup[],
  days: number,
  now: Date = new Date(),
): ZeroFilledTrend {
  const byDay = new Map<string, ClaudeUsageGroup>();
  let earliestDate: Date | null = null;
  for (const row of rows) {
    byDay.set(row.name, row);
    if (/^\d{4}-\d{2}-\d{2}$/.test(row.name)) {
      const parsed = new Date(`${row.name}T00:00:00`);
      if (!Number.isNaN(parsed.getTime()) && (!earliestDate || parsed < earliestDate)) {
        earliestDate = parsed;
      }
    }
  }

  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const start = new Date(today);
  if (days === 0 && earliestDate && earliestDate <= today) {
    start.setTime(earliestDate.getTime());
  } else {
    start.setDate(start.getDate() - ((days || 30) - 1));
  }

  const dates: string[] = [];
  const labels: string[] = [];
  const input: number[] = [];
  const output: number[] = [];
  const thinking: number[] = [];
  const requests: number[] = [];

  for (const cursor = new Date(start); cursor <= today; cursor.setDate(cursor.getDate() + 1)) {
    const key = localDateKey(cursor);
    const row = byDay.get(key);
    dates.push(key);
    labels.push(key.slice(5));
    input.push(row?.input_tokens ?? 0);
    output.push(row?.output_tokens ?? 0);
    thinking.push(row?.thinking_tokens ?? 0);
    requests.push(row?.requests ?? 0);
  }

  return { dates, labels, input, output, thinking, requests };
}

export function buildAvailableModelsWithThinking(accounts: readonly ClaudeAccount[]): string[] {
  const seen = new Set<string>();
  for (const acc of accounts) {
    if (acc.status === "expired" || acc.has_session === false) continue;
    for (const m of acc.models ?? []) {
      const id = (m.id ?? "").trim();
      if (!id) continue;
      seen.add(id);
      if (m.thinking && !id.endsWith("-thinking")) {
        seen.add(`${id}-thinking`);
      }
    }
  }
  return Array.from(seen).sort((a, b) => a.localeCompare(b));
}

export function dedupeAvailableModels(accounts: readonly ClaudeAccount[]): string[] {
  return buildAvailableModelsWithThinking(accounts);
}

export interface RefreshAllResult {
  total: number;
  succeeded: number;
  failed: number;
  errors: Array<{ email: string; error: string }>;
}

export async function refreshAllWithIsolation<T>(
  emails: readonly string[],
  worker: (email: string) => Promise<T>,
  options: {
    concurrency?: number;
    onProgress?: (completed: number, total: number, succeeded: number, failed: number) => void;
  } = {},
): Promise<RefreshAllResult> {
  const total = emails.length;
  if (total === 0) {
    return { total: 0, succeeded: 0, failed: 0, errors: [] };
  }

  const concurrency = Math.max(1, Math.min(options.concurrency ?? 4, total));
  let nextIndex = 0;
  let completed = 0;
  let succeeded = 0;
  let failed = 0;
  const errors: Array<{ email: string; error: string }> = [];

  const runLane = async (): Promise<void> => {
    while (nextIndex < total) {
      const current = nextIndex;
      nextIndex += 1;
      const email = emails[current];
      if (email === undefined) break;
      try {
        await worker(email);
        succeeded += 1;
      } catch (err) {
        failed += 1;
        errors.push({
          email,
          error: err instanceof Error ? err.message : String(err),
        });
      } finally {
        completed += 1;
        options.onProgress?.(completed, total, succeeded, failed);
      }
    }
  };

  await Promise.allSettled(Array.from({ length: concurrency }, () => runLane()));
  return { total, succeeded, failed, errors };
}

export type LatencyTone = "neutral" | "ok" | "warn" | "bad";

export function latencyTone(ms: number | undefined | null, kind: "ttft" | "total"): LatencyTone {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return "neutral";
  if (kind === "ttft") {
    if (ms <= 3000) return "ok";
    if (ms <= 10000) return "warn";
    return "bad";
  }
  if (ms <= 30000) return "ok";
  if (ms <= 60000) return "warn";
  return "bad";
}

export type LogStatusFilter = "all" | "ok" | "fail";
export type LogStreamFilter = "all" | "stream" | "sync";

export interface LogFilterCriteria {
  query: string;
  status: LogStatusFilter;
  stream: LogStreamFilter;
}

export function filterClaudeLogs(
  logs: readonly ClaudeAPILog[],
  criteria: LogFilterCriteria,
): ClaudeAPILog[] {
  const q = criteria.query.trim().toLowerCase();
  return logs.filter((row) => {
    if (criteria.status === "ok" && !row.success) return false;
    if (criteria.status === "fail" && row.success) return false;
    if (criteria.stream === "stream" && !row.stream) return false;
    if (criteria.stream === "sync" && row.stream) return false;
    if (!q) return true;
    const haystack = [
      String(row.id),
      row.model,
      row.account,
      row.endpoint,
      row.error,
      String(row.status_code),
    ]
      .join(" ")
      .toLowerCase();
    return haystack.includes(q);
  });
}

function escapeCsvCell(raw: string | number | boolean | null | undefined, neutralizeFormula = false): string {
  if (raw === null || raw === undefined) return "";
  let text = String(raw);
  if (neutralizeFormula && /^[=+\-@\t\r]/.test(text)) {
    text = `'${text}`;
  }
  if (/[",\r\n]/.test(text) || neutralizeFormula) {
    return `"${text.replace(/"/g, '""')}"`;
  }
  return text;
}

const LOG_CSV_HEADER =
  "id,created_at,endpoint,model,account,stream,success,status_code,input_tokens,output_tokens,thinking_tokens,first_token_ms,duration_ms,tps,error";

export function formatClaudeLogsJSON(logs: readonly ClaudeAPILog[]): string {
  return JSON.stringify(logs, null, 2);
}

export function formatClaudeLogsCSV(logs: readonly ClaudeAPILog[]): string {
  const rows = [LOG_CSV_HEADER];
  for (const log of logs) {
    rows.push(
      [
        escapeCsvCell(log.id),
        escapeCsvCell(log.created_at),
        escapeCsvCell(log.endpoint, true),
        escapeCsvCell(log.model, true),
        escapeCsvCell(log.account, true),
        escapeCsvCell(log.stream),
        escapeCsvCell(log.success),
        escapeCsvCell(log.status_code),
        escapeCsvCell(log.input_tokens),
        escapeCsvCell(log.output_tokens),
        escapeCsvCell(log.thinking_tokens ?? ""),
        escapeCsvCell(log.first_token_ms),
        escapeCsvCell(log.duration_ms),
        escapeCsvCell(log.tps),
        escapeCsvCell(log.error, true),
      ].join(","),
    );
  }
  return rows.join("\n");
}

export type PoolSortMode = "default" | "5h" | "7d";

export interface PoolFilterCriteria {
  query: string;
  plan: string;
  sort: PoolSortMode;
}

export function getAccountWindowUtilization(
  account: ClaudeAccount,
  windowKey: "5h" | "7d",
  nowMs = Date.now(),
): number {
  const win = account.usage?.windows?.[windowKey];
  if (!win || !Number.isFinite(win.utilization)) return -1;
  if (win.resets_at > 0 && nowMs >= win.resets_at * 1000) return 0;
  return Math.max(0, win.utilization);
}

export function extractPoolPlans(accounts: readonly ClaudeAccount[]): string[] {
  const set = new Set<string>();
  for (const acc of accounts) {
    const plan = (acc.subscription_plan ?? "").trim();
    if (plan) set.add(plan);
  }
  return Array.from(set).sort((a, b) => a.localeCompare(b));
}

export function filterAndSortPoolAccounts(
  accounts: readonly ClaudeAccount[],
  criteria: PoolFilterCriteria,
  nowMs = Date.now(),
): ClaudeAccount[] {
  const q = criteria.query.trim().toLowerCase();
  const planFilter = criteria.plan.trim();

  const filtered = accounts.filter((acc) => {
    if (planFilter && planFilter !== "all" && (acc.subscription_plan ?? "").trim() !== planFilter) {
      return false;
    }
    if (!q) return true;
    const formattedPlan = formatClaudePlan(acc.subscription_plan, "").toLowerCase();
    return (
      acc.email.toLowerCase().includes(q) ||
      (acc.subscription_plan ?? "").toLowerCase().includes(q) ||
      formattedPlan.includes(q)
    );
  });

  if (criteria.sort === "default") {
    return filtered;
  }

  const windowKey = criteria.sort;
  return [...filtered].sort((a, b) => {
    const ua = getAccountWindowUtilization(a, windowKey, nowMs);
    const ub = getAccountWindowUtilization(b, windowKey, nowMs);
    if (ua < 0 && ub < 0) return a.email.localeCompare(b.email);
    if (ua < 0) return 1;
    if (ub < 0) return -1;
    if (ua !== ub) return ua - ub;
    return a.email.localeCompare(b.email);
  });
}

export function nextClaudeQuotaResetMs(
  accounts: readonly ClaudeAccount[],
  nowMs = Date.now(),
): number | null {
  let earliest: number | null = null;
  for (const acc of accounts) {
    const windows = acc.usage?.windows;
    if (!windows) continue;
    for (const win of [windows["5h"], windows["7d"]]) {
      const resetsAt = win?.resets_at;
      if (typeof resetsAt !== "number" || !Number.isFinite(resetsAt) || resetsAt <= 0) continue;
      const resetMs = resetsAt > 1e12 ? resetsAt : resetsAt * 1000;
      if (resetMs > nowMs && (earliest === null || resetMs < earliest)) {
        earliest = resetMs;
      }
    }
  }
  return earliest;
}

export function hasMirrorRestartChange(
  initial: ClaudeConfigView["mirror"] | null,
  current: ClaudeConfigView["mirror"] | null,
): string[] {
  if (!initial || !current) return [];
  const changed: string[] = [];
  if (initial.enabled !== current.enabled) {
    changed.push("mirror.enabled");
  }
  if (initial.listen.trim() !== current.listen.trim()) {
    changed.push("mirror.listen");
  }
  return changed;
}

export type ParsedLogPart =
  | { kind: "text"; text: string }
  | { kind: "image"; url: string; caption: string }
  | { kind: "block"; blockType: string; json: string };

export interface ParsedLogMessage {
  index: number;
  role: string;
  roleLabel: string;
  name?: string;
  callId?: string;
  preview: string;
  parts: ParsedLogPart[];
}

export interface ParsedLogRequest {
  messages: ParsedLogMessage[];
  tools: unknown[];
  rawJson: string;
}

const ROLE_LABELS: Record<string, string> = {
  system: "SYSTEM",
  user: "USER",
  assistant: "ASSISTANT",
  tool: "TOOL",
  function_call: "FUNCTION",
  function_call_output: "RESULT",
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isSafeDataImageUrl(url: string): boolean {
  if (!/^data:image\/[a-zA-Z0-9.+-]+/i.test(url)) return false;
  if (url.includes("[") || url.includes("]")) return false;
  return true;
}

function extractPartImageUrl(part: Record<string, unknown>): string {
  const imageUrl = part["image_url"];
  if (typeof imageUrl === "string") return imageUrl;
  if (isRecord(imageUrl) && typeof imageUrl["url"] === "string") {
    return imageUrl["url"];
  }
  if (part["type"] === "image" && isRecord(part["source"])) {
    const data = part["source"]["data"];
    const mediaType = part["source"]["media_type"];
    if (typeof data === "string" && typeof mediaType === "string" && data.length > 0) {
      return `data:${mediaType};base64,${data}`;
    }
  }
  return "";
}

function parseContentParts(content: unknown): ParsedLogPart[] {
  if (typeof content === "string") {
    return [{ kind: "text", text: content }];
  }
  if (!Array.isArray(content)) {
    return [{ kind: "block", blockType: "json", json: JSON.stringify(content, null, 2) }];
  }
  return content.map((item): ParsedLogPart => {
    if (!isRecord(item)) {
      return { kind: "text", text: String(item) };
    }
    const partType = typeof item["type"] === "string" ? item["type"] : "block";
    if (partType === "text" || partType === "input_text" || partType === "output_text") {
      return { kind: "text", text: typeof item["text"] === "string" ? item["text"] : "" };
    }
    const url = extractPartImageUrl(item);
    if (url && isSafeDataImageUrl(url)) {
      return { kind: "image", url, caption: partType };
    }
    return { kind: "block", blockType: partType, json: JSON.stringify(item, null, 2) };
  });
}

function previewFromMessage(msg: Record<string, unknown>): string {
  const content = msg["content"] ?? msg["output"] ?? msg["arguments"] ?? msg["name"] ?? "";
  let text = "";
  if (typeof content === "string") {
    text = content;
  } else if (Array.isArray(content)) {
    text = content
      .map((part) => {
        if (typeof part === "string") return part;
        if (!isRecord(part)) return "";
        const val = part["text"] ?? part["content"] ?? part["name"] ?? part["type"] ?? "";
        return typeof val === "string" ? val : "";
      })
      .join(" ");
  } else {
    text = JSON.stringify(content);
  }
  const clean = text.replace(/\s+/g, " ").trim();
  return clean.slice(0, 36) || "—";
}

export function parseLogRequest(value: unknown): ParsedLogRequest | null {
  if (value === undefined || value === null || value === "") return null;

  let parsed: unknown = value;
  if (typeof value === "string") {
    try {
      parsed = JSON.parse(value);
    } catch {
      return {
        messages: [],
        tools: [],
        rawJson: value,
      };
    }
  }

  const rawJson = JSON.stringify(parsed, null, 2);
  if (!isRecord(parsed)) {
    return { messages: [], tools: [], rawJson };
  }

  const rawRows: Record<string, unknown>[] = [];
  if (parsed["system"]) {
    rawRows.push({ role: "system", content: parsed["system"] });
  }
  if (parsed["instructions"]) {
    rawRows.push({ role: "system", content: parsed["instructions"] });
  }
  const input = parsed["messages"] ?? parsed["input"];
  if (Array.isArray(input)) {
    for (const item of input) {
      if (isRecord(item)) rawRows.push(item);
      else rawRows.push({ role: "user", content: String(item) });
    }
  } else if (input !== undefined && input !== null) {
    rawRows.push({ role: "user", content: input });
  }

  const messages: ParsedLogMessage[] = rawRows.map((row, index) => {
    const roleRaw =
      typeof row["role"] === "string"
        ? row["role"]
        : typeof row["type"] === "string"
          ? row["type"]
          : "input";
    const roleLabel = ROLE_LABELS[roleRaw] ?? roleRaw.toUpperCase();
    const content = row["content"] ?? row["output"] ?? row["arguments"] ?? row;
    const name = typeof row["name"] === "string" ? row["name"] : undefined;
    const callId =
      typeof row["call_id"] === "string"
        ? row["call_id"]
        : typeof row["tool_call_id"] === "string"
          ? row["tool_call_id"]
          : undefined;

    return {
      index,
      role: roleRaw,
      roleLabel,
      name,
      callId,
      preview: previewFromMessage(row),
      parts: parseContentParts(content),
    };
  });

  const tools = Array.isArray(parsed["tools"]) ? parsed["tools"] : [];
  return { messages, tools, rawJson };
}

export interface ChangelogChange {
  kind: string;
  text: string;
}

export interface ChangelogRelease {
  version: string;
  date: string;
  changes: ChangelogChange[];
}

export function parseChangelogMarkdown(markdown: string): ChangelogRelease[] {
  const releases: ChangelogRelease[] = [];
  let currentKind = "";

  for (const rawLine of markdown.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;

    if (line.startsWith("## ")) {
      const heading = line.slice(3).trim();
      const parts = heading.split(/\s*[·•—]\s*|\s+-\s+/);
      const version = (parts[0] ?? heading).trim();
      const date = parts.slice(1).join(" · ").trim();
      releases.push({ version, date, changes: [] });
      currentKind = "";
      continue;
    }

    if (line.startsWith("### ")) {
      currentKind = line.slice(4).trim();
      continue;
    }

    if (/^[-*]\s+/.test(line) && releases.length > 0) {
      const text = line.replace(/^[-*]\s+/, "").trim();
      const latest = releases[releases.length - 1];
      if (text && latest) {
        latest.changes.push({
          kind: currentKind,
          text,
        });
      }
    }
  }

  return releases;
}

export type ClaudeAccountCopyFormat = "emails" | "session_keys" | "email_session";

export function formatClaudeAccountsCopy(
  items: readonly { email: string; session_key?: string }[],
  format: ClaudeAccountCopyFormat,
): { text: string; count: number; skipped: number } {
  const lines: string[] = [];
  let skipped = 0;

  for (const item of items) {
    const email = (item.email ?? "").trim();
    const sessionKey = (item.session_key ?? "").trim();
    if (format === "emails") {
      if (email) lines.push(email);
      else skipped += 1;
      continue;
    }
    if (!sessionKey) {
      skipped += 1;
      continue;
    }
    if (format === "session_keys") {
      lines.push(sessionKey);
    } else if (email) {
      lines.push(`${email}|${sessionKey}`);
    } else {
      lines.push(sessionKey);
    }
  }

  return {
    text: lines.join("\n"),
    count: lines.length,
    skipped,
  };
}
