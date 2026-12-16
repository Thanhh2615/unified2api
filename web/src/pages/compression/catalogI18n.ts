import type { Lang } from "../../i18n";

const CAVEMAN_RULE_DESC_VI: Readonly<Record<string, string>> = {
  // EN rules (49)
  compound_collapse: "Bỏ cụm bổ ngữ dư thừa 'and any potential'.",
  explanatory_prefix: "Rút gọn các cụm mở đầu giải thích dài dòng thành nhãn ngắn.",
  question_to_directive: "Chuyển câu hỏi lịch sự dài dòng thành câu mệnh lệnh trực tiếp.",
  context_setup: "Rút gọn tiêu đề giới thiệu mã nguồn dài dòng thành 'Code:'.",
  intent_clarification: "Thu gọn cụm dẫn nhập mục đích thành 'Goal:'.",
  background_removal: "Loại bỏ các cụm dẫn nhập bối cảnh dư thừa trong hội thoại.",
  meta_commentary: "Xóa các dấu chú thích bình luận siêu ngữ ở đầu dòng.",
  purpose_statement: "Rút gọn cụm diễn đạt mục đích dài dòng thành giới từ ngắn.",
  repeated_context: "Thu gọn tham chiếu lặp lại lượt trước thành 'See above.'.",
  repeated_question: "Rút gọn cách hỏi lặp lại thành thẻ ngắn.",
  reestablished_context: "Rút gọn cụm quay lại ngữ cảnh cũ thành 'Re:'.",
  summary_replacement: "Rút gọn phần mở đầu tóm tắt của trợ lý thành 'Summary:'.",
  excessive_gratitude: "Bỏ các câu cảm ơn dài dòng không mang thông tin kỹ thuật.",
  pleasantries: "Bỏ các câu xã giao nhưng vẫn giữ nguyên 'make sure' và 'be sure'.",
  polite_framing: "Loại bỏ khung yêu cầu lịch sự mà không đổi ý định tác vụ.",
  hedging: "Loại bỏ các cụm rào đón giảm nhẹ trong hội thoại.",
  verbose_instructions: "Rút gọn động từ chỉ dẫn dài dòng thành mệnh lệnh súc tích.",
  filler_adverbs: "Loại bỏ các trạng từ đệm ít thông tin.",
  filler_phrases: "Bỏ các cụm diễn đạt mong muốn dư thừa ở đầu dòng.",
  redundant_openers: "Xóa lời chào mở đầu dư thừa ở đầu dòng.",
  verbose_requests: "Loại bỏ phần dẫn nhập yêu cầu gián tiếp dài dòng.",
  self_reference: "Bỏ các cụm tự giới thiệu trạng thái ở đầu dòng.",
  qualifier_removal: "Loại bỏ các từ bổ nghĩa mức độ yếu trong hội thoại.",
  softeners: "Xóa các mệnh đề làm mềm câu mang tính xã giao.",
  uncertainty_fillers: "Loại bỏ từ đệm diễn đạt sự phân vân ít thông tin.",
  assistant_fillers: "Xóa các cụm dẫn trình bày dư thừa của trợ lý ở đầu dòng.",
  redundant_phrasing: "Thay 'make sure to' và 'be sure to' bằng 'ensure'.",
  redundant_because: "Rút gọn các mệnh đề nguyên nhân dài dòng thành 'because'.",
  redundant_directive: "Bỏ các khung mệnh lệnh bọc ngoài dư thừa.",
  list_conjunction: "Đơn giản hóa liên từ liệt kê dài dòng thành dấu phẩy.",
  purpose_phrases: "Rút gọn 'in order to' và 'so as to' thành 'to'.",
  redundant_quantifiers: "Thay lượng từ lặp 'each and every' bằng 'each'.",
  all_quantifier: "Thay cụm 'any and all' bằng 'all'.",
  verbose_connectors: "Rút gọn từ nối bổ sung dài dòng thành 'also'.",
  transition_removal: "Xóa các từ chuyển tiếp tu từ ở đầu dòng.",
  emphasis_removal: "Loại bỏ các từ nhấn mạnh chung chung trước từ chính.",
  passive_voice: "Thu gọn các cấu trúc bị động phổ biến.",
  articles: "Bỏ mạo từ tiếng Anh trước từ thường nhưng giữ nguyên danh từ riêng và chữ viết tắt.",
  leader_phrases: "Bỏ các cụm dẫn đầu dòng trước động từ hành động.",
  ultra_abbreviations: "Viết tắt 'database' thành 'DB'.",
  ultra_config_abbreviation: "Viết tắt 'configuration' thành 'config'.",
  ultra_function_abbreviation: "Viết tắt 'function' thành 'fn'.",
  ultra_request_abbreviation: "Viết tắt 'request' thành 'req'.",
  ultra_response_abbreviation: "Viết tắt 'response' thành 'res'.",
  ultra_implementation_abbreviation: "Viết tắt 'implementation' thành 'impl'.",
  ultra_authentication_abbreviation: "Viết tắt 'authentication' thành 'auth'.",
  ultra_authorization_abbreviation: "Viết tắt 'authorization' thành 'authz'.",
  ultra_application_abbreviation: "Viết tắt 'application' thành 'app'.",
  ultra_dependency_abbreviation: "Viết tắt 'dependency' và 'dependencies' thành 'dep' và 'deps'.",

  // VI rules (30)
  vi_polite_action_request: "Chuyển yêu cầu nhờ vả tiếng Việt dài dòng thành mệnh lệnh trực tiếp.",
  vi_question_opener: "Loại bỏ các cụm mở đầu câu hỏi tiếng Việt rườm rà.",
  vi_problem_framing: "Xóa phần dẫn nhập ngữ cảnh vấn đề ít thông tin.",
  vi_code_intro: "Rút gọn câu giới thiệu đoạn mã tiếng Việt thành 'Code:'.",
  vi_goal_framing: "Thu gọn câu trình bày mục tiêu tiếng Việt thành 'Mục tiêu:'.",
  vi_background_removal: "Loại bỏ phần rào đón bối cảnh chung dư thừa.",
  vi_redundant_reason: "Rút gọn cụm nối chỉ nguyên nhân dài dòng thành 'vì'.",
  vi_redundant_condition: "Rút gọn cụm diễn đạt điều kiện dài dòng thành 'nếu'.",
  vi_redundant_purpose: "Rút gọn cụm nối chỉ mục đích dài dòng thành 'để'.",
  vi_repeated_context: "Rút gọn tham chiếu lượt trước bằng tiếng Việt thành 'Như trên,'.",
  vi_summary_opener: "Rút gọn phần mở đầu tóm tắt của trợ lý thành 'Tóm tắt:'.",
  vi_polite_openings: "Xóa lời chào lịch sự tiếng Việt ở đầu dòng.",
  vi_polite_requests: "Loại bỏ các từ khung yêu cầu lịch sự trong tiếng Việt.",
  vi_help_pleas: "Bỏ các cụm nhờ giúp đỡ dư thừa ở cuối câu.",
  vi_gratitude: "Loại bỏ các câu cảm ơn tiếng Việt dài dòng.",
  vi_hedging: "Loại bỏ các cụm rào đón giảm nhẹ trong tiếng Việt.",
  vi_filler_adverbs: "Xóa trạng từ đệm chỉ mức độ dư thừa trong tiếng Việt.",
  vi_assistant_pleasantries: "Xóa lời xã giao mở đầu dòng của trợ lý bằng tiếng Việt.",
  vi_softeners: "Loại bỏ các mệnh đề làm mềm câu mang tính xã giao.",
  vi_ensure_directive: "Rút gọn cụm 'đảm bảo rằng' thành 'đảm bảo'.",
  vi_note_directive: "Rút gọn các cụm nhắc nhở dài dòng thành 'lưu ý'.",
  vi_purpose_heading: "Thu gọn câu nêu mục đích tiếng Việt thành 'mục đích:'.",
  vi_per_request: "Rút gọn 'theo như yêu cầu' thành 'theo yêu cầu'.",
  vi_verbose_connectors: "Thu gọn các từ chuyển tiếp bổ sung tiếng Việt dài dòng.",
  vi_verbose_detail_request: "Rút gọn các yêu cầu giải thích chi tiết dài dòng thành 'giải thích'.",
  vi_ultra_database: "Viết tắt 'cơ sở dữ liệu' thành 'DB'.",
  vi_ultra_config: "Viết tắt 'tệp cấu hình' thành 'config'.",
  vi_ultra_auth: "Viết tắt 'xác thực người dùng' thành 'auth'.",
  vi_ultra_dependency: "Viết tắt 'thư viện phụ thuộc' thành 'deps'.",
  vi_ultra_verbose_step: "Bỏ các cụm dẫn bước thủ tục tiếng Việt dài dòng ở mức nén tối đa.",
};

const RTK_FILTER_DESC_VI: Readonly<Record<string, string>> = {
  aws: "Nén log tiến trình AWS CLI trong khi giữ nguyên lỗi và các tệp đã tải hoàn tất.",
  biome: "Thu gọn đầu ra kiểm tra lint và định dạng mã của Biome.",
  "build-eslint": "Giữ lại chẩn đoán lỗi ESLint và bảng tóm tắt vấn đề.",
  "build-typescript": "Giữ lại lỗi biên dịch TypeScript cùng vị trí tệp và dòng.",
  "build-vite": "Giữ nguyên lỗi Vite và tóm tắt kết quả build cuối cùng.",
  "build-webpack": "Giữ lại lỗi, cảnh báo và bảng tổng kết biên dịch Webpack.",
  "bundle-install": "Lọc bỏ log nhiễu khi chạy bundle install và giữ trạng thái cuối.",
  composer: "Giữ kết quả cài đặt/cập nhật Composer, cảnh báo và lỗi phụ thuộc.",
  curl: "Loại bỏ thanh tiến trình curl, giữ nguyên mã trạng thái HTTP và lỗi.",
  df: "Giữ tiêu đề bảng dung lượng đĩa và danh sách phân vùng đang gắn.",
  "docker-build": "Giữ lỗi Docker build và tổng kết cuối, bỏ log tiến trình từng layer.",
  "docker-logs": "Giữ cảnh báo, lỗi và ngữ cảnh log Docker gần nhất.",
  "docker-ps": "Giữ tiêu đề bảng container Docker cùng số dòng trong giới hạn.",
  dotnet: "Bỏ banner và log restore của .NET; giữ trạng thái build/test, cảnh báo (CS####) và lỗi.",
  du: "Tóm tắt danh sách dung lượng thư mục, giữ lại các mục lớn nhất.",
  "error-stacktrace": "Thu gọn stack trace nhưng giữ nguyên thông báo lỗi và các frame đầu.",
  gcloud: "Nén đầu ra Google Cloud CLI và giữ nguyên các lỗi cần xử lý.",
  "generic-output": "Bộ lọc dự phòng cho đầu ra dòng lệnh không xác định.",
  gh: "Giữ kết quả lệnh GitHub CLI, lỗi và tóm tắt PR/issue; tự bỏ qua `gh api` và `--json` để không làm hỏng dữ liệu cấu trúc.",
  "git-branch": "Thu gọn đầu ra lệnh liệt kê hoặc chuyển nhánh git.",
  "git-diff": "Bỏ siêu dữ liệu diff ít giá trị, giữ nguyên tên tệp, hunk và các dòng thay đổi.",
  "git-log": "Giữ mã commit và tiêu đề từ log git dài.",
  "git-status": "Giữ tên nhánh, mục staged/unstaged và danh sách tệp thay đổi.",
  "golangci-lint": "Giữ lại các cảnh báo phát hiện và tổng kết của golangci-lint.",
  gradle: "Bỏ log daemon/chào mừng và task không đổi của Gradle; giữ trạng thái build, lỗi và cảnh báo.",
  "json-output": "Giữ các trường trạng thái, lỗi và thông điệp quan trọng trong JSON.",
  kubectl: "Giữ trạng thái, rollout và lỗi của kubectl; tự bỏ qua logs/exec/top và đầu ra `-o json/yaml`.",
  make: "Loại bỏ log chuyển thư mục và dòng trống dư thừa của make.",
  mypy: "Giữ lỗi kiểm tra kiểu mypy gom theo tệp và tổng kết cuối.",
  "npm-audit": "Giữ số lượng lỗ hổng bảo mật và gợi ý khắc phục.",
  "npm-install": "Giữ tóm tắt cài đặt gói, cảnh báo và kết quả kiểm tra bảo mật.",
  nx: "Thu gọn đồ thị tác vụ và đầu ra biên dịch của Nx.",
  pip: "Lọc log tiến trình tải gói pip, giữ tóm tắt cài đặt và lỗi.",
  playwright: "Giữ các ca kiểm thử lỗi, ngữ cảnh lỗi và tổng kết Playwright.",
  "poetry-install": "Loại bỏ log thao tác gói dư thừa của Poetry.",
  prettier: "Giữ danh sách tệp cần định dạng lại và tóm tắt cuối.",
  ps: "Giữ tiêu đề bảng tiến trình và các dòng tiến trình, bỏ nhiễu trống.",
  rsync: "Bỏ log truyền tệp rườm rà của rsync, giữ danh sách tệp đã chép và lỗi.",
  rubocop: "Giữ các vi phạm quy tắc RuboCop và tổng kết cuối.",
  ruff: "Giữ chẩn đoán lỗi Ruff và tổng kết cuối.",
  "shell-find": "Giới hạn đầu ra lệnh find quá dài, giữ phần đầu và phần cuối.",
  "shell-grep": "Khử trùng lặp đầu ra grep nhưng vẫn giữ nguyên các dòng khớp.",
  "shell-ls": "Giữ ranh giới danh sách thư mục mà không làm tràn prompt.",
  ssh: "Nén log kết nối SSH, giữ nguyên lỗi truy cập và lỗi khóa máy chủ.",
  "systemctl-status": "Giữ trạng thái service, tình trạng hoạt động và lỗi journal.",
  "terraform-plan": "Giữ các hành động thay đổi và tổng kết Terraform plan, bỏ log refresh nhiễu.",
  "test-cargo": "Giữ các ca kiểm thử Cargo bị lỗi và tổng kết cuối.",
  "test-go": "Giữ các ca kiểm thử Go bị lỗi và tổng kết từng package.",
  "test-jest": "Giữ lỗi Jest và tổng kết, loại bỏ log các ca đã đạt.",
  "test-phpunit": "Bỏ banner PHPUnit và tiến trình dấu chấm; giữ lỗi và bảng tổng kết.",
  "test-pytest": "Giữ ca lỗi pytest, traceback và tổng kết cuối.",
  "test-vitest": "Giữ bộ test lỗi, ca lỗi, phần đầu stack trace và tổng kết Vitest.",
  "tofu-plan": "Giữ các hành động thay đổi và tổng kết OpenTofu plan, bỏ log refresh nhiễu.",
  turbo: "Thu gọn log cache tác vụ và đầu ra lỗi của Turborepo.",
  "uv-sync": "Thu gọn đầu ra đồng bộ và cài đặt gói của uv.",
  wget: "Loại bỏ thanh tiến trình wget, giữ lỗi cuối hoặc tóm tắt tệp đã lưu.",
};

const REJECT_OR_SKIP_REASON_VI: Readonly<Record<string, string>> = {
  fidelity: "Không đạt ngưỡng bảo toàn",
  fidelity_gate: "Không đạt ngưỡng bảo toàn",
  circuit_breaker_open: "Ngắt mạch đang mở",
  risk_sentinel_dropped: "Phát hiện rơi khối bảo vệ rủi ro",
  inflation: "Sau nén dài hơn bản gốc",
  excluded: "Thuộc danh sách loại trừ",
  off: "Đã tắt",
  disabled: "Đã tắt",
  api_key_disabled: "Tắt theo API Key",
  header_off: "Tắt qua Header",
  concurrency_limit: "Vượt giới hạn xử lý đồng thời",
  auto_clarity: "Tự động giữ rõ ràng",
  security_topic: "Nội dung nhạy cảm / bảo mật",
  irreversible_action: "Thao tác không thể hoàn tác",
  explanation_request: "Yêu cầu giải thích chi tiết",
  error: "Lỗi thực thi",
  panic: "Lỗi đột ngột",
};

const REJECT_OR_SKIP_REASON_EN: Readonly<Record<string, string>> = {
  fidelity: "Below fidelity threshold",
  fidelity_gate: "Below fidelity threshold",
  circuit_breaker_open: "Circuit breaker open",
  risk_sentinel_dropped: "Risk sentinel dropped",
  inflation: "Output exceeded original tokens",
  excluded: "Excluded by pattern",
  off: "Disabled",
  disabled: "Disabled",
  api_key_disabled: "Disabled by API key",
  header_off: "Disabled by request header",
  concurrency_limit: "Concurrency limit reached",
  auto_clarity: "Auto-Clarity bypass",
  security_topic: "Security / sensitive topic",
  irreversible_action: "Irreversible action",
  explanation_request: "Explicit explanation request",
  error: "Execution error",
  panic: "Recovered panic",
};

export function localizeCavemanRuleDescription(
  name: string,
  fallback: string,
  lang: Lang,
): string {
  if (lang === "vi") {
    const translated = CAVEMAN_RULE_DESC_VI[name.trim().toLowerCase()];
    if (translated) return translated;
  }
  return fallback;
}

export function localizeRtkFilterDescription(
  id: string,
  fallback: string,
  lang: Lang,
): string {
  if (lang === "vi") {
    const translated = RTK_FILTER_DESC_VI[id.trim().toLowerCase()];
    if (translated) return translated;
  }
  return fallback;
}

export function localizeLanguagePackName(
  code: string,
  fallback: string,
  lang: Lang,
): string {
  const norm = code.trim().toLowerCase();
  if (lang === "vi") {
    if (norm === "en") return "Tiếng Anh";
    if (norm === "vi") return "Tiếng Việt";
  } else {
    if (norm === "en") return "English";
    if (norm === "vi") return "Vietnamese";
  }
  return fallback;
}

export function localizeCompressionReason(reason: string, lang: Lang): string {
  const raw = reason.trim();
  if (!raw) return raw;
  const key = raw.toLowerCase();
  const map = lang === "vi" ? REJECT_OR_SKIP_REASON_VI : REJECT_OR_SKIP_REASON_EN;
  const direct = map[key];
  if (direct) return direct;
  if (lang === "vi") {
    if (key.startsWith("fidelity")) return "Không đạt ngưỡng bảo toàn";
    if (key.startsWith("circuit")) return "Ngắt mạch đang mở";
    if (key.startsWith("risk")) return "Phát hiện rơi khối bảo vệ rủi ro";
  }
  return raw;
}
