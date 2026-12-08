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

export async function apiRequest<T>(url: string, init: RequestInit = {}): Promise<T> {
  const capturedVersion = sessionVersion;
  const method = (init.method ?? "GET").toUpperCase();
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has("Content-Type")) {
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

export interface PlaygroundSSEDelta {
  text?: string;
  reasoning?: string;
  error?: string;
  requestId?: string;
  done?: boolean;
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
      const reasoning =
        typeof delta["reasoning_content"] === "string" && delta["reasoning_content"].length > 0
          ? delta["reasoning_content"]
          : typeof delta["reasoning"] === "string" && delta["reasoning"].length > 0
            ? delta["reasoning"]
            : undefined;
      if (text !== undefined || reasoning !== undefined) {
        const result: PlaygroundSSEDelta = { requestId };
        if (text !== undefined) result.text = text;
        if (reasoning !== undefined) result.reasoning = reasoning;
        return result;
      }
    }
    const msg = choices[0]["message"];
    if (isRecord(msg)) {
      const text = typeof msg["content"] === "string" && msg["content"].length > 0 ? msg["content"] : undefined;
      const reasoning =
        typeof msg["reasoning_content"] === "string" && msg["reasoning_content"].length > 0
          ? msg["reasoning_content"]
          : typeof msg["reasoning"] === "string" && msg["reasoning"].length > 0
            ? msg["reasoning"]
            : undefined;
      if (text !== undefined || reasoning !== undefined) {
        const result: PlaygroundSSEDelta = { requestId };
        if (text !== undefined) result.text = text;
        if (reasoning !== undefined) result.reasoning = reasoning;
        return result;
      }
    }
  }

  const eventType = typeof data["type"] === "string" ? data["type"] : eventName;

  if (eventType === "response.output_text.delta" && typeof data["delta"] === "string") {
    return { text: data["delta"], requestId };
  }

  if (
    eventType === "response.reasoning_summary_text.delta" ||
    eventType === "response.reasoning_text.delta" ||
    eventType === "response.reasoning.delta"
  ) {
    if (typeof data["delta"] === "string" && data["delta"].length > 0) {
      return { reasoning: data["delta"], requestId };
    }
    if (isRecord(data["delta"]) && typeof data["delta"]["text"] === "string" && data["delta"]["text"].length > 0) {
      return { reasoning: data["delta"]["text"], requestId };
    }
  }

  if (eventType === "content_block_delta" && isRecord(data["delta"])) {
    const d = data["delta"];
    if (d["type"] === "text_delta" && typeof d["text"] === "string") {
      return { text: d["text"], requestId };
    }
    if (d["type"] === "thinking_delta") {
      const thinking =
        typeof d["thinking"] === "string"
          ? d["thinking"]
          : typeof d["text"] === "string"
            ? d["text"]
            : undefined;
      if (thinking !== undefined && thinking.length > 0) {
        return { reasoning: thinking, requestId };
      }
    }
  }

  return { requestId };
}

export function extractPlaygroundResponse(payload: unknown): { text: string; reasoning: string } {
  if (payload === undefined || payload === null) return { text: "", reasoning: "" };
  if (typeof payload === "string") return { text: payload, reasoning: "" };
  if (!isRecord(payload)) return { text: JSON.stringify(payload, null, 2), reasoning: "" };

  const choices = payload["choices"];
  if (Array.isArray(choices) && isRecord(choices[0])) {
    const msg = choices[0]["message"];
    if (isRecord(msg)) {
      const reasoning =
        typeof msg["reasoning_content"] === "string"
          ? msg["reasoning_content"]
          : typeof msg["reasoning"] === "string"
            ? msg["reasoning"]
            : "";
      if (typeof msg["content"] === "string") {
        return { text: msg["content"], reasoning };
      }
      if (Array.isArray(msg["content"])) {
        const textParts = msg["content"]
          .filter((b): b is Record<string, unknown> => isRecord(b) && typeof b["text"] === "string")
          .map((b) => String(b["text"] ?? ""));
        return { text: textParts.join("\n"), reasoning };
      }
      if (reasoning !== "") {
        return { text: "", reasoning };
      }
    }
  }

  const content = payload["content"];
  if (Array.isArray(content)) {
    const thinkingParts: string[] = [];
    const textParts: string[] = [];
    for (const block of content) {
      if (!isRecord(block)) continue;
      if (block["type"] === "thinking" && typeof block["thinking"] === "string") {
        thinkingParts.push(block["thinking"]);
      } else if (block["type"] === "text" && typeof block["text"] === "string") {
        textParts.push(block["text"]);
      }
    }
    if (textParts.length > 0 || thinkingParts.length > 0) {
      return { text: textParts.join("\n"), reasoning: thinkingParts.join("\n\n") };
    }
  }

  const output = payload["output"];
  if (Array.isArray(output)) {
    const reasoningParts: string[] = [];
    const textParts: string[] = [];
    for (const item of output) {
      if (!isRecord(item)) continue;
      if (item["type"] === "reasoning") {
        if (Array.isArray(item["summary"])) {
          for (const s of item["summary"]) {
            if (isRecord(s) && typeof s["text"] === "string") reasoningParts.push(s["text"]);
          }
        }
        if (Array.isArray(item["content"])) {
          for (const c of item["content"]) {
            if (isRecord(c) && typeof c["text"] === "string") reasoningParts.push(c["text"]);
          }
        }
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
    if (fallbackText !== "" || reasoningParts.length > 0) {
      return { text: fallbackText, reasoning: reasoningParts.join("\n\n") };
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
