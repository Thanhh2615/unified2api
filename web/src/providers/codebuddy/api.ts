import { apiRequest } from "../../lib/api";
import type {
  CodeBuddyAccount,
  CodeBuddyAddAccountPayload,
  CodeBuddyAppealResult,
  CodeBuddyImportResponse,
  CodeBuddyLogEntry,
  CodeBuddyModelsResponse,
  CodeBuddyOAuthSession,
  CodeBuddyOverview,
  CodeBuddyProxyTestResult,
  CodeBuddyRegion,
  CodeBuddySettings,
  CodeBuddySettingsPatch,
  CodeBuddyTestAllResult,
  CodeBuddyTestResult,
} from "./types";

const BASE = "/api/providers/codebuddy";

export const codebuddyApi = {
  getOverview: (signal?: AbortSignal) =>
    apiRequest<CodeBuddyOverview>(`${BASE}/overview`, { signal }),

  listAccounts: (signal?: AbortSignal) =>
    apiRequest<{ accounts: CodeBuddyAccount[] }>(`${BASE}/accounts`, { signal }),

  addAccount: (payload: CodeBuddyAddAccountPayload) =>
    apiRequest<CodeBuddyAccount>(`${BASE}/accounts`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  importAccounts: (content: string, region?: CodeBuddyRegion) =>
    apiRequest<CodeBuddyImportResponse>(`${BASE}/accounts/import`, {
      method: "POST",
      body: JSON.stringify({ content, region }),
    }),

  updateAccount: (
    id: string,
    payload: { name?: string; enabled?: boolean; region?: CodeBuddyRegion; proxy?: string },
  ) =>
    apiRequest<CodeBuddyAccount>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(payload),
    }),

  deleteAccount: (id: string) =>
    apiRequest<{ deleted: boolean }>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  testAccount: (id: string) =>
    apiRequest<CodeBuddyTestResult>(`${BASE}/accounts/${encodeURIComponent(id)}/test`, {
      method: "POST",
      body: "{}",
    }),

  testAllAccounts: () =>
    apiRequest<CodeBuddyTestAllResult>(`${BASE}/accounts/test-all`, {
      method: "POST",
      body: "{}",
    }),

  deleteInvalidAccounts: () =>
    apiRequest<{ removed: number }>(`${BASE}/accounts/delete-invalid`, {
      method: "POST",
      body: "{}",
    }),

  exportAccounts: (password: string, ids?: string[]) =>
    apiRequest<{ accounts: Array<Record<string, unknown>> }>(`${BASE}/accounts/export`, {
      method: "POST",
      body: JSON.stringify(ids && ids.length > 0 ? { password, ids } : { password }),
    }),

  refreshAccountToken: (id: string) =>
    apiRequest<CodeBuddyAccount>(`${BASE}/accounts/${encodeURIComponent(id)}/refresh`, {
      method: "POST",
      body: "{}",
    }),

  refreshAccountQuota: (id: string) =>
    apiRequest<CodeBuddyAccount>(`${BASE}/accounts/${encodeURIComponent(id)}/quota`, {
      method: "POST",
      body: "{}",
    }),

  checkinAccount: (id: string) =>
    apiRequest<CodeBuddyAccount>(`${BASE}/accounts/${encodeURIComponent(id)}/checkin`, {
      method: "POST",
      body: "{}",
    }),

  appealAccount: (id: string, payload?: { content?: string; mode?: "submit" | "link_only" }) =>
    apiRequest<CodeBuddyAppealResult>(`${BASE}/accounts/${encodeURIComponent(id)}/appeal`, {
      method: "POST",
      body: JSON.stringify(payload ?? {}),
    }),

  revealAccountSecret: (id: string, password: string) =>
    apiRequest<{ api_key?: string; access_token?: string; refresh_token?: string }>(
      `${BASE}/accounts/${encodeURIComponent(id)}/reveal`,
      {
        method: "POST",
        body: JSON.stringify({ password }),
      },
    ),

  refreshAllQuotas: () =>
    apiRequest<{ accounts: CodeBuddyAccount[] }>(`${BASE}/quotas/refresh`, {
      method: "POST",
      body: "{}",
    }),

  checkinAll: () =>
    apiRequest<{ accounts: CodeBuddyAccount[] }>(`${BASE}/checkin/all`, {
      method: "POST",
      body: "{}",
    }),

  oauthStart: (region: CodeBuddyRegion) =>
    apiRequest<CodeBuddyOAuthSession>(`${BASE}/oauth/start`, {
      method: "POST",
      body: JSON.stringify({ region }),
    }),

  oauthPoll: (authState: string) =>
    apiRequest<CodeBuddyOAuthSession>(`${BASE}/oauth/poll?state=${encodeURIComponent(authState)}`),

  oauthCancel: (authState: string) =>
    apiRequest<{ cancelled: boolean }>(`${BASE}/oauth/cancel`, {
      method: "POST",
      body: JSON.stringify({ auth_state: authState }),
    }),

  listModels: (signal?: AbortSignal) =>
    apiRequest<CodeBuddyModelsResponse>(`${BASE}/models`, { signal }),

  saveExposedModels: (exposed: readonly string[]) =>
    apiRequest<CodeBuddyModelsResponse>(`${BASE}/models`, {
      method: "PUT",
      body: JSON.stringify({ exposed: Array.from(exposed) }),
    }),

  refreshModelsCatalog: () =>
    apiRequest<CodeBuddyModelsResponse>(`${BASE}/models/refresh`, {
      method: "POST",
      body: "{}",
    }),

  getSettings: (signal?: AbortSignal) =>
    apiRequest<CodeBuddySettings>(`${BASE}/settings`, { signal }),

  saveSettings: (patch: CodeBuddySettingsPatch) =>
    apiRequest<CodeBuddySettings>(`${BASE}/settings`, {
      method: "PUT",
      body: JSON.stringify(patch),
    }),

  testProxy: (proxyUrl?: string) =>
    apiRequest<CodeBuddyProxyTestResult>(`${BASE}/proxy/test`, {
      method: "POST",
      body: JSON.stringify({ proxy_url: proxyUrl ?? "" }),
    }),

  getLogs: (signal?: AbortSignal) =>
    apiRequest<{ logs: CodeBuddyLogEntry[] }>(`${BASE}/logs`, { signal }),
};
