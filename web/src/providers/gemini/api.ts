import { apiRequest } from "../../lib/api";
import type {
  GeminiConfigResponse,
  GeminiCookieCheckResult,
  GeminiCookieListResponse,
  GeminiCookieRotateResult,
  GeminiCookieSyncResult,
  GeminiLogsResponse,
  GeminiMirrorConfig,
  GeminiMirrorLaunchResponse,
  GeminiMirrorPoolResponse,
  GeminiModelItem,
  GeminiModelsResponse,
  GeminiProxyListResponse,
  GeminiRequestsResponse,
  GeminiRuntimeConfig,
  GeminiStats,
  GeminiTestResult,
  GeminiTimeseries,
  GeminiTimeseriesRange,
  GeminiUpdateConfigResponse,
  GeminiUsageResponse,
  GeminiVideoQuota,
  ParsedCookieImport,
} from "./types";

const BASE = "/api/providers/gemini";

function jsonInit(method: "POST" | "PUT" | "PATCH" | "DELETE", body?: unknown): RequestInit {
  return {
    method,
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  };
}

export async function getGeminiStats(hours = 24): Promise<GeminiStats> {
  const qs = new URLSearchParams({ hours: String(hours) });
  return apiRequest<GeminiStats>(`${BASE}/stats?${qs.toString()}`);
}

export async function getGeminiTimeseries(
  range: GeminiTimeseriesRange = "24h",
): Promise<GeminiTimeseries> {
  const qs = new URLSearchParams({ range });
  return apiRequest<GeminiTimeseries>(`${BASE}/timeseries?${qs.toString()}`);
}

export async function runGeminiTestProbe(options?: {
  proxyId?: number;
  prompt?: string;
}): Promise<GeminiTestResult> {
  const qs = new URLSearchParams();
  if (options?.proxyId !== undefined) {
    qs.set("proxy_id", String(options.proxyId));
  }
  if (options?.prompt) {
    qs.set("prompt", options.prompt);
  }
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return apiRequest<GeminiTestResult>(`${BASE}/test${suffix}`);
}

export async function listGeminiCookies(): Promise<GeminiCookieListResponse> {
  return apiRequest<GeminiCookieListResponse>(`${BASE}/cookies`);
}

export async function createGeminiCookie(payload: {
  label: string;
  cookie: string;
  note?: string;
  authuser?: number;
}): Promise<{ id: number }> {
  return apiRequest<{ id: number }>(`${BASE}/cookies`, jsonInit("POST", payload));
}

export async function updateGeminiCookie(
  id: number,
  payload: {
    label?: string;
    note?: string;
    status?: string;
    authuser?: number;
    proxy_id?: number;
  },
): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/cookies/${id}`, jsonInit("PATCH", payload));
}

export async function deleteGeminiCookie(id: number): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/cookies/${id}`, jsonInit("DELETE"));
}

export async function toggleGeminiCookie(id: number): Promise<{ status: string }> {
  return apiRequest<{ status: string }>(`${BASE}/cookies/${id}/toggle`, jsonInit("POST"));
}

export async function checkGeminiCookie(id: number): Promise<GeminiCookieCheckResult> {
  return apiRequest<GeminiCookieCheckResult>(`${BASE}/cookies/${id}/check`, jsonInit("POST"));
}

export async function rotateGeminiCookie(id: number): Promise<GeminiCookieRotateResult> {
  return apiRequest<GeminiCookieRotateResult>(`${BASE}/cookies/${id}/rotate`, jsonInit("POST"));
}

export async function syncGeminiCookie(payload: {
  label: string;
  authuser?: number;
  cookie: string;
}): Promise<GeminiCookieSyncResult> {
  return apiRequest<GeminiCookieSyncResult>(`${BASE}/cookies/sync`, jsonInit("POST", payload));
}

export async function listGeminiModels(): Promise<GeminiModelsResponse> {
  const raw = await apiRequest<unknown>(`${BASE}/models`);
  if (raw && typeof raw === "object") {
    const obj = raw as Record<string, unknown>;
    const objectName = typeof obj.object === "string" ? obj.object : "list";
    const pickList = Array.isArray(obj.items)
      ? (obj.items as GeminiModelItem[])
      : Array.isArray(obj.data)
        ? (obj.data as GeminiModelItem[])
        : Array.isArray(obj.models)
          ? (obj.models as GeminiModelItem[])
          : [];
    return {
      object: objectName,
      data: pickList,
      total: typeof obj.total === "number" ? obj.total : pickList.length,
    };
  }
  return { object: "list", data: [], total: 0 };
}

export function isGeminiRequestOk(status: number | string): boolean {
  if (typeof status === "number") return status === 200;
  const normalized = String(status).trim().toLowerCase();
  return normalized === "200" || normalized === "ok";
}

export async function getGeminiVideoQuota(hours = 8): Promise<GeminiVideoQuota> {
  const qs = new URLSearchParams({ hours: String(hours) });
  return apiRequest<GeminiVideoQuota>(`${BASE}/video-quota?${qs.toString()}`);
}

export async function listGeminiProxies(): Promise<GeminiProxyListResponse> {
  return apiRequest<GeminiProxyListResponse>(`${BASE}/proxies`);
}

export async function createGeminiProxy(payload: {
  name: string;
  url: string;
  weight?: number;
}): Promise<{ id: number }> {
  return apiRequest<{ id: number }>(`${BASE}/proxies`, jsonInit("POST", payload));
}

export async function updateGeminiProxy(
  id: number,
  payload: {
    name?: string;
    url?: string;
    weight?: number;
    enabled?: boolean;
  },
): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/proxies/${id}`, jsonInit("PATCH", payload));
}

export async function deleteGeminiProxy(id: number): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/proxies/${id}`, jsonInit("DELETE"));
}

export async function toggleGeminiProxy(id: number): Promise<{ enabled: boolean }> {
  return apiRequest<{ enabled: boolean }>(`${BASE}/proxies/${id}/toggle`, jsonInit("POST"));
}

export async function resetGeminiProxy(id: number): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/proxies/${id}/reset`, jsonInit("POST"));
}

export async function probeGeminiProxies(ids?: readonly number[]): Promise<GeminiProxyListResponse> {
  return apiRequest<GeminiProxyListResponse>(
    `${BASE}/proxies/probe`,
    jsonInit("POST", ids && ids.length > 0 ? { ids } : {}),
  );
}

export async function trashGeminiProxy(id: number): Promise<{ trashed: boolean }> {
  return apiRequest<{ trashed: boolean }>(`${BASE}/proxies/${id}/trash`, jsonInit("POST"));
}

export async function restoreGeminiProxy(id: number): Promise<{ trashed: boolean }> {
  return apiRequest<{ trashed: boolean }>(`${BASE}/proxies/${id}/restore`, jsonInit("POST"));
}

export async function getGeminiUsage(): Promise<GeminiUsageResponse> {
  return apiRequest<GeminiUsageResponse>(`${BASE}/usage`);
}

export async function listGeminiMirrorPool(): Promise<GeminiMirrorPoolResponse> {
  return apiRequest<GeminiMirrorPoolResponse>(`${BASE}/mirror/pool`);
}

export async function launchGeminiMirror(accountId?: number): Promise<GeminiMirrorLaunchResponse> {
  return apiRequest<GeminiMirrorLaunchResponse>(
    `${BASE}/mirror/launch`,
    jsonInit("POST", accountId ? { account_id: accountId } : {}),
  );
}

export async function getGeminiConfig(): Promise<GeminiConfigResponse> {
  const res = await apiRequest<{
    config: GeminiRuntimeConfig & Record<string, unknown>;
    models: string[];
    deploy: GeminiConfigResponse["deploy"];
    mirror?: GeminiMirrorConfig;
    restart_required?: boolean;
    restart_fields?: string[];
  }>(`${BASE}/config`);
  return {
    config: res.config,
    models: Array.isArray(res.models) ? res.models : [],
    deploy: res.deploy ?? {},
    mirror: res.mirror,
    restart_required: res.restart_required,
    restart_fields: res.restart_fields,
    raw: res.config ? { ...res.config } : {},
  };
}

/**
 * Merges updated form fields onto the complete loaded RuntimeConfig payload so
 * unedited fields never fall back to Go zero values during PUT /config.
 */
export function mergeGeminiRuntimeConfig(
  base: GeminiRuntimeConfig,
  rawLoaded: Record<string, unknown> | undefined,
  patch: Partial<GeminiRuntimeConfig>,
): GeminiRuntimeConfig & Record<string, unknown> {
  return {
    ...(rawLoaded ?? {}),
    ...base,
    ...patch,
  };
}

export async function updateGeminiConfig(
  payload: GeminiRuntimeConfig & Record<string, unknown>,
): Promise<GeminiUpdateConfigResponse> {
  return apiRequest<GeminiUpdateConfigResponse>(`${BASE}/config`, jsonInit("PUT", payload));
}

export async function listGeminiRequests(params?: {
  limit?: number;
  offset?: number;
  model?: string;
  status?: string;
}): Promise<GeminiRequestsResponse> {
  const qs = new URLSearchParams();
  if (params?.limit !== undefined) qs.set("limit", String(params.limit));
  if (params?.offset !== undefined) qs.set("offset", String(params.offset));
  if (params?.model) qs.set("model", params.model);
  if (params?.status && params.status !== "all") qs.set("status", params.status);
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return apiRequest<GeminiRequestsResponse>(`${BASE}/requests${suffix}`);
}

export async function listGeminiLogs(params?: {
  tail?: number;
  sinceId?: number;
  source?: string;
  level?: string;
  q?: string;
}): Promise<GeminiLogsResponse> {
  const qs = new URLSearchParams();
  if (params?.tail !== undefined) qs.set("tail", String(params.tail));
  if (params?.sinceId !== undefined && params.sinceId > 0) {
    qs.set("since_id", String(params.sinceId));
  }
  if (params?.source) qs.set("source", params.source);
  if (params?.level) qs.set("level", params.level);
  if (params?.q) qs.set("q", params.q);
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return apiRequest<GeminiLogsResponse>(`${BASE}/logs${suffix}`);
}

export async function clearGeminiLogs(): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`${BASE}/logs`, jsonInit("DELETE"));
}

function summarizeCookieHeader(
  format: ParsedCookieImport["format"],
  cookieHeader: string,
  detectedAuthuser: number | null,
): ParsedCookieImport {
  const names = new Set<string>();
  const normalizedPairs: string[] = [];
  for (const part of cookieHeader.split(";")) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf("=");
    if (eq <= 0) continue;
    const name = trimmed.slice(0, eq).trim();
    const val = trimmed.slice(eq + 1).trim();
    if (!name || !val) continue;
    names.add(name);
    normalizedPairs.push(`${name}=${val}`);
  }
  const cleanHeader = normalizedPairs.join("; ");
  const cookieNames = Array.from(names);
  return {
    format,
    cookieHeader: cleanHeader,
    cookieNames,
    has1PSID: names.has("__Secure-1PSID"),
    has1PSIDTS: names.has("__Secure-1PSIDTS"),
    hasOSID: names.has("OSID"),
    hasSAPISID: names.has("SAPISID"),
    detectedAuthuser,
  };
}

/**
 * Host every Gemini cookie is eventually replayed against.
 */
const GEMINI_COOKIE_HOST = "gemini.google.com";

/**
 * RFC 6265 domain-match: a browser only sends a cookie to host when its Domain equals
 * the host or is a dot-suffix of it. An empty domain (manual header paste) always matches.
 */
function cookieDomainMatchesGemini(domain: string): boolean {
  const clean = domain.trim().toLowerCase().replace(/^\./, "");
  if (!clean) return true;
  return clean === GEMINI_COOKIE_HOST || GEMINI_COOKIE_HOST.endsWith(`.${clean}`);
}

/**
 * Flattens exported cookie objects into "name=value" pairs the way the browser would replay
 * them: drop foreign domains, then keep the most specific domain per name
 * (gemini.google.com beats .google.com) regardless of export order.
 */
function cookiePairsFromExport(entries: unknown[]): string[] {
  const order: string[] = [];
  const best = new Map<string, { value: string; domainLength: number }>();
  for (const item of entries) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const name = typeof rec.name === "string" ? rec.name.trim() : "";
    const value = typeof rec.value === "string" ? rec.value.trim() : "";
    if (!name || !value) continue;
    const domain = typeof rec.domain === "string" ? rec.domain.trim() : "";
    if (!cookieDomainMatchesGemini(domain)) continue;
    const domainLength = domain.replace(/^\./, "").length;
    const prev = best.get(name);
    if (!prev) {
      order.push(name);
      best.set(name, { value, domainLength });
      continue;
    }
    if (domainLength > prev.domainLength) {
      best.set(name, { value, domainLength });
    }
  }
  const pairs: string[] = [];
  for (const name of order) {
    const entry = best.get(name);
    if (entry) pairs.push(`${name}=${entry.value}`);
  }
  return pairs;
}

/**
 * Parses raw Cookie header lines, Copy-as-cURL snippets, or Cookie-Editor JSON
 * arrays/objects into a clean Cookie header plus required-cookie diagnostics.
 */
export function parseManualCookieInput(rawInput: string): ParsedCookieImport {
  const trimmed = rawInput.trim();
  if (!trimmed) {
    return summarizeCookieHeader("raw", "", null);
  }

  const slotMatch = trimmed.match(/gemini\.google\.com\/u\/(\d+)/i);
  const detectedAuthuser =
    slotMatch && Number.isInteger(Number(slotMatch[1])) ? Number(slotMatch[1]) : null;

  // 1. Cookie-Editor JSON array, Playwright storageState ({cookies: [...]}), or name->value map
  if (trimmed.startsWith("[") || trimmed.startsWith("{")) {
    try {
      const parsed = JSON.parse(trimmed) as unknown;
      if (Array.isArray(parsed)) {
        // Every entry belonged to another domain: report an empty json parse instead of
        // handing the raw JSON text back as the Cookie header via the raw branch.
        return summarizeCookieHeader(
          "json",
          cookiePairsFromExport(parsed).join("; "),
          detectedAuthuser,
        );
      } else if (parsed && typeof parsed === "object") {
        const record = parsed as Record<string, unknown>;
        if (Array.isArray(record.cookies)) {
          return summarizeCookieHeader(
            "json",
            cookiePairsFromExport(record.cookies).join("; "),
            detectedAuthuser,
          );
        }
        const pairs: string[] = [];
        for (const [k, v] of Object.entries(record)) {
          if (typeof v === "string" && k.trim() && v.trim()) {
            pairs.push(`${k.trim()}=${v.trim()}`);
          }
        }
        if (pairs.length > 0) {
          return summarizeCookieHeader("json", pairs.join("; "), detectedAuthuser);
        }
      }
    } catch {
      // Fall through to cURL/raw parsing.
    }
  }

  // 2. Copy-as-cURL (-b '...', --cookie '...', or -H 'cookie: ...')
  if (/^\s*curl\b/i.test(trimmed) || /(?:^|\s)(?:-H|--header|-b|--cookie)\s+/i.test(trimmed)) {
    const cleanedCurl = trimmed.replace(/\\\r?\n/g, " ").replace(/\^\r?\n/g, " ");
    const cookiePatterns = [
      /(?:-H|--header)\s+['"]\s*cookie:\s*([^'"]+)['"]/i,
      /(?:-b|--cookie)\s+['"]([^'"]+)['"]/i,
      /(?:-H|--header)\s+\$?'cookie:\s*([^']+)'/i,
    ];
    for (const pattern of cookiePatterns) {
      const m = cleanedCurl.match(pattern);
      if (m?.[1]) {
        return summarizeCookieHeader("curl", m[1].trim(), detectedAuthuser);
      }
    }
  }

  // 3. Raw Cookie header (optional "Cookie:" prefix, optional multi-line)
  const stripped = trimmed
    .replace(/^cookie:\s*/i, "")
    .replace(/\r?\n/g, "; ");
  return summarizeCookieHeader("raw", stripped, detectedAuthuser);
}
