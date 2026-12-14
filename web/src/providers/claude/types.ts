export interface ClaudeUsageWindow {
  status: string;
  resets_at: number;
  utilization: number;
}

export interface ClaudeAccountModel {
  id: string;
  name: string;
  thinking: boolean;
  context_window: number;
}

export interface ClaudeAccount {
  email: string;
  org_uuid: string;
  proxy_id?: string;
  status: string;
  subscription_plan: string;
  created_at: string;
  updated_at: string;
  has_session?: boolean;
  usage: { windows: Record<string, ClaudeUsageWindow> } | null;
  usage_updated_at?: string | null;
  models: ClaudeAccountModel[];
  models_updated_at?: string | null;
}

export interface ClaudeExportedAccount {
  email: string;
  session_key: string;
  status: string;
  subscription_plan: string;
}

export interface ClaudeUsageSummary {
  requests: number;
  successes: number;
  input_tokens: number;
  output_tokens: number;
  thinking_tokens: number;
  total_tokens: number;
  average_ms?: number;
  first_token_ms?: number;
  first_token_samples?: number;
  last_used: string;
}

export interface ClaudeUsageGroup extends ClaudeUsageSummary {
  name: string;
}

export interface ClaudeUsageOverview {
  summary: ClaudeUsageSummary;
  daily: ClaudeUsageGroup[];
  groups: ClaudeUsageGroup[];
  total: number;
  endpoints: ClaudeUsageGroup[];
  activity: ClaudeUsageGroup[];
  accounts: number;
  active_accounts: number;
}

export interface ClaudeAPILog {
  id: number;
  created_at: string;
  endpoint: string;
  model: string;
  account: string;
  stream: boolean;
  success: boolean;
  status_code: number;
  input_tokens: number;
  output_tokens: number;
  thinking_tokens: number | null;
  duration_ms: number;
  first_token_ms: number;
  tps: number;
  error: string;
  request?: unknown;
  response?: string;
}

export interface ClaudeConfigView {
  proxy: string;
  web_uc_host: string;
  status_check_interval_seconds: number;
  retry_count: number;
  chat_delete: boolean;
  max_chat_history_length: number;
  remove_invalid_account: boolean;
  detailed_api_log: boolean;
  mirror: {
    enabled: boolean;
    listen: string;
    legacy_api_enabled: boolean;
  };
}

export interface ClaudePoolListResponse {
  accounts: ClaudeAccount[];
  current?: string;
  mirror_enabled?: boolean;
  mirror_listen?: string;
  mirror_listening?: boolean;
  restart_required?: boolean;
}

export interface ClaudeConfigSaveResponse {
  config: ClaudeConfigView;
  restart_required?: boolean;
  restart_fields?: string[];
}

export interface ClaudePoolLaunchResponse {
  ticket: string;
  launch_url: string;
  direct_url: string;
  mirror_origin: string;
}

export interface ClaudeVersionInfo {
  version: string;
  latest_version?: string;
  update_available?: boolean;
  check_failed?: boolean;
}
