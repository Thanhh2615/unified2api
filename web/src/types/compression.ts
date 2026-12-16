export type CompressionProtocol =
  | "openai_chat"
  | "anthropic_messages"
  | "openai_responses";

export type CompressionMode =
  | "off"
  | "lite"
  | "standard"
  | "rtk"
  | "aggressive"
  | "stacked";

export type CompressionEngineId =
  | "session-dedup"
  | "read-lifecycle"
  | "lite"
  | "rtk"
  | "headroom"
  | "tool-desc"
  | "caveman"
  | "aggressive";

export type PreserveSystemPromptMode = "always" | "whenNoCache" | "never";

export type CavemanIntensity = "lite" | "full" | "ultra";

export type RtkIntensity = "minimal" | "standard" | "aggressive";

export type RtkRawOutputRetention = "never" | "failures" | "always";

export type OutputStyleLevel = "lite" | "full" | "ultra";

export type CacheImpact = "none" | "low" | "moderate" | "high";

export type ContextBudgetMode = "off" | "floor" | "replace-autotrigger";

export type ContextBudgetPolicy = "reserve-output" | "percentage" | "absolute";

export type KeyCompressionMode = "inherit" | "off" | "safe" | "combo";

export type CompressionSubTab = "settings" | "combos" | "caveman" | "rtk" | "studio";

export interface EngineToggle {
  enabled: boolean;
  level?: string;
}

export interface PipelineStep {
  engine: CompressionEngineId;
  intensity?: string;
}

export interface CavemanConfig {
  enabled: boolean;
  compress_roles?: string[];
  skip_rules?: string[];
  min_message_length: number;
  preserve_patterns?: string[];
  intensity: CavemanIntensity;
  language: string;
  auto_detect_language: boolean;
  enabled_language_packs?: string[];
}

export interface RtkConfig {
  enabled: boolean;
  intensity: RtkIntensity;
  apply_to_tool_results: boolean;
  apply_to_code_blocks: boolean;
  apply_to_assistant_messages: boolean;
  enabled_filters?: string[];
  disabled_filters?: string[];
  max_lines_per_result: number;
  max_chars_per_result: number;
  deduplicate_threshold: number;
  custom_filters_enabled: boolean;
  raw_output_retention: RtkRawOutputRetention;
  raw_output_max_bytes: number;
  raw_output_max_files: number;
  raw_output_max_age_days: number;
  enable_grouping: boolean;
  grouping_threshold: number;
  enable_renderers: boolean;
  renderers?: string[];
}

export interface LiteConfig {
  compress_tool_results: boolean;
  max_tool_length: number;
  replace_non_vision_images: boolean;
}

export interface HeadroomConfig {
  min_rows: number;
}

export interface SessionDedupConfig {
  min_block_chars: number;
  min_lines: number;
}

export interface ReadLifecycleConfig {
  enabled: boolean;
}

export interface ToolDescConfig {
  enabled: boolean;
}

export interface AggressiveConfig {
  summarizer_enabled: boolean;
  max_tokens_per_message: number;
  min_savings_threshold: number;
  verbatim_turns: number;
  light_turns: number;
  moderate_turns: number;
  full_summary_turns: number;
}

export interface OutputStyleSelection {
  id: string;
  level: OutputStyleLevel;
}

export interface OutputStylesConfig {
  enabled: boolean;
  auto_clarity: boolean;
  styles?: OutputStyleSelection[];
}

export interface ContextBudgetConfig {
  mode: ContextBudgetMode | string;
  policy: ContextBudgetPolicy | string;
  output_reserve: number;
  safety_margin: number;
  percentage: number;
  absolute_budget: number;
}

export interface RiskGateConfig {
  enabled: boolean;
}

export interface FidelityGateConfig {
  enabled: boolean;
  min_preserved_ratio: number;
  min_json_key_ratio: number;
}

export interface LiveZoneConfig {
  enabled: boolean;
}

export interface CircuitBreakerConfig {
  enabled: boolean;
  failure_threshold: number;
  cooldown_sec: number;
}

export interface GuardrailsConfig {
  risk_gate: RiskGateConfig;
  fidelity_gate: FidelityGateConfig;
  live_zone: LiveZoneConfig;
  circuit_breaker: CircuitBreakerConfig;
}

export interface KeyCompressionOverride {
  mode?: KeyCompressionMode;
  combo_id?: string;
  enabled?: boolean;
}

export interface CompressionConfig {
  enabled: boolean;
  default_mode: CompressionMode;
  active_combo_id?: string;
  auto_trigger_tokens: number;
  auto_trigger_mode: CompressionMode;
  cache_minutes: number;
  preserve_system_prompt_mode: PreserveSystemPromptMode;
  engines?: Partial<Record<CompressionEngineId, EngineToggle>>;
  stacked_pipeline?: PipelineStep[];
  caveman: CavemanConfig;
  rtk: RtkConfig;
  lite: LiteConfig;
  headroom: HeadroomConfig;
  session_dedup: SessionDedupConfig;
  read_lifecycle: ReadLifecycleConfig;
  tool_desc: ToolDescConfig;
  aggressive: AggressiveConfig;
  output_styles: OutputStylesConfig;
  context_budget: ContextBudgetConfig;
  guardrails: GuardrailsConfig;
  exclusions?: string[];
  allow_request_header_override: boolean;
}

export interface EngineMeta {
  id: CompressionEngineId;
  label: string;
  stack_priority: number;
  levels?: string[];
  lossy: boolean;
  cache_impact: CacheImpact;
  description: string;
}

export interface OutputStyleMeta {
  id: string;
  label: string;
  description: string;
  levels: OutputStyleLevel[];
  languages: string[];
}

export interface CompressionSettingsView {
  config: CompressionConfig;
  engines: EngineMeta[];
  effective_pipeline: PipelineStep[];
  output_styles: OutputStyleMeta[];
}

export interface CompressionCombo {
  id: string;
  name: string;
  description: string;
  pipeline: PipelineStep[];
  language_packs?: string[];
  output_styles: OutputStylesConfig;
  is_default: boolean;
  is_builtin: boolean;
  created_at: string;
  updated_at: string;
}

export interface CompressionComboInput {
  id?: string;
  name: string;
  description: string;
  pipeline: PipelineStep[];
  language_packs?: string[];
  output_styles: OutputStylesConfig;
}

export interface CompressionComboListResponse {
  combos: CompressionCombo[];
  active_combo_id: string;
}

export interface CompressionComboMutationResponse {
  combo: CompressionCombo;
}

export interface CompressionComboActivateResponse {
  combo: CompressionCombo;
  active_combo_id: string;
  effective_pipeline: PipelineStep[];
  settings: CompressionSettingsView;
}

export interface CavemanRuleMeta {
  language: string;
  name: string;
  category: string;
  context: string;
  min_intensity: CavemanIntensity | string;
  intensities: string[];
  description: string;
}

export interface LanguagePackMeta {
  language: string;
  categories: string[];
  rule_count: number;
}

export interface CavemanRulesView {
  rules_by_lang: Record<string, CavemanRuleMeta[]>;
  language_packs: LanguagePackMeta[];
  output_styles: OutputStyleMeta[];
}

export interface RtkFilterSummary {
  id: string;
  name: string;
  description: string;
  command_types?: string[];
  category: string;
  priority: number;
  source: string;
  source_format: string;
}

export interface RtkFilterCatalogResponse {
  filters: RtkFilterSummary[];
  diagnostics: string[];
}

export interface CommandDetection {
  type: string;
  command?: string;
  confidence: number;
  category: string;
  matched_patterns?: string[];
}

export interface DiffSegment {
  type: "equal" | "removed" | "added";
  text: string;
}

export interface PreviewDiff {
  segments: DiffSegment[];
  truncated: boolean;
  warning?: string;
  added_count: number;
  removed_count: number;
  unchanged_count: number;
}

export interface RtkTestRequest {
  text: string;
  command?: string;
  config?: Partial<RtkConfig>;
}

export interface RtkTestResponse {
  original_text: string;
  compressed_text: string;
  compressed: boolean;
  original_tokens: number;
  compressed_tokens: number;
  tokens_saved: number;
  savings_pct: number;
  detection: CommandDetection;
  filter_id?: string;
  renderer?: string;
  techniques_used?: string[];
  rules_applied?: string[];
  diff: PreviewDiff;
}

export interface TomlTestOutcome {
  filter_id: string;
  test_name: string;
  passed: boolean;
  actual: string;
  expected: string;
}

export interface TomlValidationResult {
  schema_version: number;
  sha256: string;
  filter_ids: string[];
  outcomes?: TomlTestOutcome[];
  filters_without_tests?: string[];
  warnings?: string[];
  passed: boolean;
}

export interface RtkImportRequest {
  action: "validate" | "install";
  content: string;
  overwrite?: boolean;
}

export interface RtkImportResponse {
  action: "validate" | "install";
  installed?: boolean;
  installed_path?: string;
  backup_created?: boolean;
  validation: TomlValidationResult;
}

export interface NoiseCandidate {
  template: string;
  pattern: string;
  hits: number;
}

export interface RtkDiscoverResult {
  sample_count: number;
  candidates: NoiseCandidate[];
}

export interface RtkReplaceRule {
  pattern: string;
  replacement: string;
}

export interface RtkMatchOutputRule {
  pattern: string;
  message: string;
  unless?: string;
}

export interface RtkFilterMatchSpec {
  outputTypes?: string[];
  commands?: string[];
  exclude_commands?: string[];
  patterns?: string[];
}

export interface RtkFilterRulesSpec {
  stripAnsi?: boolean;
  filterStderr?: boolean;
  replace?: RtkReplaceRule[];
  matchOutput?: RtkMatchOutputRule[];
  includePatterns?: string[];
  dropPatterns?: string[];
  collapsePatterns?: string[];
  deduplicate?: boolean;
  truncateLineAt?: number;
  maxLines?: number;
  headLines?: number;
  tailLines?: number;
  onEmpty?: string;
}

export interface RtkFilterPreserve {
  errorPatterns?: string[];
  summaryPatterns?: string[];
}

export interface SuggestedFilter {
  id: string;
  label: string;
  description: string;
  category: string;
  priority: number;
  match: RtkFilterMatchSpec;
  rules: RtkFilterRulesSpec;
  preserve: RtkFilterPreserve;
  drop_patterns?: string[];
  keep_patterns?: string[];
  learned_from_samples: number;
  drop_threshold: number;
}

export interface RtkLearnResult {
  command: string;
  sample_count: number;
  filter: SuggestedFilter;
}

export interface EngineBreakdown {
  engine: CompressionEngineId;
  original_tokens: number;
  compressed_tokens: number;
  savings_percent: number;
  techniques_used?: string[];
  rules_applied?: string[];
  duration_ms: number;
  rejected?: boolean;
  reject_reason?: string;
}

export interface RawOutputPointer {
  id: string;
  command?: string;
  bytes: number;
  sha256: string;
  redacted: boolean;
}

export interface PreservedBlockSummary {
  kind: string;
  preview: string;
}

export interface PreviewRequest {
  protocol?: CompressionProtocol;
  body?: unknown;
  text?: string;
  mode?: CompressionMode;
  combo_id?: string;
  pipeline?: PipelineStep[];
  request_header?: string;
  config?: CompressionConfig;
  provider_id?: string;
  model?: string;
  supports_vision?: boolean;
}

export interface PreviewResponse {
  original_text: string;
  compressed_text: string;
  compressed_body?: unknown;
  original_tokens: number;
  compressed_tokens: number;
  tokens_saved: number;
  savings_pct: number;
  mode: CompressionMode;
  source: string;
  combo_id?: string;
  duration_ms: number;
  header_value?: string;
  engine_breakdown: EngineBreakdown[];
  diff: PreviewDiff;
  preserved_blocks: PreservedBlockSummary[];
  preserved_block_count: number;
  output_styles_applied?: string[];
  output_style_bypass?: string;
  output_styles_preview?: string;
  risk_masked_count: number;
  risk_categories?: Record<string, number>;
  fidelity_rejected_count: number;
  fallback_applied: boolean;
  validation_warnings?: string[];
  validation_errors?: string[];
  error?: string;
}

export interface CompareRequest {
  protocol?: CompressionProtocol;
  body?: unknown;
  text?: string;
  engines?: CompressionEngineId[];
  combo_ids?: string[];
  config?: CompressionConfig;
  provider_id?: string;
  model?: string;
  supports_vision?: boolean;
}

export interface CompareRow {
  kind: "engine" | "combo";
  id: string;
  label: string;
  original_tokens: number;
  compressed_tokens: number;
  tokens_saved: number;
  savings_pct: number;
  duration_ms: number;
  lossy: boolean;
  fallback_applied: boolean;
  engine_breakdown?: EngineBreakdown[];
  error?: string;
}

export interface CompareResponse {
  original_tokens: number;
  rows: CompareRow[];
  error?: string;
}

export interface EngineAnalyticsRow {
  engine: CompressionEngineId;
  calls: number;
  tokens_saved: number;
  original_tokens: number;
  avg_savings_pct: number;
  avg_duration_ms: number;
  rejected_count: number;
}

export interface ProviderAnalyticsRow {
  provider: string;
  requests: number;
  compressed_count: number;
  tokens_saved: number;
  original_tokens: number;
  avg_savings_pct: number;
}

export interface HourlyAnalyticsPoint {
  hour_bucket_ms: number;
  hour_iso: string;
  requests: number;
  compressed_count: number;
  tokens_saved: number;
  original_tokens: number;
  avg_savings_pct: number;
}

export interface AnalyticsSnapshot {
  since: string;
  total_attempts: number;
  compressed_requests: number;
  skipped_requests: number;
  original_tokens: number;
  compressed_tokens: number;
  tokens_saved: number;
  avg_savings_pct: number;
  avg_duration_ms: number;
  validation_fallbacks: number;
  by_engine: EngineAnalyticsRow[];
  by_provider: ProviderAnalyticsRow[];
  hourly_series: HourlyAnalyticsPoint[];
}

export interface EventLogRow {
  id: number;
  timestamp_ms: number;
  provider: string;
  model: string;
  api_key_id?: string;
  mode: CompressionMode;
  source: string;
  combo_id?: string;
  original_tokens: number;
  compressed_tokens: number;
  tokens_saved: number;
  savings_pct: number;
  duration_ms: number;
  engine_breakdown?: EngineBreakdown[];
  output_styles_applied?: string[];
  fallback_applied: boolean;
  skip_reason?: string;
  raw_output_pointers?: RawOutputPointer[];
}

export interface CompressionLogsResponse {
  logs: EventLogRow[];
}
