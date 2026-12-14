export type CmdCodeGlobalZDR = "off" | "on" | "passthrough";
export type CmdCodeAccountZDR = "inherit" | "on" | "off";
export type CmdCodeAccountStatus = "ok" | "rate_limited" | "paused" | "auth_error" | "disabled";
export type CmdCodeNewModelsDefault = "expose" | "hide";

export interface CmdCodeOverviewUsage {
  total_requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface CmdCodeOverviewAccounts {
  total: number;
  enabled: number;
  active: number;
  rate_limited: number;
  paused: number;
  auth_error: number;
}

export interface CmdCodeOverviewModels {
  loaded: number;
  available: number;
}

export interface CmdCodeOverviewQuotas {
  synced: number;
  exceeded: number;
  low_balance: number;
  last_checked_at?: string | null;
}

export interface CmdCodeOverview {
  version: string;
  uptime_seconds: number;
  enabled: boolean;
  base_url: string;
  zdr: CmdCodeGlobalZDR;
  disable_session_identity: boolean;
  new_models_default: CmdCodeNewModelsDefault;
  usage: CmdCodeOverviewUsage;
  accounts: CmdCodeOverviewAccounts;
  models: CmdCodeOverviewModels;
  quotas: CmdCodeOverviewQuotas;
}

export interface CmdCodeQuotaSnapshot {
  org_id?: string;
  org_name?: string;
  plan?: string;
  plan_status?: string;
  cancel_at_period_end?: boolean;
  billing_period_start?: string;
  billing_period_end?: string;
  monthly_credits?: number | null;
  monthly_allowance?: number | null;
  purchased_credits?: number | null;
  free_credits?: number | null;
  total_remaining?: number | null;
  five_hour_pct?: number | null;
  five_hour_used?: number | null;
  five_hour_limit?: number | null;
  five_hour_resets_at?: string | null;
  daily_pct?: number | null;
  daily_used?: number | null;
  daily_limit?: number | null;
  daily_resets_at?: string | null;
  weekly_pct?: number | null;
  weekly_used?: number | null;
  weekly_limit?: number | null;
  weekly_resets_at?: string | null;
  usage_total_credits?: number | null;
  exceeded?: string;
  low_balance?: boolean;
  last_checked?: string | null;
  last_error?: string;
  failures?: string[];
}

export interface CmdCodeBoostedModel {
  id: string;
  name: string;
  category?: string;
  allowance_usd: number;
  factor: number;
  remaining_usd: number;
  five_hour_usd?: number | null;
  weekly_usd?: number | null;
}

export interface CmdCodeBoostedSummary {
  plan: string;
  pool_credits: number;
  standard_usd: number;
  standard_models: number;
  source?: string;
  captured?: string;
  models: CmdCodeBoostedModel[];
}

export interface CmdCodeAccount {
  id: string;
  name: string;
  key_masked: string;
  enabled: boolean;
  rate_limited: boolean;
  paused: boolean;
  pause_below_credits: number;
  zdr: CmdCodeAccountZDR;
  status: CmdCodeAccountStatus;
  errors: number;
  auth_failures: number;
  last_error?: string;
  last_error_at?: string;
  last_used_at?: string;
  rate_limited_until?: string;
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  quota: CmdCodeQuotaSnapshot | null;
  boosted: CmdCodeBoostedSummary | null;
  available_models: string[];
  available_model_count: number;
}

export interface CmdCodeAddAccountPayload {
  name: string;
  api_key: string;
  pause_below_credits?: number;
  zdr?: CmdCodeAccountZDR;
}

export interface CmdCodeUpdateAccountPayload {
  name?: string;
  api_key?: string;
  enabled?: boolean;
  pause_below_credits?: number;
  zdr?: CmdCodeAccountZDR;
}

export interface CmdCodeTestResult {
  ok: boolean;
  status?: number;
  latency_ms: number;
  models?: number;
  error?: string;
}

export interface CmdCodeRevealResult {
  id: string;
  name: string;
  api_key: string;
}

export interface CmdCodeRefreshAllQuotasResult {
  started?: boolean;
  accounts?: number | CmdCodeAccount[];
}

export interface CmdCodeModelItem {
  id: string;
  name?: string;
  exposed: boolean;
  category?: string;
  minimum_plan?: string;
  max_output_tokens?: number;
  context_window?: number;
  vision: boolean;
  thinking: boolean;
  zdr?: boolean | null;
  hidden: boolean;
  in_plan_intersection: boolean;
}

export interface CmdCodeModelsResponse {
  models: CmdCodeModelItem[];
  exclude_models: string[];
  expose_models: string[];
  new_models_default: CmdCodeNewModelsDefault;
  plan_intersection_active: boolean;
  plan_intersection_count: number;
  catalog_error?: string;
  refresh_error?: string;
}

export interface CmdCodeModelsPutResponse {
  ok?: boolean;
  new_models_default?: CmdCodeNewModelsDefault;
  exclude_models?: string[];
  expose_models?: string[];
}

export interface CmdCodeSettings {
  base_url: string;
  zdr: CmdCodeGlobalZDR;
  disable_session_identity: boolean;
  debug: boolean;
  new_models_default: CmdCodeNewModelsDefault;
  exclude_models: string[];
  expose_models: string[];
}

export type CmdCodeSettingsPatch = Partial<
  Pick<
    CmdCodeSettings,
    "base_url" | "zdr" | "disable_session_identity" | "debug" | "new_models_default"
  >
>;

export interface CmdCodeOAuthStartResponse {
  state: string;
  auth_url: string;
  already_running?: boolean;
}

export interface CmdCodeOAuthStatus {
  state: string;
  auth_url?: string;
  account_id?: string;
  account_name?: string;
  error?: string;
}

export interface CmdCodeLogEntry {
  seq: number;
  time: string;
  line: string;
}

export interface CmdCodeLogsResponse {
  entries: CmdCodeLogEntry[];
  last_seq: number;
}
