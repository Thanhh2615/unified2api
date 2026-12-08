import type {
  OpenCodeAnonymousBackoffConfig,
  OpenCodeConfigView,
  OpenCodeLogEvent,
  OpenCodeMonitorResponse,
  OpenCodeOAuthView,
  OpenCodeRotationGroup,
  OpenCodeRotationSnapshot,
  OpenCodeSecretInput,
  OpenCodeSecretView,
  ProxyCheckVerdictState,
} from "./types";

export interface ClassifiedProxyCheck {
  state: ProxyCheckVerdictState;
  reason: string;
  latency_ms: number | null;
  status: number | null;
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

  return {
    state: state as ProxyCheckVerdictState,
    reason,
    latency_ms: latency,
    status,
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
