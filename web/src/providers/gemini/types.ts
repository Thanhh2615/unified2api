import type { ProxyIntel } from "../../lib/proxyIntel";

export type GeminiTabId =
  | "overview"
  | "accounts"
  | "chat"
  | "models"
  | "proxies"
  | "config"
  | "logs";

export type GeminiTimeseriesRange = "24h" | "7d" | "30d";

export interface GeminiErrorBreakdownItem {
  kind: string;
  count: number;
  sample?: string;
}

export interface GeminiModelStat {
  model: string;
  requests: number;
  success: number;
  avg_ms: number;
  prompt_tokens: number;
  output_tokens: number;
}

export interface GeminiProxyStat {
  proxy: string;
  requests: number;
  success: number;
  avg_ms: number;
}

export interface GeminiStats {
  window_hours: number;
  total_requests: number;
  success: number;
  failures: number;
  success_rate: number;
  avg_ms: number;
  prompt_tokens: number;
  output_tokens: number;
  error_breakdown: GeminiErrorBreakdownItem[];
  by_model: GeminiModelStat[];
  by_proxy: GeminiProxyStat[];
}

export interface GeminiTimeseriesPoint {
  bucket: number;
  requests: number;
  successes: number;
  p50_ms: number;
  p95_ms: number;
  prompt_tokens: number;
  output_tokens: number;
}

export interface GeminiTimeseries {
  range: GeminiTimeseriesRange;
  bucket_sec: number;
  series: GeminiTimeseriesPoint[];
}

export interface GeminiTestResult {
  ok: boolean;
  status: string;
  http_code: number;
  total_ms: number;
  proxy_id: number;
  proxy_name?: string;
  use_direct: boolean;
  response_text?: string;
  upstream_snip?: string;
  diagnostic?: string;
  impersonate?: string;
}

export type GeminiCookieStatus = "enabled" | "disabled";
export type GeminiCookieHealth = "ok" | "dead" | "disabled" | "unknown";

export interface GeminiCookieAccount {
  id: number;
  label: string;
  status: GeminiCookieStatus;
  health: GeminiCookieHealth | string;
  note: string;
  created_at: number;
  last_used_at: number;
  last_ok_at: number;
  last_error: string;
  fail_count: number;
  cookie_count: number;
  key_cookies: string[];
  sapisid_tail?: string;
  has_1psidts: boolean;
  has_osid: boolean;
  proxy_id: number;
  proxy_name?: string;
  authuser: number;
  cooldown_until?: number;
}

export interface GeminiCookieListResponse {
  items: GeminiCookieAccount[];
  total: number;
  enabled: number;
}

export interface GeminiCookieCheckResult {
  ok: boolean;
  detail: string;
  proxy_name?: string;
  took_ms: number;
}

export interface GeminiCookieRotateResult {
  ok: boolean;
  detail: string;
  refreshed?: string[];
  next_sec?: number;
}

export interface GeminiCookieSyncResult {
  success: boolean;
  id: number;
  action: "added" | "updated" | "unchanged" | string;
  message: string;
}

export interface GeminiModelItem {
  id: string;
  object?: string;
  created?: number;
  owned_by?: string;
  name?: string;
  description?: string;
  upstream?: string;
  capability?: string;
  needs_login?: boolean;
  available?: boolean;
}

export interface GeminiModelsResponse {
  object?: string;
  data: GeminiModelItem[];
  total?: number;
}

export interface GeminiVideoQuotaEvent {
  at: number;
  kind: string;
  cid: string;
  title?: string;
  reset_at?: number;
}

export interface GeminiVideoQuotaAccount {
  id: number;
  label: string;
  status: "available" | "exhausted" | "error" | string;
  videos_last_5h: number;
  window_started_at?: number;
  last_video_at?: number;
  last_refusal_at?: number;
  reset_at?: number;
  reset_source?: "google" | "estimated" | string;
  error?: string;
  events?: GeminiVideoQuotaEvent[];
}

export interface GeminiVideoQuota {
  now: number;
  window_seconds: number;
  accounts: GeminiVideoQuotaAccount[];
  note?: string;
  history_incomplete?: boolean;
}

export interface GeminiProxyItem {
  id: number;
  name: string;
  url: string;
  enabled: boolean;
  trashed?: boolean;
  weight: number;
  fail_count: number;
  last_used: number;
  last_error: string;
  created_at: number;
  intel?: ProxyIntel;
}

export interface GeminiProxyListResponse {
  items: GeminiProxyItem[];
}

export interface GeminiUsageItem {
  proxy_id: number;
  name: string;
  inflight: number;
  rpm: number;
  rph: number;
  limit_concurrent: number;
  limit_rpm: number;
  limit_rph: number;
}

export interface GeminiUsageResponse {
  items: GeminiUsageItem[];
}

export interface GeminiRuntimeConfig {
  retry_attempts: number;
  retry_delay_sec: number;
  request_timeout_sec: number;
  default_model: string;
  per_ip_concurrent: number;
  per_ip_rpm: number;
  per_ip_rph: number;
  per_account_concurrent: number;
  per_account_min_interval_sec: number;
  retention_days: number;
  log_requests: boolean;
  impersonate: string;
  gemini_bl: string;
  proxy_cooldown_min: number;
  fallback_direct: boolean;
  strict_proxy_binding: boolean;
  fallback_anon: boolean;
  gemini_bl_auto: boolean;
  max_prompt_bytes: number;
  multi_turn: boolean;
  auto_delete_conversation: boolean;
  anon_first: boolean;
  temporary_chat: boolean;
  image_upscale: boolean;
  web_channel: boolean;
  firefox_fingerprint: boolean;
  strict_model: boolean;
  strict_model_cooldown_min: number;
  retry_on_timeout: boolean;
  stream_keepalive_sec: number;
  stream_idle_timeout_sec: number;
  image_fallback_models: string;
}

export const GEMINI_RUNTIME_CONFIG_KEYS: readonly (keyof GeminiRuntimeConfig)[] = [
  "retry_attempts",
  "retry_delay_sec",
  "request_timeout_sec",
  "default_model",
  "per_ip_concurrent",
  "per_ip_rpm",
  "per_ip_rph",
  "per_account_concurrent",
  "per_account_min_interval_sec",
  "retention_days",
  "log_requests",
  "impersonate",
  "gemini_bl",
  "proxy_cooldown_min",
  "fallback_direct",
  "strict_proxy_binding",
  "fallback_anon",
  "gemini_bl_auto",
  "max_prompt_bytes",
  "multi_turn",
  "auto_delete_conversation",
  "anon_first",
  "temporary_chat",
  "image_upscale",
  "web_channel",
  "firefox_fingerprint",
  "strict_model",
  "strict_model_cooldown_min",
  "retry_on_timeout",
  "stream_keepalive_sec",
  "stream_idle_timeout_sec",
  "image_fallback_models",
] as const;

export interface GeminiDeployInfo {
  host?: string;
  port?: string | number;
  db_path?: string;
  cookie_file?: string;
  admin_auth?: boolean;
  api_key_locked?: boolean;
}

export interface GeminiMirrorConfig {
  enabled: boolean;
  listen: string;
  legacy_api_enabled?: boolean;
}

export interface GeminiMirrorAccountView {
  id: number;
  label: string;
  status: string;
  health: string;
  authuser: number;
  proxy_id: number;
  proxy_name?: string;
  cookie_count: number;
  fail_count: number;
  cooldown_until: number;
  cooldown_reason?: string;
  last_ok_at: number;
  last_used_at: number;
  last_error?: string;
}

export interface GeminiMirrorPoolResponse {
  accounts: GeminiMirrorAccountView[];
  mirror_enabled: boolean;
  mirror_listen: string;
  mirror_listening?: boolean;
  restart_required?: boolean;
}

export interface GeminiMirrorLaunchResponse {
  ticket: string;
  launch_url: string;
  direct_url: string;
  mirror_origin: string;
  account_id: number;
  label: string;
  authuser: number;
}

export interface GeminiConfigResponse {
  config: GeminiRuntimeConfig;
  models: string[];
  deploy: GeminiDeployInfo;
  mirror?: GeminiMirrorConfig;
  restart_required?: boolean;
  restart_fields?: string[];
  raw?: Record<string, unknown>;
}

export interface GeminiUpdateConfigResponse {
  ok: boolean;
  config: GeminiRuntimeConfig;
  mirror?: GeminiMirrorConfig;
  restart_required?: boolean;
  restart_fields?: string[];
}

export interface GeminiRequestLog {
  id: number;
  ts: number;
  model: string;
  upstream_model: string;
  proxy_id: number;
  proxy_name: string;
  account_id: number;
  account_label: string;
  status: number | string;
  error: string;
  ttfb_ms: number;
  total_ms: number;
  prompt_chars: number;
  response_chars: number;
  prompt_tokens: number;
  output_tokens: number;
  endpoint: string;
  stream: boolean;
}

export interface GeminiRequestsResponse {
  items: GeminiRequestLog[];
  total: number;
  limit: number;
  offset: number;
}

export interface GeminiSystemLog {
  id: number;
  ts: number;
  time: string;
  level: string;
  source: string;
  message: string;
  raw?: string;
}

export interface GeminiLogsResponse {
  total: number;
  items: GeminiSystemLog[];
}

export interface ParsedCookieImport {
  format: "json" | "curl" | "raw";
  cookieHeader: string;
  cookieNames: string[];
  has1PSID: boolean;
  has1PSIDTS: boolean;
  hasOSID: boolean;
  hasSAPISID: boolean;
  detectedAuthuser: number | null;
}
