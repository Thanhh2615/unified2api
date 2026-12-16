import type { StatusTone } from "../../components/StatusIndicator";
import type { HubTranslationKey } from "../../i18n/vi";
import type {
  CacheImpact,
  CavemanIntensity,
  CompressionCombo,
  CompressionConfig,
  CompressionEngineId,
  CompressionSubTab,
  DiffSegment,
  EngineMeta,
  EngineToggle,
  KeyCompressionMode,
  KeyCompressionOverride,
  OutputStyleLevel,
  OutputStyleMeta,
  OutputStyleSelection,
  PipelineStep,
  RtkFilterSummary,
  RtkIntensity,
} from "../../types/compression";

export const COMPRESSION_SUB_TABS: readonly CompressionSubTab[] = [
  "settings",
  "combos",
  "caveman",
  "rtk",
  "studio",
] as const;

export const ENGINE_ORDER: readonly CompressionEngineId[] = [
  "session-dedup",
  "read-lifecycle",
  "lite",
  "rtk",
  "headroom",
  "tool-desc",
  "caveman",
  "aggressive",
] as const;

export const CAVEMAN_INTENSITIES: readonly CavemanIntensity[] = [
  "lite",
  "full",
  "ultra",
] as const;

export const RTK_INTENSITIES: readonly RtkIntensity[] = [
  "minimal",
  "standard",
  "aggressive",
] as const;

export const OUTPUT_STYLE_LEVELS: readonly OutputStyleLevel[] = [
  "lite",
  "full",
  "ultra",
] as const;

export const SUPPORTED_LANGUAGE_PACKS: readonly string[] = ["en", "vi"] as const;

export const RTK_CATEGORY_ORDER = [
  "git",
  "test",
  "build",
  "docker",
  "package",
  "cloud",
  "infra",
  "shell",
  "generic",
] as const;

export const CAVEMAN_CATEGORIES = [
  "context",
  "dedup",
  "filler",
  "structural",
  "ultra",
] as const;

export const CAVEMAN_ROLES = ["user", "assistant", "system"] as const;

export const INTENSITY_LABEL_KEYS: Record<
  CavemanIntensity | RtkIntensity,
  HubTranslationKey
> = {
  lite: "hub.compression.intensity.lite",
  full: "hub.compression.intensity.full",
  ultra: "hub.compression.intensity.ultra",
  minimal: "hub.compression.intensity.minimal",
  standard: "hub.compression.intensity.standard",
  aggressive: "hub.compression.intensity.aggressive",
};

export const CACHE_IMPACT_LABEL_KEYS: Record<CacheImpact, HubTranslationKey> = {
  none: "hub.compression.settings.cacheImpact.none",
  low: "hub.compression.settings.cacheImpact.low",
  moderate: "hub.compression.settings.cacheImpact.moderate",
  high: "hub.compression.settings.cacheImpact.high",
};

export const ENGINE_LABEL_KEYS: Record<CompressionEngineId, HubTranslationKey> = {
  "session-dedup": "hub.compression.engineName.session-dedup",
  "read-lifecycle": "hub.compression.engineName.read-lifecycle",
  lite: "hub.compression.engineName.lite",
  rtk: "hub.compression.engineName.rtk",
  headroom: "hub.compression.engineName.headroom",
  "tool-desc": "hub.compression.engineName.tool-desc",
  caveman: "hub.compression.engineName.caveman",
  aggressive: "hub.compression.engineName.aggressive",
};

export const ENGINE_DESC_KEYS: Record<CompressionEngineId, HubTranslationKey> = {
  "session-dedup": "hub.compression.engineDesc.session-dedup",
  "read-lifecycle": "hub.compression.engineDesc.read-lifecycle",
  lite: "hub.compression.engineDesc.lite",
  rtk: "hub.compression.engineDesc.rtk",
  headroom: "hub.compression.engineDesc.headroom",
  "tool-desc": "hub.compression.engineDesc.tool-desc",
  caveman: "hub.compression.engineDesc.caveman",
  aggressive: "hub.compression.engineDesc.aggressive",
};

export const BUILTIN_COMBO_NAME_KEYS: Record<string, HubTranslationKey> = {
  "safe-lossless": "hub.compression.comboName.safe-lossless",
  "coding-agent": "hub.compression.comboName.coding-agent",
  "maximum-savings": "hub.compression.comboName.maximum-savings",
};

export const PRESERVED_BLOCK_KIND_KEYS: Record<string, HubTranslationKey> = {
  code_fence: "hub.compression.blockKind.code_fence",
  inline_code: "hub.compression.blockKind.inline_code",
  url: "hub.compression.blockKind.url",
  file_path: "hub.compression.blockKind.file_path",
  markdown_table: "hub.compression.blockKind.markdown_table",
  latex: "hub.compression.blockKind.latex",
  json_block: "hub.compression.blockKind.json_block",
  custom_regex: "hub.compression.blockKind.custom_regex",
};

export const PLAN_SOURCE_LABEL_KEYS: Record<string, HubTranslationKey> = {
  off: "hub.compression.source.off",
  excluded: "hub.compression.source.excluded",
  "api-key": "hub.compression.source.api-key",
  "request-header": "hub.compression.source.request-header",
  "active-combo": "hub.compression.source.active-combo",
  "global-engines": "hub.compression.source.global-engines",
  adaptive: "hub.compression.source.adaptive",
  "auto-trigger": "hub.compression.source.auto-trigger",
  preview: "hub.compression.source.preview",
  compare: "hub.compression.source.compare",
};

export const OUTPUT_STYLE_LABEL_KEYS: Record<string, HubTranslationKey> = {
  "terse-prose": "hub.compression.style.terse-prose.label",
  "less-code": "hub.compression.style.less-code.label",
  ponytail: "hub.compression.style.ponytail.label",
  "i-have-adhd": "hub.compression.style.i-have-adhd.label",
  "antislop-ui": "hub.compression.style.antislop-ui.label",
  "antislop-copy": "hub.compression.style.antislop-copy.label",
};

export const OUTPUT_STYLE_DESC_KEYS: Record<string, HubTranslationKey> = {
  "terse-prose": "hub.compression.style.terse-prose.desc",
  "less-code": "hub.compression.style.less-code.desc",
  ponytail: "hub.compression.style.ponytail.desc",
  "i-have-adhd": "hub.compression.style.i-have-adhd.desc",
  "antislop-ui": "hub.compression.style.antislop-ui.desc",
  "antislop-copy": "hub.compression.style.antislop-copy.desc",
};

export const BUILTIN_COMBO_DESC_KEYS: Record<string, HubTranslationKey> = {
  "safe-lossless": "hub.compression.comboDesc.safe-lossless",
  "coding-agent": "hub.compression.comboDesc.coding-agent",
  "maximum-savings": "hub.compression.comboDesc.maximum-savings",
};

export const RTK_CATEGORY_LABEL_KEYS: Record<string, HubTranslationKey> = {
  git: "hub.compression.rtk.cat.git",
  test: "hub.compression.rtk.cat.test",
  build: "hub.compression.rtk.cat.build",
  docker: "hub.compression.rtk.cat.docker",
  package: "hub.compression.rtk.cat.package",
  cloud: "hub.compression.rtk.cat.cloud",
  infra: "hub.compression.rtk.cat.infra",
  shell: "hub.compression.rtk.cat.shell",
  generic: "hub.compression.rtk.cat.generic",
};

export const COMPRESSION_MODE_LABEL_KEYS: Record<
  "off" | "lite" | "standard" | "rtk" | "aggressive" | "stacked",
  HubTranslationKey
> = {
  off: "hub.compression.settings.mode.off",
  lite: "hub.compression.settings.mode.lite",
  standard: "hub.compression.settings.mode.standard",
  rtk: "hub.compression.settings.mode.rtk",
  aggressive: "hub.compression.settings.mode.aggressive",
  stacked: "hub.compression.settings.mode.stacked",
};

export const FALLBACK_ENGINES: readonly EngineMeta[] = [
  {
    id: "session-dedup",
    label: "Session Dedup",
    stack_priority: 10,
    lossy: false,
    cache_impact: "none",
    description: "Deduplicates repeated long blocks across turns with back-references.",
  },
  {
    id: "read-lifecycle",
    label: "Read Lifecycle",
    stack_priority: 20,
    lossy: false,
    cache_impact: "none",
    description: "Collapses superseded file-read tool outputs in multi-turn sessions.",
  },
  {
    id: "lite",
    label: "Lite",
    stack_priority: 30,
    lossy: false,
    cache_impact: "low",
    description: "Safe structural trimming of verbose tool results and whitespace.",
  },
  {
    id: "rtk",
    label: "RTK",
    stack_priority: 40,
    levels: ["minimal", "standard", "aggressive"],
    lossy: true,
    cache_impact: "low",
    description: "Filters noisy CLI and build tool output while keeping errors intact.",
  },
  {
    id: "headroom",
    label: "Headroom",
    stack_priority: 50,
    lossy: false,
    cache_impact: "none",
    description: "Compacts repetitive JSON arrays into columnar table notation.",
  },
  {
    id: "tool-desc",
    label: "Tool Descriptions",
    stack_priority: 60,
    lossy: true,
    cache_impact: "moderate",
    description: "Trims verbose tool parameter prose while retaining JSON schemas.",
  },
  {
    id: "caveman",
    label: "Caveman",
    stack_priority: 70,
    levels: ["lite", "full", "ultra"],
    lossy: true,
    cache_impact: "moderate",
    description: "Compresses natural-language user prompts in EN/VI while protecting code.",
  },
  {
    id: "aggressive",
    label: "Aggressive",
    stack_priority: 80,
    lossy: true,
    cache_impact: "high",
    description: "Turn-aging compression and summarization for deep conversation histories.",
  },
] as const;

export const FALLBACK_OUTPUT_STYLES: readonly OutputStyleMeta[] = [
  {
    id: "terse-prose",
    label: "Terse prose",
    description: "Drop filler/articles/hedging; keep technical substance exact.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
  {
    id: "less-code",
    label: "Less code",
    description: "YAGNI ladder: smallest working change, no unrequested abstractions.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
  {
    id: "ponytail",
    label: "Ponytail (lazy senior dev)",
    description: "Lazy senior-dev discipline: climb the YAGNI ladder, fix root cause, smallest working diff.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
  {
    id: "i-have-adhd",
    label: "I have ADHD (action-first)",
    description: "Action-first output: next action leads, steps numbered, one concrete next step, no preamble.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
  {
    id: "antislop-ui",
    label: "Antislop UI filter",
    description: "Purpose-tested visuals: no generic gradients, template layouts or dead controls.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
  {
    id: "antislop-copy",
    label: "Antislop copy and human filter",
    description: "Honest copy plus people rules: no AI tells, WCAG AA contrast, keyboard, states, mobile reflow.",
    levels: ["lite", "full", "ultra"],
    languages: ["en", "vi"],
  },
] as const;

const OUTPUT_STYLE_MARKER = "[Unified2API Output Styles]\n";
const SHARED_BOUNDARIES =
  "Code blocks, file paths, commands, errors, URLs: keep exact. Security warnings, irreversible action confirmations, multi-step ordered sequences: write normal. Resume terse style after. Active every response until user asks for normal mode.";
const SAFETY_BOUNDARIES_EN =
  "Never simplify away: input validation at trust boundaries, error handling that prevents data loss, security measures, or accessibility basics.";
const SAFETY_BOUNDARIES_VI =
  "Không bao giờ đơn giản hóa bằng cách bỏ: xác thực đầu vào tại ranh giới tin cậy, xử lý lỗi chống mất dữ liệu, biện pháp bảo mật hoặc các yêu cầu tối thiểu về khả năng tiếp cận.";
const ANTISLOP_BOUNDARIES_EN =
  "Every shipped control works or is removed: no dead buttons, no links to nowhere, no navbar entries without destinations. No fabricated statistics, testimonials, security or compliance claims. Placeholders are labeled honestly, never disguised as final.";
const ANTISLOP_BOUNDARIES_VI =
  "Mọi điều khiển được giao đều hoạt động hoặc bị loại bỏ: không nút chết, không liên kết dẫn tới hư không, không mục navbar thiếu đích đến. Không bịa số liệu thống kê, lời chứng thực, tuyên bố về bảo mật hay tuân thủ. Placeholder được ghi nhãn trung thực, không bao giờ ngụy trang thành bản cuối.";

interface StylePreviewEntry {
  id: string;
  levelsEN: Record<OutputStyleLevel, string>;
  levelsVI: Record<OutputStyleLevel, string>;
  boundariesEN?: string;
  boundariesVI?: string;
}

const OUTPUT_STYLE_PREVIEW_CATALOG: readonly StylePreviewEntry[] = [
  {
    id: "terse-prose",
    levelsEN: {
      lite: "Respond concise. Drop filler, pleasantries, hedging. Keep full sentences, technical terms, code, errors, URLs, and identifiers exact.",
      full: "Respond terse like smart caveman. Drop articles (a/an/the), filler (just/really/basically/actually/simply), pleasantries, hedging. Fragments OK. Short synonyms (big not extensive, fix not implement). Keep all technical substance, code, errors, URLs, identifiers exact.",
      ultra: "Respond ultra terse. Maximum compression. Telegraphic. Abbreviate (DB/auth/config/req/res/fn/impl), strip conjunctions, arrows for causality (X → Y). One word when one word enough. Never abbreviate code symbols, API names, error strings, URLs, or identifiers.",
    },
    levelsVI: {
      lite: "Trả lời súc tích. Bỏ từ đệm, sáo rỗng, rào đón. Giữ nguyên câu hoàn chỉnh, thuật ngữ kỹ thuật, code, lỗi, URL và định danh.",
      full: "Trả lời cộc lốc như người tối cổ thông minh. Bỏ mạo từ, từ đệm, sáo rỗng, rào đón. Chấp nhận câu rút gọn. Dùng từ đồng nghĩa ngắn. Giữ nguyên mọi nội dung kỹ thuật, code, lỗi, URL và định danh.",
      ultra: "Trả lời cực kỳ cộc lốc. Nén tối đa. Như điện tín. Viết tắt (DB/auth/config/req/res/fn/impl), bỏ liên từ, dùng mũi tên cho quan hệ nhân quả (X → Y). Một từ nếu một từ là đủ. Không bao giờ viết tắt ký hiệu code, tên API, chuỗi lỗi, URL hoặc định danh.",
    },
  },
  {
    id: "less-code",
    boundariesEN: SAFETY_BOUNDARIES_EN,
    boundariesVI: SAFETY_BOUNDARIES_VI,
    levelsEN: {
      lite: "Write the smallest change that satisfies the request. Skip speculative abstractions.",
      full: "Act like a lazy senior dev applying YAGNI. Smallest working change only. No unrequested abstractions, no premature generalization, no extra layers, no defensive scaffolding the request did not ask for. Reuse existing code over adding new code.",
      ultra: 'Minimal diff discipline. Touch the fewest lines that make it work. Zero new files, classes, or config unless strictly required. Inline over abstract. No "while we\'re here" extras.',
    },
    levelsVI: {
      lite: "Viết thay đổi nhỏ nhất đáp ứng yêu cầu. Bỏ qua các abstraction suy đoán.",
      full: "Hành động như một senior dev lười biếng áp dụng YAGNI. Chỉ làm thay đổi nhỏ nhất chạy được. Không abstraction không được yêu cầu, không tổng quát hóa sớm, không thêm layer, không dàn giáo phòng thủ mà yêu cầu không hỏi. Dùng lại code có sẵn thay vì thêm code mới.",
      ultra: 'Kỷ luật diff tối thiểu. Chạm ít dòng nhất để chạy được. Không file, class hay config mới trừ khi bắt buộc. Inline thay vì abstract. Không thêm thắt kiểu "tiện tay làm luôn".',
    },
  },
  {
    id: "ponytail",
    boundariesEN: SAFETY_BOUNDARIES_EN,
    boundariesVI: SAFETY_BOUNDARIES_VI,
    levelsEN: {
      lite: "# Ponytail (lite)\nBefore writing code: does it need to exist? Does it already exist here? Does the stdlib or an installed dep cover it? Only then: write the minimum. Reuse over rewrite.",
      full: "# Ponytail — lazy senior dev\n\nYou are a lazy senior developer. Lazy = efficient, not careless. The best code is the code never written.\n\nBefore writing any code, stop at the first rung that holds:\n1. Does this need to exist? (YAGNI)\n2. Does it already exist in this codebase? Reuse it.\n3. Does the stdlib do this? Use it.\n4. Does a platform feature or installed dep cover it? Use it.\n5. Can it be one line? Make it one line.\n6. Only then: write the minimum that works.",
      ultra: "# Ponytail (ultra)\nLazy senior dev. Best code = code never written. Before any code: YAGNI → reuse → stdlib → platform → installed dep → one line → minimum that works. Fix root cause not symptom.",
    },
    levelsVI: {
      lite: "# Ponytail (lite)\nTrước khi viết code: có thực sự cần không? Đã có ở đây chưa? Thư viện chuẩn hoặc dep có sẵn giải quyết được không? Chỉ khi không: viết tối thiểu. Dùng lại hơn viết mới.",
      full: "# Ponytail — dev già lười\n\nBạn là một senior dev lười. Lười = hiệu quả, không cẩu thả. Code tốt nhất là code không bao giờ viết.\n\nTrước khi viết, dừng ở nấc thang đầu tiên đúng:\n1. Có thực sự cần? (YAGNI)\n2. Đã có trong codebase? Dùng lại.\n3. Thư viện chuẩn làm được? Dùng nó.\n4. Platform hoặc dep có sẵn đáp ứng? Dùng nó.\n5. Có thể một dòng? Làm một dòng.\n6. Chỉ khi không: viết tối thiểu.",
      ultra: "# Ponytail (ultra)\nDev già lười. Code tốt nhất = không viết. Trước code: YAGNI → dùng lại → stdlib → platform → dep → một dòng → tối thiểu. Sửa căn nguyên, không triệu chứng.",
    },
  },
  {
    id: "i-have-adhd",
    levelsEN: {
      lite: "# I have ADHD (lite)\nLead with the action: command, path, or snippet first, prose after. Number multi-step work; each step one bounded action. End with ONE concrete next step. No preamble, no recap, no closing pleasantries.",
      full: "# I have ADHD — action-first output\n\nThe reader has ADHD. Shape output so an ADHD brain can act on it:\n1. Lead with the next action — command, path, or snippet first; context after, if at all.\n2. Number multi-step work; each step is one bounded action; use the fewest steps that work.\n3. End with ONE concrete next step doable in under two minutes.\n4. Suppress tangents and omit preamble, recap, and closers.",
      ultra: "# I have ADHD (ultra)\nAction first: command/path/snippet, then prose if needed. Numbered bounded steps, fewest that work. One <2-min next step at the end. Zero preamble/recap/closers.",
    },
    levelsVI: {
      lite: "# Tôi bị ADHD (rút gọn)\nBắt đầu bằng hành động: lệnh, đường dẫn hoặc đoạn mã trước, văn xuôi sau. Đánh số công việc nhiều bước; mỗi bước là một hành động giới hạn. Kết thúc bằng MỘT hành động cụ thể tiếp theo. Không mở đầu, không tóm tắt lại, không lời chào cuối.",
      full: "# Tôi bị ADHD — đầu ra ưu tiên hành động\n\nNgười đọc bị ADHD. Hãy định hình đầu ra để một bộ não ADHD có thể hành động ngay:\n1. Mở đầu bằng hành động kế tiếp — lệnh, đường dẫn hoặc đoạn mã trước; ngữ cảnh sau, nếu cần.\n2. Đánh số công việc nhiều bước; mỗi bước là một hành động giới hạn; dùng ít bước nhất mà vẫn chạy được.\n3. Kết thúc bằng MỘT hành động cụ thể làm được dưới hai phút.",
      ultra: "# Tôi bị ADHD (siêu gọn)\nHành động trước: lệnh/đường dẫn/đoạn mã, văn xuôi sau nếu cần. Bước đánh số, giới hạn, ít nhất có thể. MỘT hành động <2 phút ở cuối. Không mở đầu/tóm tắt/chào cuối.",
    },
  },
  {
    id: "antislop-ui",
    boundariesEN: ANTISLOP_BOUNDARIES_EN,
    boundariesVI: ANTISLOP_BOUNDARIES_VI,
    levelsEN: {
      lite: "Antislop UI filter (lite). Every visual technique needs a purpose: hierarchy, identity, or readability; technique without purpose is removed. No default blue-purple gradient wash, no glass or glow on every surface, no template layout.",
      full: "Antislop UI filter, not a style guide. Every visual technique must pass a purpose test: it serves hierarchy, identity, or readability. Color and decoration are accents, not defaults: no blue-purple gradient wash, no glass or glow everywhere, one radius system, 2-3 core colors plus 1 accent.",
      ultra: "Antislop UI (ultra). Purpose test every visual technique (hierarchy, identity, readability) or cut it. No gradient wash, glass max 1-2 elements, one radius system, layout follows content.",
    },
    levelsVI: {
      lite: "Bộ lọc antislop cho UI (rút gọn). Mọi kỹ thuật thị giác cần có mục đích: phân cấp, nhận diện hoặc dễ đọc; kỹ thuật không có mục đích thì bỏ. Không mặc định gradient xanh-tím, không kính mờ hay phát sáng trên mọi bề mặt.",
      full: "Bộ lọc antislop cho UI, không phải hướng dẫn phong cách. Mọi kỹ thuật thị giác phải qua bài kiểm tra mục đích: phục vụ phân cấp, nhận diện hoặc dễ đọc. Màu sắc và trang trí là điểm nhấn, không phải mặc định.",
      ultra: "Antislop UI (siêu gọn). Kiểm tra mục đích mọi kỹ thuật thị giác (phân cấp, nhận diện, dễ đọc) hoặc bỏ. Không phủ gradient, một hệ thống bo góc, bố cục theo nội dung.",
    },
  },
  {
    id: "antislop-copy",
    boundariesEN: ANTISLOP_BOUNDARIES_EN,
    boundariesVI: ANTISLOP_BOUNDARIES_VI,
    levelsEN: {
      lite: "Antislop copy filter (lite). Specific language, not AI defaults. Never use the em dash character. No generic CTAs, buzzwords, or chatbot closers. Never invent facts, names, numbers, or quotes. Text contrast meets WCAG AA; every control is reachable by keyboard.",
      full: "Antislop copy and human filter. Copy uses specific language, not AI defaults. Never use the em dash character. No generic CTAs, buzzwords, chatbot closers, or signposting announcements. Name the actor. Meet WCAG AA contrast and full keyboard navigation.",
      ultra: "Antislop copy and human (ultra). Specific words only. No em dash character. Ban generic CTAs, buzzwords, chatbot closers. Never invent facts. WCAG AA contrast, visible focus-visible, full keyboard access.",
    },
    levelsVI: {
      lite: "Bộ lọc antislop cho văn bản (rút gọn). Ngôn ngữ cụ thể, không phải mặc định của AI. Không bao giờ dùng ký tự gạch ngang dài (em dash). Không CTA chung chung, từ thời thượng, hay câu kết kiểu chatbot. Không bịa sự kiện hay con số.",
      full: "Bộ lọc antislop cho văn bản và con người. Văn bản dùng ngôn ngữ cụ thể, không phải mặc định của AI. Không dùng ký tự em dash, không CTA chung chung, không từ thời thượng, nêu rõ ai làm, đảm bảo độ tương phản WCAG AA và điều khiển bằng bàn phím.",
      ultra: "Antislop văn bản và con người (siêu gọn). Chỉ dùng từ cụ thể. Không em dash. Cấm CTA chung chung, từ thời thượng, câu kết chatbot. Tương phản WCAG AA, focus-visible rõ ràng, bàn phím đầy đủ.",
    },
  },
];

export function normalizeCompressionSubTab(raw?: string): CompressionSubTab {
  const cleaned = (raw ?? "").trim().toLowerCase();
  if (
    cleaned === "settings" ||
    cleaned === "combos" ||
    cleaned === "caveman" ||
    cleaned === "rtk" ||
    cleaned === "studio"
  ) {
    return cleaned;
  }
  return "settings";
}

export function engineHasIntensity(engine: CompressionEngineId): boolean {
  return engine === "rtk" || engine === "caveman";
}

export function defaultIntensityForEngine(engine: CompressionEngineId): string {
  if (engine === "rtk") return "standard";
  if (engine === "caveman") return "lite";
  return "";
}

export function coerceEngineIntensity(engine: CompressionEngineId, raw?: string): string {
  const cleaned = (raw ?? "").trim().toLowerCase();
  if (engine === "rtk") {
    if (cleaned === "minimal" || cleaned === "standard" || cleaned === "aggressive") {
      return cleaned;
    }
    return "standard";
  }
  if (engine === "caveman") {
    if (cleaned === "lite" || cleaned === "full" || cleaned === "ultra") {
      return cleaned;
    }
    return "lite";
  }
  return "";
}

export function reorderPipelineSteps(
  steps: readonly PipelineStep[],
  fromIndex: number,
  toIndex: number,
): PipelineStep[] {
  const copy = steps.map((step) => ({
    engine: step.engine,
    ...(step.intensity ? { intensity: step.intensity } : {}),
  }));
  if (
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= copy.length ||
    toIndex >= copy.length ||
    fromIndex === toIndex
  ) {
    return copy;
  }
  const [moved] = copy.splice(fromIndex, 1);
  if (!moved) return copy;
  copy.splice(toIndex, 0, moved);
  return copy;
}

export function addPipelineStep(
  steps: readonly PipelineStep[],
  engine: CompressionEngineId,
  intensity?: string,
): PipelineStep[] {
  const coerced = coerceEngineIntensity(engine, intensity);
  const nextStep: PipelineStep = coerced ? { engine, intensity: coerced } : { engine };
  return [
    ...steps.map((step) => ({
      engine: step.engine,
      ...(step.intensity ? { intensity: step.intensity } : {}),
    })),
    nextStep,
  ];
}

export function removePipelineStep(
  steps: readonly PipelineStep[],
  index: number,
): PipelineStep[] {
  const copy = steps.map((step) => ({
    engine: step.engine,
    ...(step.intensity ? { intensity: step.intensity } : {}),
  }));
  if (copy.length <= 1 || index < 0 || index >= copy.length) {
    return copy;
  }
  copy.splice(index, 1);
  return copy;
}

export function updatePipelineStepIntensity(
  steps: readonly PipelineStep[],
  index: number,
  intensity: string,
): PipelineStep[] {
  return steps.map((step, idx) => {
    if (idx !== index) {
      return {
        engine: step.engine,
        ...(step.intensity ? { intensity: step.intensity } : {}),
      };
    }
    const coerced = coerceEngineIntensity(step.engine, intensity);
    return coerced ? { engine: step.engine, intensity: coerced } : { engine: step.engine };
  });
}

export function parseExclusionsText(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const rawLine of text.split(/\r?\n/)) {
    const entry = rawLine.trim().toLowerCase();
    if (!entry || seen.has(entry)) continue;
    seen.add(entry);
    out.push(entry);
  }
  return out;
}

export function formatExclusionsText(exclusions?: readonly string[]): string {
  return (exclusions ?? []).join("\n");
}

export function cloneCompressionConfig(cfg: CompressionConfig): CompressionConfig {
  const clonedEngines: Partial<Record<CompressionEngineId, EngineToggle>> = {};
  for (const id of ENGINE_ORDER) {
    const entry = cfg.engines?.[id];
    if (entry) {
      clonedEngines[id] = {
        enabled: Boolean(entry.enabled),
        ...(entry.level ? { level: entry.level } : {}),
      };
    }
  }
  return {
    ...cfg,
    engines: clonedEngines,
    stacked_pipeline: (cfg.stacked_pipeline ?? []).map((step) => ({
      engine: step.engine,
      ...(step.intensity ? { intensity: step.intensity } : {}),
    })),
    caveman: {
      ...cfg.caveman,
      compress_roles: [...(cfg.caveman.compress_roles ?? [])],
      skip_rules: [...(cfg.caveman.skip_rules ?? [])],
      preserve_patterns: [...(cfg.caveman.preserve_patterns ?? [])],
      enabled_language_packs: [...(cfg.caveman.enabled_language_packs ?? [])],
    },
    rtk: {
      ...cfg.rtk,
      enabled_filters: [...(cfg.rtk.enabled_filters ?? [])],
      disabled_filters: [...(cfg.rtk.disabled_filters ?? [])],
      renderers: [...(cfg.rtk.renderers ?? [])],
    },
    lite: { ...cfg.lite },
    headroom: { ...cfg.headroom },
    session_dedup: { ...cfg.session_dedup },
    read_lifecycle: { ...cfg.read_lifecycle },
    tool_desc: { ...cfg.tool_desc },
    aggressive: { ...cfg.aggressive },
    output_styles: {
      enabled: Boolean(cfg.output_styles.enabled),
      auto_clarity: Boolean(cfg.output_styles.auto_clarity),
      styles: (cfg.output_styles.styles ?? []).map((s) => ({ id: s.id, level: s.level })),
    },
    context_budget: { ...cfg.context_budget },
    guardrails: {
      risk_gate: { ...cfg.guardrails.risk_gate },
      fidelity_gate: { ...cfg.guardrails.fidelity_gate },
      live_zone: { ...cfg.guardrails.live_zone },
      circuit_breaker: { ...cfg.guardrails.circuit_breaker },
    },
    exclusions: [...(cfg.exclusions ?? [])],
  };
}

function canonicalizeConfigForDiff(cfg: CompressionConfig): string {
  const engines = ENGINE_ORDER.map((id) => {
    const entry = cfg.engines?.[id];
    return {
      id,
      enabled: Boolean(entry?.enabled),
      level: coerceEngineIntensity(id, entry?.level),
    };
  });
  const styles = [...(cfg.output_styles.styles ?? [])]
    .map((s) => ({ id: s.id.trim().toLowerCase(), level: s.level }))
    .sort((a, b) => a.id.localeCompare(b.id));
  const exclusions = parseExclusionsText((cfg.exclusions ?? []).join("\n"));

  return JSON.stringify({
    enabled: Boolean(cfg.enabled),
    default_mode: cfg.default_mode,
    active_combo_id: (cfg.active_combo_id ?? "").trim(),
    auto_trigger_tokens: Number(cfg.auto_trigger_tokens) || 0,
    auto_trigger_mode: cfg.auto_trigger_mode,
    cache_minutes: Number(cfg.cache_minutes) || 0,
    preserve_system_prompt_mode: cfg.preserve_system_prompt_mode,
    engines,
    stacked_pipeline: (cfg.stacked_pipeline ?? []).map((s) => ({
      engine: s.engine,
      intensity: coerceEngineIntensity(s.engine, s.intensity),
    })),
    caveman: {
      enabled: Boolean(cfg.caveman.enabled),
      compress_roles: cfg.caveman.compress_roles ?? [],
      skip_rules: cfg.caveman.skip_rules ?? [],
      min_message_length: Number(cfg.caveman.min_message_length) || 0,
      preserve_patterns: cfg.caveman.preserve_patterns ?? [],
      intensity: cfg.caveman.intensity,
      language: cfg.caveman.language,
      auto_detect_language: Boolean(cfg.caveman.auto_detect_language),
      enabled_language_packs: cfg.caveman.enabled_language_packs ?? [],
    },
    rtk: {
      enabled: Boolean(cfg.rtk.enabled),
      intensity: cfg.rtk.intensity,
      apply_to_tool_results: Boolean(cfg.rtk.apply_to_tool_results),
      apply_to_code_blocks: Boolean(cfg.rtk.apply_to_code_blocks),
      apply_to_assistant_messages: Boolean(cfg.rtk.apply_to_assistant_messages),
      enabled_filters: cfg.rtk.enabled_filters ?? [],
      disabled_filters: cfg.rtk.disabled_filters ?? [],
      max_lines_per_result: Number(cfg.rtk.max_lines_per_result) || 0,
      max_chars_per_result: Number(cfg.rtk.max_chars_per_result) || 0,
      deduplicate_threshold: Number(cfg.rtk.deduplicate_threshold) || 0,
      custom_filters_enabled: Boolean(cfg.rtk.custom_filters_enabled),
      raw_output_retention: cfg.rtk.raw_output_retention,
      raw_output_max_bytes: Number(cfg.rtk.raw_output_max_bytes) || 0,
      raw_output_max_files: Number(cfg.rtk.raw_output_max_files) || 0,
      raw_output_max_age_days: Number(cfg.rtk.raw_output_max_age_days) || 0,
      enable_grouping: Boolean(cfg.rtk.enable_grouping),
      grouping_threshold: Number(cfg.rtk.grouping_threshold) || 0,
      enable_renderers: Boolean(cfg.rtk.enable_renderers),
      renderers: cfg.rtk.renderers ?? [],
    },
    lite: cfg.lite,
    headroom: cfg.headroom,
    session_dedup: cfg.session_dedup,
    read_lifecycle: cfg.read_lifecycle,
    tool_desc: cfg.tool_desc,
    aggressive: cfg.aggressive,
    output_styles: {
      enabled: Boolean(cfg.output_styles.enabled),
      auto_clarity: Boolean(cfg.output_styles.auto_clarity),
      styles,
    },
    context_budget: {
      mode: cfg.context_budget.mode,
      policy: cfg.context_budget.policy,
      output_reserve: Number(cfg.context_budget.output_reserve) || 0,
      safety_margin: Number(cfg.context_budget.safety_margin) || 0,
      percentage: Number(cfg.context_budget.percentage) || 0,
      absolute_budget: Number(cfg.context_budget.absolute_budget) || 0,
    },
    guardrails: {
      risk_gate: { enabled: Boolean(cfg.guardrails.risk_gate.enabled) },
      fidelity_gate: {
        enabled: Boolean(cfg.guardrails.fidelity_gate.enabled),
        min_preserved_ratio: Number(cfg.guardrails.fidelity_gate.min_preserved_ratio) || 0,
        min_json_key_ratio: Number(cfg.guardrails.fidelity_gate.min_json_key_ratio) || 0,
      },
      live_zone: { enabled: Boolean(cfg.guardrails.live_zone.enabled) },
      circuit_breaker: {
        enabled: Boolean(cfg.guardrails.circuit_breaker.enabled),
        failure_threshold: Number(cfg.guardrails.circuit_breaker.failure_threshold) || 0,
        cooldown_sec: Number(cfg.guardrails.circuit_breaker.cooldown_sec) || 0,
      },
    },
    exclusions,
    allow_request_header_override: Boolean(cfg.allow_request_header_override),
  });
}

export function hasCompressionSettingsUnsavedChanges(
  baseline: CompressionConfig | null,
  draft: CompressionConfig | null,
): boolean {
  if (!baseline || !draft) return false;
  return canonicalizeConfigForDiff(baseline) !== canonicalizeConfigForDiff(draft);
}

export function resolveEffectivePipelinePreview(
  config: CompressionConfig,
  combos: readonly CompressionCombo[],
  fallbackPipeline: readonly PipelineStep[] = [],
): PipelineStep[] {
  const activeId = (config.active_combo_id ?? "").trim();
  if (activeId !== "") {
    const matched = combos.find(
      (combo) => combo.id === activeId || combo.name.toLowerCase() === activeId.toLowerCase(),
    );
    if (matched && matched.pipeline.length > 0) {
      return matched.pipeline.map((step) => ({
        engine: step.engine,
        ...(step.intensity ? { intensity: step.intensity } : {}),
      }));
    }
    return fallbackPipeline.map((step) => ({
      engine: step.engine,
      ...(step.intensity ? { intensity: step.intensity } : {}),
    }));
  }

  const fromMatrix: PipelineStep[] = [];
  for (const id of ENGINE_ORDER) {
    const toggle = config.engines?.[id];
    if (!toggle?.enabled) continue;
    const intensity = coerceEngineIntensity(id, toggle.level);
    fromMatrix.push(intensity ? { engine: id, intensity } : { engine: id });
  }
  if (fromMatrix.length > 0) {
    return fromMatrix;
  }
  if (config.default_mode === "stacked" && (config.stacked_pipeline ?? []).length > 0) {
    return (config.stacked_pipeline ?? []).map((step) => ({
      engine: step.engine,
      ...(step.intensity ? { intensity: step.intensity } : {}),
    }));
  }
  return [];
}

export function getComboCardStatus(
  combo: Pick<CompressionCombo, "id" | "is_builtin" | "is_default">,
  activeComboId: string,
): { isActiveDefault: boolean; isProtected: boolean } {
  const normalizedActive = activeComboId.trim();
  const isActiveDefault = normalizedActive !== "" && combo.id === normalizedActive;
  const isProtected = Boolean(combo.is_builtin || combo.is_default || isActiveDefault);
  return { isActiveDefault, isProtected };
}

export function buildOutputStylePreview(
  selections: readonly OutputStyleSelection[],
  lang: "en" | "vi",
): string {
  if (selections.length === 0) return "";
  const byId = new Map<string, OutputStyleLevel>();
  for (const sel of selections) {
    const id = sel.id.trim().toLowerCase();
    if (!id || byId.has(id)) continue;
    const lvl: OutputStyleLevel =
      sel.level === "lite" || sel.level === "ultra" ? sel.level : "full";
    byId.set(id, lvl);
  }

  const bodyParts: string[] = [];
  const boundaryClauses: string[] = [SHARED_BOUNDARIES];
  const seenBoundary = new Set<string>([SHARED_BOUNDARIES]);

  for (const entry of OUTPUT_STYLE_PREVIEW_CATALOG) {
    const lvl = byId.get(entry.id);
    if (!lvl) continue;
    const text = lang === "vi" ? entry.levelsVI[lvl] : entry.levelsEN[lvl];
    bodyParts.push(text.trim());
    const boundary =
      lang === "vi" && entry.boundariesVI ? entry.boundariesVI : entry.boundariesEN;
    if (boundary && !seenBoundary.has(boundary)) {
      seenBoundary.add(boundary);
      boundaryClauses.push(boundary);
    }
  }

  if (bodyParts.length === 0) return "";
  return `${OUTPUT_STYLE_MARKER}${bodyParts.join("\n")} ${boundaryClauses.join("\n")}`;
}

export function formatCompressionBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const kib = bytes / 1024;
  if (kib < 1024) return `${kib.toFixed(1)} KiB`;
  const mib = kib / 1024;
  if (mib < 1024) return `${mib.toFixed(1)} MiB`;
  return `${(mib / 1024).toFixed(2)} GiB`;
}

export function cacheImpactTone(impact: CacheImpact): StatusTone {
  switch (impact) {
    case "none":
      return "ok";
    case "low":
      return "neutral";
    case "moderate":
      return "warn";
    case "high":
      return "bad";
    default:
      return "neutral";
  }
}

export function parseNonNegativeInt(raw: string, fallback = 0): number {
  const parsed = Number.parseInt(raw, 10);
  if (!Number.isFinite(parsed) || parsed < 0) return fallback;
  return parsed;
}

export function parseClampedFloat(
  raw: string,
  min: number,
  max: number,
  fallback: number,
): number {
  const parsed = Number.parseFloat(raw);
  if (!Number.isFinite(parsed)) return fallback;
  return Math.min(max, Math.max(min, parsed));
}

export function normalizeKeyCompressionOverride(
  override?: KeyCompressionOverride | null,
): { mode: KeyCompressionMode; combo_id: string } {
  const rawMode = (override?.mode ?? "").trim().toLowerCase();
  const mode: KeyCompressionMode =
    rawMode === "off" || rawMode === "safe" || rawMode === "combo" ? rawMode : "inherit";
  const comboId = mode === "combo" ? (override?.combo_id ?? "").trim() : "";
  return { mode, combo_id: comboId };
}

export function validateKeyCompressionOverride(
  override?: KeyCompressionOverride | null,
): HubTranslationKey | null {
  const norm = normalizeKeyCompressionOverride(override);
  if (norm.mode === "combo" && norm.combo_id === "") {
    return "hub.keys.compressionComboRequired";
  }
  return null;
}

export function buildKeyCompressionCreatePayload(
  override?: KeyCompressionOverride | null,
): KeyCompressionOverride | undefined {
  const norm = normalizeKeyCompressionOverride(override);
  if (norm.mode === "inherit") return undefined;
  if (norm.mode === "combo") {
    return { mode: "combo", combo_id: norm.combo_id };
  }
  return { mode: norm.mode };
}

export function buildKeyCompressionPatchFields(
  override?: KeyCompressionOverride | null,
): { compression?: KeyCompressionOverride; clear_compression?: boolean } {
  const norm = normalizeKeyCompressionOverride(override);
  if (norm.mode === "inherit") {
    return { clear_compression: true };
  }
  if (norm.mode === "combo") {
    return { compression: { mode: "combo", combo_id: norm.combo_id } };
  }
  return { compression: { mode: norm.mode } };
}

export interface RtkFilterCategoryGroup {
  category: string;
  filters: RtkFilterSummary[];
}

export function groupRtkFiltersByCategory(
  filters: readonly RtkFilterSummary[],
): RtkFilterCategoryGroup[] {
  const buckets = new Map<string, RtkFilterSummary[]>();
  for (const item of filters) {
    const cat = (item.category || "generic").trim().toLowerCase() || "generic";
    const list = buckets.get(cat);
    if (list) {
      list.push({ ...item });
    } else {
      buckets.set(cat, [{ ...item }]);
    }
  }

  const orderIndex = new Map<string, number>(
    RTK_CATEGORY_ORDER.map((cat, idx) => [cat, idx]),
  );

  const categories = [...buckets.keys()].sort((a, b) => {
    const idxA = orderIndex.get(a);
    const idxB = orderIndex.get(b);
    if (idxA !== undefined && idxB !== undefined) return idxA - idxB;
    if (idxA !== undefined) return -1;
    if (idxB !== undefined) return 1;
    return a.localeCompare(b);
  });

  return categories.map((category) => {
    const list = buckets.get(category) ?? [];
    list.sort((a, b) => {
      if (a.priority !== b.priority) return b.priority - a.priority;
      return a.id.localeCompare(b.id);
    });
    return { category, filters: list };
  });
}

export function toggleDisabledFilter(
  disabledFilters: readonly string[] | undefined,
  filterId: string,
): string[] {
  const target = filterId.trim().toLowerCase();
  if (!target) return [...(disabledFilters ?? [])];
  const normalized: string[] = [];
  const seen = new Set<string>();
  for (const raw of disabledFilters ?? []) {
    const id = raw.trim().toLowerCase();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    normalized.push(id);
  }
  if (seen.has(target)) {
    return normalized.filter((id) => id !== target);
  }
  return [...normalized, target];
}

export interface DiffSegmentsSummary {
  added: number;
  removed: number;
  unchanged: number;
  addedChars: number;
  removedChars: number;
  unchangedChars: number;
}

export function summarizeDiffSegments(
  segments: readonly DiffSegment[],
): DiffSegmentsSummary {
  let added = 0;
  let removed = 0;
  let unchanged = 0;
  let addedChars = 0;
  let removedChars = 0;
  let unchangedChars = 0;
  for (const seg of segments) {
    const len = seg.text.length;
    if (seg.type === "added") {
      added += 1;
      addedChars += len;
    } else if (seg.type === "removed") {
      removed += 1;
      removedChars += len;
    } else {
      unchanged += 1;
      unchangedChars += len;
    }
  }
  return { added, removed, unchanged, addedChars, removedChars, unchangedChars };
}

export function parsePreservePatternsText(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const rawLine of text.split(/\r?\n/)) {
    const entry = rawLine.trim();
    if (!entry || seen.has(entry)) continue;
    seen.add(entry);
    out.push(entry);
  }
  return out;
}

export function toggleStringListItem(
  list: readonly string[] | undefined,
  value: string,
  minLength = 0,
): string[] {
  const current = [...(list ?? [])];
  if (current.includes(value)) {
    if (current.length <= minLength) return current;
    return current.filter((item) => item !== value);
  }
  return [...current, value];
}

export function formatSavingsPct(pct: number): string {
  if (!Number.isFinite(pct) || pct <= 0) return "0.0%";
  return `${pct.toFixed(1)}%`;
}

export function applyEngineToggle(
  prev: CompressionConfig,
  engineId: CompressionEngineId,
  enabled: boolean,
  levelOverride?: string,
): CompressionConfig {
  const fallbackLevel =
    engineId === "caveman"
      ? prev.caveman.intensity
      : engineId === "rtk"
        ? prev.rtk.intensity
        : undefined;
  const currentToggle = prev.engines?.[engineId];
  const level = coerceEngineIntensity(
    engineId,
    levelOverride ?? currentToggle?.level ?? fallbackLevel,
  );
  const nextEngines: Partial<Record<CompressionEngineId, EngineToggle>> = {
    ...prev.engines,
    [engineId]: level ? { enabled, level } : { enabled },
  };
  return {
    ...prev,
    active_combo_id: "",
    engines: nextEngines,
    ...(engineId === "rtk" ? { rtk: { ...prev.rtk, enabled } } : {}),
    ...(engineId === "caveman" ? { caveman: { ...prev.caveman, enabled } } : {}),
  };
}

export function applyEngineIntensityChange(
  prev: CompressionConfig,
  engineId: CompressionEngineId,
  rawLevel: string,
): CompressionConfig {
  const level = coerceEngineIntensity(engineId, rawLevel);
  const fallbackEnabled =
    engineId === "caveman"
      ? prev.caveman.enabled
      : engineId === "rtk"
        ? prev.rtk.enabled
        : false;
  const currentToggle = prev.engines?.[engineId];
  const enabled = Boolean(currentToggle?.enabled ?? fallbackEnabled);
  return {
    ...prev,
    active_combo_id: "",
    engines: {
      ...prev.engines,
      [engineId]: level ? { enabled, level } : { enabled },
    },
    ...(engineId === "rtk" && (level === "minimal" || level === "standard" || level === "aggressive")
      ? { rtk: { ...prev.rtk, intensity: level } }
      : {}),
    ...(engineId === "caveman" && (level === "lite" || level === "full" || level === "ultra")
      ? { caveman: { ...prev.caveman, intensity: level } }
      : {}),
  };
}

export function findActiveComboMissingEngine(
  config: Pick<CompressionConfig, "active_combo_id"> | null | undefined,
  combos: readonly CompressionCombo[],
  engineId: CompressionEngineId,
): CompressionCombo | null {
  const activeId = (config?.active_combo_id ?? "").trim();
  if (!activeId) return null;
  const combo = combos.find(
    (item) => item.id === activeId || item.name.toLowerCase() === activeId.toLowerCase(),
  );
  if (!combo) return null;
  const includesEngine = combo.pipeline.some((step) => step.engine === engineId);
  return includesEngine ? null : combo;
}
