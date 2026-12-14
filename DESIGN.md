# Unified2API — UI/UX Style Rules & Design System (`DESIGN.md`)

Tài liệu này là **bộ quy tắc chuẩn bắt buộc (authoritative style rules)** cho toàn bộ giao diện WebUI của **Unified2API** (`web/src/`). Mọi PR, màn hình mới, hoặc chỉnh sửa component đều phải tuân thủ tuyệt đối các quy tắc bên dưới để giữ giao diện **Clean Editorial · Precision Cobalt Slate** sắc nét, đồng nhất và không bị "AI slop".

---

## 1. Bản sắc & Màu sắc chủ đạo (Precision Cobalt Slate)

Giữ nguyên hệ màu thương hiệu **Precision Cobalt Slate** của Unified2API (Light: *Cool Porcelain*, Dark: *Deep Carbon*). Tuyệt đối không tự ý đổi sang tím/violet, hồng neon, hoặc gradient nhiều màu.

### Light Theme (`:root`)
| Role | CSS Token | Value | Mục đích sử dụng |
|---|---|---|---|
| Canvas Ground | `--bg` + `.editorial-canvas` | `#f1f3f7` + micro-dot `rgba(17,24,39,0.06)` (16px) | Nền workspace chính |
| Primary Surface | `--surface`, `--sidebar-bg` | `#ffffff` | Thẻ, panel, sidebar, topbar, modal |
| Subtle Surface | `--surface-2`, `--bg-subtle` | `#f6f8fb`, `#e5e9f2` | Ô metric phụ, thanh toolbar, nền input/table header |
| Primary Ink / Active | `--ink`, `--ink-inv` | `#111827`, `#ffffff` | Nút chính, tab active, callout badge trên biểu đồ/card |
| Brand Cobalt Accent | `--accent`, `--accent-hover`, `--accent-text` | `#2563eb`, `#1d4ed8`, `#1d4ed8` | Focus ring, checkbox, heatmap, thanh segmented chính, link nhấn |
| Selective Card Tints | `--tint-slate`, `--tint-sage`, `--tint-rose` | `#edf3fe`, `#eef2f7`, `#f1f5fb` | Chỉ dùng tối đa 2–3 thẻ capacity/quota trọng tâm trên 1 màn hình |
| Text Hierarchy (3 cấp) | `--text-1`, `--text-2`, `--text-3` | `#111827`, `#4b5563`, `#6b7280` | Tiêu đề/giá trị, nội dung phụ, metadata/placeholder |
| Hairline Borders | `--border-1`, `--border-2`, `--border-dash` | `rgba(17,24,39,0.09 / 0.17 / 0.24)` | Viền 1px yên tĩnh; dashed chỉ cho ô trống của `SegmentedMeter` |
| Semantic States | `--ok`, `--warn`, `--bad` | `#15803d`, `#a16207`, `#dc2626` | Trạng thái có ý nghĩa kèm `--*-bg` và `--*-border` |

### Dark Theme (`:root[data-theme="dark"]`)
| Role | CSS Token | Value |
|---|---|---|
| Canvas / Surfaces | `--bg`, `--surface`, `--surface-2` | `#0d1117`, `#131820`, `#18202c` |
| Primary Ink / Active | `--ink`, `--ink-inv` | `#e6edf3`, `#0d1117` |
| Brand Cobalt Accent | `--accent`, `--accent-text` | `#4f8ff7`, `#74a7fa` |
| Selective Card Tints | `--tint-slate`, `--tint-sage`, `--tint-rose` | `#141e2e`, `#151c27`, `#161f2e` |
| Semantic States | `--ok`, `--warn`, `--bad` | `#3fb950`, `#d29922`, `#f85149` |

### Cấm tuyệt đối về màu sắc
- **Cấm** gradient nhiều màu (`violet -> blue`, `pink -> purple`), chữ gradient (`bg-clip-text`), glow màu (`shadow-[0_0_20px_...]`), blob mờ trang trí nền, glassmorphism trang trí.
- **Cấm** hardcode mã màu hex/Tailwind màu thô (`bg-blue-500`, `text-slate-900`, `bg-green-500`) trong component — luôn dùng semantic CSS tokens trong `web/src/styles/tokens.css`.

---

## 2. Thang Bo Góc Kiến Trúc (Cấm bo tròn quá mức)

Đây là giao diện **desktop Operate console**, không phải app mobile bong bóng. Mọi góc bo phải tuân theo công thức nested-radius (`inner = outer - padding`):

| Token | Giá trị | Áp dụng cho |
|---|---|---|
| `--r-cell` | `3px` | Ô của `SegmentedMeter`, vạch `StatusBar`, cell `HeatmapChart`, legend chip |
| `--r-sm` | `4px` | `Badge`, `StatusTag`, `.kbd-keycap`, chip filter bên trong group, nút icon nhỏ |
| `--r-md` | `6px` | Button, Input, Select, Sidebar nav item, Tab, Panel phụ |
| `--r-lg` / `--r-xl` | `10px` | Card, Panel chính (`.panel-surface`), Modal, Popover, `MirrorStage` |

- **CẤM** dùng `rounded-full` cho tab, button, card, thanh progress, hoặc status indicator.
- **CẤM** dùng bo góc > `12px` (`rounded-2xl`, `rounded-3xl`) trên bất kỳ container nào của dashboard.

---

## 3. Quy tắc Trạng thái — Cấm hoàn toàn chấm tròn xanh (Zero Status Dots)

**CẤM TUYỆT ĐỐI** các chấm tròn màu trạng thái (`h-1.5 w-1.5 rounded-full bg-[var(--ok)]`, `h-2 w-2 rounded-full`, chấm traffic-light giả macOS ở khung iframe).

Bắt buộc dùng 3 component chuẩn trong `web/src/components/StatusIndicator.tsx`:

1. **`<StatusBar tone size />`** (vạch dọc `2.5px–3px`, bo `2px`):
   - Dùng cạnh tiêu đề provider card, nút Extension Bridge, hàng trong popover nhảy nhanh, sidebar footer.
2. **`<StatusTag tone />`** (tag monospace bo `4px`, viền hairline 1px):
   - Dùng cho trạng thái rõ nghĩa: `UP`, `READY`, `COOLING`, `ERROR`, `OFF`, `LIVE`, `SYNC`, `AUTH`, `NEW`.
3. **`<MiniHealthCells active total tone />`** (3–4 vạch dọc mini cạnh nhau):
   - Dùng trong danh sách compact (như popover tổng hợp provider ở Topbar) để đọc tỉ lệ tài khoản khỏe ngay lập tức mà không cần chấm tròn.

---

## 4. Biểu đồ & Thanh đo (Data Visualization)

- **Quota / Capacity / Account Load**: Dùng `<SegmentedMeter />` (`web/src/components/SegmentedMeter.tsx`) — các ô vuông bo `3px` tô đầy (`--seg-primary` / `--seg-secondary` / semantic) ghép với ô trống viền nét đứt (`--border-dash`). Dùng cho Hero `MetricCard`, Claude 5h/7d windows, Gemini session health.
- **Biểu đồ phân bổ / cột chính**: Dùng `<HatchedBarChart />` (`web/src/components/Charts.tsx`) — nền cột kẻ chéo `.hatched-track`, thanh bar bo `4px`, callout badge nền `--ink` / chữ `--ink-inv` hiển thị số liệu trên cột nổi bật/hover, legend dùng ô vuông bo `3px`.
- **Con số**: Mọi con số, tỉ lệ, port, latency, token count bắt buộc có `tabular-nums` (`font-mono tabular-nums`).

---

## 5. Typography, Spacing & Copy Hygiene

- **Font**: `Geist` (`--font-sans`) cho UI và `SF Mono` / `ui-monospace` (`--font-mono`) chỉ cho mã, endpoint, số liệu đo lường và status tag.
- **Tiêu đề trang**: Dùng kiểu editorial mixed-weight (`font-normal` + `font-semibold`, `20px–22px`, `tracking-[-0.02em]`). **Cấm** `font-extrabold` / `font-black` (800–900).
- **Tránh slop chữ**:
  - **Cấm** kicker/eyebrow chữ in hoa giãn chữ (`tracking-widest uppercase`) nằm trên tiêu đề.
  - **Cấm** dấu chấm than (`!`, `!!`), câu chào giả tạo (`Welcome back!`), từ thổi phồng (`supercharge`, `magic`, `seamless`).
  - **Cấm** emoji hoặc icon `Sparkles` trang trí cho tính năng AI. Mọi icon dùng duy nhất bộ `lucide-react` với nét thống nhất `strokeWidth={1.5}`–`1.75`.
- **Spacing**: Tuân theo lưới `4px` (`gap-2`, `gap-3`, `gap-4`, `p-3`, `p-4`). Cấm các giá trị lẻ tùy tiện kiểu `mt-[13px]`, `py-[11px]`.
- **Chrome & Điều hướng**:
  - `AppSidebar`: item active dùng nền `--ink` / chữ `--ink-inv`, footer hiển thị 1 thẻ Gateway Status gọn.
  - `TopUtilityBar`: tối giản — Breadcrumb + 1 thanh Telemetry duy nhất (mở popover nhảy nhanh provider) + Search `Ctrl K` + utility icon gọn. Không nhồi nhiều pill trạng thái rời rạc.
  - `MirrorStage`: toolbar sạch với `StatusTag`, ô origin bo `6px`, slot `headerExtra` (ví dụ chuyển `Web Mirror | API Chat` ở Gemini), không có 3 chấm macOS giả.

---

## 6. Quy tắc Đa ngôn ngữ (EN / VI) & Cấm lọt chữ Trung (Zero CJK)

- **WebUI**: 100% chuỗi hiển thị phải đi qua hệ `i18n` (`vi` và `en` đầy đủ key tương ứng, vượt qua `npm test` / `i18n.test.ts`).
- **Go Backend**: Mọi thông báo lỗi HTTP, trạng thái trả về Admin API, ghi chú quota, lý do rotation và log hệ thống phải viết bằng **tiếng Anh chuẩn, ngắn gọn, không emoji, không lẫn chữ Trung (CJK)**.

---

## 7. Checklist kiểm tra trước khi hoàn tất PR

- [ ] Không có chấm tròn trạng thái nào (`rounded-full` kèm `h-1.5` / `h-2`) trong `web/src/`.
- [ ] Không dùng `rounded-full` cho button/tab/card/progress; góc bo đúng thang `3 / 4 / 6 / 10px`.
- [ ] Màu chủ đạo giữ đúng Precision Cobalt Slate (`tokens.css`), tương phản đạt chuẩn ở cả **Light** và **Dark** mode.
- [ ] Không dùng `Sparkles`, emoji trang trí, gradient text, hay colored glow.
- [ ] Không có chữ Trung (CJK) lọt vào WebUI hoặc response API của Go backend.
- [ ] Đã chạy qua `npm run typecheck`, `npm test`, `npm run build` và `go test ./...`.
