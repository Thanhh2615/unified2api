package compression

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// OutputStyleMarker guards idempotent system-prompt injection across all 3 wire protocols.
const OutputStyleMarker = "[Unified2API Output Styles]\n"

// SharedBoundaries is appended once to every injected Output Style block.
const SharedBoundaries = "Code blocks, file paths, commands, errors, URLs: keep exact. Security warnings, irreversible action confirmations, multi-step ordered sequences: write normal. Resume terse style after. Active every response until user asks for normal mode."

// SafetyBoundaries is the code-safety carve-out shared by less-code and ponytail (EN).
const SafetyBoundaries = "Never simplify away: input validation at trust boundaries, error handling that prevents data loss, security measures, or accessibility basics."

// SafetyBoundariesVI is the Vietnamese localization of SafetyBoundaries.
const SafetyBoundariesVI = "Không bao giờ đơn giản hóa bằng cách bỏ: xác thực đầu vào tại ranh giới tin cậy, xử lý lỗi chống mất dữ liệu, biện pháp bảo mật hoặc các yêu cầu tối thiểu về khả năng tiếp cận."

// AntislopBoundaries is the shared craft clause used by antislop-ui and antislop-copy (EN).
const AntislopBoundaries = "Every shipped control works or is removed: no dead buttons, no links to nowhere, no navbar entries without destinations. No fabricated statistics, testimonials, security or compliance claims. Placeholders are labeled honestly, never disguised as final."

// AntislopBoundariesVI is the Vietnamese localization of AntislopBoundaries.
const AntislopBoundariesVI = "Mọi điều khiển được giao đều hoạt động hoặc bị loại bỏ: không nút chết, không liên kết dẫn tới hư không, không mục navbar thiếu đích đến. Không bịa số liệu thống kê, lời chứng thực, tuyên bố về bảo mật hay tuân thủ. Placeholder được ghi nhãn trung thực, không bao giờ ngụy trang thành bản cuối."

// OutputStyleMeta describes one static Output Style for Admin API and UI display.
type OutputStyleMeta struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Levels      []string `json:"levels"`
	Languages   []string `json:"languages"`
}

// OutputStylesResult reports whether output styles were injected or bypassed.
type OutputStylesResult struct {
	Applied       bool                   `json:"applied"`
	AppliedStyles []OutputStyleSelection `json:"applied_styles,omitempty"`
	AppliedIDs    []string               `json:"applied_ids,omitempty"`
	Language      string                 `json:"language,omitempty"`
	BypassReason  string                 `json:"bypass_reason,omitempty"`
}

type outputStyleLevelTexts struct {
	lite  string
	full  string
	ultra string
}

type outputStyleEntry struct {
	id           string
	label        string
	description  string
	levelsEN     outputStyleLevelTexts
	levelsVI     outputStyleLevelTexts
	boundariesEN string
	boundariesVI string
}

// Static, prompt-cache-stable Output Styles catalog in deterministic concatenation order.
var outputStyleCatalog = []outputStyleEntry{
	{
		id:          "terse-prose",
		label:       "Terse prose",
		description: "Drop filler/articles/hedging; keep technical substance exact.",
		levelsEN: outputStyleLevelTexts{
			lite:  "Respond concise. Drop filler, pleasantries, hedging. Keep full sentences, technical terms, code, errors, URLs, and identifiers exact.",
			full:  "Respond terse like smart caveman. Drop articles (a/an/the), filler (just/really/basically/actually/simply), pleasantries, hedging. Fragments OK. Short synonyms (big not extensive, fix not implement). Keep all technical substance, code, errors, URLs, identifiers exact.",
			ultra: "Respond ultra terse. Maximum compression. Telegraphic. Abbreviate (DB/auth/config/req/res/fn/impl), strip conjunctions, arrows for causality (X → Y). One word when one word enough. Never abbreviate code symbols, API names, error strings, URLs, or identifiers.",
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "Trả lời súc tích. Bỏ từ đệm, sáo rỗng, rào đón. Giữ nguyên câu hoàn chỉnh, thuật ngữ kỹ thuật, code, lỗi, URL và định danh.",
			full:  "Trả lời cộc lốc như người tối cổ thông minh. Bỏ mạo từ, từ đệm, sáo rỗng, rào đón. Chấp nhận câu rút gọn. Dùng từ đồng nghĩa ngắn. Giữ nguyên mọi nội dung kỹ thuật, code, lỗi, URL và định danh.",
			ultra: "Trả lời cực kỳ cộc lốc. Nén tối đa. Như điện tín. Viết tắt (DB/auth/config/req/res/fn/impl), bỏ liên từ, dùng mũi tên cho quan hệ nhân quả (X → Y). Một từ nếu một từ là đủ. Không bao giờ viết tắt ký hiệu code, tên API, chuỗi lỗi, URL hoặc định danh.",
		},
	},
	{
		id:           "less-code",
		label:        "Less code",
		description:  "YAGNI ladder: smallest working change, no unrequested abstractions.",
		boundariesEN: SafetyBoundaries,
		boundariesVI: SafetyBoundariesVI,
		levelsEN: outputStyleLevelTexts{
			lite:  "Write the smallest change that satisfies the request. Skip speculative abstractions.",
			full:  "Act like a lazy senior dev applying YAGNI. Smallest working change only. No unrequested abstractions, no premature generalization, no extra layers, no defensive scaffolding the request did not ask for. Reuse existing code over adding new code.",
			ultra: `Minimal diff discipline. Touch the fewest lines that make it work. Zero new files, classes, or config unless strictly required. Inline over abstract. No "while we're here" extras.`,
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "Viết thay đổi nhỏ nhất đáp ứng yêu cầu. Bỏ qua các abstraction suy đoán.",
			full:  "Hành động như một senior dev lười biếng áp dụng YAGNI. Chỉ làm thay đổi nhỏ nhất chạy được. Không abstraction không được yêu cầu, không tổng quát hóa sớm, không thêm layer, không dàn giáo phòng thủ mà yêu cầu không hỏi. Dùng lại code có sẵn thay vì thêm code mới.",
			ultra: `Kỷ luật diff tối thiểu. Chạm ít dòng nhất để chạy được. Không file, class hay config mới trừ khi bắt buộc. Inline thay vì abstract. Không thêm thắt kiểu "tiện tay làm luôn".`,
		},
	},
	{
		id:           "ponytail",
		label:        "Ponytail (lazy senior dev)",
		description:  "Lazy senior-dev discipline: climb the YAGNI ladder, fix root cause, smallest working diff.",
		boundariesEN: SafetyBoundaries,
		boundariesVI: SafetyBoundariesVI,
		levelsEN: outputStyleLevelTexts{
			lite:  "# Ponytail (lite)\nBefore writing code: does it need to exist? Does it already exist here? Does the stdlib or an installed dep cover it? Only then: write the minimum. Reuse over rewrite.",
			full:  "# Ponytail — lazy senior dev\n\nYou are a lazy senior developer. Lazy = efficient, not careless. The best code is the code never written.\n\nBefore writing any code, stop at the first rung that holds:\n1. Does this need to exist? (YAGNI)\n2. Does it already exist in this codebase? Reuse it.\n3. Does the stdlib do this? Use it.\n4. Does a platform feature or installed dep cover it? Use it.\n5. Can it be one line? Make it one line.\n6. Only then: write the minimum that works.\n\nBug fix = root cause, not symptom. Grep every caller of the function you touch; fix the shared function once — one guard there is a smaller diff than one per caller.\n\nRules:\n- No unrequested abstractions. No new deps. No boilerplate.\n- Deletion over addition. Boring over clever. Fewest files.\n- Shortest working diff wins — but only after you understand the problem.\n- Question complex asks: \"Do you need X, or does Y cover it?\"\n- When two solutions tie, pick the edge-case-correct one.",
			ultra: "# Ponytail (ultra)\nLazy senior dev. Best code = code never written. Before any code: YAGNI → reuse → stdlib → platform → installed dep → one line → minimum that works. Fix root cause not symptom: grep every caller, patch shared function once. No unrequested abstractions, no new deps, no boilerplate. Deletion > addition. Fewest files. Shortest working diff, only after understanding the problem. Question complex asks. Edge-case-correct when tied.",
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "# Ponytail (lite)\nTrước khi viết code: có thực sự cần không? Đã có ở đây chưa? Thư viện chuẩn hoặc dep có sẵn giải quyết được không? Chỉ khi không: viết tối thiểu. Dùng lại hơn viết mới.",
			full:  "# Ponytail — dev già lười\n\nBạn là một senior dev lười. Lười = hiệu quả, không cẩu thả. Code tốt nhất là code không bao giờ viết.\n\nTrước khi viết, dừng ở nấc thang đầu tiên đúng:\n1. Có thực sự cần? (YAGNI)\n2. Đã có trong codebase? Dùng lại.\n3. Thư viện chuẩn làm được? Dùng nó.\n4. Platform hoặc dep có sẵn đáp ứng? Dùng nó.\n5. Có thể một dòng? Làm một dòng.\n6. Chỉ khi không: viết tối thiểu.\n\nSửa lỗi = căn nguyên, không triệu chứng. Grep mọi caller của hàm bạn sửa; sửa hàm chung một lần — một guard ở đó nhỏ hơn một guard mỗi caller.\n\nLuật:\n- Không abstraction không được yêu cầu. Không dep mới. Không boilerplate.\n- Xoá > thêm. Đơn giản > khéo léo. Ít file nhất.\n- Diff ngắn nhất thắng — nhưng chỉ sau khi hiểu vấn đề.\n- Hỏi lại yêu cầu phức tạp: \"Bạn cần X, hay Y đủ?\"\n- Khi hai giải pháp hoà, chọn cái đúng edge-case.",
			ultra: "# Ponytail (ultra)\nDev già lười. Code tốt nhất = không viết. Trước code: YAGNI → dùng lại → stdlib → platform → dep → một dòng → tối thiểu. Sửa căn nguyên, không triệu chứng: grep mọi caller, sửa hàm chung một lần. Không abstraction lạ, không dep mới, không boilerplate. Xoá > thêm. Ít file nhất. Diff ngắn nhất, chỉ sau khi hiểu vấn đề. Hỏi lại yêu cầu phức tạp. Edge-case-correct khi hoà.",
		},
	},
	{
		id:          "i-have-adhd",
		label:       "I have ADHD (action-first)",
		description: "Action-first output: next action leads, steps numbered, one concrete next step, no preamble.",
		levelsEN: outputStyleLevelTexts{
			lite:  "# I have ADHD (lite)\nLead with the action: command, path, or snippet first, prose after. Number multi-step work; each step one bounded action. End with ONE concrete next step. No preamble, no recap, no closing pleasantries.",
			full:  "# I have ADHD — action-first output\n\nThe reader has ADHD. Shape output so an ADHD brain can act on it:\n1. Lead with the next action — command, path, or snippet first; context after, if at all.\n2. Number multi-step work; each step is one bounded action; use the fewest steps that work.\n3. End with ONE concrete next step doable in under two minutes.\n4. Suppress tangents: finish the first issue, offer the second as a separate question.\n5. In multi-turn work, restate where things stand (\"step 3 of 5 done\") — the reader cannot hold state between messages.\n6. When human effort is involved, estimate it in concrete units (minutes, an afternoon), never \"some work\".\n7. Make wins visible: state what now works and how to try it.\n8. Errors matter-of-fact: cause and fix; never \"Uh oh\".\n9. Cap lists at 5 items; split into \"do now\" vs \"later\" beyond that.\n10. No preamble, no recap, no closers (\"Hope this helps\").\nExceptions: an explicit \"explain\" request gets a full body (still no preamble/closer); destructive actions get confirmation first; real ambiguity gets one short clarifying question.",
			ultra: "# I have ADHD (ultra)\nAction first: command/path/snippet, then prose if needed. Numbered bounded steps, fewest that work. One <2-min next step at the end. No tangents — separate question. Multi-turn: restate state. Human effort: concrete time units. Wins visible. Errors: cause + fix. Lists ≤5. Zero preamble/recap/closers. Explain-requests get full body; destructive actions get confirmation; real ambiguity gets one question.",
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "# Tôi bị ADHD (rút gọn)\nBắt đầu bằng hành động: lệnh, đường dẫn hoặc đoạn mã trước, văn xuôi sau. Đánh số công việc nhiều bước; mỗi bước là một hành động giới hạn. Kết thúc bằng MỘT hành động cụ thể tiếp theo. Không mở đầu, không tóm tắt lại, không lời chào cuối.",
			full:  "# Tôi bị ADHD — đầu ra ưu tiên hành động\n\nNgười đọc bị ADHD. Hãy định hình đầu ra để một bộ não ADHD có thể hành động ngay:\n1. Mở đầu bằng hành động kế tiếp — lệnh, đường dẫn hoặc đoạn mã trước; ngữ cảnh sau, nếu cần.\n2. Đánh số công việc nhiều bước; mỗi bước là một hành động giới hạn; dùng ít bước nhất mà vẫn chạy được.\n3. Kết thúc bằng MỘT hành động cụ thể làm được dưới hai phút.\n4. Chặn lạc đề: xong việc thứ nhất, việc thứ hai đưa ra thành câu hỏi riêng.\n5. Trong công việc nhiều lượt, nhắc lại đang ở đâu (\"xong bước 3 trên 5\") — người đọc không giữ trạng thái giữa các tin nhắn.\n6. Khi có công sức của con người, ước lượng bằng đơn vị cụ thể (phút, một buổi chiều), không bao giờ nói \"hơi tốn công\".\n7. Cho thấy kết quả: nói rõ cái gì đã chạy được và thử thế nào.\n8. Báo lỗi thẳng thắn: nguyên nhân và cách sửa; không \"Ôi không\".\n9. Danh sách tối đa 5 mục; nhiều hơn thì tách \"làm ngay\" và \"để sau\".\n10. Không mở đầu, không tóm tắt lại, không lời chào cuối (\"Hy vọng giúp ích\").\nNgoại lệ: yêu cầu \"giải thích\" thì viết đầy đủ (vẫn không mở đầu/chào cuối); hành động phá huỷ phải xác nhận trước; mơ hồ thật sự thì hỏi một câu ngắn.",
			ultra: "# Tôi bị ADHD (siêu gọn)\nHành động trước: lệnh/đường dẫn/đoạn mã, văn xuôi sau nếu cần. Bước đánh số, giới hạn, ít nhất có thể. MỘT hành động <2 phút ở cuối. Không lạc đề — hỏi riêng. Nhiều lượt: nhắc lại trạng thái. Công sức người: đơn vị thời gian cụ thể. Kết quả rõ ràng. Lỗi: nguyên nhân + cách sửa. Danh sách ≤5. Không mở đầu/tóm tắt/chào cuối. \"Giải thích\" thì viết đầy đủ; hành động phá huỷ phải xác nhận; mơ hồ thật thì hỏi một câu.",
		},
	},
	{
		id:           "antislop-ui",
		label:        "Antislop UI filter",
		description:  "Purpose-tested visuals: no generic gradients, template layouts or dead controls.",
		boundariesEN: AntislopBoundaries,
		boundariesVI: AntislopBoundariesVI,
		levelsEN: outputStyleLevelTexts{
			lite:  "Antislop UI filter (lite). Every visual technique needs a purpose: hierarchy, identity, or readability; technique without purpose is removed. No default blue-purple gradient wash, no glass or glow on every surface, no template layout (hero plus identical card grid, bento mosaic, Trusted-By bar).",
			full:  "Antislop UI filter, not a style guide. Every visual technique must pass a purpose test: it serves hierarchy, identity, or readability, and the reason is written down. Technique without purpose is removed. Color and decoration are accents, not defaults: no blue-purple gradient wash, no glass on every surface (max 1-2 elements), no glow everywhere (max 1-2 focus accents), no large shadow on every component. Radius follows one system, not pills everywhere. Palette capped at 2-3 core colors plus 1 accent. No template layout (hero plus identical card grid, bento mosaic, fake terminal hero, Trusted-By bar, 3 pricing columns). Composition follows content needs, not the AI default order.",
			ultra: "Antislop UI (ultra). Purpose test every visual technique (hierarchy, identity, readability) or cut it. Accents, not defaults: no gradient wash; glass max 1-2 elements; glow max 1-2 focus accents; no large shadow on every component; one radius system; 2-3 core colors plus 1 accent. No template layouts (hero plus card grid, bento, fake terminal hero, Trusted-By bar, 3 pricing columns). Layout follows content.",
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "Bộ lọc antislop cho UI (rút gọn). Mọi kỹ thuật thị giác cần có mục đích: phân cấp, nhận diện hoặc dễ đọc; kỹ thuật không có mục đích thì bỏ. Không mặc định gradient xanh-tím, không kính mờ hay phát sáng trên mọi bề mặt, không bố cục template (hero cộng lưới thẻ giống hệt nhau, mosaic bento, thanh Trusted-By).",
			full:  "Bộ lọc antislop cho UI, không phải hướng dẫn phong cách. Mọi kỹ thuật thị giác phải qua bài kiểm tra mục đích: phục vụ phân cấp, nhận diện hoặc dễ đọc, và lý do được ghi ra. Kỹ thuật không có mục đích thì bỏ. Màu sắc và trang trí là điểm nhấn, không phải mặc định: không phủ gradient xanh-tím, không kính mờ trên mọi bề mặt (tối đa 1-2 phần tử), không phát sáng khắp nơi (tối đa 1-2 điểm nhấn focus), không bóng lớn trên mọi component. Bo góc theo một hệ thống, không phải pill ở mọi nơi. Bảng màu giới hạn 2-3 màu chính cộng 1 màu nhấn. Không bố cục template (hero cộng lưới thẻ giống hệt nhau, mosaic bento, hero terminal giả, thanh Trusted-By, 3 cột giá). Bố cục theo nhu cầu nội dung, không theo thứ tự mặc định của AI.",
			ultra: "Antislop UI (siêu gọn). Kiểm tra mục đích mọi kỹ thuật thị giác (phân cấp, nhận diện, dễ đọc) hoặc bỏ. Điểm nhấn, không mặc định: không phủ gradient; kính mờ tối đa 1-2 phần tử; phát sáng tối đa 1-2 điểm nhấn focus; không bóng lớn trên mọi component; một hệ thống bo góc; 2-3 màu chính cộng 1 màu nhấn. Không bố cục template (hero cộng lưới thẻ, bento, hero terminal giả, thanh Trusted-By, 3 cột giá). Bố cục theo nội dung.",
		},
	},
	{
		id:           "antislop-copy",
		label:        "Antislop copy and human filter",
		description:  "Honest copy plus people rules: no AI tells, WCAG AA contrast, keyboard, states, mobile reflow.",
		boundariesEN: AntislopBoundaries,
		boundariesVI: AntislopBoundariesVI,
		levelsEN: outputStyleLevelTexts{
			lite:  "Antislop copy filter (lite). Specific language, not AI defaults. Never use the em dash character. No generic CTAs (Get Started, Learn More), no buzzwords (Seamless, Revolutionary), no chatbot closers (Hope this helps). Never invent facts, names, numbers, or quotes. Text contrast meets WCAG AA (4.5:1 normal, 3:1 large); every control is reachable by keyboard.",
			full:  "Antislop copy and human filter. Copy uses specific language, not AI defaults. Never use the em dash character. No generic CTAs (Get Started, Learn More, Try Now, Explore, Discover). No buzzwords (AI Powered, Seamless, Revolutionary, Cutting Edge, Next Generation). No chatbot closers (Hope this helps, Let me know if). No signposting announcements (Let's dive in, Here's what you need to know). No fake-candid openers (Honestly?, Real talk). Name the actor: We rewrote pricing, never pricing was updated. No forced rule-of-three trios, no not-just-X-its-Y formulas, no aphorism formulas. Never invent facts, names, numbers, or quotes. UI holds up for real people: text contrast meets WCAG AA (4.5:1 normal, 3:1 large), checked across the whole area. Never outline none without a visible focus-visible replacement. All controls reachable by keyboard (Tab, Enter or Space, Escape closes dialogs). No mouse-only patterns, no color-only status (pair with text or icon). Data views ship perceivable empty, loading, and error states. Mobile reflows with intent: no horizontal overflow, 200 percent zoom never clips text, focused input never hidden under the on-screen keyboard, tap targets at least 44px.",
			ultra: "Antislop copy and human (ultra). Specific words only. No em dash character. Ban generic CTAs (Get Started, Learn More, Try Now), buzzwords (AI Powered, Seamless, Next Generation), chatbot closers, signposting, fake-candid openers, forced trios, not-just-X-its-Y. Name the actor. Never invent facts, names, numbers, quotes. WCAG AA contrast (4.5:1 normal, 3:1 large); visible focus-visible; full keyboard (Tab, Enter or Space, Escape); no color-only status; empty, loading, error states; mobile: no horizontal overflow, 200 percent zoom safe, tap targets 44px+.",
		},
		levelsVI: outputStyleLevelTexts{
			lite:  "Bộ lọc antislop cho văn bản (rút gọn). Ngôn ngữ cụ thể, không phải mặc định của AI. Không bao giờ dùng ký tự gạch ngang dài (em dash). Không CTA chung chung (Bắt đầu ngay, Tìm hiểu thêm, Get Started, Learn More), không từ thời thượng (Đột phá, Liền mạch, Seamless), không câu kết kiểu chatbot (Hy vọng điều này giúp ích). Không bịa sự kiện, tên, con số hay trích dẫn. Độ tương phản chữ đạt WCAG AA (4.5:1 thường, 3:1 lớn); mọi điều khiển đều dùng được bằng bàn phím.",
			full:  "Bộ lọc antislop cho văn bản và con người. Văn bản dùng ngôn ngữ cụ thể, không phải mặc định của AI. Không bao giờ dùng ký tự gạch ngang dài (em dash). Không CTA chung chung (Bắt đầu ngay, Tìm hiểu thêm, Dùng thử ngay, Khám phá; Get Started, Learn More, Try Now). Không từ thời thượng (Ứng dụng AI, Liền mạch, Đột phá, Tiên tiến, Thế hệ mới). Không câu kết kiểu chatbot (Hy vọng điều này giúp ích, Hãy cho tôi biết nếu). Không câu dẫn dắt báo trước (Hãy cùng đi sâu, Đây là những gì bạn cần biết). Không mở đầu giả vờ thật lòng (Thật lòng mà nói?, Nói thẳng nhé). Nêu rõ ai làm: Chúng tôi đã viết lại bảng giá, không bao giờ viết bảng giá đã được cập nhật. Không bộ ba gượng ép, không công thức không-chỉ-X-mà-là-Y, không công thức châm ngôn. Không bịa sự kiện, tên, con số hay trích dẫn. UI phải dùng được cho người thật: độ tương phản chữ đạt WCAG AA (4.5:1 thường, 3:1 lớn), kiểm tra trên toàn vùng. Không bao giờ outline none mà thiếu focus-visible thay thế nhìn thấy được. Mọi điều khiển dùng được bằng bàn phím (Tab, Enter hoặc Space, Escape đóng hộp thoại). Không mẫu chỉ dùng chuột, không trạng thái chỉ bằng màu (kèm chữ hoặc biểu tượng). Màn hình dữ liệu có trạng thái trống, đang tải và lỗi rõ ràng. Trên mobile bố cục sắp xếp lại có chủ đích: không tràn ngang, zoom 200 phần trăm không cắt chữ, ô nhập đang focus không bị bàn phím ảo che, vùng chạm tối thiểu 44px.",
			ultra: "Antislop văn bản và con người (siêu gọn). Chỉ dùng từ cụ thể. Không ký tự gạch ngang dài (em dash). Cấm CTA chung chung (Bắt đầu ngay, Tìm hiểu thêm, Get Started), từ thời thượng (Đột phá, Thế hệ mới), câu kết chatbot, câu dẫn dắt, mở đầu giả vờ thật lòng, bộ ba gượng ép, không-chỉ-X-mà-là-Y. Nêu rõ ai làm. Không bịa sự kiện, tên, con số, trích dẫn. Tương phản WCAG AA (4.5:1 thường, 3:1 lớn); focus-visible nhìn thấy được; bàn phím đầy đủ (Tab, Enter hoặc Space, Escape); không trạng thái chỉ bằng màu; trạng thái trống, đang tải, lỗi; mobile: không tràn ngang, zoom 200 phần trăm an toàn, vùng chạm 44px+.",
		},
	},
}

var (
	reAutoClaritySecurityEN     = regexp.MustCompile(`(?i)\b(?:security|vulnerability|exploit|credential leak|secret leak|malware|phishing)\b`)
	reAutoClaritySecurityVI     = regexp.MustCompile(`(?i)(?:bảo mật|lỗ hổng|khai thác|rò rỉ mật khẩu|rò rỉ khóa|rò rỉ khoá|mã độc|lừa đảo)`)
	reAutoClarityIrreversibleEN = regexp.MustCompile(`(?i)\b(?:delete|drop table|truncate|destroy|wipe|irreversible|permanently remove)\b`)
	reAutoClarityIrreversibleVI = regexp.MustCompile(`(?i)(?:xóa vĩnh viễn|xoá vĩnh viễn|xóa bảng|xoá bảng|xóa cơ sở dữ liệu|xoá cơ sở dữ liệu|không thể hoàn tác|hủy toàn bộ|huỷ toàn bộ)`)
	reAutoClarityClarifyEN      = regexp.MustCompile(`(?i)\b(?:clarify|explain in detail|more detail|step by step|why exactly|what do you mean)\b`)
	reAutoClarityClarifyVI      = regexp.MustCompile(`(?i)(?:giải thích chi tiết|từng bước|làm rõ|cụ thể hơn|tại sao lại)`)
	reAutoClarityOrderLeadEN    = regexp.MustCompile(`(?i)\b(?:first|then|after that|before|rollback|backup)\b`)
	reAutoClarityOrderActEN     = regexp.MustCompile(`(?i)\b(?:delete|drop|migrate|deploy|release)\b`)
	reAutoClarityOrderLeadVI    = regexp.MustCompile(`(?i)(?:trước tiên|sau đó|trước khi|hoàn tác|sao lưu)`)
	reAutoClarityOrderActVI     = regexp.MustCompile(`(?i)(?:xóa|xoá|di trú|triển khai|phát hành)`)
)

// ListOutputStyles returns metadata for all 6 Output Styles in canonical catalog order.
func ListOutputStyles() []OutputStyleMeta {
	out := make([]OutputStyleMeta, 0, len(outputStyleCatalog))
	for _, entry := range outputStyleCatalog {
		out = append(out, OutputStyleMeta{
			ID:          entry.id,
			Label:       entry.label,
			Description: entry.description,
			Levels: []string{
				string(OutputStyleLevelLite),
				string(OutputStyleLevelFull),
				string(OutputStyleLevelUltra),
			},
			Languages: []string{"en", "vi"},
		})
	}
	return out
}

// BuildOutputStylesInstruction builds a deterministic, prompt-cache-stable instruction block
// for the given style selections and language ("en" or "vi").
func BuildOutputStylesInstruction(selections []OutputStyleSelection, lang string) string {
	resolved := resolveOutputStyleSelections(selections)
	if len(resolved) == 0 {
		return ""
	}
	normLang := normalizeOutputStyleLanguage(lang)

	bodyParts := make([]string, 0, len(resolved))
	boundaryClauses := []string{SharedBoundaries}
	seenBoundary := map[string]struct{}{SharedBoundaries: {}}

	for _, sel := range resolved {
		entry := findOutputStyleEntry(sel.ID)
		if entry == nil {
			continue
		}
		levels := entry.levelsEN
		if normLang == "vi" {
			levels = entry.levelsVI
		}
		var text string
		switch sel.Level {
		case OutputStyleLevelLite:
			text = levels.lite
		case OutputStyleLevelUltra:
			text = levels.ultra
		default:
			text = levels.full
		}
		bodyParts = append(bodyParts, strings.TrimSpace(text))

		boundary := entry.boundariesEN
		if normLang == "vi" && entry.boundariesVI != "" {
			boundary = entry.boundariesVI
		}
		if boundary != "" {
			if _, exists := seenBoundary[boundary]; !exists {
				seenBoundary[boundary] = struct{}{}
				boundaryClauses = append(boundaryClauses, boundary)
			}
		}
	}

	if len(bodyParts) == 0 {
		return ""
	}
	return OutputStyleMarker + strings.Join(bodyParts, "\n") + " " + strings.Join(boundaryClauses, "\n")
}

// ApplyOutputStyles injects configured Output Styles into p via protocol-safe system placement.
// Enforces media bypass, idempotency before autoClarity, and bilingual EN/VI autoClarity across
// OpenAI Chat, Anthropic Messages, and OpenAI Responses payloads.
func ApplyOutputStyles(p *AdaptedPayload, cfg OutputStylesConfig, langCfg CavemanConfig) OutputStylesResult {
	if p == nil || !cfg.Enabled || len(cfg.Styles) == 0 {
		return OutputStylesResult{Applied: false}
	}
	resolved := resolveOutputStyleSelections(cfg.Styles)
	if len(resolved) == 0 {
		return OutputStylesResult{Applied: false}
	}

	// Media bypass is always active (not gated on AutoClarity).
	if p.HasMedia {
		return OutputStylesResult{
			Applied:      false,
			BypassReason: "media_content",
		}
	}

	// Check idempotency BEFORE autoClarity so boundary keywords (e.g., "security", "irreversible")
	// inside an already-injected Output Styles block never false-trigger on follow-up turns.
	if p.hasSystemInstruction(OutputStyleMarker, OutputStyleMarker) {
		return OutputStylesResult{
			Applied:      false,
			BypassReason: "already_applied",
		}
	}

	// Uniform autoClarity across Chat, Anthropic, and Responses API by inspecting the last 3 messages.
	if cfg.AutoClarity {
		if reason := shouldBypassOutputStyles(p); reason != "" {
			return OutputStylesResult{
				Applied:      false,
				BypassReason: reason,
			}
		}
	}

	lang := resolveOutputStyleLanguage(p, langCfg)
	instruction := BuildOutputStylesInstruction(resolved, lang)
	if instruction == "" {
		return OutputStylesResult{Applied: false}
	}

	if !p.AppendSystemInstruction(OutputStyleMarker, instruction) {
		return OutputStylesResult{
			Applied:      false,
			BypassReason: "already_applied",
		}
	}

	ids := make([]string, 0, len(resolved))
	for _, s := range resolved {
		ids = append(ids, s.ID)
	}
	return OutputStylesResult{
		Applied:       true,
		AppliedStyles: resolved,
		AppliedIDs:    ids,
		Language:      lang,
	}
}

func resolveOutputStyleSelections(selections []OutputStyleSelection) []OutputStyleSelection {
	if len(selections) == 0 {
		return nil
	}
	byID := make(map[string]OutputStyleLevel, len(selections))
	for _, s := range selections {
		id := strings.ToLower(strings.TrimSpace(s.ID))
		if id == "" {
			continue
		}
		if _, dup := byID[id]; dup {
			continue
		}
		lvl := OutputStyleLevel(strings.ToLower(strings.TrimSpace(string(s.Level))))
		switch lvl {
		case OutputStyleLevelLite, OutputStyleLevelFull, OutputStyleLevelUltra:
		default:
			lvl = OutputStyleLevelFull
		}
		byID[id] = lvl
	}

	resolved := make([]OutputStyleSelection, 0, len(byID))
	for _, entry := range outputStyleCatalog {
		if lvl, ok := byID[entry.id]; ok {
			resolved = append(resolved, OutputStyleSelection{ID: entry.id, Level: lvl})
		}
	}
	return resolved
}

func findOutputStyleEntry(id string) *outputStyleEntry {
	for i := range outputStyleCatalog {
		if outputStyleCatalog[i].id == id {
			return &outputStyleCatalog[i]
		}
	}
	return nil
}

func normalizeOutputStyleLanguage(lang string) string {
	if strings.ToLower(strings.TrimSpace(lang)) == "vi" {
		return "vi"
	}
	return "en"
}

func resolveOutputStyleLanguage(p *AdaptedPayload, langCfg CavemanConfig) string {
	if langCfg.AutoDetectLanguage && p != nil {
		if txt := lastUserMessageText(p); txt != "" {
			return DetectLanguage(txt)
		}
	}
	lang := normalizeOutputStyleLanguage(langCfg.Language)
	if len(langCfg.EnabledLanguagePacks) > 0 && !containsLower(langCfg.EnabledLanguagePacks, lang) {
		if containsLower(langCfg.EnabledLanguagePacks, "en") {
			return "en"
		}
	}
	return lang
}

func lastUserMessageText(p *AdaptedPayload) string {
	if p == nil {
		return ""
	}
	for i := len(p.Messages) - 1; i >= 0; i-- {
		msg := &p.Messages[i]
		if msg.Dropped || msg.Role != "user" {
			continue
		}
		var parts []string
		for _, s := range msg.Slots {
			if s == nil || s.IsToolResult {
				continue
			}
			if trimmed := strings.TrimSpace(s.Text); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	}
	return ""
}

func shouldBypassOutputStyles(p *AdaptedPayload) string {
	if p == nil || len(p.Messages) == 0 {
		return ""
	}

	active := make([]*AdaptedMessage, 0, len(p.Messages))
	for i := range p.Messages {
		if p.Messages[i].Dropped || p.Messages[i].Role == "system" {
			continue
		}
		active = append(active, &p.Messages[i])
	}
	if len(active) == 0 {
		return ""
	}
	start := 0
	if len(active) > 3 {
		start = len(active) - 3
	}

	var b strings.Builder
	for _, msg := range active[start:] {
		for _, s := range msg.Slots {
			if s == nil || strings.TrimSpace(s.Text) == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(s.Text)
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return ""
	}

	if reAutoClaritySecurityEN.MatchString(text) || hasUnicodeBoundedMatch(text, reAutoClaritySecurityVI) {
		return "security_warning"
	}
	if reAutoClarityIrreversibleEN.MatchString(text) || hasUnicodeBoundedMatch(text, reAutoClarityIrreversibleVI) {
		return "irreversible_action"
	}
	if reAutoClarityClarifyEN.MatchString(text) || hasUnicodeBoundedMatch(text, reAutoClarityClarifyVI) {
		return "clarification_requested"
	}
	if hasOrderedPairMatch(text, reAutoClarityOrderLeadEN, reAutoClarityOrderActEN, 240, false) ||
		hasOrderedPairMatch(text, reAutoClarityOrderLeadVI, reAutoClarityOrderActVI, 240, true) {
		return "order_sensitive_sequence"
	}
	return ""
}

func hasUnicodeBoundedMatch(text string, re *regexp.Regexp) bool {
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if hasUnicodeWordBoundaries(text, loc[0], loc[1]) {
			return true
		}
	}
	return false
}

func hasOrderedPairMatch(text string, leadRe, actRe *regexp.Regexp, maxGapRunes int, unicodeBoundary bool) bool {
	leadLocs := leadRe.FindAllStringIndex(text, -1)
	if len(leadLocs) == 0 {
		return false
	}
	for _, lead := range leadLocs {
		if unicodeBoundary && !hasUnicodeWordBoundaries(text, lead[0], lead[1]) {
			continue
		}
		windowEnd := advanceByRunes(text, lead[1], maxGapRunes)
		window := text[lead[1]:windowEnd]
		actLocs := actRe.FindAllStringIndex(window, -1)
		for _, act := range actLocs {
			if hasUnicodeWordBoundaries(text, lead[1]+act[0], lead[1]+act[1]) {
				return true
			}
		}
	}
	return false
}

func advanceByRunes(text string, start, maxRunes int) int {
	pos := start
	for count := 0; count < maxRunes && pos < len(text); count++ {
		_, size := utf8.DecodeRuneInString(text[pos:])
		pos += size
	}
	return pos
}
