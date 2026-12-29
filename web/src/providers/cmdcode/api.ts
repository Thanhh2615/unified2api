import { apiRequest } from "../../lib/api";
import type {
  CmdCodeAccount,
  CmdCodeAddAccountPayload,
  CmdCodeLogsResponse,
  CmdCodeModelsPutResponse,
  CmdCodeModelsResponse,
  CmdCodeOAuthStartResponse,
  CmdCodeOAuthStatus,
  CmdCodeOverview,
  CmdCodeRefreshAllQuotasResult,
  CmdCodeRevealResult,
  CmdCodeSettings,
  CmdCodeSettingsPatch,
  CmdCodeTestResult,
  CmdCodeUpdateAccountPayload,
} from "./types";

const BASE = "/api/providers/cmdcode";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function normalizeSettingsPayload(payload: unknown): CmdCodeSettings {
  const src = isRecord(payload) && isRecord(payload["settings"]) ? payload["settings"] : payload;
  if (!isRecord(src)) {
    return {
      base_url: "",
      zdr: "off",
      moat_credits: "passthrough",
      disable_session_identity: false,
      debug: false,
      new_models_default: "expose",
      exclude_models: [],
      expose_models: [],
    };
  }
  const zdrRaw = src["zdr"];
  const zdr = zdrRaw === "on" || zdrRaw === "passthrough" ? zdrRaw : "off";
  const moatRaw = src["moat_credits"];
  const moatCredits = moatRaw === "on" || moatRaw === "off" ? moatRaw : "passthrough";
  const newModelsRaw = src["new_models_default"];
  const newModelsDefault = newModelsRaw === "hide" ? "hide" : "expose";
  const toStrArray = (v: unknown): string[] =>
    Array.isArray(v) ? v.filter((item): item is string => typeof item === "string") : [];

  return {
    base_url: typeof src["base_url"] === "string" ? src["base_url"] : "",
    zdr,
    moat_credits: moatCredits,
    disable_session_identity: src["disable_session_identity"] === true,
    debug: src["debug"] === true,
    new_models_default: newModelsDefault,
    exclude_models: toStrArray(src["exclude_models"]),
    expose_models: toStrArray(src["expose_models"]),
  };
}

export const cmdcodeApi = {
  getOverview: (signal?: AbortSignal) => apiRequest<CmdCodeOverview>(`${BASE}/overview`, { signal }),

  listAccounts: (signal?: AbortSignal) =>
    apiRequest<{ accounts: CmdCodeAccount[] }>(`${BASE}/accounts`, { signal }),

  addAccount: (payload: CmdCodeAddAccountPayload) =>
    apiRequest<CmdCodeAccount>(`${BASE}/accounts`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  updateAccount: (id: string, payload: CmdCodeUpdateAccountPayload) =>
    apiRequest<CmdCodeAccount>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(payload),
    }),

  deleteAccount: (id: string) =>
    apiRequest<{ deleted: boolean }>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  testAccount: (id: string) =>
    apiRequest<CmdCodeTestResult>(`${BASE}/accounts/${encodeURIComponent(id)}/test`, {
      method: "POST",
      body: "{}",
    }),

  refreshAccountQuota: (id: string) =>
    apiRequest<CmdCodeAccount>(`${BASE}/accounts/${encodeURIComponent(id)}/quota/refresh`, {
      method: "POST",
      body: "{}",
    }),

  refreshAllQuotas: () =>
    apiRequest<CmdCodeRefreshAllQuotasResult>(`${BASE}/quotas/refresh`, {
      method: "POST",
      body: "{}",
    }),

  revealAccountKey: (id: string, password: string) =>
    apiRequest<CmdCodeRevealResult>(`${BASE}/accounts/${encodeURIComponent(id)}/reveal`, {
      method: "POST",
      body: JSON.stringify({ password }),
    }),

  listModels: (signal?: AbortSignal) => apiRequest<CmdCodeModelsResponse>(`${BASE}/models`, { signal }),

  saveExposedModels: (exposed: readonly string[]) =>
    apiRequest<CmdCodeModelsPutResponse>(`${BASE}/models`, {
      method: "PUT",
      body: JSON.stringify({ exposed: Array.from(exposed) }),
    }),

  refreshModelsCatalog: () =>
    apiRequest<CmdCodeModelsResponse>(`${BASE}/models/refresh`, {
      method: "POST",
      body: "{}",
    }),

  getSettings: async (signal?: AbortSignal): Promise<CmdCodeSettings> => {
    const raw = await apiRequest<unknown>(`${BASE}/settings`, { signal });
    return normalizeSettingsPayload(raw);
  },

  saveSettings: async (patch: CmdCodeSettingsPatch): Promise<CmdCodeSettings> => {
    const raw = await apiRequest<unknown>(`${BASE}/settings`, {
      method: "PUT",
      body: JSON.stringify(patch),
    });
    return normalizeSettingsPayload(raw);
  },

  oauthStart: (callbackUrl?: string) =>
    apiRequest<CmdCodeOAuthStartResponse>(`${BASE}/oauth/start`, {
      method: "POST",
      body: JSON.stringify(callbackUrl ? { callback_url: callbackUrl } : {}),
    }),

  oauthStatus: (signal?: AbortSignal) =>
    apiRequest<CmdCodeOAuthStatus>(`${BASE}/oauth/status`, { signal }),

  oauthComplete: (callbackUrl: string) =>
    apiRequest<CmdCodeOAuthStatus>(`${BASE}/oauth/complete`, {
      method: "POST",
      body: JSON.stringify({ callback_url: callbackUrl }),
    }),

  oauthCancel: () =>
    apiRequest<{ canceled?: boolean }>(`${BASE}/oauth/cancel`, {
      method: "POST",
      body: "{}",
    }),

  getLogs: (afterSeq: number, signal?: AbortSignal) =>
    apiRequest<CmdCodeLogsResponse>(`${BASE}/logs?after=${encodeURIComponent(String(afterSeq))}`, {
      signal,
    }),
};
