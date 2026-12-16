import { describe, expect, it } from "vitest";
import { parseDashboardHash } from "../../../lib/routing";
import type { CompressionConfig, PipelineStep } from "../../../types/compression";
import {
  addPipelineStep,
  applyEngineIntensityChange,
  applyEngineToggle,
  buildOutputStylePreview,
  cloneCompressionConfig,
  coerceEngineIntensity,
  findActiveComboMissingEngine,
  formatCompressionBytes,
  formatExclusionsText,
  getComboCardStatus,
  hasCompressionSettingsUnsavedChanges,
  normalizeCompressionSubTab,
  normalizeKeyCompressionOverride,
  parseExclusionsText,
  removePipelineStep,
  reorderPipelineSteps,
  resolveEffectivePipelinePreview,
  updatePipelineStepIntensity,
  validateKeyCompressionOverride,
} from "../helpers";

function makeBaseConfig(): CompressionConfig {
  return {
    enabled: false,
    default_mode: "stacked",
    active_combo_id: "safe-lossless",
    auto_trigger_tokens: 0,
    auto_trigger_mode: "lite",
    cache_minutes: 5,
    preserve_system_prompt_mode: "always",
    engines: {
      "session-dedup": { enabled: true },
      "read-lifecycle": { enabled: true },
      lite: { enabled: true },
      rtk: { enabled: false, level: "standard" },
      headroom: { enabled: true },
      "tool-desc": { enabled: false },
      caveman: { enabled: false, level: "lite" },
      aggressive: { enabled: false },
    },
    stacked_pipeline: [
      { engine: "session-dedup" },
      { engine: "read-lifecycle" },
      { engine: "lite" },
      { engine: "headroom" },
    ],
    caveman: {
      enabled: false,
      compress_roles: ["user"],
      min_message_length: 50,
      intensity: "lite",
      language: "en",
      auto_detect_language: true,
      enabled_language_packs: ["en", "vi"],
    },
    rtk: {
      enabled: false,
      intensity: "standard",
      apply_to_tool_results: true,
      apply_to_code_blocks: false,
      apply_to_assistant_messages: false,
      max_lines_per_result: 120,
      max_chars_per_result: 12000,
      deduplicate_threshold: 3,
      custom_filters_enabled: true,
      raw_output_retention: "never",
      raw_output_max_bytes: 1048576,
      raw_output_max_files: 5000,
      raw_output_max_age_days: 14,
      enable_grouping: false,
      grouping_threshold: 3,
      enable_renderers: true,
    },
    lite: {
      compress_tool_results: true,
      max_tool_length: 2000,
      replace_non_vision_images: false,
    },
    headroom: {
      min_rows: 8,
    },
    session_dedup: {
      min_block_chars: 80,
      min_lines: 3,
    },
    read_lifecycle: {
      enabled: true,
    },
    tool_desc: {
      enabled: false,
    },
    aggressive: {
      summarizer_enabled: false,
      max_tokens_per_message: 2048,
      min_savings_threshold: 0.05,
      verbatim_turns: 2,
      light_turns: 4,
      moderate_turns: 7,
      full_summary_turns: 10,
    },
    output_styles: {
      enabled: false,
      auto_clarity: true,
      styles: [],
    },
    context_budget: {
      mode: "off",
      policy: "reserve-output",
      output_reserve: 4096,
      safety_margin: 1024,
      percentage: 0.75,
      absolute_budget: 0,
    },
    guardrails: {
      risk_gate: { enabled: true },
      fidelity_gate: {
        enabled: true,
        min_preserved_ratio: 0.95,
        min_json_key_ratio: 0.9,
      },
      live_zone: { enabled: false },
      circuit_breaker: {
        enabled: true,
        failure_threshold: 3,
        cooldown_sec: 30,
      },
    },
    exclusions: [],
    allow_request_header_override: true,
  };
}

describe("compression hash routing", () => {
  const modules = [
    {
      id: "opencode",
      defaultTab: "overview",
      tabs: [{ id: "overview" }],
    },
  ];

  it("parses #hub/compression?tab=rtk into hub compression route with tab query", () => {
    expect(parseDashboardHash("#hub/compression?tab=rtk", modules)).toEqual({
      section: "hub",
      tab: "compression",
      query: { tab: "rtk" },
    });
    expect(parseDashboardHash("#hub/compression", modules)).toEqual({
      section: "hub",
      tab: "compression",
      query: {},
    });
  });

  it("normalizes valid compression sub-tabs and defaults unknown or empty values to settings", () => {
    expect(normalizeCompressionSubTab("settings")).toBe("settings");
    expect(normalizeCompressionSubTab("combos")).toBe("combos");
    expect(normalizeCompressionSubTab("caveman")).toBe("caveman");
    expect(normalizeCompressionSubTab("RTK")).toBe("rtk");
    expect(normalizeCompressionSubTab(" studio ")).toBe("studio");
    expect(normalizeCompressionSubTab("")).toBe("settings");
    expect(normalizeCompressionSubTab(undefined)).toBe("settings");
    expect(normalizeCompressionSubTab("invalid-tab")).toBe("settings");
  });
});

describe("pipeline step editing helpers", () => {
  it("reorders steps immutably and ignores out-of-bounds indices", () => {
    const initial: PipelineStep[] = [
      { engine: "session-dedup" },
      { engine: "rtk", intensity: "standard" },
      { engine: "caveman", intensity: "full" },
    ];
    const moved = reorderPipelineSteps(initial, 2, 0);
    expect(moved).toEqual([
      { engine: "caveman", intensity: "full" },
      { engine: "session-dedup" },
      { engine: "rtk", intensity: "standard" },
    ]);
    // Original remains unmodified
    expect(initial[0]?.engine).toBe("session-dedup");
    expect(reorderPipelineSteps(initial, -1, 1)).toEqual(initial);
    expect(reorderPipelineSteps(initial, 0, 10)).toEqual(initial);
  });

  it("adds and removes steps while enforcing minLength >= 1 and coercing intensities", () => {
    expect(coerceEngineIntensity("rtk", "AGGRESSIVE")).toBe("aggressive");
    expect(coerceEngineIntensity("rtk", "bogus")).toBe("standard");
    expect(coerceEngineIntensity("caveman", "ultra")).toBe("ultra");
    expect(coerceEngineIntensity("caveman", "bogus")).toBe("lite");
    expect(coerceEngineIntensity("lite", "ultra")).toBe("");

    const single: PipelineStep[] = [{ engine: "lite" }];
    // Cannot drop below 1 step
    expect(removePipelineStep(single, 0)).toEqual([{ engine: "lite" }]);

    const withRtk = addPipelineStep(single, "rtk", "bogus");
    expect(withRtk).toEqual([{ engine: "lite" }, { engine: "rtk", intensity: "standard" }]);

    const withCaveman = addPipelineStep(withRtk, "caveman", "full");
    expect(withCaveman).toEqual([
      { engine: "lite" },
      { engine: "rtk", intensity: "standard" },
      { engine: "caveman", intensity: "full" },
    ]);

    const updatedIntensity = updatePipelineStepIntensity(withCaveman, 2, "ultra");
    expect(updatedIntensity[2]).toEqual({ engine: "caveman", intensity: "ultra" });

    const removed = removePipelineStep(updatedIntensity, 1);
    expect(removed).toEqual([{ engine: "lite" }, { engine: "caveman", intensity: "ultra" }]);
  });
});

describe("compression settings unsaved change detection", () => {
  it("returns false for identical cloned configs and detects every tracked field group", () => {
    const base = makeBaseConfig();
    const identical = cloneCompressionConfig(base);
    expect(hasCompressionSettingsUnsavedChanges(base, identical)).toBe(false);
    expect(hasCompressionSettingsUnsavedChanges(null, identical)).toBe(false);

    // Master enabled toggle
    const enabledDiff = cloneCompressionConfig(base);
    enabledDiff.enabled = true;
    expect(hasCompressionSettingsUnsavedChanges(base, enabledDiff)).toBe(true);

    // Engine toggle & intensity
    const engineDiff = cloneCompressionConfig(base);
    engineDiff.engines = { ...engineDiff.engines, rtk: { enabled: true, level: "aggressive" } };
    expect(hasCompressionSettingsUnsavedChanges(base, engineDiff)).toBe(true);

    // Output styles enabled / auto_clarity / selections
    const styleDiff = cloneCompressionConfig(base);
    styleDiff.output_styles = {
      enabled: true,
      auto_clarity: true,
      styles: [{ id: "terse-prose", level: "full" }],
    };
    expect(hasCompressionSettingsUnsavedChanges(base, styleDiff)).toBe(true);

    // Guardrails & cache protection
    const guardDiff = cloneCompressionConfig(base);
    guardDiff.guardrails.fidelity_gate.min_preserved_ratio = 0.9;
    expect(hasCompressionSettingsUnsavedChanges(base, guardDiff)).toBe(true);

    const cacheDiff = cloneCompressionConfig(base);
    cacheDiff.preserve_system_prompt_mode = "whenNoCache";
    expect(hasCompressionSettingsUnsavedChanges(base, cacheDiff)).toBe(true);

    // Adaptive context budget & auto-trigger
    const budgetDiff = cloneCompressionConfig(base);
    budgetDiff.context_budget.mode = "floor";
    expect(hasCompressionSettingsUnsavedChanges(base, budgetDiff)).toBe(true);

    const autoDiff = cloneCompressionConfig(base);
    autoDiff.auto_trigger_tokens = 16000;
    expect(hasCompressionSettingsUnsavedChanges(base, autoDiff)).toBe(true);

    // Exclusions (normalized comparison ignores blank/whitespace-only differences)
    const exclDiff = cloneCompressionConfig(base);
    exclDiff.exclusions = ["claude/claude-opus-*"];
    expect(hasCompressionSettingsUnsavedChanges(base, exclDiff)).toBe(true);
  });
});

describe("compression formatting, exclusions, output preview, and key override helpers", () => {
  it("parses and formats exclusions and bytes cleanly", () => {
    expect(parseExclusionsText("  Claude/* \n\nopenai/gpt-4o\nclaude/*\n")).toEqual([
      "claude/*",
      "openai/gpt-4o",
    ]);
    expect(formatExclusionsText(["claude/*", "openai/gpt-4o"])).toBe("claude/*\nopenai/gpt-4o");
    expect(formatCompressionBytes(0)).toBe("0 B");
    expect(formatCompressionBytes(512)).toBe("512 B");
    expect(formatCompressionBytes(1536)).toBe("1.5 KiB");
    expect(formatCompressionBytes(2 * 1024 * 1024)).toBe("2.0 MiB");
  });

  it("resolves effective pipeline preview from active combo or custom engine matrix", () => {
    const cfg = makeBaseConfig();
    const combos = [
      {
        id: "safe-lossless",
        name: "Safe Lossless",
        description: "",
        pipeline: [{ engine: "session-dedup" as const }, { engine: "lite" as const }],
        language_packs: ["en", "vi"],
        output_styles: { enabled: false, auto_clarity: true },
        is_default: true,
        is_builtin: true,
        created_at: "",
        updated_at: "",
      },
    ];
    expect(resolveEffectivePipelinePreview(cfg, combos)).toEqual([
      { engine: "session-dedup" },
      { engine: "lite" },
    ]);

    const customCfg = cloneCompressionConfig(cfg);
    customCfg.active_combo_id = "";
    customCfg.engines = {
      ...customCfg.engines,
      rtk: { enabled: true, level: "aggressive" },
    };
    expect(resolveEffectivePipelinePreview(customCfg, combos)).toEqual([
      { engine: "session-dedup" },
      { engine: "read-lifecycle" },
      { engine: "lite" },
      { engine: "rtk", intensity: "aggressive" },
      { engine: "headroom" },
    ]);

    // When active_combo_id is "" and all matrix engines are disabled, fall back to stacked_pipeline (not stale fallbackPipeline)
    const allOffStacked = cloneCompressionConfig(cfg);
    allOffStacked.active_combo_id = "";
    allOffStacked.engines = {
      "session-dedup": { enabled: false },
      "read-lifecycle": { enabled: false },
      lite: { enabled: false },
      rtk: { enabled: false },
      headroom: { enabled: false },
      "tool-desc": { enabled: false },
      caveman: { enabled: false },
      aggressive: { enabled: false },
    };
    allOffStacked.stacked_pipeline = [{ engine: "lite" }];
    expect(
      resolveEffectivePipelinePreview(allOffStacked, combos, [{ engine: "aggressive" }]),
    ).toEqual([{ engine: "lite" }]);

    // When default_mode is not stacked and matrix is empty, return [] instead of stale fallbackPipeline
    const allOffNoStack = cloneCompressionConfig(allOffStacked);
    allOffNoStack.default_mode = "off";
    expect(
      resolveEffectivePipelinePreview(allOffNoStack, combos, [{ engine: "aggressive" }]),
    ).toEqual([]);
  });

  it("distinguishes active default from SQLite delete-protection when activeComboId is cleared", () => {
    expect(
      getComboCardStatus(
        { id: "safe-lossless", is_builtin: false, is_default: true },
        "",
      ),
    ).toEqual({ isActiveDefault: false, isProtected: true });

    expect(
      getComboCardStatus(
        { id: "safe-lossless", is_builtin: true, is_default: true },
        "safe-lossless",
      ),
    ).toEqual({ isActiveDefault: true, isProtected: true });

    expect(
      getComboCardStatus(
        { id: "my-custom", is_builtin: false, is_default: false },
        "safe-lossless",
      ),
    ).toEqual({ isActiveDefault: false, isProtected: false });
  });

  it("builds deterministic output style previews in EN and VI and validates key overrides", () => {
    const enPreview = buildOutputStylePreview([{ id: "terse-prose", level: "lite" }], "en");
    expect(enPreview).toContain("[Unified2API Output Styles]");
    expect(enPreview).toContain("Respond concise.");
    const viPreview = buildOutputStylePreview([{ id: "terse-prose", level: "lite" }], "vi");
    expect(viPreview).toContain("Trả lời súc tích.");

    expect(normalizeKeyCompressionOverride(undefined)).toEqual({ mode: "inherit", combo_id: "" });
    expect(validateKeyCompressionOverride({ mode: "inherit" })).toBeNull();
    expect(validateKeyCompressionOverride({ mode: "combo", combo_id: "" })).toBe(
      "hub.keys.compressionComboRequired",
    );
    expect(validateKeyCompressionOverride({ mode: "combo", combo_id: "coding-agent" })).toBeNull();
  });

  it("clears active_combo_id when enabling or tuning Caveman/RTK and detects active combos missing an engine", () => {
    const base = makeBaseConfig();
    const combos = [
      {
        id: "safe-lossless",
        name: "Safe Lossless",
        description: "",
        pipeline: [{ engine: "session-dedup" as const }, { engine: "lite" as const }],
        language_packs: ["en", "vi"],
        output_styles: { enabled: false, auto_clarity: true },
        is_default: true,
        is_builtin: true,
        created_at: "",
        updated_at: "",
      },
      {
        id: "coding-agent",
        name: "Coding Agent",
        description: "",
        pipeline: [{ engine: "rtk" as const, intensity: "standard" }, { engine: "caveman" as const, intensity: "full" }],
        language_packs: ["en", "vi"],
        output_styles: { enabled: false, auto_clarity: true },
        is_default: false,
        is_builtin: true,
        created_at: "",
        updated_at: "",
      },
    ];

    expect(findActiveComboMissingEngine(base, combos, "caveman")?.id).toBe("safe-lossless");
    expect(findActiveComboMissingEngine(base, combos, "rtk")?.id).toBe("safe-lossless");
    expect(findActiveComboMissingEngine(base, combos, "lite")).toBeNull();

    // Enabling Caveman clears active_combo_id so custom engine matrix executes Caveman
    const cavemanEnabled = applyEngineToggle(base, "caveman", true, "full");
    expect(cavemanEnabled.active_combo_id).toBe("");
    expect(cavemanEnabled.caveman.enabled).toBe(true);
    expect(cavemanEnabled.engines?.caveman).toEqual({ enabled: true, level: "full" });
    expect(findActiveComboMissingEngine(cavemanEnabled, combos, "caveman")).toBeNull();
    expect(resolveEffectivePipelinePreview(cavemanEnabled, combos)).toContainEqual({
      engine: "caveman",
      intensity: "full",
    });

    // Changing Caveman intensity while combo is active clears active_combo_id and syncs both fields
    const cavemanUltra = applyEngineIntensityChange(base, "caveman", "ultra");
    expect(cavemanUltra.active_combo_id).toBe("");
    expect(cavemanUltra.caveman.intensity).toBe("ultra");
    expect(cavemanUltra.engines?.caveman).toEqual({ enabled: false, level: "ultra" });

    // Enabling RTK clears active_combo_id so custom engine matrix executes RTK
    const rtkEnabled = applyEngineToggle(base, "rtk", true, base.rtk.intensity);
    expect(rtkEnabled.active_combo_id).toBe("");
    expect(rtkEnabled.rtk.enabled).toBe(true);
    expect(rtkEnabled.engines?.rtk).toEqual({ enabled: true, level: "standard" });
    expect(findActiveComboMissingEngine(rtkEnabled, combos, "rtk")).toBeNull();
    expect(resolveEffectivePipelinePreview(rtkEnabled, combos)).toContainEqual({
      engine: "rtk",
      intensity: "standard",
    });

    // Changing RTK intensity while combo is active clears active_combo_id and syncs both fields
    const rtkAggressive = applyEngineIntensityChange(base, "rtk", "aggressive");
    expect(rtkAggressive.active_combo_id).toBe("");
    expect(rtkAggressive.rtk.intensity).toBe("aggressive");
    expect(rtkAggressive.engines?.rtk).toEqual({ enabled: false, level: "aggressive" });

    // Combo that includes both engines does not trigger missing-engine notice
    const codingCfg = { ...cloneCompressionConfig(base), active_combo_id: "coding-agent" };
    expect(findActiveComboMissingEngine(codingCfg, combos, "caveman")).toBeNull();
    expect(findActiveComboMissingEngine(codingCfg, combos, "rtk")).toBeNull();
  });
});
