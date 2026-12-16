import type { ComponentType } from "react";
import type { ProxyIntel } from "../../../lib/proxyIntel";

export type FreeProviderId = "openrouter" | "cloudflare" | "nvidia-nim";
export type FreeMirrorProviderId = "claude" | "gemini" | "codebuddy" | "chatgpt" | FreeProviderId;
export type UnifiedLogProviderId = FreeMirrorProviderId | "cmdcode" | "opencode";
export type UnifiedLogFilterProvider = "all" | UnifiedLogProviderId;
export type UnifiedLogStatusFilter = "all" | "2xx" | "errors";
export type FreeTabId = "overview" | "keys" | "mirror" | "models" | "pool" | "logs" | "config";

export type RotationStrategy =
  | "round_robin"
  | "weighted"
  | "least_used"
  | "fill_first"
  | "least_remaining"
  | "session_sticky";

export type ProxyMode = "direct" | "sticky" | "rotate";

export type MarkComponent = ComponentType<{
  className?: string;
  strokeWidth?: number | string;
}>;

export interface FreeKitProviderMeta {
  readonly id: FreeMirrorProviderId;
  readonly name: string;
  readonly shortName: string;
  readonly endpoint: string;
  readonly defaultBaseUrl: string;
  readonly portalUrl: string;
  readonly getKeyUrl: string;
  readonly docsUrl: string;
  readonly keyPrefix: string;
  readonly rateLimitSummary: string;
  readonly requiresAccountId: boolean;
  readonly supportsOAuthPKCE: boolean;
  readonly routes: readonly string[];
  readonly quotaNoteKey: string;
  readonly portalNoteKey: string;
}

export interface FreeKitProviderSpec {
  readonly id: FreeProviderId;
  readonly name: string;
  readonly shortCode: string;
  readonly icon: MarkComponent;
  readonly getKeyUrl: string;
  readonly docsUrl: string;
  readonly rateLimitSummary: string;
  readonly i18nVi: Record<string, string>;
  readonly i18nEn: Record<string, string>;
}

export interface FreeKitKeyView {
  id: string;
  provider_id?: string;
  name: string;
  masked_key: string;
  account_id?: string;
  quota_group?: string;
  auth_type?: string;
  email?: string;
  note?: string;
  weight: number;
  enabled: boolean;
  proxy_id?: string;
  status: string;
  cooldown_until?: string;
  cooldown_remaining_sec?: number;
  cooldown_reason?: string;
  rpm_used?: number;
  rpm_limit?: number;
  daily_used?: number;
  daily_limit?: number;
  active_slots?: number;
  max_concurrency?: number;
  requests?: number;
  errors?: number;
  auth_failures?: number;
  last_error?: string;
  last_used_at?: string;
  tier_info?: string;
  credits_usd?: number;
}

export interface FreeKitKeyInput {
  name?: string;
  api_key: string;
  account_id?: string;
  quota_group?: string;
  auth_type?: string;
  email?: string;
  note?: string;
  weight?: number;
  enabled?: boolean;
  proxy_id?: string;
}

export interface FreeKitKeyPatch {
  name?: string;
  account_id?: string;
  quota_group?: string;
  auth_type?: string;
  email?: string;
  note?: string;
  weight?: number;
  enabled?: boolean;
  proxy_id?: string;
}

export interface ParsedBatchKeyEntry {
  provider_id?: FreeMirrorProviderId;
  name: string;
  api_key: string;
  account_id?: string;
  note?: string;
  quota_group?: string;
}

export interface FreeKitImportSSEEvent {
  type: "start" | "progress" | "done" | "error";
  total?: number;
  index?: number;
  name?: string;
  ok?: boolean;
  status?: number | string;
  message?: string;
  tier_info?: string;
  latency_ms?: number;
  added?: number;
  skipped?: number;
  invalid?: number;
}

export interface FreeKitKeyTestResult {
  ok: boolean;
  status?: number;
  latency_ms: number;
  models?: number;
  tier_info?: string;
  error?: string;
}

export interface FreeKitOverviewBucket {
  time?: string;
  label?: string;
  requests: number;
  failovers?: number;
  errors?: number;
}

export interface FreeKitOverviewSnapshot {
  provider_id: string;
  display_name?: string;
  enabled: boolean;
  status: string;
  keys_total: number;
  keys_active: number;
  keys_cooling?: number;
  models_count?: number;
  requests_60m: number;
  failovers_60m?: number;
  errors_60m?: number;
  daily_used?: number;
  daily_limit?: number;
  quota_summary?: string;
  avg_latency_ms?: number;
  buckets?: FreeKitOverviewBucket[];
}

export interface FreeKitConfigView {
  enabled?: boolean;
  base_url: string;
  strategy: RotationStrategy | string;
  proxy_mode: ProxyMode | string;
  free_only?: boolean;
  referer?: string;
  title?: string;
  default_rpm: number;
  max_concurrency: number;
  max_body_bytes?: number;
  exposed_models?: string[];
  hidden_models?: string[];
  aliases?: Record<string, string>;
  extra?: Record<string, unknown>;
}

export interface FreeKitModelEntry {
  id: string;
  provider_id: string;
  name?: string;
  context_window?: number;
  max_output?: number;
  modalities?: string[];
  free?: boolean;
  rate_limit_hint?: string;
  supports_reasoning?: boolean;
  supports_tools?: boolean;
  source?: string;
  visible?: boolean;
  exposed?: boolean;
  alias?: string;
}

export interface FreeKitLogEntry {
  id?: string | number;
  seq?: number;
  sequence?: number;
  time: string;
  provider_id: string;
  protocol?: string;
  model: string;
  status: number;
  level?: string;
  latency_ms: number;
  hops?: number;
  key_name?: string;
  quota_group?: string;
  error?: string;
  detail?: string;
  trace?: string[];
  payload?: string;
}

export interface SharedProxyProfile extends ProxyIntel {
  id: string;
  name: string;
  url: string;
  masked_url?: string;
  type?: string;
  enabled: boolean;
  paused: boolean;
  trashed?: boolean;
  trashed_at?: string;
  consecutive_failures?: number;
  latency_ms?: number;
  exit_ip?: string;
  last_error?: string;
  last_checked_at?: string;
  assigned_count?: number;
  assigned_by_provider?: Record<string, number>;
}

export type ProxyAssignMode = "one_to_one" | "balanced" | "single" | "unassign";

export interface ProxyAssignTargetRef {
  provider_id: FreeMirrorProviderId;
  account_id: string;
}

export interface ProxyAssignRequest {
  mode: ProxyAssignMode;
  proxy_ids?: string[];
  target_proxy_id?: string;
  targets: ProxyAssignTargetRef[];
  only_unassigned?: boolean;
  skip_unhealthy?: boolean;
  dry_run?: boolean;
}

export interface ProxyAssignPlanItem {
  provider_id: FreeMirrorProviderId;
  account_id: string;
  account_name?: string;
  old_proxy_id: string;
  old_proxy_name?: string;
  new_proxy_id: string;
  new_proxy_name?: string;
  status: "planned" | "skipped";
  reason?: string;
}

export interface ProxyAssignResponse {
  dry_run: boolean;
  applied: boolean;
  mode: ProxyAssignMode;
  items: ProxyAssignPlanItem[];
  planned_count: number;
  applied_count: number;
  skipped_count: number;
  deduplicated_count: number;
  proxy_loads_after: Record<string, number>;
  proxies: SharedProxyProfile[];
}

// MENTOR: PUT /api/hub/pool/proxies replaces the whole pool, so every field the
// operator can hand-set (id, name, enabled, paused) must round-trip through it.
export interface SharedProxyInput {
  id?: string;
  name?: string;
  url: string;
  enabled?: boolean;
  paused?: boolean;
  trashed?: boolean;
  trashed_at?: string;
}

export interface SharedResilienceConfig {
  base_cooldown_sec: number;
  max_backoff_steps: number;
  retry_after_max_sec: number;
  auth_failure_threshold: number;
  cb_failure_threshold: number;
  cb_reset_sec: number;
  recovery_probe_sec: number;
  auto_pause_proxy?: boolean;
  single_flight_recovery?: boolean;
}

export interface SharedCooldownEntry {
  id?: string;
  provider_id: string;
  provider_name?: string;
  key_id?: string;
  key_name?: string;
  quota_group?: string;
  model?: string;
  scope: string;
  reason?: string;
  remaining_text?: string;
  used?: number;
  limit?: number;
  remaining_sec: number;
  resets_at?: string;
}

export interface OpenRouterOAuthStartResponse {
  auth_url: string;
  state?: string;
  already_running?: boolean;
}

export interface OpenRouterOAuthStatusResponse {
  state: "idle" | "pending" | "success" | "failed" | string;
  key_id?: string;
  key_name?: string;
  error?: string;
}

export interface OpenRouterOAuthCompleteResponse {
  ok?: boolean;
  key?: FreeKitKeyView;
  key_id?: string;
  key_name?: string;
}

export interface CloudflareDetectAccountItem {
  id: string;
  name: string;
}

export interface CloudflareDetectAccountResponse {
  accounts: CloudflareDetectAccountItem[];
}

export interface BridgeSyncEvent {
  id: string;
  provider: string;
  source: string;
  status: string;
  label?: string;
  masked_key?: string;
  account_id?: string;
  verified?: boolean;
  provider_enabled?: boolean;
  message?: string;
  synced_at: string;
}

export interface BridgeStatusResponse {
  paired: boolean;
  paired_count: number;
  bridge_url: string;
  extension_path: string;
  active_challenge_id?: string;
  active_code_expires_at?: string;
  challenge_status?: "pending" | "paired" | "expired" | "";
  last_seen_at?: string;
  recent_events: BridgeSyncEvent[];
}

export interface BridgePairCodeResponse {
  challenge_id: string;
  code: string;
  expires_at: string;
  expires_in_sec: number;
  bridge_url: string;
}

export interface LocalScanItemView {
  provider: string;
  source: string;
  status: string;
  masked_key?: string;
  account_id?: string;
  provider_enabled?: boolean;
  message?: string;
}

export interface LocalScanResponse {
  scanned_sources: number;
  found: number;
  added: number;
  exists: number;
  failed: number;
  items: LocalScanItemView[];
}
