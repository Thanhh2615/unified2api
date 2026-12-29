import { apiRequest } from "../../lib/api";
import type {
  OpenCodeAvailabilityItem,
  OpenCodeConfigPutPayload,
  OpenCodeConfigPutResponse,
  OpenCodeConfigView,
  OpenCodeDebugInferenceResult,
  OpenCodeDebugModelsResponse,
  OpenCodeLogEvent,
  OpenCodeMonitorResponse,
  OpenCodeOAuthView,
  OpenCodeProxyBlacklistSnapshot,
  OpenCodeProxyCheckResult,
  OpenCodeQuotasResponse,
  OpenCodeReloadResponse,
  OpenCodeRevealResponse,
  OpenCodeRotationSnapshot,
} from "./types";

const BASE = "/api/providers/opencode";

export function buildOpenCodeLogsUrl(limit = 200, after = 0): string {
  const params = new URLSearchParams({ limit: String(limit) });
  if (after > 0) params.set("after", String(after));
  return `${BASE}/logs?${params.toString()}`;
}

export const opencodeApi = {
  getMonitor: (signal?: AbortSignal) =>
    apiRequest<OpenCodeMonitorResponse>(`${BASE}/monitor`, signal ? { signal } : undefined),

  getConfig: (signal?: AbortSignal) =>
    apiRequest<OpenCodeConfigView>(`${BASE}/config`, signal ? { signal } : undefined),

  putConfig: (payload: OpenCodeConfigPutPayload | Record<string, unknown>, signal?: AbortSignal) =>
    apiRequest<OpenCodeConfigPutResponse>(`${BASE}/config`, {
      method: "PUT",
      body: JSON.stringify(payload),
      signal,
    }),

  reloadConfig: (signal?: AbortSignal) =>
    apiRequest<OpenCodeReloadResponse>(`${BASE}/config/reload`, {
      method: "POST",
      body: "{}",
      signal,
    }),

  revealSecrets: (password: string, signal?: AbortSignal) =>
    apiRequest<OpenCodeRevealResponse>(`${BASE}/config/reveal`, {
      method: "POST",
      body: JSON.stringify({ password }),
      signal,
    }),

  checkProxy: (input: { id?: string; value?: string }, signal?: AbortSignal) =>
    apiRequest<OpenCodeProxyCheckResult>(`${BASE}/proxies/check`, {
      method: "POST",
      body: JSON.stringify(input),
      signal,
    }),

  getProxyBlacklist: (signal?: AbortSignal) =>
    apiRequest<OpenCodeProxyBlacklistSnapshot>(
      `${BASE}/proxies/blacklist`,
      signal ? { signal } : undefined,
    ),

  clearProxyBlacklist: (target?: { id?: string; proxy?: string }) =>
    apiRequest<{ cleared: number; snapshot: OpenCodeProxyBlacklistSnapshot }>(
      `${BASE}/proxies/blacklist`,
      {
        method: "DELETE",
        body: JSON.stringify(target ?? {}),
      },
    ),

  getQuotas: (signal?: AbortSignal) =>
    apiRequest<OpenCodeQuotasResponse>(`${BASE}/model-quotas`, signal ? { signal } : undefined),

  getAvailability: (signal?: AbortSignal) =>
    apiRequest<{ models: OpenCodeAvailabilityItem[] }>(
      `${BASE}/models/availability`,
      signal ? { signal } : undefined,
    ),

  probeModels: () =>
    apiRequest<{ models: OpenCodeAvailabilityItem[] }>(`${BASE}/models/probe`, {
      method: "POST",
      body: "{}",
    }),

  restoreModel: (model: string) =>
    apiRequest<{ models: OpenCodeAvailabilityItem[] }>(`${BASE}/models/restore`, {
      method: "POST",
      body: JSON.stringify({ model }),
    }),

  setManualModel: (model: string, manual: boolean) =>
    apiRequest<{ models: OpenCodeAvailabilityItem[] }>(`${BASE}/models/manual`, {
      method: "POST",
      body: JSON.stringify({ model, manual }),
    }),

  getRotation: (signal?: AbortSignal) =>
    apiRequest<OpenCodeRotationSnapshot>(`${BASE}/rotation`, signal ? { signal } : undefined),

  saveRotation: (payload: Record<string, unknown>) =>
    apiRequest<OpenCodeRotationSnapshot>(`${BASE}/rotation`, {
      method: "PUT",
      body: JSON.stringify(payload),
    }),

  selectRotation: (group: string, model: string) =>
    apiRequest<OpenCodeRotationSnapshot>(`${BASE}/rotation/current`, {
      method: "POST",
      body: JSON.stringify({ group, model }),
    }),

  getDebugModels: (signal?: AbortSignal) =>
    apiRequest<OpenCodeDebugModelsResponse>(
      `${BASE}/debug/models`,
      signal ? { signal } : undefined,
    ),

  runDebugInference: (payload: Record<string, unknown>) =>
    apiRequest<OpenCodeDebugInferenceResult>(`${BASE}/debug/inference`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  getOAuthStatus: (plan: "go" | "zen", signal?: AbortSignal) =>
    apiRequest<OpenCodeOAuthView>(`${BASE}/${plan}/auth`, signal ? { signal } : undefined),

  startOAuth: (plan: "go" | "zen", signal?: AbortSignal) =>
    apiRequest<OpenCodeOAuthView>(`${BASE}/${plan}/auth/start`, {
      method: "POST",
      body: JSON.stringify(plan === "zen" ? { acknowledge_payg: true } : {}),
      signal,
    }),

  pollOAuth: (plan: "go" | "zen", id: string, organizationId?: string, signal?: AbortSignal) =>
    apiRequest<OpenCodeOAuthView>(`${BASE}/${plan}/auth/poll`, {
      method: "POST",
      body: JSON.stringify(organizationId ? { id, organization_id: organizationId } : { id }),
      signal,
    }),

  cancelOAuth: (plan: "go" | "zen", signal?: AbortSignal) =>
    apiRequest<OpenCodeOAuthView>(`${BASE}/${plan}/auth`, {
      method: "DELETE",
      body: "{}",
      signal,
    }),

  disconnectOAuth: (plan: "go" | "zen", signal?: AbortSignal) =>
    apiRequest<OpenCodeOAuthView>(`${BASE}/${plan}/connection`, {
      method: "DELETE",
      body: "{}",
      signal,
    }),

  getLogs: (limit = 200, after = 0, signal?: AbortSignal) =>
    apiRequest<{ events: OpenCodeLogEvent[]; gap?: boolean }>(
      buildOpenCodeLogsUrl(limit, after),
      signal ? { signal } : undefined,
    ),

  logStreamUrl: () => `${BASE}/logs/stream`,
};
