import { apiRequest, streamSSEPost } from "../../lib/api";
import type {
  ClaudeAPILog,
  ClaudeAccount,
  ClaudeConfigSaveResponse,
  ClaudeConfigView,
  ClaudeExportedAccount,
  ClaudePoolLaunchResponse,
  ClaudePoolListResponse,
  ClaudeUsageOverview,
  ClaudeVersionInfo,
} from "./types";

const BASE = "/api/providers/claude";

function putConfig(patch: Partial<ClaudeConfigView>): Promise<ClaudeConfigSaveResponse> {
  return apiRequest<ClaudeConfigSaveResponse>(`${BASE}/config`, {
    method: "PUT",
    body: JSON.stringify(patch),
  });
}

export const claudeApi = {
  getUsage: (params: {
    days: number;
    group: "model" | "account";
    offset: number;
    limit: number;
    account?: string;
  }) => {
    const q = new URLSearchParams({
      days: String(params.days),
      timezone_offset: String(new Date().getTimezoneOffset()),
      group: params.group,
      offset: String(params.offset),
      limit: String(params.limit),
    });
    if (params.account) {
      q.set("account", params.account);
    }
    return apiRequest<{ usage: ClaudeUsageOverview }>(`${BASE}/usage?${q.toString()}`);
  },
  listAccounts: () => apiRequest<{ accounts: ClaudeAccount[] }>(`${BASE}/accounts`),
  exportAccounts: (password: string, emails?: readonly string[]) =>
    apiRequest<{ accounts: ClaudeExportedAccount[] }>(`${BASE}/accounts/export`, {
      method: "POST",
      body: JSON.stringify({
        password,
        ...(emails && emails.length > 0 ? { emails: Array.from(emails) } : {}),
      }),
    }),
  importAccountsSSE: (
    sessionKeys: string,
    onEvent: (event: string, data: unknown) => void,
    signal?: AbortSignal,
  ) => streamSSEPost(`${BASE}/accounts/import`, { session_keys: sessionKeys }, onEvent, signal),
  refreshAccount: (email: string) =>
    apiRequest<{ account?: ClaudeAccount; removed?: number }>(`${BASE}/accounts/refresh`, {
      method: "POST",
      body: JSON.stringify({ email }),
    }),
  updateAccountProxy: (email: string, proxyId: string) =>
    apiRequest<{ account: ClaudeAccount }>(`${BASE}/accounts/proxy`, {
      method: "PATCH",
      body: JSON.stringify({ email, proxy_id: proxyId }),
    }),
  deleteAccount: (email: string) =>
    apiRequest<{ removed: number }>(`${BASE}/accounts/delete`, {
      method: "POST",
      body: JSON.stringify({ email }),
    }),
  deleteExpired: () =>
    apiRequest<{ removed: number; emails: string[] }>(`${BASE}/accounts/delete-expired`, {
      method: "POST",
      body: "{}",
    }),
  listPool: () => apiRequest<ClaudePoolListResponse>(`${BASE}/pool`),
  launchMirror: (email: string) =>
    apiRequest<ClaudePoolLaunchResponse>(`${BASE}/pool/launch`, {
      method: "POST",
      body: JSON.stringify({ email }),
    }),
  listLogs: (limit: number, offset: number) =>
    apiRequest<{ logs: ClaudeAPILog[]; total: number }>(`${BASE}/logs?limit=${limit}&offset=${offset}`),
  getLog: (id: number) => apiRequest<{ log: ClaudeAPILog }>(`${BASE}/logs/${id}`),
  deleteLogs: (payload: { ids?: number[]; keep?: number }) =>
    apiRequest<{ removed: number }>(`${BASE}/logs/delete`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  getConfig: () => apiRequest<ClaudeConfigSaveResponse>(`${BASE}/config`),
  updateConfig: putConfig,
  saveConfig: putConfig,
  getVersion: () => apiRequest<ClaudeVersionInfo>(`${BASE}/version`),
  getChangelog: async () => {
    const r = await fetch(`${BASE}/changelog`, { credentials: "same-origin", cache: "no-store" });
    if (!r.ok) {
      throw new Error(`HTTP ${r.status}`);
    }
    return r.text();
  },
};
