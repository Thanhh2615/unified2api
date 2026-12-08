export type ProviderHealthState = "ok" | "degraded" | "disabled" | "error";

export interface SessionInfo {
  authenticated: boolean;
  username: string;
  csrf_token: string;
  expires_at?: string;
  version: string;
  listeners: {
    gateway_listen: string;
    webui_listen: string;
    webui_enabled: boolean;
  };
}

export interface ProviderSummary {
  id: string;
  name: string;
  enabled: boolean;
  status: ProviderHealthState;
  models_count: number;
  max_body_bytes: number;
  has_mirror: boolean;
  mirror_listen?: string;
  mirror_enabled?: boolean;
  capabilities?: string[];
  summary?: Record<string, unknown>;
}

export interface RoutingRule {
  match: string;
  providers: string[];
}

export interface RoutingConfig {
  default_provider: string;
  priority: string[];
  rules: RoutingRule[];
  cross_failover: boolean;
  expose_prefixed_models: boolean;
}

export interface HubSettingsView {
  gateway_listen: string;
  webui_listen: string;
  webui_enabled: boolean;
  data_dir?: string;
  routing: RoutingConfig;
  effective: {
    gateway_listen: string;
    webui_listen: string;
    webui_enabled: boolean;
    mirrors?: Record<string, string>;
  };
  restart_required: boolean;
  restart_fields: string[];
  providers: Array<{
    id: string;
    name: string;
    enabled: boolean;
    has_mirror: boolean;
    mirror?: {
      enabled: boolean;
      listen: string;
      legacy_api_enabled: boolean;
    };
  }>;
}

export interface APIKeyUsage {
  requests: number;
  by_provider: Record<string, number>;
  last_used_at?: string;
}

export type ProviderKeyScopeMode = "all" | "accounts" | "plans";

export interface ProviderKeyScope {
  mode: ProviderKeyScopeMode;
  accounts?: string[];
  plans?: string[];
}

export interface APIKeyView {
  id: string;
  name: string;
  masked_key: string;
  scopes: string[];
  provider_scopes?: Record<string, ProviderKeyScope>;
  enabled: boolean;
  created_at?: string;
  usage: APIKeyUsage;
}

export interface CreatedAPIKeyResponse {
  key: APIKeyView;
  raw_key: string;
}

export interface UnifiedModelEntry {
  id: string;
  name?: string;
  owned_by?: string;
  provider: string;
  providers: string[];
}

export interface UpstreamRepoStatus {
  provider_id: string;
  provider_name: string;
  repo: string;
  repo_url: string;
  fork_repo?: string;
  branch: string;
  embedded_version: string;
  embedded_commit: string;
  embedded_fork_commit?: string;
  latest_version?: string;
  latest_commit?: string;
  latest_commit_date?: string;
  latest_commit_message?: string;
  fork_latest_commit?: string;
  fork_compare_url?: string;
  update_available: boolean;
  check_failed: boolean;
  error?: string;
  release_url?: string;
  compare_url?: string;
  checked_at: string;
}

export interface UpstreamUpdatesSnapshot {
  checked_at: string;
  any_update: boolean;
  items: UpstreamRepoStatus[];
}

export interface HubOverviewResponse {
  version: string;
  status: string;
  uptime_seconds: number;
  listeners: {
    gateway_listen: string;
    webui_listen: string;
    webui_enabled: boolean;
  };
  api_keys: {
    total: number;
    enabled: number;
    total_requests: number;
  };
  models_total: number;
  providers: ProviderSummary[];
  updates?: UpstreamUpdatesSnapshot;
}

export interface PlaygroundRequest {
  provider: string;
  endpoint: "chat" | "responses" | "messages";
  model: string;
  system?: string;
  prompt: string;
  messages?: unknown[];
  temperature?: number;
  max_tokens?: number;
  stream?: boolean;
}

export interface PlaygroundResponse {
  ok: boolean;
  http_status: number;
  duration_ms: number;
  routed_provider: string;
  request_id?: string;
  response: unknown;
}
