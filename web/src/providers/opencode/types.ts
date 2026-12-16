import type { ProxyIntel } from "../../lib/proxyIntel";

export interface OpenCodeSecretView {
  id: string;
  display: string;
  intel?: ProxyIntel;
}

export interface OpenCodeSecretInput {
  id?: string;
  value?: string;
}

export interface OpenCodeWebUIView {
  enabled: boolean;
  listen: string;
  username: string;
  session_ttl_minutes: number;
}

export interface OpenCodeEffectiveView {
  listen: string;
  webui_listen: string;
  webui_enabled: boolean;
}

export interface OpenCodeAnonymousBackoffConfig {
  threshold?: number;
  base_hours?: number;
  max_hours?: number;
}

export interface OpenCodeConfigView {
  embedded?: boolean;
  listen: string;
  server_keys: OpenCodeSecretView[];
  zen_keys: OpenCodeSecretView[];
  go_keys: OpenCodeSecretView[];
  anonymous: boolean;
  keys_direct: boolean;
  warp: {
    enabled: boolean;
    pool_size: number;
    stack: string;
    proxy_fallback?: boolean;
    source_ipv6?: string;
  };
  proxies: OpenCodeSecretView[];
  trashed_proxies?: OpenCodeSecretView[];
  proxyfile: string;
  proxy_bindings?: Record<string, string>;
  upstream: {
    zen: string;
    go: string;
    anonymous: string;
    prompt_environment?: Record<string, unknown>;
  };
  retry: {
    max_attempts: number;
    timeout_seconds: number;
    stream_resume_enabled?: boolean;
    stream_resume_max_attempts?: number;
    stream_resume_timeout?: number;
  };
  models: {
    refresh_seconds: number;
    protocols?: Record<string, string>;
    aliases?: Record<string, string>;
    strip_free_suffix?: boolean;
    free_only?: boolean;
    active_probes?: boolean;
    anonymous_backoff?: OpenCodeAnonymousBackoffConfig | null;
  };
  performance: {
    max_idle_conns: number;
    max_idle_conns_per_host: number;
    max_conns_per_host: number;
    idle_conn_timeout_seconds: number;
    connect_timeout_seconds: number;
    failure_cooldown_seconds: number;
    attempt_timeout_seconds: number;
    first_event_timeout_seconds?: number;
    stream_idle_timeout_seconds?: number;
    max_anonymous_exits?: number;
    free_tier_block_seconds?: number;
  };
  logging: {
    level: string;
    ring_size: number;
    file_path?: string;
    dump_request_bodies?: boolean;
  };
  prefer: string;
  reasoning?: {
    effort?: string;
    effort_by_model?: Record<string, string>;
  };
  webui: OpenCodeWebUIView;
  effective: OpenCodeEffectiveView;
  restart_required_fields?: string[];
}

export interface OpenCodeConfigPutPayload {
  listen?: string;
  server_keys?: OpenCodeSecretInput[];
  zen_keys: OpenCodeSecretInput[];
  go_keys: OpenCodeSecretInput[];
  anonymous: boolean;
  keys_direct: boolean;
  warp: {
    enabled: boolean;
    proxy_fallback: boolean;
    pool_size: number;
    stack: string;
    source_ipv6: string;
  };
  proxies: OpenCodeSecretInput[];
  trashed_proxies?: OpenCodeSecretInput[];
  proxyfile: string;
  proxy_bindings: Record<string, string>;
  prefer: string;
  upstream: {
    zen: string;
    go: string;
    anonymous: string;
    prompt_environment?: Record<string, unknown>;
  };
  retry: {
    max_attempts: number;
    timeout_seconds: number;
    stream_resume_enabled: boolean;
    stream_resume_max_attempts: number;
    stream_resume_timeout: number;
  };
  models: {
    refresh_seconds: number;
    protocols: Record<string, string>;
    aliases: Record<string, string>;
    strip_free_suffix: boolean;
    free_only: boolean;
    active_probes: boolean;
    anonymous_backoff?: OpenCodeAnonymousBackoffConfig | null;
  };
  reasoning: {
    effort: string;
    effort_by_model: Record<string, string>;
  };
  performance: {
    max_idle_conns: number;
    max_idle_conns_per_host: number;
    max_conns_per_host: number;
    idle_conn_timeout_seconds: number;
    connect_timeout_seconds: number;
    failure_cooldown_seconds: number;
    attempt_timeout_seconds: number;
    first_event_timeout_seconds: number;
    stream_idle_timeout_seconds: number;
    max_anonymous_exits: number;
    free_tier_block_seconds: number;
  };
  logging: {
    level: string;
    ring_size: number;
    file_path: string;
    dump_request_bodies: boolean;
  };
  webui?: OpenCodeWebUIView;
}

export interface OpenCodeConfigPutResponse {
  result: {
    restart_required?: boolean;
    restart_fields?: string[];
  };
  config: OpenCodeConfigView;
}

export interface OpenCodeReloadResponse {
  restart_required?: boolean;
  restart_fields?: string[];
}

export interface OpenCodeRevealResponse {
  server_keys?: string[];
  zen_keys: string[];
  go_keys: string[];
  proxies: string[];
}

export interface OpenCodeMetricSummary {
  total: number;
  success: number;
  errors: number;
  success_rate: number;
  average_ms?: number;
  p50_ms?: number;
  p95_ms?: number;
  p99_ms?: number;
}

export interface OpenCodeMetricSeries {
  minute: string;
  total: number;
  success: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  reasoning_tokens: number;
  total_tokens: number;
  usage_reported: number;
}

export interface OpenCodeTokenCounts {
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  reasoning_tokens: number;
  total_tokens: number;
}

export interface OpenCodeServerKeyUsage extends OpenCodeTokenCounts {
  requests: number;
}

export interface OpenCodeUsagePeriod {
  requests: number;
  reported: number;
  coverage: number;
  tokens: OpenCodeTokenCounts;
  models: Record<string, OpenCodeTokenCounts>;
  tiers: Record<string, OpenCodeTokenCounts>;
  sessions: Record<string, OpenCodeTokenCounts>;
  server_keys: Record<string, OpenCodeServerKeyUsage>;
}

export interface OpenCodeUsageSnapshot {
  lifetime: OpenCodeUsagePeriod;
  last_hour: OpenCodeUsagePeriod;
}

export interface OpenCodeAttemptCounts {
  total: number;
  success: number;
  failed: number;
}

export interface OpenCodeAttemptAggregate extends OpenCodeAttemptCounts {
  success_rate: number;
  tiers: Record<string, OpenCodeAttemptCounts>;
  channels: Record<string, OpenCodeAttemptCounts>;
  keys: Record<string, OpenCodeAttemptCounts>;
}

export interface OpenCodeUpstreamRequest {
  time: string;
  request_id: string;
  session?: string;
  server_key_id?: string;
  model: string;
  tier?: string;
  key_id?: string;
  channel: string;
  anonymous: boolean;
  proxy_node?: string;
  attempts: number;
  status: number;
  duration_ms: number;
  success: boolean;
  outcome: string;
}

export interface OpenCodeUpstreamAttempt {
  time: string;
  request_id: string;
  model: string;
  tier: string;
  attempt: number;
  key_id: string;
  channel: string;
  anonymous: boolean;
  proxy_node: string;
  status?: number;
  duration_ms: number;
  success: boolean;
  outcome: string;
}

export interface OpenCodeUpstreamSnapshot {
  lifetime: OpenCodeAttemptAggregate;
  last_hour: OpenCodeAttemptAggregate;
  requests: OpenCodeUpstreamRequest[];
  recent: OpenCodeUpstreamAttempt[];
}

export interface OpenCodeCatalogSnapshot {
  zen: number;
  go: number;
  total: number;
  exposed: number;
  updated_at?: string;
  cache_source?: string;
  stale: boolean;
}

export interface OpenCodeMetadataSnapshot {
  ready: boolean;
  models: number;
  updated_at?: string;
  stale: boolean;
  last_error?: string;
  next_refresh?: string;
}

export interface OpenCodeProxyStatus {
  id?: string;
  index: number;
  address: string;
  healthy: boolean;
  checking: boolean;
  zen_keys: number;
  go_keys: number;
  anonymous: boolean;
  rate_limited_until?: string;
  rate_limit_tier?: "daily" | "cooldown" | (string & {});
  rate_limit_reason?: string;
  blocked_until?: string;
  ewma_latency_ms?: number;
  intel?: ProxyIntel;
}

export interface OpenCodeAnonymousPoolSummary {
  timezone: string;
  current_day: string;
  next_reset_at: string;
  total_proxies: number;
  available: number;
  blacklisted_429: number;
  short_cooldown_429: number;
  blocked_403: number;
}

export interface OpenCodeProxyBlacklistEntry {
  id: string;
  proxy: string;
  host: string;
  reason: string;
  model?: string;
  day: string;
  hits: number;
  blacklisted_at: string;
  expires_at: string;
}

export interface OpenCodeProxyBlacklistSnapshot extends OpenCodeAnonymousPoolSummary {
  entries: OpenCodeProxyBlacklistEntry[];
}

export interface OpenCodeKeyStatus {
  id: string;
  tier: string;
  index: number;
  proxy_index: number;
  bound?: boolean;
  failures: number;
  cooldown_until?: string;
}

export interface OpenCodeWarpStatus {
  enabled: boolean;
  stack: string;
  size: number;
  active: number;
  standby: number;
  cooling: number;
  egress?: string[];
}

export interface OpenCodeResourceSnapshot {
  models: OpenCodeCatalogSnapshot;
  keys: OpenCodeKeyStatus[];
  proxies: OpenCodeProxyStatus[];
  anonymous: boolean;
  anonymous_pool?: OpenCodeAnonymousPoolSummary;
  warp?: OpenCodeWarpStatus;
  metadata: OpenCodeMetadataSnapshot;
}

export interface OpenCodeMonitorMetrics {
  started_at: string;
  uptime_seconds: number;
  active_requests: number;
  active_streams: number;
  lifetime: OpenCodeMetricSummary;
  last_hour: OpenCodeMetricSummary;
  series: OpenCodeMetricSeries[];
  endpoints: Record<string, number>;
  models: Record<string, number>;
  tiers: Record<string, number>;
  statuses: Record<string, number>;
}

export interface OpenCodeMonitorResponse {
  version: string;
  metrics: OpenCodeMonitorMetrics;
  usage: OpenCodeUsageSnapshot;
  upstream: OpenCodeUpstreamSnapshot;
  resources: OpenCodeResourceSnapshot;
}

export interface OpenCodeQuotaWindow {
  status: string;
  used_percent: number;
  remaining_percent: number;
  resets_at: string;
}

export interface OpenCodeQuotaAccount {
  id: string;
  display: string;
  status: string;
  error?: string;
  fetched_at?: string;
  checked_at: string;
  windows?: Record<string, OpenCodeQuotaWindow>;
}

export interface OpenCodeQuotasResponse {
  source?: string;
  scope?: string;
  cache_seconds?: number;
  note?: string;
  accounts: OpenCodeQuotaAccount[];
  models?: Array<{ id: string; protocol: string }>;
  catalog?: OpenCodeCatalogSnapshot;
}

export interface OpenCodeEffortProbe {
  effort?: string;
  protocol?: string;
}

export interface OpenCodeAvailabilityItem {
  model: string;
  disabled: boolean;
  checked_at?: string;
  next_check: string;
  reason?: string;
  channel?: string;
  manual?: boolean;
  probe_version?: number;
  auto_effort?: OpenCodeEffortProbe;
  effort_checked_at?: string;
}

export type ProxyCheckVerdictState =
  | "available"
  | "unavailable"
  | "limited"
  | "rejected"
  | "inconclusive";

export type ProxyRowState = "unchecked" | "checking" | ProxyCheckVerdictState;

export interface OpenCodeProxyCheckResult {
  ok: boolean;
  state: ProxyCheckVerdictState;
  reason: string;
  latency_ms: number;
  status?: number;
  intel?: ProxyIntel;
}

export interface OpenCodeRotationSwitch {
  time: string;
  from: string;
  to: string;
  reason: string;
}

export interface OpenCodeRotationAttempt {
  time: string;
  request: string;
  alias: string;
  model: string;
  number: number;
  outcome: string;
}

export interface OpenCodeRotationGroup {
  id: "sota" | "sweet";
  alias: string;
  current: string;
  generation?: number;
  order: string[];
  available: Record<string, boolean>;
  paused: Record<string, string>;
  switches: OpenCodeRotationSwitch[];
}

export interface OpenCodeRotationSnapshot {
  first_output_seconds: number;
  persistence_error?: string;
  groups: OpenCodeRotationGroup[];
  attempts: OpenCodeRotationAttempt[];
}

export interface OpenCodeAnonymousDecision {
  allowed: boolean;
  source: string;
  known: boolean;
  deprecated: boolean;
  input_cost?: number | null;
  output_cost?: number | null;
}

export interface OpenCodeRouteDiagnostic {
  model: string;
  requested_protocol?: string;
  native_protocol: string;
  native_protocols?: Record<string, string>;
  protocol_source: string;
  available_zen: boolean;
  available_go: boolean;
  tier?: string;
  anonymous: boolean;
  key_id?: string;
  channel?: string;
  attempts?: number;
  key_tiers?: string[];
  anonymous_eligibility: OpenCodeAnonymousDecision;
  route_error?: string;
}

export interface OpenCodeDebugKeyView {
  id: string;
  tier: string;
  display: string;
  index: number;
  failures: number;
  cooldown_until?: string;
}

export interface OpenCodeDebugInferenceResult {
  ok: boolean;
  http_status: number;
  duration_ms: number;
  request_id?: string;
  route: OpenCodeRouteDiagnostic;
  selected_key?: OpenCodeDebugKeyView;
  key_test?: string;
  relay_test?: string;
  response: unknown;
}

export interface OpenCodeDebugModelsResponse {
  models: OpenCodeRouteDiagnostic[];
  keys: Record<string, OpenCodeDebugKeyView[]>;
  relays: string[] | null;
  metadata: OpenCodeMetadataSnapshot;
  catalog: OpenCodeCatalogSnapshot;
  last_inference?: OpenCodeDebugInferenceResult | null;
}

export interface OpenCodeLogEvent {
  sequence: number;
  time: string;
  level: string;
  component?: string;
  event?: string;
  message: string;
  fields?: Record<string, unknown>;
}

export interface OpenCodeOAuthView {
  connected: boolean;
  account?: {
    email: string;
    organization: string;
    expires_at: string;
    models: number;
    needs_login: boolean;
    error?: string;
  };
  pending?: {
    id: string;
    status: string;
    verification_url?: string;
    user_code?: string;
    expires_at: string;
    interval_seconds: number;
    retry_after_seconds: number;
    organizations?: Array<{ id: string; name: string }>;
    error?: string;
  };
}
