# Unified2API Bridge Extension (Chrome / Edge MV3 · v2.2.0)

Tiện ích trình duyệt cục bộ giúp tự động đồng bộ phiên **Claude (`claude.ai`)**, **Gemini (`gemini.google.com`)**, **ChatGPT (`chatgpt.com`)** và **CodeBuddy (`codebuddy.ai` / `codebuddy.cn` / `copilot.tencent.com`)**, đồng thời nhập nhanh API key từ các cổng OpenRouter, Cloudflare Workers AI, NVIDIA NIM và Command Code về Unified2API.

## Cài đặt nhanh (1 lần duy nhất)

1. Mở `chrome://extensions` (Chrome) hoặc `edge://extensions` (Edge).
2. Bật **Developer mode** (Chế độ dành cho nhà phát triển).
3. Chọn **Load unpacked** (Tải tiện ích đã giải nén) và chọn thư mục `extension` này.
4. Mở Unified2API WebUI (`http://127.0.0.1:8081`), chọn **Extension** → **Tạo mã ghép nối (5 phút)**.
5. Mở biểu tượng **Unified2API Bridge** (logo màu Ngọc lục bảo / Teal) trên thanh trình duyệt và dán mã ghép nối.

## Đồng bộ phiên (Claude, Gemini, ChatGPT, CodeBuddy) và lấy key nhanh

- **Claude (`claude.ai`):** Tự động đồng bộ nền cookie phiên (`sessionKey`) theo định kỳ mỗi phút và ngay khi cookie thay đổi.
- **Gemini (`gemini.google.com`):** Đồng bộ cookie phiên (`__Secure-1PSID`, `__Secure-1PSIDTS`, `OSID` và các cookie không Secure như `SID`) tự động nền hoặc bấm đồng bộ trực tiếp trong popup.
- **ChatGPT (`chatgpt.com`):** Đọc `accessToken` JWT từ `/api/auth/session` trên tab `chatgpt.com` đang đăng nhập (hoặc truy vấn nền khi trình duyệt cho phép) và hỗ trợ dán token / `~/.codex/auth.json`.
- **CodeBuddy (`codebuddy.ai`, `codebuddy.cn`, `copilot.tencent.com`):** Trích xuất token phiên / tệp `.info` hoặc khóa `ck_...` trên tab CodeBuddy đang mở.
- **OpenRouter (`sk-or-v1-...`), Cloudflare (`cfut_`/`cfat_`/40 ký tự), NVIDIA NIM (`nvapi-...`), Command Code (`cc_...`):**
  - Mở trang tạo key của hãng → mở popup **Unified2API Bridge** → chọn **Quét key trên tab này** hoặc bấm Copy trên cổng rồi chọn **Dán từ Clipboard** → bấm **Lưu & kiểm tra**.
  - Với OpenRouter, có nút **Đăng nhập OpenRouter 1 chạm (OAuth PKCE)** ngay trong popup.
  - Với Cloudflare, tiện ích tự lấy Account ID từ URL (`dash.cloudflare.com/<account-id>/...`) hoặc mở danh sách chọn Account ID khi tài khoản có nhiều workspace.

## Bảo mật & Quyền trình duyệt

- Chỉ giao tiếp với loopback (`127.0.0.1` / `localhost` / `[::1]`) ở cả tầng kết nối (`RemoteAddr`) lẫn `Host`.
- Không chèn content script cào DOM bị động hay overlay lên các trang web; chỉ đọc tab hiện tại khi bạn bấm **Quét key trên tab này** hoặc **Đồng bộ**.
- **Lưu trữ token phiên:** Phía extension lưu **raw Bearer token** trong `chrome.storage.local` (cô lập theo profile trình duyệt) để gửi header `Authorization: Bearer <token>` tới bridge cục bộ; phía máy chủ Unified2API chỉ lưu **bản băm SHA-256** của token đó theo từng `client_id`, hỗ trợ kiểm tra kết nối (`/health`) và thu hồi đối xứng (`/revoke`) khi ngắt kết nối.
- **Lý do giữ nguyên quyền `http://google.com/*` và `http://*.google.com/*` trong `manifest.json`:** Google gắn cờ **non-Secure** cho các cookie `SID`/`HSID`/`APISID`/`SIDCC`. Chromium (`chrome.cookies.getAll`) chỉ trả về các cookie non-Secure này khi extension có khai báo quyền host `http://` (xem `extension/background.js`). Do đó các mục `http://google.com/*` và `http://*.google.com/*` trong `extension/manifest.json` là bắt buộc cho luồng đồng bộ Gemini và không được xóa nhầm khi rà soát quyền.
