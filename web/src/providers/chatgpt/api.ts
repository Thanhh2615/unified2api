import { apiRequest } from "../../lib/api";
import type {
  ChatGPTAccount,
  ChatGPTClearConversationsResponse,
  ChatGPTImportResult,
  ChatGPTImportSource,
  ChatGPTLogEntry,
  ChatGPTMemoryResponse,
  ChatGPTModelsResponse,
  ChatGPTOAuthStart,
  ChatGPTOverview,
  ChatGPTPoolStats,
  ChatGPTProxyTestResult,
  ChatGPTRefreshAllResult,
  ChatGPTSettings,
  ChatGPTSourceSyncResponse,
  ChatGPTTestAllResult,
} from "./types";

const BASE = "/api/providers/chatgpt";

export const chatgptApi = {
  getOverview: () => apiRequest<ChatGPTOverview>(`${BASE}/overview`),

  listAccounts: () =>
    apiRequest<{ accounts: ChatGPTAccount[]; stats: ChatGPTPoolStats }>(`${BASE}/accounts`),

  addAccount: (body: {
    access_token: string;
    refresh_token?: string;
    id_token?: string;
    name?: string;
    proxy?: string;
  }) =>
    apiRequest<{ account: ChatGPTAccount; updated: boolean }>(`${BASE}/accounts`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  importAccounts: (payload: string) =>
    apiRequest<ChatGPTImportResult>(`${BASE}/accounts/import`, {
      method: "POST",
      body: JSON.stringify({ payload }),
    }),

  patchAccount: (id: string, body: { enabled?: boolean; name?: string; proxy?: string }) =>
    apiRequest<{ account: ChatGPTAccount }>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),

  deleteAccount: (id: string) =>
    apiRequest<{ ok: boolean }>(`${BASE}/accounts/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  testAccount: (id: string) =>
    apiRequest<{ ok: boolean; email?: string; error?: string }>(
      `${BASE}/accounts/${encodeURIComponent(id)}/test`,
      { method: "POST" },
    ),

  refreshAccount: (id: string) =>
    apiRequest<{ ok: boolean; changed?: boolean; account?: ChatGPTAccount; error?: string }>(
      `${BASE}/accounts/${encodeURIComponent(id)}/refresh`,
      { method: "POST" },
    ),

  revealAccountSecret: (id: string, password: string) =>
    apiRequest<{ access_token?: string; refresh_token?: string; id_token?: string }>(
      `${BASE}/accounts/${encodeURIComponent(id)}/reveal`,
      {
        method: "POST",
        body: JSON.stringify({ password }),
      },
    ),

  getAccountMemory: (id: string) =>
    apiRequest<ChatGPTMemoryResponse>(`${BASE}/accounts/${encodeURIComponent(id)}/memory`),

  setAccountMemory: (id: string, enabled: boolean) =>
    apiRequest<ChatGPTMemoryResponse>(`${BASE}/accounts/${encodeURIComponent(id)}/memory`, {
      method: "PUT",
      body: JSON.stringify({ enabled }),
    }),

  clearAccountConversations: (id: string) =>
    apiRequest<ChatGPTClearConversationsResponse>(
      `${BASE}/accounts/${encodeURIComponent(id)}/conversations/clear`,
      {
        method: "POST",
        body: "{}",
      },
    ),

  clearAccountCooldown: (id: string) =>
    apiRequest<{ ok: boolean; account: ChatGPTAccount }>(
      `${BASE}/accounts/${encodeURIComponent(id)}/cooldown/clear`,
      {
        method: "POST",
        body: "{}",
      },
    ),

  refreshAllAccounts: (force = false) =>
    apiRequest<ChatGPTRefreshAllResult>(`${BASE}/accounts/refresh-all`, {
      method: "POST",
      body: JSON.stringify({ force }),
    }),

  testAllAccounts: () =>
    apiRequest<ChatGPTTestAllResult>(`${BASE}/accounts/test-all`, {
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

  startOAuth: (email?: string) =>
    apiRequest<ChatGPTOAuthStart>(`${BASE}/oauth/start`, {
      method: "POST",
      body: JSON.stringify({ email: email ?? "" }),
    }),

  completeOAuth: (sessionId: string, callback: string) =>
    apiRequest<{ account: ChatGPTAccount; updated: boolean }>(`${BASE}/oauth/complete`, {
      method: "POST",
      body: JSON.stringify({ session_id: sessionId, callback }),
    }),

  cancelOAuth: (sessionId: string) =>
    apiRequest<{ ok: boolean }>(`${BASE}/oauth/cancel`, {
      method: "POST",
      body: JSON.stringify({ session_id: sessionId }),
    }),

  listSources: () => apiRequest<{ sources: ChatGPTImportSource[] }>(`${BASE}/sources`),

  saveSource: (body: {
    id?: string;
    kind: "cpa" | "sub2api";
    name: string;
    base_url: string;
    secret_key?: string;
    api_key?: string;
    email?: string;
    password?: string;
    group_id?: string;
  }) =>
    apiRequest<{ source: ChatGPTImportSource }>(`${BASE}/sources`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  deleteSource: (id: string) =>
    apiRequest<{ ok: boolean }>(`${BASE}/sources/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  syncSource: (id: string) =>
    apiRequest<ChatGPTSourceSyncResponse>(`${BASE}/sources/${encodeURIComponent(id)}/sync`, {
      method: "POST",
    }),

  getModels: () => apiRequest<ChatGPTModelsResponse>(`${BASE}/models`),

  saveModels: (body: {
    new_models_default: "expose" | "hide";
    exclude_models: string[];
    expose_models: string[];
  }) =>
    apiRequest<ChatGPTModelsResponse>(`${BASE}/models`, {
      method: "PUT",
      body: JSON.stringify(body),
    }),

  refreshModels: () =>
    apiRequest<{ ok: boolean; count: number; models: ChatGPTModelsResponse["models"] }>(
      `${BASE}/models/refresh`,
      { method: "POST" },
    ),

  getSettings: () => apiRequest<ChatGPTSettings>(`${BASE}/settings`),

  saveSettings: (
    body: Partial<ChatGPTSettings> & {
      cf_clearance?: string;
      cf_cookies?: string;
      clear_cf_clearance?: boolean;
      clear_cf_cookies?: boolean;
    },
  ) =>
    apiRequest<ChatGPTSettings>(`${BASE}/settings`, {
      method: "PUT",
      body: JSON.stringify(body),
    }),

  testProxy: (proxyUrl?: string) =>
    apiRequest<ChatGPTProxyTestResult>(`${BASE}/proxy/test`, {
      method: "POST",
      body: JSON.stringify({ proxy_url: proxyUrl ?? "" }),
    }),

  getLogs: () => apiRequest<{ logs: ChatGPTLogEntry[] }>(`${BASE}/logs`),
};
