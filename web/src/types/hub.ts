import type { KeyCompressionOverride } from "./compression";

export type ProviderHealthState = "ok" | "degraded" | "disabled" | "error";

export interface ListenerSummary {
  gateway_listen: string;
  webui_listen: string;
  webui_enabled: boolean;
  public_gateway_url?: string;
  active_tunnel_url?: string;
}

export type ReleaseChannel = "dev" | "production";

export interface SessionInfo {
  authenticated: boolean;
  username: string;
  csrf_token: string;
  expires_at?: string;
  version: string;
  channel?: ReleaseChannel;
  restart_supported?: boolean;
  require_reauth_for_reveal?: boolean;
  listeners: ListenerSummary;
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
  public_gateway_url?: string;
  data_dir?: string;
  require_reauth_for_reveal?: boolean;
  routing: RoutingConfig;
  search: {
    enabled: boolean;
    order: string[];
    timeout_sec: number;
    has_brave_key: boolean;
    has_exa_key: boolean;
    has_tavily_key: boolean;
  };
  effective: {
    gateway_listen: string;
    webui_listen: string;
    webui_enabled: boolean;
    mirrors?: Record<string, string>;
  };
  restart_required: boolean;
  restart_fields: string[];
  pool_sync_warning?: string;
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
  compression?: KeyCompressionOverride;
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

export interface ReleaseAsset {
  name: string;
  url: string;
  size: number;
  digest?: string;
}

export interface ReleaseApplyResponse {
  applied: boolean;
  restarting?: boolean;
  manual?: boolean;
  version: string;
  previous_version?: string;
  release_url?: string;
  asset_url?: string;
  reason?: string;
}

export interface AdminHealthzResponse {
  status: string;
  version: string;
  channel?: ReleaseChannel;
  boot_id?: string;
}

export interface HubRestartResponse {
  restarting: boolean;
  manual?: boolean;
  reason?: string;
  boot_id?: string;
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
  release_name?: string;
  release_notes?: string;
  published_at?: string;
  assets?: ReleaseAsset[];
  apply_supported?: boolean;
}

export interface UpstreamUpdatesSnapshot {
  channel?: ReleaseChannel;
  checked_at: string;
  any_update: boolean;
  items: UpstreamRepoStatus[];
}

export interface HubOverviewResponse {
  version: string;
  channel?: ReleaseChannel;
  status: string;
  uptime_seconds: number;
  restart_supported?: boolean;
  listeners: ListenerSummary;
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
  compression_mode?: string;
}

export interface PlaygroundToolCall {
  id?: string;
  index?: number;
  name: string;
  arguments?: string;
  status?: "pending" | "ok" | "error";
  summary?: string;
}

export interface PlaygroundResponse {
  ok: boolean;
  http_status: number;
  duration_ms: number;
  routed_provider: string;
  request_id?: string;
  compression?: string;
  tool_calls?: PlaygroundToolCall[];
  response: unknown;
}

export type TunnelProvider = "" | "cloudflared" | "tailscale" | "ngrok";

export type TunnelMode = "" | "named" | "quick";

export type TunnelPhase = "stopped" | "starting" | "running" | "error";

export interface TunnelBackendStatus {
  installed: boolean;
  binary_path?: string;
  install_url: string;
}

export interface TunnelConfigView {
  provider?: string;
  cloudflare_mode?: string;
  cloudflare_config_path?: string;
  cloudflare_hostname?: string;
  cloudflare_binary?: string;
  ngrok_domain?: string;
  ngrok_binary?: string;
  tailscale_binary?: string;
}

export interface TunnelStatus {
  provider: TunnelProvider;
  mode?: TunnelMode;
  phase: TunnelPhase;
  running: boolean;
  public_url?: string;
  api_url?: string;
  target_url: string;
  sse_supported: boolean;
  sse_warning?: string;
  has_enabled_api_keys: boolean;
  has_cloudflare_token: boolean;
  has_ngrok_authtoken: boolean;
  config: TunnelConfigView;
  backends: Record<string, TunnelBackendStatus>;
  last_error?: string;
}

export interface TunnelConfigUpdate {
  provider?: string;
  cloudflare_mode?: string;
  cloudflare_token?: string;
  clear_cloudflare_token?: boolean;
  cloudflare_config_path?: string;
  cloudflare_hostname?: string;
  cloudflare_binary?: string;
  ngrok_authtoken?: string;
  clear_ngrok_authtoken?: boolean;
  ngrok_domain?: string;
  ngrok_binary?: string;
  tailscale_binary?: string;
}

export interface DataImportStageResult {
  staged: boolean;
  files_count: number;
  included_paths: string[];
  restarting?: boolean;
  manual?: boolean;
  boot_id?: string;
  requires_relogin?: boolean;
}
