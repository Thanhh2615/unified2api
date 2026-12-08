# unified2api

[English](README.md) | [Tiếng Việt](README.vi.md)

[![CI](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml/badge.svg)](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)
![Build](https://img.shields.io/badge/Binary-Single%20Static%20CGO__ENABLED%3D0-10B981)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

`unified2api` là một file thực thi Go tĩnh duy nhất (`CGO_ENABLED=0`) hợp nhất **OpenCode** ([`opencode2api`](https://github.com/jasonxu114514/opencode2api)) và **Claude** ([`claude2api`](https://github.com/basketikun/claude2api)) đằng sau một API gateway có thể mở rộng, một bảng điều khiển React 19 nhúng sẵn, một tệp cấu hình duy nhất (`config.json`), và một listener web mirror cô lập.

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
  - Hỗ trợ `POST /v1/chat/completions`, `POST /v1/responses`, `GET /v1/models` (chuẩn OpenAI), `POST /v1/messages` (chuẩn Anthropic), `POST /v1/systemone` (pass-through System One) và `GET /healthz`.
  - Thứ tự định tuyến rõ ràng: tiền tố tường minh (`/<id>/v1/*` hoặc `<id>/<model>`) -> luật glob trong `rules` -> danh sách `priority` (`HandlesModel`) -> `default_provider`, hỗ trợ tùy chọn `cross_failover` trước byte phản hồi đầu tiên và giới hạn `MaxBodyBytes` theo từng provider.
- **Hub API Key phân quyền sâu (`sk-u2a-...`):**
  - Phân quyền theo provider (`*`, `opencode`, `claude`) kèm so sánh constant-time và bộ đếm request theo từng provider.
  - Hỗ trợ phạm vi tài khoản & gói cước Claude v1.2.0 (`provider_scopes.claude.mode`: `all` | `accounts` | `plans`) với round-robin độc lập theo từng API key, không đuổi client hợp lệ ra khỏi phiên đang mở và lọc đồng bộ cả Gateway, `/v1/models`, Pool và Mirror.
- **Quản trị toàn diện cho OpenCode & Claude:**
  - **OpenCode (`opencode2api`):** Zen / Zen Go / Anonymous, Device OAuth (Go & Zen), proxy pool & WARP tunnel kèm sao chép proxy hàng loạt (tự động giải mã `user:pass` qua xác thực mật khẩu Hub và lọc riêng proxy kết nối tốt), cấu hình reasoning effort & protocol từng model, nhóm xoay vòng `sota` / `sweet`, nhật ký request ledger, live SSE log và ma trận chẩn đoán định tuyến.
  - **Claude (`claude2api`):** nhập hàng loạt `sessionKey`, chọn & sao chép tài khoản hàng loạt (email tức thì hoặc xuất `sessionKey` / `email|sessionKey` qua xác thực mật khẩu Hub), theo dõi gói cước & hạn mức (`5h` / `7d`), ước lượng token, chi tiết log gọi API, Playground đa lượt kèm ảnh & reasoning, cùng màn hình gộp **Web Mirror & Pool** trực quan.
- **Kiểm tra cập nhật nhận biết Fork (`GET /api/hub/updates`, `POST /api/hub/updates/check`):**
  - Theo dõi đồng thời upstream (`jasonxu114514/opencode2api`, `basketikun/claude2api`) và commit nhánh fork (`EmbeddedForkCommit` của `Thanhh2615/opencode2api`) không báo nhầm.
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
    Main --> Web["web (go:embed all:dist)"]
    Hub --> BuildInfo["internal/buildinfo"]
    Hub --> FSUtil["internal/fsutil"]
    Hub --> Security["internal/security"]
    OpenCode --> FSUtil
    OpenCode --> Security
    Claude --> FSUtil
    Claude --> Security
```

`internal/hub` tuyệt đối không import `internal/providers/*`. Xem [docs/adding-a-provider.md](docs/adding-a-provider.md) để biết chi tiết hợp đồng Go và TypeScript khi tích hợp provider thứ ba.

---

## Khởi chạy nhanh

### Yêu cầu khi build từ mã nguồn

- **Go 1.25+** (hoặc Docker image `golang:1.25-alpine`)
- **Node.js 24+** (chỉ cần lúc build `web/dist`; khi chạy file nhị phân không cần Node.js)

### 1. Build từ mã nguồn

<details open>
<summary><strong>Windows (PowerShell 5.1)</strong></summary>

```powershell
git clone https://github.com/Thanhh2615/unified2api.git
Set-Location unified2api

Push-Location .\web; npm ci; Pop-Location
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1 -Version v1.0.0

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

CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X unified2api/internal/buildinfo.Version=v1.0.0" -o unified2api ./cmd/unified2api

cp config.example.json config.json
./unified2api -config config.json
```

</details>

### 2. Chạy bộ kiểm thử

```powershell
# Kiểm tra TypeScript + Vitest + Vite build
Set-Location .\web
npm run typecheck; if ($LASTEXITCODE -eq 0) { npm test }; if ($LASTEXITCODE -eq 0) { npm run build }
Set-Location ..

# Chạy Go tests (dùng Go 1.25 local hoặc tự fallback sang Docker golang:1.25-alpine)
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

### 3. Chạy bằng Docker Compose

Sử dụng [`Dockerfile`](Dockerfile) và [`compose.yaml`](compose.yaml):

```bash
mkdir -p data
cp config.example.json data/config.json
# Chỉnh data/config.json (đặt mật khẩu mạnh, bật WebUI và provider)
docker compose up -d --build
docker compose logs -f
```

`compose.yaml` bind cổng host chặt chẽ về loopback (`127.0.0.1:8080`, `127.0.0.1:8081`, `127.0.0.1:8789`), mount `./data:/data`, chạy bằng user không phải root trên Alpine và kiểm tra sức khỏe qua `http://127.0.0.1:8080/healthz`.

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
| `-import` | — | Cờ lặp lại `<provider_id>=<path>` để nhập provider tổng quát |
| `-import-force` | `false` | Cho phép ghi đè mục cấu hình provider đã có sẵn khi nhập |
| `-import-only` | `false` | Chạy nhập dữ liệu vào `config.json` / `hub.data_dir` rồi thoát ngay |
| `-version` | `false` | In phiên bản nhúng sẵn và thoát |

---

## Tham chiếu API & Kết nối Client

Mọi route `/v1/*` và `/<provider>/v1/*` đều yêu cầu Hub API key đang bật (`sk-u2a-...`) gửi qua header `Authorization: Bearer ...` hoặc `x-api-key`. Khi dùng model dạng `<provider>/<model>` (ví dụ `claude/claude-sonnet-4-6` hoặc `opencode/gpt-5`) và bật `expose_prefixed_models`, request sẽ định tuyến thẳng tới provider đó.

| Phương thức | Đường dẫn | Chức năng |
| --- | --- | --- |
| `GET` | `/v1/models` | Danh sách model hợp nhất từ các provider đang bật theo scope của API key |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions (JSON & SSE) |
| `POST` | `/v1/responses` | OpenAI Responses API (JSON & SSE) |
| `POST` | `/v1/messages` | Anthropic Messages API (JSON & SSE) |
| `POST` | `/v1/systemone` | Pass-through System One của OpenCode |
| `*` | `/<provider>/v1/*` | Gọi trực tiếp từng provider (`/opencode/v1/...`, `/claude/v1/...`) |
| `GET` | `/healthz` | Kiểm tra sức khỏe Gateway không cần xác thực |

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

Bạn có thể nhập toàn bộ cấu hình và database SQLite từ hai dịch vụ `opencode2api` và `claude2api` đang chạy vào một thư mục cô lập (`.\data-test\`) mà không làm gián đoạn hệ thống hiện tại:

- **Snapshot SQLite WAL an toàn:** Bộ nhập Claude dùng `sqlite3` `VACUUM INTO` kết hợp `PRAGMA integrity_check` để sao lưu nhất quán ngay cả khi dịch vụ cũ đang ghi dữ liệu ở chế độ WAL.
- **Chống đụng cổng Live:** Script `scripts\run-test-instance.ps1` chặn hoàn toàn các cổng production (`8080`, `8081`, `8789`) và chạy bản thử nghiệm ở `18080`, `18081`, `18789`.

```powershell
.\unified2api.exe -config .\data-test\config.json `
  -import-opencode C:\path\to\opencode2api-data `
  -import-claude C:\path\to\claude2api-data `
  -import-only

powershell -ExecutionPolicy Bypass -File .\scripts\run-test-instance.ps1 -ConfigPath .\data-test\config.json
```

Khi chuyển đổi chính thức sang PM2 sau khi tắt các tiến trình cũ, tham khảo mẫu cấu hình trong [`ecosystem.config.example.js`](ecosystem.config.example.js).

---

## Bảo mật & Giấy phép

- **Xác thực & CSP chặt chẽ:** Mật khẩu quản trị được băm Argon2id tự động khi khởi chạy lần đầu; phiên dùng cookie `HttpOnly; SameSite=Strict`, bảo vệ CSRF, kiểm tra `Origin`, rate limit đăng nhập và CSP `script-src 'self'`, `style-src 'self'`, không phụ thuộc CDN bên thứ ba.
- **Giấy phép & Ghi nhận bản quyền:** `unified2api` phát hành theo giấy phép **MIT** ([`LICENSE`](LICENSE)). Thông tin chi tiết về các thành phần mã nguồn mở gốc — bao gồm **`opencode2api` (upstream GPL-3.0, đã được điều chỉnh cho Hub đa nhà cung cấp vào 2026-12-08)**, **`claude2api` (MIT)** và **`ai-route` (MIT)** — được ghi nhận minh bạch tại [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).
