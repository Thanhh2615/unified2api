export type CodeBuddyRegion = "intl" | "cn";
export type CodeBuddyAuthKind = "oauth" | "api_key";
export type CodeBuddyAccountStatus = "active" | "disabled" | "cooldown" | "restricted" | "auth_error";

export interface CodeBuddyQuotaSnapshot {
  status?: string;
  plan?: string;
  remaining?: number;
  total?: number;
  used?: number;
  used_pct?: number;
  enterprise?: boolean;
  message?: string;
  updated_at?: string;
}

export interface CodeBuddyCheckinRecord {
  state?: string;
  date?: string;
  message?: string;
  updated_at?: string;
}

export interface CodeBuddyAccount {
  id: string;
  name: string;
  enabled: boolean;
  status: CodeBuddyAccountStatus;
  region: CodeBuddyRegion;
  auth_kind: CodeBuddyAuthKind;
  credential_masked: string;
  has_refresh_token: boolean;
  expires_at?: number;
  user_id?: string;
  email?: string;
  domain?: string;
  enterprise_id?: string;
  tenant_id?: string;
  proxy?: string;
  created_at: string;
  updated_at: string;
  cooldown_until?: string;
  last_error?: string;
  fail_count: number;
  total_requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  quota?: CodeBuddyQuotaSnapshot;
  checkin?: CodeBuddyCheckinRecord;
}

export interface CodeBuddyPoolStats {
  total: number;
  enabled: number;
  active: number;
  rate_limited: number;
  restricted?: number;
  intl_count: number;
  cn_count: number;
}

export interface CodeBuddyOverview {
  version: string;
  uptime_seconds: number;
  enabled: boolean;
  default_region: CodeBuddyRegion;
  auto_checkin: boolean;
  auto_checkin_hour: number;
  server_tools_enabled: boolean;
  sanitize_agent_prompt: boolean;
  thinking_ladder_enabled: boolean;
  prompt_cache_enabled: boolean;
  accounts: CodeBuddyPoolStats;
  models: {
    loaded: number;
    available: number;
    dynamic: number;
  };
  usage: {
    total_requests: number;
    prompt_tokens: number;
    completion_tokens: number;
  };
}

export interface CodeBuddyModelItem {
  id: string;
  name: string;
  vendor?: string;
  region?: string;
  context_window?: number;
  max_output_tokens?: number;
  supports_reasoning?: boolean;
  supported_efforts?: string[];
  default_effort?: string;
  supports_images?: boolean;
  supports_tools?: boolean;
  is_free?: boolean;
  is_enterprise?: boolean;
  exposed: boolean;
}

export interface CodeBuddyModelsResponse {
  models: CodeBuddyModelItem[];
  new_models_default: "expose" | "hide";
  exclude_models: string[];
  expose_models: string[];
  catalog_error?: string;
  dynamic_count?: number;
}

export interface CodeBuddySettings {
  default_region: CodeBuddyRegion;
  auto_checkin: boolean;
  auto_checkin_hour: number;
  server_tools_enabled: boolean;
  sanitize_agent_prompt: boolean;
  thinking_ladder_enabled: boolean;
  prompt_cache_enabled: boolean;
  proxy_url: string;
  new_models_default: "expose" | "hide";
  debug: boolean;
}

export type CodeBuddySettingsPatch = Partial<CodeBuddySettings>;

export interface CodeBuddyOAuthSession {
  auth_state?: string;
  region?: CodeBuddyRegion;
  base_url?: string;
  auth_url?: string;
  status: "pending" | "completed" | "error" | "cancelled";
  account_id?: string;
  account_name?: string;
  error?: string;
}

export interface CodeBuddyAddAccountPayload {
  name?: string;
  region?: CodeBuddyRegion;
  api_key?: string;
  access_token?: string;
  refresh_token?: string;
  domain?: string;
  enterprise_id?: string;
  proxy?: string;
}

export interface CodeBuddyImportResponse {
  added: number;
  updated: number;
  accounts: CodeBuddyAccount[];
}

export interface CodeBuddyTestResult {
  ok: boolean;
  region?: string;
  models?: number;
  latency_ms?: number;
  error?: string;
}

export interface CodeBuddyTestAllResult {
  total: number;
  healthy: number;
  failed: number;
  results?: Array<{ id: string; name?: string; ok: boolean; error?: string; latency_ms?: number }>;
}

export interface CodeBuddyProxyTestResult {
  ok: boolean;
  status: number;
  latency_ms: number;
  error?: string;
}

export interface CodeBuddyLogEntry {
  time: string;
  level: string;
  message: string;
}

export interface CodeBuddyAppealResult {
  ok: boolean;
  account_id: string;
  account_name: string;
  submitted: boolean;
  feedback_id?: string;
  redirect_url?: string;
  sso_appeal_url?: string;
  support_url: string;
  docs_url: string;
  support_email: string;
  mailto_url: string;
  request_id?: string;
  appeal_text: string;
  endpoint_used?: string;
  submit_error?: string;
}
