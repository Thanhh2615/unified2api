import { normalizeProxyIntel, type ProxyIntel } from "../../lib/proxyIntel";
import type {
  OpenCodeAnonymousBackoffConfig,
  OpenCodeConfigPutPayload,
  OpenCodeConfigPutResponse,
  OpenCodeConfigView,
  OpenCodeLogEvent,
  OpenCodeMonitorResponse,
  OpenCodeOAuthView,
  OpenCodeProxyBlacklistEntry,
  OpenCodeProxyStatus,
  OpenCodeRotationGroup,
  OpenCodeRotationSnapshot,
  OpenCodeSecretInput,
  OpenCodeSecretView,
  ProxyCheckVerdictState,
  ProxyRowState,
} from "./types";

export interface ClassifiedProxyCheck {
  state: ProxyCheckVerdictState;
  reason: string;
  latency_ms: number | null;
  status: number | null;
  intel?: ProxyIntel;
}

export interface ReadinessStep {
  id: "server_key" | "upstream" | "proxy" | "models";
  done: boolean;
  hubManaged?: boolean;
}

export interface OpenCodeOAuthReadiness {
  go?: OpenCodeOAuthView | null;
  zen?: OpenCodeOAuthView | null;
}

const PROXY_VERDICT_STATES: ReadonlySet<string> = new Set([
  "available",
  "unavailable",
  "limited",
  "rejected",
  "inconclusive",
]);

const KNOWN_AVAILABILITY_REASONS: ReadonlySet<string> = new Set([
  "passive_traffic_succeeded",
  "probe_succeeded",
  "manually_enabled",
  "legacy_probe_recheck",
  "probe_failed",
  "model_unavailable",
  "rate_limited",
  "upstream_error",
  "transport_error",
]);

const KNOWN_AVAILABILITY_CHANNELS: ReadonlySet<string> = new Set([
  "anonymous",
  "zen",
  "go",
  "probe",
  "manual",
]);

const KNOWN_ROTATION_REASONS: ReadonlySet<string> = new Set([
  "success",
  "client_canceled",
  "quota_or_rate_limit",
  "transport_error",
  "first_output_timeout",
  "stream_error",
  "response_read_error",
  "response_conversion_error",
  "request_conversion_error",
  "upstream_error",
]);

const KNOWN_PROXY_REASONS: ReadonlySet<string> = new Set([
  "ok",
  "upstream_responded",
  "authentication_required",
  "proxy_unreachable",
  "proxy_authentication_required",
  "rate_limited",
  "upstream_rejected",
  "proxy_tunnel_rejected",
  "check_timeout",
  "transport_error",
  "canceled",
  "response_too_large",
  "invalid_response",
  "runtime_unavailable",
  "invalid_proxy",
  "management_error",
]);

export function normalizeRotationSnapshot(raw: unknown): OpenCodeRotationSnapshot {
  const input = (raw && typeof raw === "object" ? raw : {}) as Partial<OpenCodeRotationSnapshot>;
  const rawGroups = Array.isArray(input.groups) ? input.groups : [];
  const groups: OpenCodeRotationGroup[] = rawGroups
    .filter((g): g is OpenCodeRotationGroup => !!g && typeof g === "object")
    .map((g) => ({
      id: g.id === "sweet" ? "sweet" : "sota",
      alias: typeof g.alias === "string" ? g.alias : g.id ?? "",
      current: typeof g.current === "string" ? g.current : "",
      generation: typeof g.generation === "number" ? g.generation : undefined,
      order: Array.isArray(g.order) ? [...g.order] : [],
      available: g.available && typeof g.available === "object" ? { ...g.available } : {},
      paused: g.paused && typeof g.paused === "object" ? { ...g.paused } : {},
      switches: Array.isArray(g.switches) ? [...g.switches] : [],
    }));

  return {
    first_output_seconds:
      typeof input.first_output_seconds === "number" && Number.isFinite(input.first_output_seconds)
        ? input.first_output_seconds
        : 0,
    persistence_error: typeof input.persistence_error === "string" ? input.persistence_error : undefined,
    groups,
    attempts: Array.isArray(input.attempts) ? [...input.attempts] : [],
  };
}

export function resolveRotationModelState(group: OpenCodeRotationGroup, model: string, nowMs: number) {
  if (!group.available[model] || !group.order.includes(model)) return "unavailable";
  const until = group.paused[model];
  return until && Date.parse(until) > nowMs ? "paused" : "ready";
}

export function summarizeRotationGroup(group: OpenCodeRotationGroup, nowMs: number) {
  const currentState = group.current && group.order.length > 0
    ? resolveRotationModelState(group, group.current, nowMs)
    : "waiting";
  return {
    currentState,
    readyCount: group.order.filter((model) => resolveRotationModelState(group, model, nowMs) === "ready").length,
  };
}

export function mergeRotationLiveState(
  draft: OpenCodeRotationSnapshot,
  live: OpenCodeRotationSnapshot,
): OpenCodeRotationSnapshot {
  return {
    ...live,
    first_output_seconds: draft.first_output_seconds,
    groups: live.groups.map((group) => {
      const pending = draft.groups.find((entry) => entry.id === group.id);
      return pending ? { ...group, order: pending.order, alias: pending.alias } : group;
    }),
  };
}

export function mergeLogEvents(
  existing: readonly OpenCodeLogEvent[],
  incoming: readonly OpenCodeLogEvent[],
  maxSize = 2000,
): OpenCodeLogEvent[] {
  const bySeq = new Map<number, OpenCodeLogEvent>();
  const unsequenced: OpenCodeLogEvent[] = [];

  for (const item of existing) {
    if (typeof item.sequence === "number" && item.sequence > 0) {
      bySeq.set(item.sequence, item);
    } else {
      unsequenced.push(item);
    }
  }
  for (const item of incoming) {
    if (typeof item.sequence === "number" && item.sequence > 0) {
      bySeq.set(item.sequence, item);
    } else {
      unsequenced.push(item);
    }
  }

  const ordered = [...bySeq.values()].sort((a, b) => a.sequence - b.sequence);
  const combined = unsequenced.length > 0 ? [...ordered, ...unsequenced] : ordered;
  if (combined.length <= maxSize) return combined;
  return combined.slice(combined.length - maxSize);
}

export function filterLogEvents(
  events: readonly OpenCodeLogEvent[],
  filter: { level?: string; component?: string; query?: string },
  maxDisplay = 500,
): OpenCodeLogEvent[] {
  const level = (filter.level ?? "").trim().toLowerCase();
  const component = (filter.component ?? "").trim().toLowerCase();
  const query = (filter.query ?? "").trim().toLowerCase();

  const matched = events.filter((item) => {
    if (level && (item.level ?? "").toLowerCase() !== level) return false;
    if (component && !(item.component ?? "").toLowerCase().includes(component)) return false;
    if (query) {
      const fieldsText = item.fields ? JSON.stringify(item.fields) : "";
      const haystack = `${item.level} ${item.component ?? ""} ${item.event ?? ""} ${item.message} ${fieldsText}`.toLowerCase();
      if (!haystack.includes(query)) return false;
    }
    return true;
  });

  return matched.length > maxDisplay ? matched.slice(matched.length - maxDisplay) : matched;
}

export function formatLogFields(fields: Record<string, unknown> | undefined): string {
  if (!fields) return "";
  const entries = Object.entries(fields);
  if (entries.length === 0) return "";
  return entries
    .map(([key, val]) => {
      if (val === null || val === undefined) return `${key}=null`;
      if (typeof val === "string") return `${key}=${val}`;
      if (typeof val === "number" || typeof val === "boolean") return `${key}=${String(val)}`;
      return `${key}=${JSON.stringify(val)}`;
    })
    .join(" ");
}

export interface FormattedLogFieldEntry {
  key: string;
  value: string;
  multiline: boolean;
}

function tryPrettyJsonString(raw: string): string | null {
  const trimmed = raw.trim();
  if (
    !(
      (trimmed.startsWith("{") && trimmed.endsWith("}")) ||
      (trimmed.startsWith("[") && trimmed.endsWith("]"))
    )
  ) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return JSON.stringify(parsed, null, 2);
  } catch {
    return null;
  }
}

/**
 * Produces a bounded single-line summary of log fields without serializing large
 * nested payloads or multi-kilobyte body dumps in collapsed list rows.
 */
export function formatLogFieldsPreview(
  fields: Record<string, unknown> | undefined,
  maxLength = 120,
): string {
  if (!fields) return "";
  const entries = Object.entries(fields);
  if (entries.length === 0) return "";

  const parts: string[] = [];
  let totalLen = 0;
  let truncated = false;

  for (const [key, val] of entries) {
    let text: string;
    if (val === null || val === undefined) {
      text = "null";
    } else if (typeof val === "string") {
      const sample = val.length > 512 ? val.slice(0, 512) : val;
      const compact = sample.replace(/\s+/g, " ").trim();
      text = compact.length > 48 ? `${compact.slice(0, 48)}…` : compact;
    } else if (typeof val === "number" || typeof val === "boolean") {
      text = String(val);
    } else {
      const rawJson =
        JSON.stringify(val, (_key, value) =>
          typeof value === "string" && value.length > 512 ? value.slice(0, 512) : value,
        ) ?? "";
      text = rawJson.length > 48 ? `${rawJson.slice(0, 48)}…` : rawJson;
    }

    const token = `${key}=${text}`;
    if (parts.length > 0 && totalLen + 1 + token.length > maxLength) {
      truncated = true;
      break;
    }
    parts.push(token);
    totalLen += (parts.length > 1 ? 1 : 0) + token.length;
    if (totalLen >= maxLength) {
      truncated = entries.length > parts.length;
      break;
    }
  }

  const summary = parts.join(" ");
  if (truncated && !summary.endsWith("…")) {
    return `${summary} …`;
  }
  return summary.length > maxLength ? `${summary.slice(0, maxLength)}…` : summary;
}

/**
 * Formats each log field for expanded inspection, pretty-printing nested objects
 * and embedded JSON strings such as `fields.body`.
 */
export function formatLogFieldEntries(
  fields: Record<string, unknown> | undefined,
): FormattedLogFieldEntry[] {
  if (!fields) return [];
  const out: FormattedLogFieldEntry[] = [];
  for (const [key, val] of Object.entries(fields)) {
    if (val === null || val === undefined) {
      out.push({ key, value: "null", multiline: false });
      continue;
    }
    if (typeof val === "number" || typeof val === "boolean") {
      out.push({ key, value: String(val), multiline: false });
      continue;
    }
    if (typeof val === "string") {
      const prettyJson = tryPrettyJsonString(val);
      if (prettyJson !== null) {
        out.push({ key, value: prettyJson, multiline: true });
      } else {
        out.push({
          key,
          value: val,
          multiline: val.includes("\n") || val.length > 140,
        });
      }
      continue;
    }
    out.push({ key, value: JSON.stringify(val, null, 2), multiline: true });
  }
  return out;
}

/** Formats one log event as a full untruncated line for bulk copy/download. */
export function serializeLogEventLine(ev: OpenCodeLogEvent): string {
  const fieldsText =
    ev.fields && Object.keys(ev.fields).length > 0 ? ` ${formatLogFields(ev.fields)}` : "";
  return `${ev.time} [${ev.level.toUpperCase()}] [${ev.component || "core"}] ${ev.message}${fieldsText}`;
}

/** Formats one expanded log event with pretty-printed fields for single-event copy. */
export function formatLogEventDetailText(ev: OpenCodeLogEvent): string {
  const eventTag = ev.event ? ` (${ev.event})` : "";
  const header = `${ev.time} [${ev.level.toUpperCase()}] [${ev.component || "core"}]${eventTag} ${ev.message}`;
  const entries = formatLogFieldEntries(ev.fields);
  if (entries.length === 0) return header;
  const body = entries
    .map((entry) => (entry.multiline ? `${entry.key}:\n${entry.value}` : `${entry.key}=${entry.value}`))
    .join("\n");
  return `${header}\n${body}`;
}

export function validateOAuthVerificationUrl(raw: string | undefined): string | null {
  if (!raw) return null;
  try {
    const parsed = new URL(raw, "https://opencode.ai/console/");
    if (
      parsed.protocol !== "https:" ||
      parsed.host !== "opencode.ai" ||
      parsed.username !== "" ||
      parsed.password !== ""
    ) {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

export function formatDraftProxyDisplay(raw: string, invalidLabel: string): string {
  const trimmed = raw.trim();
  const pooled = /^pool\+/i.test(trimmed) || /#pool$/i.test(trimmed);
  const clean = trimmed.replace(/^pool\+/i, "").replace(/#pool$/i, "");
  if (clean === "direct" || clean === "direct4" || clean === "direct6") {
    return pooled ? invalidLabel : clean;
  }
  try {
    const parsed = new URL(clean);
    if (
      !["http:", "https:", "socks5:", "socks5h:"].includes(parsed.protocol) ||
      !parsed.host
    ) {
      return invalidLabel;
    }
    const masked = parsed.username || parsed.password ? "***@" : "";
    return `${parsed.protocol}//${masked}${parsed.host}${pooled ? "#pool" : ""}`;
  } catch {
    return invalidLabel;
  }
}

export function classifyProxyCheckResponse(raw: unknown): ClassifiedProxyCheck {
  if (!raw || typeof raw !== "object") {
    return { state: "inconclusive", reason: "invalid_response", latency_ms: null, status: null };
  }
  const obj = raw as Record<string, unknown>;
  const state = typeof obj.state === "string" ? obj.state : "";
  const ok = obj.ok;
  if (!PROXY_VERDICT_STATES.has(state) || ok !== (state === "available")) {
    return { state: "inconclusive", reason: "invalid_response", latency_ms: null, status: null };
  }
  const reason = typeof obj.reason === "string" && obj.reason ? obj.reason : "invalid_response";
  const latency =
    typeof obj.latency_ms === "number" && Number.isFinite(obj.latency_ms) && obj.latency_ms >= 0
      ? Math.round(obj.latency_ms)
      : null;
  const status =
    typeof obj.status === "number" && Number.isInteger(obj.status) && obj.status >= 100 && obj.status <= 599
      ? obj.status
      : null;

  const intel = normalizeProxyIntel(obj.intel);

  return {
    state: state as ProxyCheckVerdictState,
    reason,
    latency_ms: latency,
    status,
    ...(intel ? { intel } : {}),
  };
}

export async function runConcurrentQueue<T>(
  items: readonly T[],
  concurrency: number,
  worker: (item: T) => Promise<void>,
  signal?: AbortSignal,
): Promise<void> {
  if (items.length === 0 || signal?.aborted) return;
  const limit = Math.max(1, Math.min(Math.floor(concurrency), items.length));
  let cursor = 0;

  const runner = async (): Promise<void> => {
    while (!signal?.aborted && cursor < items.length) {
      const idx = cursor++;
      const item = items[idx];
      if (item === undefined) break;
      await worker(item);
    }
  };

  await Promise.all(Array.from({ length: limit }, runner));
}

export function localizeAvailabilityReason(
  reason: string | undefined,
  t: (key: string) => string,
): string {
  if (!reason) return "";
  if (KNOWN_AVAILABILITY_REASONS.has(reason)) {
    return t(`oc.quotas.reason.${reason}`);
  }
  return reason;
}

export function localizeAvailabilityChannel(
  channel: string | undefined,
  t: (key: string) => string,
): string {
  if (!channel) return "";
  const normalized = channel.toLowerCase();
  if (KNOWN_AVAILABILITY_CHANNELS.has(normalized)) {
    return t(`oc.quotas.channel.${normalized}`);
  }
  return channel;
}

export function localizeRotationReason(
  reason: string | undefined,
  t: (key: string) => string,
): string {
  if (!reason) return "—";
  if (KNOWN_ROTATION_REASONS.has(reason)) {
    return t(`oc.rotation.reason.${reason}`);
  }
  return reason;
}

export function localizeProxyReason(
  reason: string | undefined,
  t: (key: string) => string,
): string {
  const key = reason && KNOWN_PROXY_REASONS.has(reason) ? reason : "invalid_response";
  return t(`oc.proxy.reason.${key}`);
}

export type ProxyExclusionKind = "blacklisted" | "cooldown";
export type ProxyPoolFilter = "all" | "available" | "blacklisted" | "dead";

export interface ProxyOperationalInfo {
  exclusionKind: ProxyExclusionKind | null;
  exclusionUntil: string | null;
  exclusionReason: string | null;
  blocked403: boolean;
  blockedUntil: string | null;
  canClearBlacklist: boolean;
  checkLimited: boolean;
  blacklistModel: string | null;
  blacklistHits: number;
  checkDead: boolean;
  runtimeDead: boolean;
  isAvailable: boolean;
}

export interface ProxyPoolCounts {
  all: number;
  available: number;
  blacklisted: number;
  dailyBlacklisted: number;
  cooldown: number;
  blocked: number;
  dead: number;
}

const CHECK_DEAD_STATES: ReadonlySet<ProxyRowState> = new Set([
  "unavailable",
  "inconclusive",
  "rejected",
]);

function isFutureIsoTimestamp(iso: string | undefined, nowMs: number): boolean {
  if (!iso) return false;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) && parsed > nowMs;
}

/**
 * Normalizes a redacted proxy URL for lookup across JS `URL()` (which omits
 * default ports :80/:443) and Go `RedactURL` (which preserves explicit ports).
 */
export function normalizeProxyLookupKey(display: string): string {
  const trimmed = display.trim().toLowerCase();
  if (!trimmed || trimmed === "direct" || trimmed === "direct4" || trimmed === "direct6") {
    return trimmed;
  }
  const pooled = trimmed.endsWith("#pool");
  const clean = pooled ? trimmed.slice(0, -"#pool".length) : trimmed;
  try {
    const parsed = new URL(clean);
    return `${parsed.protocol}//${parsed.username ? "***@" : ""}${parsed.host}${pooled ? "#pool" : ""}`;
  } catch {
    return trimmed;
  }
}

/**
 * Classifies one proxy's operational exclusion (429 daily blacklist, short 429
 * cooldown, or 403 block) and dead-check state from local check results and
 * runtime/blacklist snapshots.
 */
export function resolveProxyOperationalInfo(params: {
  checkState?: ProxyRowState;
  runtimeStatus?: OpenCodeProxyStatus | null;
  blacklistEntry?: OpenCodeProxyBlacklistEntry | null;
  nowMs?: number;
}): ProxyOperationalInfo {
  const nowMs = params.nowMs ?? Date.now();
  const checkState = params.checkState ?? "unchecked";
  const rt = params.runtimeStatus ?? null;
  const bl = params.blacklistEntry ?? null;

  const blActive = Boolean(bl && isFutureIsoTimestamp(bl.expires_at, nowMs));
  const rtRateActive = Boolean(rt && isFutureIsoTimestamp(rt.rate_limited_until, nowMs));
  const rtDaily = rtRateActive && rt?.rate_limit_tier === "daily";
  const rtCooldown = rtRateActive && !rtDaily;
  const blocked403 = Boolean(rt && isFutureIsoTimestamp(rt.blocked_until, nowMs));
  const blockedUntil = blocked403 ? (rt?.blocked_until ?? null) : null;

  let exclusionKind: ProxyExclusionKind | null = null;
  let exclusionUntil: string | null = null;
  let exclusionReason: string | null = null;

  if (blActive || rtDaily) {
    exclusionKind = "blacklisted";
    exclusionUntil = (blActive ? bl?.expires_at : rt?.rate_limited_until) ?? null;
    exclusionReason = (blActive ? bl?.reason : rt?.rate_limit_reason) ?? null;
  } else if (rtCooldown) {
    exclusionKind = "cooldown";
    exclusionUntil = rt?.rate_limited_until ?? null;
    exclusionReason = rt?.rate_limit_reason ?? null;
  }

  const checkLimited = checkState === "limited";
  const canClearBlacklist = blActive || rtRateActive;
  const runtimeDead = Boolean(rt && !rt.healthy && checkState !== "available");
  const checkDead = CHECK_DEAD_STATES.has(checkState) || runtimeDead;
  const isAvailable =
    exclusionKind === null &&
    !blocked403 &&
    !checkLimited &&
    !checkDead &&
    checkState !== "checking" &&
    (!rt || rt.healthy || checkState === "available");

  return {
    exclusionKind,
    exclusionUntil,
    exclusionReason,
    blocked403,
    blockedUntil,
    canClearBlacklist,
    checkLimited,
    blacklistModel: blActive ? (bl?.model ?? null) : null,
    blacklistHits: blActive ? (bl?.hits ?? 0) : 0,
    checkDead,
    runtimeDead,
    isAvailable,
  };
}

/** Reports whether a classified proxy matches the selected pool filter tab. */
export function matchesProxyPoolFilter(
  info: ProxyOperationalInfo,
  filter: ProxyPoolFilter,
): boolean {
  if (filter === "all") return true;
  if (filter === "available") return info.isAvailable;
  if (filter === "blacklisted") {
    return info.exclusionKind !== null || info.blocked403 || info.checkLimited;
  }
  return info.checkDead;
}

/** Aggregates filter tab and badge counts across a proxy list. */
export function summarizeProxyPoolCounts(
  items: readonly ProxyOperationalInfo[],
): ProxyPoolCounts {
  const counts: ProxyPoolCounts = {
    all: items.length,
    available: 0,
    blacklisted: 0,
    dailyBlacklisted: 0,
    cooldown: 0,
    blocked: 0,
    dead: 0,
  };
  for (const item of items) {
    if (item.isAvailable) counts.available++;
    if (item.exclusionKind !== null || item.blocked403 || item.checkLimited) counts.blacklisted++;
    if (item.exclusionKind === "blacklisted") counts.dailyBlacklisted++;
    if (item.exclusionKind === "cooldown" || (item.exclusionKind === null && item.checkLimited)) {
      counts.cooldown++;
    }
    if (item.blocked403) counts.blocked++;
    if (item.checkDead) counts.dead++;
  }
  return counts;
}

/** Localizes backend 429 rate-limit / blacklist reasons for UI display. */
export function localizeRateLimitReason(
  reason: string | undefined,
  t: (key: string) => string,
): string {
  if (!reason) return "";
  switch (reason) {
    case "body:daily_limit":
      return t("oc.proxy.rateReason.dailyLimit");
    case "429_escalated_daily":
      return t("oc.proxy.rateReason.escalatedDaily");
    case "429_burst_stage1":
      return t("oc.proxy.rateReason.burstStage1");
    case "header:retry-after":
    case "header:retry-after-ms":
      return t("oc.proxy.rateReason.retryAfter");
    case "header:reset":
      return t("oc.proxy.rateReason.headerReset");
    case "rate_limited":
      return t("oc.proxy.reason.rate_limited");
    default:
      if (reason.startsWith("header:")) return t("oc.proxy.rateReason.headerReset");
      if (reason.startsWith("body:")) return t("oc.proxy.rateReason.bodyReset");
      return reason.replace(/_/g, " ");
  }
}

export function statusCodeTone(code: string | number): "ok" | "warn" | "bad" | "neutral" {
  const text = String(code);
  if (text.startsWith("2") || text.startsWith("3")) return "ok";
  if (text.startsWith("4")) return "warn";
  if (text.startsWith("5")) return "bad";
  return "neutral";
}

export function buildPlaygroundTemplate(
  protocol: "chat" | "responses" | "anthropic",
  model: string,
  prompt: string,
): Record<string, unknown> {
  const resolvedModel = model || "YOUR_MODEL";
  if (protocol === "responses") {
    return { model: resolvedModel, input: prompt };
  }
  if (protocol === "anthropic") {
    return {
      model: resolvedModel,
      max_tokens: 512,
      messages: [{ role: "user", content: prompt }],
    };
  }
  return {
    model: resolvedModel,
    messages: [{ role: "user", content: prompt }],
  };
}

export function isEmbeddedConfig(config: OpenCodeConfigView | null): boolean {
  if (!config) return false;
  if (typeof config.embedded === "boolean") return config.embedded;
  if (config.webui?.enabled === false) return true;
  if (config.effective?.webui_enabled === false) return true;
  return false;
}

function isOAuthAccountReady(view: OpenCodeOAuthView | null | undefined): boolean {
  return Boolean(view?.connected && !view.account?.needs_login);
}

export function normalizePromptEnvironmentPayload(
  parsed: Record<string, unknown> | null | undefined,
): Record<string, unknown> | undefined {
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return undefined;
  return Object.keys(parsed).length > 0 ? parsed : undefined;
}

export function buildAnonymousBackoffPayload(fields: {
  threshold: string;
  baseHours: string;
  maxHours: string;
}): OpenCodeAnonymousBackoffConfig | null {
  const tRaw = fields.threshold.trim();
  const bRaw = fields.baseHours.trim();
  const mRaw = fields.maxHours.trim();
  if (!tRaw && !bRaw && !mRaw) return null;
  const out: OpenCodeAnonymousBackoffConfig = {};
  if (tRaw) {
    const val = Number(tRaw);
    if (Number.isFinite(val) && val > 0) out.threshold = Math.floor(val);
  }
  if (bRaw) {
    const val = Number(bRaw);
    if (Number.isFinite(val) && val > 0) out.base_hours = Math.floor(val);
  }
  if (mRaw) {
    const val = Number(mRaw);
    if (Number.isFinite(val) && val > 0) out.max_hours = Math.floor(val);
  }
  return Object.keys(out).length > 0 ? out : null;
}

export function computeReadinessChecks(
  config: OpenCodeConfigView | null,
  monitor: OpenCodeMonitorResponse | null,
  oauthStatus?: OpenCodeOAuthReadiness,
): { steps: ReadinessStep[]; allReady: boolean } {
  const resources = monitor?.resources;
  const models = resources?.models;
  const hubManaged = isEmbeddedConfig(config);
  const hasServerKey = hubManaged || (config?.server_keys?.length ?? 0) > 0;
  const hasOAuth =
    isOAuthAccountReady(oauthStatus?.go) || isOAuthAccountReady(oauthStatus?.zen);
  const hasUpstream =
    (config?.zen_keys?.length ?? 0) + (config?.go_keys?.length ?? 0) > 0 ||
    Boolean(config?.anonymous) ||
    hasOAuth ||
    (resources?.keys?.length ?? 0) > 0;
  const hasProxy =
    (resources?.warp?.active ?? 0) > 0 ||
    (resources?.proxies ?? []).some((proxy) => proxy.healthy);
  const hasModels =
    (models?.exposed ?? 0) > 0 &&
    Boolean(models?.updated_at && !models.updated_at.startsWith("0001-"));

  const steps: ReadinessStep[] = [
    { id: "server_key", done: hasServerKey, ...(hubManaged ? { hubManaged: true } : {}) },
    { id: "upstream", done: hasUpstream },
    { id: "proxy", done: hasProxy },
    { id: "models", done: hasModels },
  ];

  return { steps, allReady: steps.every((s) => s.done) };
}

export interface BulkProxyTarget {
  input: OpenCodeSecretInput;
  display: string;
}

export function resolveBulkProxyCopyLines(
  targets: readonly BulkProxyTarget[],
  savedProxies: readonly OpenCodeSecretView[],
  revealedProxies?: readonly string[],
): { lines: string[]; needsReveal: boolean } {
  const savedIndexById = new Map<string, number>();
  for (let i = 0; i < savedProxies.length; i += 1) {
    const item = savedProxies[i];
    if (item && item.id) {
      savedIndexById.set(item.id, i);
    }
  }

  const lines: string[] = [];
  let needsReveal = false;

  for (const target of targets) {
    const draftValue = (target.input.value ?? "").trim();
    if (draftValue) {
      lines.push(draftValue);
      continue;
    }

    const id = target.input.id ?? "";
    const savedIndex = id ? savedIndexById.get(id) : undefined;
    const revealedValue =
      savedIndex !== undefined && revealedProxies ? (revealedProxies[savedIndex] ?? "").trim() : "";
    if (revealedValue) {
      lines.push(revealedValue);
      continue;
    }

    const display = target.display.trim();
    if (display.includes("***")) {
      needsReveal = true;
    }
    if (display) {
      lines.push(display);
    }
  }

  return { lines, needsReveal };
}

export type OpenCodeSecretBucket =
  | "proxies"
  | "trashed_proxies"
  | "zen_keys"
  | "go_keys"
  | "server_keys";

export function toSecretInputs(items?: readonly OpenCodeSecretView[]): OpenCodeSecretInput[] {
  return (items ?? []).map((item) => ({ id: item.id }));
}

export function buildOpenCodePutPayload(
  cfg: OpenCodeConfigView,
  overrides: Partial<Pick<OpenCodeConfigPutPayload, OpenCodeSecretBucket>> = {},
): OpenCodeConfigPutPayload {
  const embedded = isEmbeddedConfig(cfg);
  const promptEnv = normalizePromptEnvironmentPayload(cfg.upstream?.prompt_environment);

  return {
    ...(!embedded
      ? {
          listen: cfg.listen ?? "",
          server_keys: overrides.server_keys ?? toSecretInputs(cfg.server_keys),
          webui: {
            enabled: Boolean(cfg.webui?.enabled),
            listen: cfg.webui?.listen ?? "",
            username: cfg.webui?.username ?? "",
            session_ttl_minutes: Number(cfg.webui?.session_ttl_minutes ?? 1440),
          },
        }
      : {}),
    zen_keys: overrides.zen_keys ?? toSecretInputs(cfg.zen_keys),
    go_keys: overrides.go_keys ?? toSecretInputs(cfg.go_keys),
    anonymous: Boolean(cfg.anonymous),
    keys_direct: Boolean(cfg.keys_direct),
    warp: {
      enabled: Boolean(cfg.warp?.enabled),
      proxy_fallback: Boolean(cfg.warp?.proxy_fallback),
      pool_size: Number(cfg.warp?.pool_size ?? 2),
      stack: cfg.warp?.stack || "ipv6",
      source_ipv6: cfg.warp?.source_ipv6 ?? "",
    },
    proxies: overrides.proxies ?? toSecretInputs(cfg.proxies),
    trashed_proxies: overrides.trashed_proxies ?? toSecretInputs(cfg.trashed_proxies),
    proxyfile: cfg.proxyfile ?? "",
    proxy_bindings: { ...(cfg.proxy_bindings ?? {}) },
    prefer: cfg.prefer ?? "go",
    upstream: {
      zen: cfg.upstream?.zen ?? "",
      go: cfg.upstream?.go ?? "",
      anonymous: cfg.upstream?.anonymous ?? "",
      ...(promptEnv ? { prompt_environment: promptEnv } : {}),
    },
    retry: {
      max_attempts: Number(cfg.retry?.max_attempts ?? 3),
      timeout_seconds: Number(cfg.retry?.timeout_seconds ?? 60),
      stream_resume_enabled: Boolean(cfg.retry?.stream_resume_enabled),
      stream_resume_max_attempts: Number(cfg.retry?.stream_resume_max_attempts ?? 1),
      stream_resume_timeout: Number(cfg.retry?.stream_resume_timeout ?? 60),
    },
    models: {
      refresh_seconds: Number(cfg.models?.refresh_seconds ?? 300),
      protocols: { ...(cfg.models?.protocols ?? {}) },
      aliases: { ...(cfg.models?.aliases ?? {}) },
      strip_free_suffix: Boolean(cfg.models?.strip_free_suffix),
      free_only: Boolean(cfg.models?.free_only),
      active_probes: Boolean(cfg.models?.active_probes),
      anonymous_backoff: cfg.models?.anonymous_backoff ?? null,
    },
    reasoning: {
      effort: cfg.reasoning?.effort ?? "",
      effort_by_model: { ...(cfg.reasoning?.effort_by_model ?? {}) },
    },
    performance: {
      max_idle_conns: Number(cfg.performance?.max_idle_conns ?? 100),
      max_idle_conns_per_host: Number(cfg.performance?.max_idle_conns_per_host ?? 20),
      max_conns_per_host: Number(cfg.performance?.max_conns_per_host ?? 0),
      idle_conn_timeout_seconds: Number(cfg.performance?.idle_conn_timeout_seconds ?? 90),
      connect_timeout_seconds: Number(cfg.performance?.connect_timeout_seconds ?? 15),
      failure_cooldown_seconds: Number(cfg.performance?.failure_cooldown_seconds ?? 60),
      attempt_timeout_seconds: Number(cfg.performance?.attempt_timeout_seconds ?? 60),
      first_event_timeout_seconds: Number(cfg.performance?.first_event_timeout_seconds ?? 0),
      stream_idle_timeout_seconds: Number(cfg.performance?.stream_idle_timeout_seconds ?? 0),
      max_anonymous_exits: Number(cfg.performance?.max_anonymous_exits ?? 0),
      free_tier_block_seconds: Number(cfg.performance?.free_tier_block_seconds ?? 0),
    },
    logging: {
      level: cfg.logging?.level ?? "info",
      ring_size: Number(cfg.logging?.ring_size ?? 2000),
      file_path: cfg.logging?.file_path ?? "",
      dump_request_bodies: Boolean(cfg.logging?.dump_request_bodies),
    },
  };
}

export async function persistSavedSecretRemoval(params: {
  bucket: OpenCodeSecretBucket;
  removeIds: ReadonlySet<string> | readonly string[];
  getConfig: () => Promise<OpenCodeConfigView>;
  putConfig: (payload: OpenCodeConfigPutPayload) => Promise<OpenCodeConfigPutResponse>;
}): Promise<OpenCodeConfigPutResponse | null> {
  const idsToRemove = new Set(params.removeIds);
  if (idsToRemove.size === 0) return null;

  const currentConfig = await params.getConfig();
  const currentItems = currentConfig[params.bucket] ?? [];
  const kept = currentItems.filter((item) => !idsToRemove.has(item.id));
  if (kept.length === currentItems.length) {
    return { result: {}, config: currentConfig };
  }

  const payload = buildOpenCodePutPayload(currentConfig, {
    [params.bucket]: toSecretInputs(kept),
  });
  return params.putConfig(payload);
}

export async function persistOpenCodeProxyTrashMutation(params: {
  action: "trash" | "restore" | "delete_forever";
  ids: ReadonlySet<string> | readonly string[];
  getConfig: () => Promise<OpenCodeConfigView>;
  putConfig: (payload: OpenCodeConfigPutPayload) => Promise<OpenCodeConfigPutResponse>;
}): Promise<OpenCodeConfigPutResponse | null> {
  const idSet = new Set(params.ids);
  if (idSet.size === 0) return null;

  const currentConfig = await params.getConfig();
  const active = currentConfig.proxies ?? [];
  const trashed = currentConfig.trashed_proxies ?? [];

  let nextActive = active;
  let nextTrashed = trashed;

  if (params.action === "trash") {
    const moving = active.filter((item) => idSet.has(item.id));
    if (moving.length === 0) return { result: {}, config: currentConfig };
    nextActive = active.filter((item) => !idSet.has(item.id));
    const existingTrashedIds = new Set(trashed.map((item) => item.id));
    nextTrashed = [...trashed, ...moving.filter((item) => !existingTrashedIds.has(item.id))];
  } else if (params.action === "restore") {
    const restoring = trashed.filter((item) => idSet.has(item.id));
    if (restoring.length === 0) return { result: {}, config: currentConfig };
    nextTrashed = trashed.filter((item) => !idSet.has(item.id));
    const existingActiveIds = new Set(active.map((item) => item.id));
    nextActive = [...active, ...restoring.filter((item) => !existingActiveIds.has(item.id))];
  } else {
    nextTrashed = trashed.filter((item) => !idSet.has(item.id));
    if (nextTrashed.length === trashed.length) return { result: {}, config: currentConfig };
  }

  const payload = buildOpenCodePutPayload(currentConfig, {
    proxies: toSecretInputs(nextActive),
    trashed_proxies: toSecretInputs(nextTrashed),
  });
  return params.putConfig(payload);
}
