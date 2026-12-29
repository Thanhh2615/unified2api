# unified2api

[English](README.md) | [Tiếng Việt](README.vi.md)

[![CI](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml/badge.svg)](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)
![Build](https://img.shields.io/badge/Binary-Single%20Static%20CGO__ENABLED%3D0-10B981)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

`unified2api` là một file thực thi Go tĩnh duy nhất (`CGO_ENABLED=0`) hợp nhất **OpenCode** ([`opencode2api`](https://github.com/jasonxu114514/opencode2api)), **Claude** ([`claude2api`](https://github.com/basketikun/claude2api)), **Command Code** ([`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api)), **Gemini** ([`gemini-web2api-go`](https://github.com/zexadev/gemini-web2api-go)), **CodeBuddy** ([`codebuddy2api`](https://github.com/orangeboyChen/codebuddy2api)) và **ChatGPT** ([`basketikun/chatgpt2api`](https://github.com/basketikun/chatgpt2api), chỉ text/chat) đằng sau một API gateway có thể mở rộng, một bảng điều khiển React 19 nhúng sẵn, một tệp cấu hình duy nhất (`config.json`), và các listener web mirror cô lập.

> [!WARNING]
> **Miễn trừ trách nhiệm:**
>
> Dự án này chỉ phục vụ mục đích học tập cá nhân, nghiên cứu tương thích giao thức và tự lưu trữ phi thương mại.
>
> - **Nghiêm cấm** sử dụng cho mục đích thương mại, bán lại dịch vụ, lạm dụng tự động hóa hoặc gọi hàng loạt vi phạm Điều khoản dịch vụ của nhà cung cấp gốc.
> - Người dùng tự chịu mọi rủi ro về giới hạn quota, khóa tạm thời hoặc khóa vĩnh viễn tài khoản upstream.
> - Giao thức và chính sách kiểm soát rủi ro phía upstream có thể thay đổi bất cứ lúc nào; không dùng tài khoản chính quan trọng để thử nghiệm.

---

## Tính năng cốt lõi

- **Một binary duy nhất + Dashboard React 19 nhúng sẵn:**
  - Backend Go `1.25.0` kết hợp React 19 + TypeScript + Vite 6 + Tailwind v4 đóng gói sẵn vào `web/dist` qua `web/embed.go` (`//go:embed all:dist`), chạy trực tiếp không cần Node.js hay database ngoài.
  - Giao diện full-viewport với thanh sidebar thu gọn được, TopUtilityBar `44px`, bảng lệnh nhanh `Ctrl+K` / `Cmd+K`, chế độ Sáng/Tối/Hệ thống và song ngữ **Tiếng Việt (`VI`) / Tiếng Anh (`EN`)**.
- **Gateway đa nhà cung cấp thống nhất (`:8080`):**
  - Hỗ trợ `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/embeddings`, `POST /v1/rerank`, `GET /v1/models` (chuẩn OpenAI), `POST /v1/messages` và `POST /v1/messages/count_tokens` (chuẩn Anthropic), `POST /v1/systemone` (pass-through System One), `POST /v1/web-search` và `POST /v1/web-fetch` (công cụ web Command Code), công cụ web tích hợp sẵn `GET /v1/search`, `POST /v1/fetch`, `POST /v1/mcp`, các shim billing cho dashboard (`/v1/dashboard/billing/*`) cùng `GET /healthz`.
  - Thứ tự định tuyến rõ ràng: tiền tố tường minh (`/<id>/v1/*` hoặc `<id>/<model>`) -> luật glob trong `rules` -> danh sách `priority` (`HandlesModel`) -> `default_provider`, hỗ trợ tùy chọn `cross_failover` trước byte phản hồi đầu tiên và giới hạn `MaxBodyBytes` theo từng provider.
- **Hub API Key phân quyền sâu (`sk-u2a-...`):**
  - Phân quyền theo provider (`*`, `opencode`, `claude`, `cmdcode`, `gemini`, `codebuddy`, `chatgpt`, `openrouter`, `cloudflare`, `nvidia-nim`) kèm so sánh constant-time và bộ đếm request theo từng provider.
  - Hỗ trợ phân quyền phụ theo tài khoản & gói cước/vùng (`provider_scopes.<provider>.mode`: `all` | `accounts` | `plans`): Claude (`provider_scopes.claude`) với round-robin độc lập theo từng API key, không đuổi client hợp lệ ra khỏi phiên đang mở và lọc đồng bộ cả Gateway, `/v1/models`, Pool và Mirror; Command Code (`provider_scopes.cmdcode`), CodeBuddy (`provider_scopes.codebuddy`, tài khoản + vùng/gói `intl`/`cn`) và ChatGPT (`provider_scopes.chatgpt`, tài khoản + gói `free`/`plus`/`pro`/`team`) với cơ chế fail-closed khi lọc model và định tuyến.
- **Quản trị toàn diện cho các Provider độc lập:**
  - **OpenCode (`opencode2api`):** Zen / Zen Go / Anonymous, Device OAuth (Go & Zen), proxy pool & WARP tunnel kèm sao chép proxy hàng loạt (tự động giải mã `user:pass` qua xác thực mật khẩu Hub và lọc riêng proxy kết nối tốt), cấu hình reasoning effort & protocol từng model, nhóm xoay vòng `sota` / `sweet`, nhật ký request ledger, live SSE log và ma trận chẩn đoán định tuyến.
  - **Claude (`claude2api`):** nhập hàng loạt `sessionKey`, chọn & sao chép tài khoản hàng loạt (email tức thì hoặc xuất `sessionKey` / `email|sessionKey` qua xác thực mật khẩu Hub), theo dõi gói cước & hạn mức (`5h` / `7d`), ước lượng token, chi tiết log gọi API, Playground đa lượt kèm ảnh & reasoning, cùng màn hình gộp **Web Mirror & Pool** trực quan.
  - **Command Code (`cmdcode2api`):** xoay vòng nhiều tài khoản & cooldown (`429` cooldown, tự tạm dừng `pause_below_credits`, khóa khi lỗi xác thực), OAuth (loopback `127.0.0.1:5959-5968` & dán URL redirect callback thủ công), theo dõi hạn mức (`5h` / `weekly` / `monthly`) & bảng **Boosted USD Allowance**, danh mục model kèm làm mới ETag/`304` & giao gói tài khoản (plan intersection), đa giao thức `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, công cụ web `/v1/web-search` & `/v1/web-fetch`, ZDR & gắn kết phiên (`disable_session_identity`), live logs tăng dần (`?after=SEQ`), phân quyền phụ Hub API key theo tài khoản/gói cước (`provider_scopes.cmdcode`), và di trú qua `-import-cmdcode`.
  - **CodeBuddy (`codebuddy2api`):** provider Go thuần hỗ trợ cả 2 vùng Quốc tế (`www.codebuddy.ai` / `www.workbuddy.ai`) và Trung Quốc (`copilot.tencent.com` / `www.codebuddy.cn` / `www.workbuddy.cn`), CLI OAuth + API key `ck_` + nhập `.info`/JSON, `/v1/models` + `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, bậc thinking (thinking ladder), tự chèn `cache_control` tạm thời, lọc lỗi `11133` & sanitize prompt agent, theo dõi quota & tự điểm danh hằng ngày, cùng vòng lặp `web_search`/`web_fetch` phía server kết nối công cụ web của Hub.
  - **ChatGPT (`chatgpt2api`, chỉ text/chat):** engine ChatGPT Web nhúng sẵn (`/backend-api/f/conversation` + `/prepare`) kèm giải Sentinel PoW/Turnstile, `tls-client` (`Chrome_146`), kho tài khoản & nguồn đồng bộ CPA/Sub2API dùng SQLite (`<data_dir>/chatgpt/chatgpt.db`), PKCE OAuth (`auth.openai.com`), hỗ trợ proxy / FlareSolverr / `cf_clearance` thủ công, tự làm mới token nền, `/v1/models` + `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, mô phỏng gọi công cụ XML và ước lượng token `O200kBase` (chủ đích không tích hợp sinh ảnh và âm thanh).
- **Kiểm tra cập nhật nhận biết Fork (`GET /api/hub/updates`, `POST /api/hub/updates/check`):**
  - Theo dõi đồng thời 6 repo upstream (`jasonxu114514/opencode2api`, `basketikun/claude2api`, `peach0x33a/cmdcode2api`, `zexadev/gemini-web2api-go`, `orangeboyChen/codebuddy2api`, `basketikun/chatgpt2api`) và commit nhánh fork (`EmbeddedForkCommit` của `Thanhh2615/opencode2api`) không báo nhầm.
- **Sandbox Claude Web Mirror cô lập (`:8789`):**
  - Origin riêng cho `claude.ai` mirror và `uc.localhost`, nhúng iframe an toàn bằng launch ticket dùng 1 lần có hạn 60 giây (`/__hub_launch?ticket=...`), cookie `unified2api_mirror_session` HTTP-only, CSP `frame-ancestors`, chuẩn hóa `mergeProxyCookies`, kiểm tra phạm vi `/pool` và tùy chọn legacy `/v1/*`.

---

## Kiến trúc & Đồ thị phụ thuộc (DAG)

`unified2api` tuân thủ kiến trúc không chu trình nghiêm ngặt để thêm provider mới mà không phải sửa lõi Hub hay khung giao diện:

```mermaid
flowchart TD
    Main["cmd/unified2api"] --> Hub["internal/hub<br/>(Provider interfaces, Registry, ConfigStore, Auth, Keys, Router, Updates, Importer)"]
    Main --> OpenCode["internal/providers/opencode"]
    Main --> Claude["internal/providers/claude"]
    Main --> CommandCode["internal/providers/cmdcode"]
    Main --> Gemini["internal/providers/gemini"]
    Main --> CodeBuddy["internal/providers/codebuddy"]
    Main --> ChatGPT["internal/providers/chatgpt"]
    Main --> Web["web (go:embed all:dist)"]
    Hub --> BuildInfo["internal/buildinfo"]
    Hub --> FSUtil["internal/fsutil"]
    Hub --> Security["internal/security"]
    OpenCode --> FSUtil
    OpenCode --> Security
    Claude --> FSUtil
    Claude --> Security
    CommandCode --> FSUtil
    CommandCode --> Security
    Gemini --> FSUtil
    Gemini --> Security
    CodeBuddy --> FSUtil
    CodeBuddy --> Security
    ChatGPT --> FSUtil
    ChatGPT --> Security
```

`internal/hub` tuyệt đối không import `internal/providers/*`. Xem [docs/adding-a-provider.md](docs/adding-a-provider.md) để biết chi tiết hợp đồng Go và TypeScript khi tích hợp provider thứ ba.

---

## Khởi chạy nhanh

### 1. Chạy bằng bản build sẵn (không cần `git clone`, Go hay Node.js)

Tải bản binary Windows chính thức mới nhất từ GitHub Releases:

1. Tải `unified2api-windows-amd64.exe` và `SHA256SUMS.txt` tại [Releases](https://github.com/Thanhh2615/unified2api/releases/latest).
2. Kiểm tra mã băm SHA-256 trước khi chạy (PowerShell 5.1):

```powershell
$expected = (Get-Content .\SHA256SUMS.txt).Trim().Split()[0].ToLowerInvariant()
$actual = (Get-FileHash .\unified2api-windows-amd64.exe -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actual -ne $expected) { throw "Checksum mismatch: $actual != $expected" }
"SHA-256 OK: $actual"
```

3. Tạo `config.json` tối thiểu cạnh file thực thi (không cần clone repo):

```json
{
  "version": 1,
  "hub": {
    "data_dir": "./data",
    "gateway_listen": "127.0.0.1:8080",
    "webui_listen": "127.0.0.1:8081",
    "webui_enabled": true,
    "auth": {
      "username": "admin",
      "password": "DOI_MAT_KHAU_MANH_CUA_BAN",
      "session_ttl_minutes": 720
    }
  },
  "providers": {}
}
```

4. Khởi chạy `unified2api-windows-amd64.exe -config .\config.json` rồi mở `http://127.0.0.1:8081` để cấu hình provider, API key và proxy trực tiếp trên WebUI.

5. **Cập nhật & cờ CLI:**
   - **Trên WebUI:** bấm nút Cập nhật ở thanh tiện ích trên cùng (bản production kiểm tra GitHub Releases và hỗ trợ tự cập nhật Windows 1 chạm có xác minh SHA-256 qua `POST /api/hub/updates/apply`).
   - **Kiểm tra bằng CLI:** `.\unified2api-windows-amd64.exe -config .\config.json -check-update`
   - **Cập nhật bằng CLI (Windows):** `.\unified2api-windows-amd64.exe -config .\config.json -update` (tải về, xác minh SHA-256, thay binary nguyên tử rồi thoát; khởi động lại tiến trình hoặc để PM2/systemd tự khởi động lại). Các nền tảng khác nhận hướng dẫn cập nhật thủ công.
   - Hai cờ CLI không dùng chung và chỉ chạy ở kênh `production`. Nếu kênh hiện tại là `dev`, thêm `-release-channel production` để chủ động chọn bản phát hành. Không bắt buộc có tệp cấu hình; nếu có thì chỉ đọc cài đặt cập nhật, không chạy import hay ghi lại mật khẩu. `-check-update` không tạo thư mục dữ liệu hoặc thay binary.

### 2. Build từ mã nguồn

#### Yêu cầu khi build từ mã nguồn

- **Go 1.25+** (hoặc Docker image `golang:1.25-alpine`)
- **Node.js 24+** (chỉ cần lúc build `web/dist`; khi chạy file nhị phân không cần Node.js)

<details open>
<summary><strong>Windows (PowerShell 5.1)</strong></summary>

```powershell
git clone https://github.com/Thanhh2615/unified2api.git
Set-Location unified2api

Push-Location .\web; npm ci; Pop-Location
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1 -Version v1.1.0 -Channel production

Copy-Item .\config.example.json .\config.json
# Sửa config.json: đổi mật khẩu hub.auth.password, bật webui_enabled nếu cần và điền cấu hình provider
.\unified2api.exe -config .\config.json
```

</details>

<details>
<summary><strong>Linux / macOS (Bash)</strong></summary>

```bash
git clone https://github.com/Thanhh2615/unified2api.git
cd unified2api

cd web
npm ci
npm run build
cd ..

CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X unified2api/internal/buildinfo.Version=v1.1.0 -X unified2api/internal/buildinfo.Channel=production" -o unified2api ./cmd/unified2api

cp config.example.json config.json
./unified2api -config config.json
```

</details>

### 3. Chạy bộ kiểm thử

```powershell
# Kiểm tra TypeScript + Vitest + Vite build
Set-Location .\web
npm run typecheck; if ($LASTEXITCODE -eq 0) { npm test }; if ($LASTEXITCODE -eq 0) { npm run build }
Set-Location ..

# Chạy Go tests (dùng Go 1.25 local hoặc tự fallback sang Docker golang:1.25-alpine)
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

### 4. Chạy bằng Docker Compose

Sử dụng [`Dockerfile`](Dockerfile) và [`compose.yaml`](compose.yaml):

```bash
mkdir -p data
cp config.example.json data/config.json
# Chỉnh data/config.json (đặt mật khẩu mạnh, bật WebUI và provider)
# Trên máy chủ Linux: thư mục ./data phải thuộc quyền ghi của user không phải root trong Dockerfile (UID 100 / GID 101)
sudo chown -R 100:101 data
# Cách thay thế không cần sudo trên host (khi đã có Docker):
# docker run --rm -v "$PWD/data:/data" alpine:3.21 chown -R 100:101 /data
docker compose up -d --build
docker compose logs -f
```

`compose.yaml` bind cổng host chặt chẽ về loopback (`127.0.0.1:8080`, `127.0.0.1:8081`, `127.0.0.1:8789`), mount `./data:/data`, chạy bằng user không phải root `unified2api` trên Alpine (UID `100` / GID `101`), cấu hình `stop_grace_period: 30s` để hoàn tất 15 giây xả kết nối HTTP gọn gàng và kiểm tra sức khỏe qua `http://127.0.0.1:8080/healthz`.

Khi cần công khai riêng gateway qua HTTPS — từ máy local bằng bảng tunnel tích hợp trong WebUI (Cloudflare Named/Quick, Tailscale Funnel, ngrok) hoặc từ VPS bằng lớp Caddy dựng qua Docker — hãy làm theo [`docs/PUBLISHING.md`](docs/PUBLISHING.md). Tài liệu này cũng nêu rõ listener nào bắt buộc giữ loopback và cách kiểm chứng SSE streaming từ đầu đến cuối.

---

## Cổng mặc định & Cờ dòng lệnh

| Thành phần | Cổng Production mặc định | Cổng Test song song | Ghi chú |
| --- | --- | --- | --- |
| Unified Gateway | `127.0.0.1:8080` | `127.0.0.1:18080` | `/v1/*`, `/<id>/v1/*`, `GET /healthz` |
| WebUI & Control Plane | `127.0.0.1:8081` | `127.0.0.1:18081` | Giao diện quản trị, `/api/hub/*`, `/api/providers/<id>/*` |
| Claude Mirror Sandbox | `127.0.0.1:8789` | `127.0.0.1:18789` | Origin cô lập khi bật Claude web mirror |

### Tham số CLI

| Cờ | Mặc định | Chức năng |
| --- | --- | --- |
| `-config` | `./config.json` | Đường dẫn tới tệp cấu hình `config.json` |
| `-gateway-listen` | `hub.gateway_listen` | Ghi đè địa chỉ lắng nghe gateway (`host:port`) |
| `-web-listen` | `hub.webui_listen` | Ghi đè địa chỉ lắng nghe WebUI (`host:port`) |
| `-mirror-listen` | theo config provider | Ghi đè địa chỉ lắng nghe Claude web mirror |
| `-import-opencode` | — | Nhập cấu hình & trạng thái từ thư mục dữ liệu `opencode2api` |
| `-import-claude` | — | Nhập cấu hình & SQLite state từ thư mục `claude2api` |
| `-import-cmdcode` | — | Nhập cấu hình & trạng thái `usage.json` từ thư mục `cmdcode2api` |
| `-import` | — | Cờ lặp lại `<provider_id>=<path>` để nhập provider tổng quát (ví dụ `-import cmdcode=<path>`) |
| `-import-force` | `false` | Cho phép ghi đè mục cấu hình provider đã có sẵn khi nhập |
| `-import-only` | `false` | Chạy nhập dữ liệu vào `config.json` / `hub.data_dir` rồi thoát ngay |
| `-release-channel` | `auto` | Ghi đè kênh cập nhật (`auto`, `dev`, `production`; biến môi trường `UNIFIED2API_CHANNEL`) |
| `-release-repo` | `Thanhh2615/unified2api` | Ghi đè repo GitHub phát hành dạng `owner/repo` (biến môi trường `UNIFIED2API_RELEASE_REPO`) |
| `-check-update` | `false` | Kiểm tra GitHub Release production mới nhất, in kết quả và thoát mà không thay đổi dữ liệu cục bộ |
| `-update [version]` | `false` | Xác minh SHA-256 và áp dụng bản production mới nhất trên Windows; có thể yêu cầu khớp phiên bản chỉ định |
| `-version` | `false` | In phiên bản nhúng sẵn và thoát |

---

## Tham chiếu API & Kết nối Client

Mọi route `/v1/*`, `/<provider>/v1/*` và các route công cụ web đều yêu cầu Hub API key đang bật (`sk-u2a-...`) gửi qua header `Authorization: Bearer ...` hoặc `x-api-key`. Khi dùng model dạng `<provider>/<model>` (ví dụ `claude/claude-sonnet-4-6`, `opencode/gpt-5` hoặc `cmdcode/deepseek/deepseek-v4-flash`) và bật `expose_prefixed_models`, request sẽ định tuyến thẳng tới provider đó (chỉ bóc đúng một tiền tố `<provider>/` ở đầu).

| Phương thức | Đường dẫn | Chức năng |
| --- | --- | --- |
| `GET` | `/v1/models` | Danh sách model hợp nhất từ các provider đang bật theo scope của API key |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions (JSON & SSE) |
| `POST` | `/v1/responses` | OpenAI Responses API (JSON & SSE) |
| `POST` | `/v1/messages` | Anthropic Messages API (JSON & SSE) |
| `POST` | `/v1/systemone` | Pass-through System One của OpenCode |
| `POST` | `/v1/messages/count_tokens` | Ước lượng token cục bộ cho client Anthropic (`{"input_tokens": N}`, xấp xỉ `cl100k_base`) |
| `POST` | `/v1/embeddings` | Embeddings chuẩn OpenAI trên các provider FreeKit (NVIDIA NIM, Cloudflare Workers AI); provider khác trả `501 embeddings_not_supported` |
| `POST` | `/v1/rerank` | Rerank kiểu Cohere (`query`, `documents`, `top_n`) trên NVIDIA NIM và Cloudflare Workers AI; provider khác trả `501 rerank_not_supported` |
| `GET` | `/v1/search` | Tìm kiếm web tích hợp sẵn (`q`, `max_results`, `allow_domain`, `block_domain`, `freshness`) theo `hub.search.order` (`gemini`, `brave`, `exa`, `tavily`); `503 search_disabled` / `search_unavailable` |
| `POST` | `/v1/fetch` | Tải nội dung trang có chặn SSRF (`{"url":"..."}`; chặn loopback, private, link-local, CGNAT và ULA, giới hạn 2 MiB) |
| `POST` | `/v1/mcp` | Endpoint JSON-RPC MCP (`initialize`, `tools/list`, `tools/call`) cung cấp `web_search` và `web_fetch` |
| `GET` | `/v1/dashboard/billing/subscription`, `/v1/dashboard/billing/usage` | Shim billing để dashboard của client OpenAI-compatible hiển thị gói nội bộ không giới hạn |
| `POST` | `/v1/web-search` | Cầu nối tìm kiếm web của Command Code (`ExtraGatewayRoutes`, yêu cầu scope `cmdcode`) |
| `POST` | `/v1/web-fetch` | Cầu nối tải nội dung trang web của Command Code (`ExtraGatewayRoutes`, yêu cầu scope `cmdcode`) |
| `*` | `/<provider>/v1/*` | Gọi trực tiếp từng provider (`/opencode/v1/...`, `/claude/v1/...`, `/cmdcode/v1/...`, `/gemini/v1/...`, `/codebuddy/v1/...`, `/chatgpt/v1/...`) |
| `GET` | `/healthz` | Kiểm tra sức khỏe Gateway không cần xác thực |

Công cụ web tích hợp sẵn là tùy chọn và dùng chung một khối cấu hình (`hub.search`): `enabled`, `order` (mảng `gemini`, `brave`, `exa`, `tavily`), `brave_key`, `exa_key`, `tavily_key` và `timeout_sec` (giới hạn `3`-`120`, mặc định `20`). Backend `gemini` dùng lại pool cookie Gemini và bị bỏ qua khi pool rỗng; `brave`, `exa`, `tavily` cần API key riêng. Các key được coi là bí mật: `security.Redactor` che khi ghi log và `GET /api/hub/settings` chỉ trả về `enabled`, `order`, `timeout_sec` cùng `has_brave_key` / `has_exa_key` / `has_tavily_key`.

- **OpenAI SDK / Codex CLI:** `OPENAI_BASE_URL=http://127.0.0.1:8080/v1`, `OPENAI_API_KEY=YOUR_HUB_API_KEY`
- **Anthropic SDK / Claude Code:** `ANTHROPIC_BASE_URL=http://127.0.0.1:8080`, `ANTHROPIC_API_KEY=YOUR_HUB_API_KEY`
- Với các model Claude hỗ trợ extended thinking, thêm hậu tố `-thinking` (ví dụ `claude-sonnet-4-6-thinking`).

<details>
<summary>Ví dụ gọi nhanh với <code>curl</code></summary>

```bash
# Lấy danh sách model hợp lệ theo scope của API key
curl http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer YOUR_HUB_API_KEY"

# OpenAI Chat Completions
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer YOUR_HUB_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"Trả lời OK."}],"stream":false}'

# OpenAI Responses API
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer YOUR_HUB_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude/claude-sonnet-4-6","input":"Trả lời OK."}'

# Anthropic Messages
curl http://127.0.0.1:8080/v1/messages \
  -H "x-api-key: YOUR_HUB_API_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude-sonnet-4-6","max_tokens":512,"messages":[{"role":"user","content":"Trả lời OK."}]}'
```

</details>

---

## Di trú dữ liệu an toàn & Kiểm thử song song

Bạn có thể nhập toàn bộ cấu hình và dữ liệu từ các dịch vụ `opencode2api`, `claude2api` và `cmdcode2api` đang chạy vào một thư mục cô lập (`.\data-test\`) mà không làm gián đoạn hệ thống hiện tại:

- **Snapshot SQLite WAL an toàn:** Bộ nhập Claude dùng `sqlite3` `VACUUM INTO` kết hợp `PRAGMA integrity_check` để sao lưu nhất quán ngay cả khi dịch vụ cũ đang ghi dữ liệu ở chế độ WAL.
- **Di trú YAML & Usage của Command Code:** Bộ nhập `cmdcode2api` (`-import-cmdcode <path>` hoặc `-import cmdcode=<path>`) đọc `config.yaml` mà không sửa thư mục nguồn và sao chép nguyên tử `usage.json` vào `<data_dir>\cmdcode\usage.json`.
- **Chống đụng cổng Live:** Script `scripts\run-test-instance.ps1` chặn hoàn toàn các cổng production (`8080`, `8081`, `8789`) và chạy bản thử nghiệm ở `18080`, `18081`, `18789`.

```powershell
.\unified2api.exe -config .\data-test\config.json `
  -import-opencode C:\path\to\opencode2api-data `
  -import-claude C:\path\to\claude2api-data `
  -import-cmdcode C:\path\to\cmdcode2api-data `
  -import-only

powershell -ExecutionPolicy Bypass -File .\scripts\run-test-instance.ps1 -ConfigPath .\data-test\config.json
```

Khi chuyển đổi chính thức sang PM2 sau khi tắt các tiến trình cũ, tham khảo mẫu cấu hình trong [`ecosystem.config.example.js`](ecosystem.config.example.js).

---

## Kênh cập nhật Dev / Production & Phát hành

`unified2api` tách biệt luồng cập nhật dành cho máy chủ repo (`dev`) và bản cài cho người dùng cuối (`production`):

- **Thứ tự ưu tiên xác định kênh:** `-release-channel` / `UNIFIED2API_CHANNEL` > `hub.updates.channel` > nhãn build (`buildinfo.Channel`) > `dev`. Bản build production không có cấu hình ghi đè sẽ chuyển về `dev` nếu tài khoản GitHub CLI đang dùng là chủ sở hữu `release_repo`. Ứng dụng đọc `hosts.yml` trước, không cần mạng; chỉ dùng `gh api user --jq .login` khi không có tài khoản cục bộ hoặc có token ghi đè.
- **Chế độ Dev (`channel=dev`):** giữ nguyên modal so sánh 6 repo upstream gốc (`GET /api/hub/updates`, `POST /api/hub/updates/check`) và chặn tự cập nhật (`403`).
- **Chế độ Production (`channel=production`):** kiểm tra bản GitHub Release chính thức mới nhất của `Thanhh2615/unified2api`, hiển thị số phiên bản thật trên sidebar, và hỗ trợ tải + xác minh SHA-256 + thay binary tự động trên Windows qua `POST /api/hub/updates/apply` (chỉ nhận HTTPS khớp tiền tố `https://github.com/<repo>/releases/download/` và chuyển hướng tới `objects.githubusercontent.com` / `release-assets.githubusercontent.com`, giới hạn 200 MiB, đổi tên nguyên tử có dự phòng `.old`, tự tắt tiến trình sạch và theo dõi `GET /api/hub/healthz` khi chạy dưới PM2/systemd/`UNIFIED2API_SUPERVISED=1`, hoặc thông báo khởi động lại thủ công khi chạy độc lập trên Windows). Môi trường Docker/Linux nhận hướng dẫn cập nhật thủ công.
- **Đóng gói và phát hành:**
  - Build bản production cục bộ: `powershell -File .\scripts\build.ps1 -Version v1.1.0 -Channel production`
  - Build Docker có stamp phiên bản: `docker build --build-arg VERSION=v1.1.0 --build-arg CHANNEL=production .`
  - Tự động phát hành GitHub Release: push tag semver `vX.Y.Z` (hoặc bản thử nghiệm `vX.Y.Z-alpha.N` / `-beta.N` / `-rc.N`, tự động gắn cờ prerelease và không đặt làm `latest`) sẽ kích hoạt [`.github/workflows/release.yml`](.github/workflows/release.yml) để kiểm thử & build ở job chỉ đọc (`contents: read`), tạo `unified2api-windows-amd64.exe` + `SHA256SUMS.txt` rồi phát hành ở job `publish` tách biệt. **Điểm chặn trước khi phát hành:** không push tag phát hành công khai hay phân phối binary công khai cho đến khi xử lý xong bản quyền upstream của `internal/providers/cmdcode` (`cmdcode2api`) — xem [`docs/PUBLISHING.md`](docs/PUBLISHING.md#8-publishing-a-new-release) và [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).

---

## Bảo mật & Giấy phép

- **Xác thực & CSP chặt chẽ:** Mật khẩu quản trị được băm Argon2id tự động khi khởi chạy lần đầu; phiên dùng cookie `HttpOnly; SameSite=Strict`, bảo vệ CSRF, kiểm tra `Origin`, rate limit đăng nhập và CSP `script-src 'self'`, `style-src 'self'`, không phụ thuộc CDN bên thứ ba.
- **Giấy phép & Ghi nhận bản quyền:** `unified2api` (với tư cách tác phẩm hợp nhất có nhúng `opencode2api`) được phát hành theo giấy phép **GNU General Public License v3.0 (GPL-3.0)** ([`LICENSE`](LICENSE)). Các thành phần gốc tách rời được và các thành phần upstream cấp phép MIT (`claude2api`, `ai-route`, `gemini-web2api-go`, `codebuddy2api`, `chatgpt2api`) vẫn giữ thông báo bản quyền MIT tương thích; bản phân phối hợp nhất tuân theo GPL-3.0.
- **Ngoại lệ & Điểm chặn phát hành (`cmdcode2api`):** `internal/providers/cmdcode` được chuyển thể từ [`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api) (phiên bản `v0.4.5`, commit `5477f94066b5d7c6acfa74d69a0b97f296bb9d27`; riêng `allowances.json` đồng bộ thêm từ `origin/chore/catalog` @ `88f3eaa`, `2026-12-28`), nơi repo upstream **không có tệp `LICENSE` hay mã SPDX** (mặc định bảo lưu mọi quyền bởi tác giả upstream). Do đó, **`internal/providers/cmdcode` bị loại trừ rõ ràng khỏi phạm vi cấp phép GPL-3.0 gốc**, chỉ giữ nguyên chức năng trong mã nguồn để nghiên cứu cá nhân và **chặn mọi đợt phân phối binary công khai** cho đến khi có giấy phép rõ ràng từ `peach0x33a` hoặc loại bỏ/viết lại thành phần này.
- Chi tiết đầy đủ về tất cả thành phần bên thứ ba — bao gồm **`opencode2api` (GPL-3.0, đã điều chỉnh vào 2026-12-08)**, **`claude2api` (MIT)**, **`ai-route` (MIT)**, **`cmdcode2api` (chưa có giấy phép upstream / bảo lưu mọi quyền, loại trừ khỏi GPL-3.0 gốc)**, **`gemini-web2api-go` (MIT)**, **`codebuddy2api` ([`orangeboyChen/codebuddy2api`](https://github.com/orangeboyChen/codebuddy2api) & [`maiphucgiang/codebuddy2api`](https://github.com/maiphucgiang/codebuddy2api), MIT)** và **`chatgpt2api` ([`basketikun/chatgpt2api`](https://github.com/basketikun/chatgpt2api), `v2.2.1`, commit `b35f9180e3802ff53d818fb5c861da0775462d4b`, MIT, bản chỉ text/chat)** — được ghi nhận minh bạch tại [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).
