import type { HubSettingsView, TunnelStatus } from "../types/hub";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

let csrfToken = "";
let sessionVersion = 0;
let unauthorizedHandler: (() => void) | null = null;

export function setCsrfToken(token: string): void {
  csrfToken = token;
}

export function bumpSessionVersion(): number {
  sessionVersion += 1;
  return sessionVersion;
}

export function getSessionVersion(): number {
  return sessionVersion;
}

export function setUnauthorizedHandler(fn: (() => void) | null): void {
  unauthorizedHandler = fn;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function extractError(payload: unknown, fallbackStatus: number): { code: string; message: string } {
  if (isRecord(payload)) {
    if (isRecord(payload["error"])) {
      const code = typeof payload["error"]["code"] === "string" ? payload["error"]["code"] : `http_${fallbackStatus}`;
      const message =
        typeof payload["error"]["message"] === "string"
          ? payload["error"]["message"]
          : `Request failed with HTTP ${fallbackStatus}`;
      return { code, message };
    }
    if (typeof payload["error"] === "string") {
      return { code: `http_${fallbackStatus}`, message: payload["error"] };
    }
    if (typeof payload["message"] === "string") {
      return { code: `http_${fallbackStatus}`, message: payload["message"] };
    }
  }
  return { code: `http_${fallbackStatus}`, message: `Request failed with HTTP ${fallbackStatus}` };
}

async function sendAuthenticatedRequest(url: string, init: RequestInit = {}): Promise<Response> {
  const capturedVersion = sessionVersion;
  const method = (init.method ?? "GET").toUpperCase();
  const headers = new Headers(init.headers);
  const isFormData = typeof FormData !== "undefined" && init.body instanceof FormData;
  if (init.body !== undefined && !isFormData && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  if (method !== "GET" && method !== "HEAD" && csrfToken !== "") {
    headers.set("X-CSRF-Token", csrfToken);
  }

  const response = await fetch(url, {
    ...init,
    credentials: "same-origin",
    headers,
  });

  if (capturedVersion !== sessionVersion) {
    throw new DOMException("Session changed during request", "AbortError");
  }

  if (response.status === 401 && url !== "/api/hub/auth/login") {
    csrfToken = "";
    unauthorizedHandler?.();
  }

  return response;
}

export function parseContentDispositionFilename(header: string | null, fallback: string): string {
  if (!header) return fallback;
  const match = /filename\*?=(?:UTF-8''|")?([^\r\n";]+)/i.exec(header);
  if (!match?.[1]) return fallback;
  let candidate = match[1].trim().replace(/^["']|["']$/g, "");
  try {
    candidate = decodeURIComponent(candidate);
  } catch {
    // keep raw segment when percent-encoding is malformed
  }
  const base = candidate.split(/[/\\]/).pop()?.trim() ?? "";
  return base !== "" ? base : fallback;
}

export async function apiRequest<T>(url: string, init: RequestInit = {}): Promise<T> {
  const response = await sendAuthenticatedRequest(url, init);

  if (response.status === 204) {
    return undefined as T;
  }

  const text = await response.text();
  let parsed: unknown = undefined;
  if (text.trim() !== "") {
    try {
      parsed = JSON.parse(text) as unknown;
    } catch {
      parsed = text;
    }
  }

  if (!response.ok) {
    const err = extractError(parsed, response.status);
    throw new ApiError(response.status, err.code, err.message);
  }

  return parsed as T;
}

export async function apiDownloadPost(
  url: string,
  body: unknown,
  fallbackFilename: string,
): Promise<{ blob: Blob; filename: string }> {
  const response = await sendAuthenticatedRequest(url, {
    method: "POST",
    body: JSON.stringify(body),
  });

  if (!response.ok) {
    const text = await response.text();
    let parsed: unknown = text;
    if (text.trim() !== "") {
      try {
        parsed = JSON.parse(text) as unknown;
      } catch {
        // keep raw response text
      }
    }
    const err = extractError(parsed, response.status);
    throw new ApiError(response.status, err.code, err.message);
  }

  const blob = await response.blob();
  const filename = parseContentDispositionFilename(
    response.headers.get("Content-Disposition"),
    fallbackFilename,
  );
  return { blob, filename };
}

export async function streamSSEPost(
  url: string,
  body: unknown,
  onEvent: (event: string, data: unknown) => void,
  signal?: AbortSignal,
  options?: { onHeaders?: (headers: Headers) => void },
): Promise<void> {
  const headers = new Headers({
    "Content-Type": "application/json",
    Accept: "text/event-stream",
  });
  if (csrfToken !== "") {
    headers.set("X-CSRF-Token", csrfToken);
  }

  const response = await fetch(url, {
    method: "POST",
    credentials: "same-origin",
    headers,
    body: JSON.stringify(body),
    signal,
  });

  if (response.status === 401) {
    csrfToken = "";
    unauthorizedHandler?.();
  }

  if (!response.ok || !response.body) {
    const text = await response.text();
    let parsed: unknown = text;
    try {
      parsed = JSON.parse(text) as unknown;
    } catch {
      // keep raw text
    }
    const err = extractError(parsed, response.status);
    throw new ApiError(response.status, err.code, err.message);
  }

  options?.onHeaders?.(response.headers);

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  const processBlock = (block: string) => {
    const lines = block.split("\n");
    let eventName = "message";
    const dataLines: string[] = [];
    for (const line of lines) {
      if (line.startsWith("event:")) {
        eventName = line.slice(6).trim();
      } else if (line.startsWith("data:")) {
        dataLines.push(line.slice(5).trim());
      }
    }
    if (dataLines.length === 0) return;
    const raw = dataLines.join("\n");
    try {
      onEvent(eventName, JSON.parse(raw) as unknown);
    } catch {
      onEvent(eventName, raw);
    }
  };

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true }).replace(/\r\n/g, "\n");
    let splitIndex = buffer.indexOf("\n\n");
    while (splitIndex !== -1) {
      const chunk = buffer.slice(0, splitIndex).trim();
      buffer = buffer.slice(splitIndex + 2);
      if (chunk !== "") processBlock(chunk);
      splitIndex = buffer.indexOf("\n\n");
    }
  }
  buffer += decoder.decode().replace(/\r\n/g, "\n");
  if (buffer.trim() !== "") {
    processBlock(buffer.trim());
  }
}

export interface PlaygroundToolCall {
  id?: string;
  index?: number;
  name: string;
  arguments?: string;
  status?: "pending" | "ok" | "error";
  summary?: string;
}

export interface PlaygroundSSEDelta {
  text?: string;
  reasoning?: string;
  toolCalls?: PlaygroundToolCall[];
  error?: string;
  requestId?: string;
  done?: boolean;
}

export function sanitizePlaygroundReasoning(raw: string): string {
  if (raw.trim().toLowerCase() === "[redacted thinking]") {
    return "";
  }
  return raw;
}

export function mergePlaygroundToolCalls(
  existing: PlaygroundToolCall[] | undefined,
  incoming: PlaygroundToolCall[] | undefined,
): PlaygroundToolCall[] | undefined {
  if (!incoming || incoming.length === 0) return existing;
  const next = existing ? existing.map((item) => ({ ...item })) : [];
  for (const inc of incoming) {
    const matchIdx = next.findIndex(
      (item) =>
        (inc.id && item.id === inc.id) ||
        (inc.index !== undefined && item.index === inc.index),
    );
    if (matchIdx >= 0) {
      const cur = next[matchIdx]!;
      next[matchIdx] = {
        ...cur,
        id: inc.id ?? cur.id,
        index: inc.index ?? cur.index,
        name: inc.name || cur.name,
        arguments:
          inc.status && inc.status !== "pending"
            ? (inc.arguments ?? cur.arguments)
            : inc.arguments !== undefined
              ? `${cur.arguments ?? ""}${inc.arguments}`
              : cur.arguments,
        status: inc.status && inc.status !== "pending" ? inc.status : (cur.status ?? inc.status),
        summary: inc.summary ?? cur.summary,
      };
    } else {
      next.push({ ...inc });
    }
  }
  return next.length > 0 ? next : undefined;
}

function parseToolCallsArray(raw: unknown): PlaygroundToolCall[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const out: PlaygroundToolCall[] = [];
  for (const item of raw) {
    if (!isRecord(item)) continue;
    const index = typeof item["index"] === "number" ? item["index"] : undefined;
    const id = typeof item["id"] === "string" && item["id"] ? item["id"] : undefined;
    const fn = isRecord(item["function"]) ? item["function"] : item;
    const name = typeof fn["name"] === "string" ? fn["name"] : "";
    const argsRaw =
      typeof fn["arguments"] === "string"
        ? fn["arguments"]
        : isRecord(item["input"])
          ? JSON.stringify(item["input"])
          : undefined;
    if (name || argsRaw || id || index !== undefined) {
      out.push({
        ...(id ? { id } : {}),
        ...(index !== undefined ? { index } : {}),
        name,
        ...(argsRaw !== undefined ? { arguments: argsRaw } : {}),
        status: "pending",
      });
    }
  }
  return out.length > 0 ? out : undefined;
}

export function extractPlaygroundSSEDelta(
  eventName: string,
  data: unknown,
): PlaygroundSSEDelta {
  if (data === "[DONE]") {
    return { done: true };
  }
  if (!isRecord(data)) {
    return {};
  }
  const requestId = typeof data["id"] === "string" ? data["id"] : undefined;

  if (eventName === "playground_tool") {
    const name = typeof data["name"] === "string" ? data["name"] : "";
    if (!name) return { requestId };
    const statusRaw = data["status"];
    const status: PlaygroundToolCall["status"] =
      statusRaw === "ok" ? "ok" : statusRaw === "error" ? "error" : "pending";
    return {
      toolCalls: [
        {
          ...(typeof data["id"] === "string" && data["id"] ? { id: data["id"] } : {}),
          name,
          ...(typeof data["arguments"] === "string" ? { arguments: data["arguments"] } : {}),
          status,
          ...(typeof data["summary"] === "string" ? { summary: data["summary"] } : {}),
        },
      ],
    };
  }

  if (
    eventName === "error" ||
    data["type"] === "error" ||
    data["type"] === "response.failed" ||
    isRecord(data["error"])
  ) {
    const errObj = isRecord(data["error"]) ? data["error"] : data;
    const msg = typeof errObj["message"] === "string" ? errObj["message"] : "Streaming error";
    return { error: msg, requestId };
  }

  const choices = data["choices"];
  if (Array.isArray(choices) && isRecord(choices[0])) {
    const delta = choices[0]["delta"];
    if (isRecord(delta)) {
      const text = typeof delta["content"] === "string" && delta["content"].length > 0 ? delta["content"] : undefined;
      const rawReasoning =
        typeof delta["reasoning_content"] === "string" && delta["reasoning_content"].length > 0
          ? delta["reasoning_content"]
          : typeof delta["reasoning"] === "string" && delta["reasoning"].length > 0
            ? delta["reasoning"]
            : undefined;
      const reasoning =
        rawReasoning !== undefined && sanitizePlaygroundReasoning(rawReasoning) !== ""
          ? rawReasoning
          : undefined;
      const toolCalls = parseToolCallsArray(delta["tool_calls"]);
      if (text !== undefined || reasoning !== undefined || toolCalls !== undefined) {
        const result: PlaygroundSSEDelta = { requestId };
        if (text !== undefined) result.text = text;
        if (reasoning !== undefined) result.reasoning = reasoning;
        if (toolCalls !== undefined) result.toolCalls = toolCalls;
        return result;
      }
    }
    const msg = choices[0]["message"];
    if (isRecord(msg)) {
      const text = typeof msg["content"] === "string" && msg["content"].length > 0 ? msg["content"] : undefined;
      const rawReasoning =
        typeof msg["reasoning_content"] === "string" && msg["reasoning_content"].length > 0
          ? msg["reasoning_content"]
          : typeof msg["reasoning"] === "string" && msg["reasoning"].length > 0
            ? msg["reasoning"]
            : undefined;
      const reasoning =
        rawReasoning !== undefined && sanitizePlaygroundReasoning(rawReasoning) !== ""
          ? rawReasoning
          : undefined;
      const toolCalls = parseToolCallsArray(msg["tool_calls"]);
      if (text !== undefined || reasoning !== undefined || toolCalls !== undefined) {
        const result: PlaygroundSSEDelta = { requestId };
        if (text !== undefined) result.text = text;
        if (reasoning !== undefined) result.reasoning = reasoning;
        if (toolCalls !== undefined) result.toolCalls = toolCalls;
        return result;
      }
    }
  }

  const eventType = typeof data["type"] === "string" ? data["type"] : eventName;

  if (eventType === "response.output_text.delta" && typeof data["delta"] === "string") {
    return { text: data["delta"], requestId };
  }

  if (eventType === "response.output_item.added" && isRecord(data["item"])) {
    const item = data["item"];
    if (item["type"] === "function_call" && typeof item["name"] === "string") {
      const id =
        typeof item["call_id"] === "string"
          ? item["call_id"]
          : typeof item["id"] === "string"
            ? item["id"]
            : undefined;
      return {
        requestId,
        toolCalls: [
          {
            ...(id ? { id } : {}),
            name: item["name"],
            ...(typeof item["arguments"] === "string" ? { arguments: item["arguments"] } : {}),
            status: "pending",
          },
        ],
      };
    }
  }

  if (eventType === "response.function_call_arguments.delta" && typeof data["delta"] === "string") {
    const itemId = typeof data["item_id"] === "string" ? data["item_id"] : undefined;
    return {
      requestId,
      toolCalls: [{ ...(itemId ? { id: itemId } : {}), name: "", arguments: data["delta"], status: "pending" }],
    };
  }

  if (
    eventType === "response.reasoning_summary_text.delta" ||
    eventType === "response.reasoning_text.delta" ||
    eventType === "response.reasoning.delta"
  ) {
    const rawDelta =
      typeof data["delta"] === "string" && data["delta"].length > 0
        ? data["delta"]
        : isRecord(data["delta"]) && typeof data["delta"]["text"] === "string" && data["delta"]["text"].length > 0
          ? data["delta"]["text"]
          : undefined;
    if (rawDelta !== undefined && sanitizePlaygroundReasoning(rawDelta) !== "") {
      return { reasoning: rawDelta, requestId };
    }
  }

  if (eventType === "content_block_start" && isRecord(data["content_block"])) {
    const cb = data["content_block"];
    const index = typeof data["index"] === "number" ? data["index"] : undefined;
    if (cb["type"] === "tool_use" && typeof cb["name"] === "string") {
      return {
        requestId,
        toolCalls: [
          {
            ...(typeof cb["id"] === "string" ? { id: cb["id"] } : {}),
            ...(index !== undefined ? { index } : {}),
            name: cb["name"],
            status: "pending",
          },
        ],
      };
    }
  }

  if (eventType === "content_block_delta" && isRecord(data["delta"])) {
    const d = data["delta"];
    if (d["type"] === "text_delta" && typeof d["text"] === "string") {
      return { text: d["text"], requestId };
    }
    if (d["type"] === "input_json_delta" && typeof d["partial_json"] === "string") {
      const index = typeof data["index"] === "number" ? data["index"] : undefined;
      return {
        requestId,
        toolCalls: [
          {
            ...(index !== undefined ? { index } : {}),
            name: "",
            arguments: d["partial_json"],
            status: "pending",
          },
        ],
      };
    }
    if (d["type"] === "thinking_delta") {
      const thinking =
        typeof d["thinking"] === "string"
          ? d["thinking"]
          : typeof d["text"] === "string"
            ? d["text"]
            : undefined;
      if (thinking !== undefined && sanitizePlaygroundReasoning(thinking) !== "") {
        return { reasoning: thinking, requestId };
      }
    }
  }

  return { requestId };
}

export function extractPlaygroundResponse(payload: unknown): {
  text: string;
  reasoning: string;
  toolCalls?: PlaygroundToolCall[];
} {
  if (payload === undefined || payload === null) return { text: "", reasoning: "" };
  if (typeof payload === "string") return { text: payload, reasoning: "" };
  if (!isRecord(payload)) return { text: JSON.stringify(payload, null, 2), reasoning: "" };

  const choices = payload["choices"];
  if (Array.isArray(choices) && isRecord(choices[0])) {
    const msg = choices[0]["message"];
    if (isRecord(msg)) {
      const rawReasoning =
        typeof msg["reasoning_content"] === "string"
          ? msg["reasoning_content"]
          : typeof msg["reasoning"] === "string"
            ? msg["reasoning"]
            : "";
      const reasoning = sanitizePlaygroundReasoning(rawReasoning);
      const toolCalls = parseToolCallsArray(msg["tool_calls"]);
      if (typeof msg["content"] === "string") {
        return { text: msg["content"], reasoning, ...(toolCalls ? { toolCalls } : {}) };
      }
      if (Array.isArray(msg["content"])) {
        const textParts = msg["content"]
          .filter((b): b is Record<string, unknown> => isRecord(b) && typeof b["text"] === "string")
          .map((b) => String(b["text"] ?? ""));
        return { text: textParts.join("\n"), reasoning, ...(toolCalls ? { toolCalls } : {}) };
      }
      if (reasoning !== "" || toolCalls !== undefined) {
        return { text: "", reasoning, ...(toolCalls ? { toolCalls } : {}) };
      }
    }
  }

  const content = payload["content"];
  if (Array.isArray(content)) {
    const thinkingParts: string[] = [];
    const textParts: string[] = [];
    const toolCalls: PlaygroundToolCall[] = [];
    for (const block of content) {
      if (!isRecord(block)) continue;
      if (block["type"] === "thinking" && typeof block["thinking"] === "string") {
        const clean = sanitizePlaygroundReasoning(block["thinking"]);
        if (clean) thinkingParts.push(clean);
      } else if (block["type"] === "text" && typeof block["text"] === "string") {
        textParts.push(block["text"]);
      } else if (block["type"] === "tool_use" && typeof block["name"] === "string") {
        toolCalls.push({
          ...(typeof block["id"] === "string" ? { id: block["id"] } : {}),
          name: block["name"],
          ...(isRecord(block["input"]) ? { arguments: JSON.stringify(block["input"]) } : {}),
          status: "pending",
        });
      }
    }
    if (textParts.length > 0 || thinkingParts.length > 0 || toolCalls.length > 0) {
      return {
        text: textParts.join("\n"),
        reasoning: thinkingParts.join("\n\n"),
        ...(toolCalls.length > 0 ? { toolCalls } : {}),
      };
    }
  }

  const output = payload["output"];
  if (Array.isArray(output)) {
    const reasoningParts: string[] = [];
    const textParts: string[] = [];
    const toolCalls: PlaygroundToolCall[] = [];
    for (const item of output) {
      if (!isRecord(item)) continue;
      if (item["type"] === "reasoning") {
        if (Array.isArray(item["summary"])) {
          for (const s of item["summary"]) {
            if (isRecord(s) && typeof s["text"] === "string") {
              const clean = sanitizePlaygroundReasoning(s["text"]);
              if (clean) reasoningParts.push(clean);
            }
          }
        }
        if (Array.isArray(item["content"])) {
          for (const c of item["content"]) {
            if (isRecord(c) && typeof c["text"] === "string") {
              const clean = sanitizePlaygroundReasoning(c["text"]);
              if (clean) reasoningParts.push(clean);
            }
          }
        }
        continue;
      }
      if (item["type"] === "function_call" && typeof item["name"] === "string") {
        const id =
          typeof item["call_id"] === "string"
            ? item["call_id"]
            : typeof item["id"] === "string"
              ? item["id"]
              : undefined;
        toolCalls.push({
          ...(id ? { id } : {}),
          name: item["name"],
          ...(typeof item["arguments"] === "string" ? { arguments: item["arguments"] } : {}),
          status: "pending",
        });
        continue;
      }
      if (Array.isArray(item["content"])) {
        for (const part of item["content"]) {
          if (isRecord(part) && typeof part["text"] === "string") {
            textParts.push(part["text"]);
          }
        }
      }
    }
    const fallbackText =
      textParts.length > 0
        ? textParts.join("\n")
        : typeof payload["output_text"] === "string"
          ? payload["output_text"]
          : "";
    if (fallbackText !== "" || reasoningParts.length > 0 || toolCalls.length > 0) {
      return {
        text: fallbackText,
        reasoning: reasoningParts.join("\n\n"),
        ...(toolCalls.length > 0 ? { toolCalls } : {}),
      };
    }
  }

  if (typeof payload["output_text"] === "string") {
    return { text: payload["output_text"], reasoning: "" };
  }

  return { text: JSON.stringify(payload, null, 2), reasoning: "" };
}

export function derivedGatewayOrigin(gatewayListen: string): string {
  const host = typeof window !== "undefined" ? window.location.hostname : "127.0.0.1";
  const proto = typeof window !== "undefined" ? window.location.protocol : "http:";
  const idx = gatewayListen.lastIndexOf(":");
  const port = idx >= 0 ? gatewayListen.slice(idx + 1) : "8080";
  return `${proto}//${host}:${port}`;
}

function normalizeGatewayOrigin(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (trimmed === "") return "";
  return /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`;
}

/**
 * Resolves the origin clients must call: a live tunnel wins over the configured
 * public gateway URL, which wins over the loopback listener derived at runtime.
 */
export function resolveGatewayOrigin(
  gatewayListen: string,
  publicGatewayUrl?: string,
  activeTunnelUrl?: string,
): string {
  const tunnelOrigin = normalizeGatewayOrigin(activeTunnelUrl ?? "");
  if (tunnelOrigin !== "") return tunnelOrigin;
  const publicOrigin = normalizeGatewayOrigin(publicGatewayUrl ?? "");
  if (publicOrigin !== "") return publicOrigin;
  return derivedGatewayOrigin(gatewayListen);
}

export interface GatewayPublishContext {
  gatewayListen: string;
  publicGatewayUrl?: string;
  activeTunnelUrl?: string;
}

/**
 * Reads the publish-facing gateway addresses. Both endpoints are optional at
 * runtime (older servers, restarting hub), so failures degrade to loopback.
 */
export async function fetchGatewayPublishContext(): Promise<GatewayPublishContext> {
  const [settings, tunnel] = await Promise.all([
    apiRequest<HubSettingsView>("/api/hub/settings").catch(() => null),
    apiRequest<TunnelStatus>("/api/hub/tunnel").catch(() => null),
  ]);
  return {
    gatewayListen: settings?.effective?.gateway_listen ?? ":8080",
    publicGatewayUrl: settings?.public_gateway_url,
    activeTunnelUrl: tunnel?.running ? tunnel.public_url : undefined,
  };
}

export function updateRevealPolicy(payload: {
  password: string;
  require_reauth_for_reveal: boolean;
}): Promise<{ require_reauth_for_reveal: boolean }> {
  return apiRequest<{ require_reauth_for_reveal: boolean }>("/api/hub/auth/reveal-policy", {
    method: "PUT",
    body: JSON.stringify(payload),
  });
}
