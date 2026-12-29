export interface ChatGPTPoolStats {
  total: number;
  enabled: number;
  active: number;
  rate_limited: number;
  error_count: number;
  by_plan: Record<string, number>;
}

export interface ChatGPTOverview {
  enabled: boolean;
  version: string;
  db_path: string;
  stats: ChatGPTPoolStats;
  requests_total: number;
  prompt_tokens: number;
  completion_tokens: number;
  models_count: number;
  sources_count: number;
  clearance_mode: "none" | "manual" | "flaresolverr";
  proxy_configured: boolean;
  auto_refresh: boolean;
  catalog_updated_at?: string | null;
}

export interface ChatGPTAccount {
  id: string;
  email: string;
  name: string;
  plan: string;
  status: string;
  enabled: boolean;
  user_id?: string;
  account_id?: string;
  token_masked: string;
  has_refresh_token: boolean;
  proxy?: string;
  expires_at?: number;
  total_requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  fail_count: number;
  last_error?: string;
  cooldown_until?: string;
  cooldown_reason?: string;
  cooldown_active?: boolean;
  last_used_at?: string;
  last_refresh_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ChatGPTImportSource {
  id: string;
  kind: "cpa" | "sub2api";
  name: string;
  base_url: string;
  email?: string;
  group_id?: string;
  has_secret: boolean;
  last_sync_at?: string;
  last_sync_added: number;
  last_sync_error?: string;
  created_at: string;
  updated_at: string;
}

export interface ChatGPTModel {
  id: string;
  name: string;
  category?: string;
  plans?: string[];
  context_window?: number;
  exposed: boolean;
}

export interface ChatGPTModelsResponse {
  models: ChatGPTModel[];
  new_models_default: "expose" | "hide";
  exclude_models: string[];
  expose_models: string[];
  catalog_updated_at?: string | null;
}

export interface ChatGPTSettings {
  default_model: string;
  thinking_effort: string;
  system_prompt: string;
  proxy_url: string;
  clearance_mode: "none" | "manual" | "flaresolverr";
  flaresolverr_url: string;
  cf_clearance_configured: boolean;
  cf_cookies_configured: boolean;
  clearance_user_agent: string;
  auto_refresh: boolean;
  refresh_interval_min: number;
  auto_remove_invalid: boolean;
  remove_conversation: boolean;
  timeout_sec: number;
  debug: boolean;
}

export interface ChatGPTLogEntry {
  time: string;
  level: string;
  message: string;
}

export interface ChatGPTOAuthStart {
  session_id: string;
  authorize_url: string;
  expires_in: number;
  redirect_uri_prefix: string;
}

export interface ChatGPTImportResult {
  added: number;
  updated: number;
  failed: number;
  errors?: string[];
}

export interface ChatGPTSourceSyncResponse {
  ok: boolean;
  error?: string;
  result: {
    source_id: string;
    added: number;
    updated: number;
    failed: number;
    errors?: string[];
  };
}

export interface ChatGPTProxyTestResult {
  ok: boolean;
  status: number;
  latency_ms: number;
  error?: string;
}

export interface ChatGPTRefreshAllResult {
  checked: number;
  refreshed: number;
  failed: number;
  removed: number;
  errors?: string[];
}

export interface ChatGPTTestAllResult {
  total: number;
  healthy: number;
  failed: number;
  results?: Array<{ id: string; email?: string; ok: boolean; error?: string }>;
}

export interface ChatGPTMemoryResponse {
  memory_enabled: boolean;
  memory_opted_out?: boolean;
  account: ChatGPTAccount;
}

export interface ChatGPTClearConversationsResponse {
  cleared: boolean;
  account: ChatGPTAccount;
}
