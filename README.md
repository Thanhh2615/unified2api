# unified2api

[English](README.md) | [Tiếng Việt](README.vi.md)

[![CI](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml/badge.svg)](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)
![Build](https://img.shields.io/badge/Binary-Single%20Static%20CGO__ENABLED%3D0-10B981)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

`unified2api` is a single static Go binary (`CGO_ENABLED=0`) that unifies **OpenCode** ([`opencode2api`](https://github.com/jasonxu114514/opencode2api)), **Claude** ([`claude2api`](https://github.com/basketikun/claude2api)), **Command Code** ([`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api)), **Gemini** ([`gemini-web2api-go`](https://github.com/zexadev/gemini-web2api-go)), **CodeBuddy** ([`codebuddy2api`](https://github.com/orangeboyChen/codebuddy2api)), and **ChatGPT** ([`basketikun/chatgpt2api`](https://github.com/basketikun/chatgpt2api), text/chat-only) behind one extensible API gateway, one embedded React 19 control plane, one configuration file (`config.json`), and isolated web mirror sandboxes.

> [!WARNING]
> **Disclaimer:**
>
> This project is intended strictly for personal learning, protocol adaptation research, and non-commercial self-hosted workflows.
>
> - Do **not** use this project for commercial resale, arbitrage, automated abuse, or high-volume scraping that violates upstream Terms of Service.
> - You bear full responsibility for upstream account status, rate limits, bans, and local compliance.
> - Upstream web/API behavior, risk controls, and model availability may change without notice. Avoid testing with critical primary accounts.

---

## Core Capabilities

- **Single Static Binary + Embedded Control Plane:**
  - Go `1.25.0` backend with React 19 + TypeScript + Vite 6 + Tailwind v4 compiled into `web/dist` and embedded via `web/embed.go` (`//go:embed all:dist`), running with zero Node.js or external database dependencies.
  - Full-viewport workspace layout with a collapsible left sidebar, `44px` top utility bar, `Ctrl+K` / `Cmd+K` Command Palette, Light/Dark/System themes, and bilingual **English / Vietnamese (`EN | VI`)** localization.
- **Unified Multi-Provider Gateway (`:8080`):**
  - OpenAI-compatible `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/embeddings`, `POST /v1/rerank`, `GET /v1/models`, Anthropic-compatible `POST /v1/messages` and `POST /v1/messages/count_tokens`, OpenCode native `POST /v1/systemone`, Command Code web tools `POST /v1/web-search` and `POST /v1/web-fetch`, hosted web tools `GET /v1/search`, `POST /v1/fetch` and `POST /v1/mcp`, dashboard billing shims (`/v1/dashboard/billing/*`), and open readiness probe `GET /healthz`.
  - Deterministic routing precedence: explicit provider prefix (`/<id>/v1/*` or `<id>/<model>`) -> ordered `rules` globs -> `priority` order (`HandlesModel`) -> `default_provider`, with optional pre-first-byte `cross_failover` and per-provider `MaxBodyBytes` limits.
- **Scoped Hub API Keys (`sk-u2a-...`):**
  - Provider-level scopes (`*`, `opencode`, `claude`, `cmdcode`, `gemini`, `codebuddy`, `chatgpt`, `openrouter`, `cloudflare`, `nvidia-nim`) with constant-time comparison and per-provider request counters.
  - Account and subscription-plan/region sub-scoping (`provider_scopes.<provider>.mode`: `all` | `accounts` | `plans`): Claude (`provider_scopes.claude`) with independent per-key round-robin scheduling, non-eviction of active out-of-scope accounts, and SQLite pool/mirror filtering; Command Code (`provider_scopes.cmdcode`), CodeBuddy (`provider_scopes.codebuddy`, accounts + regions/plans `intl`/`cn`), and ChatGPT (`provider_scopes.chatgpt`, accounts + plans `free`/`plus`/`pro`/`team`) with fail-closed scoped routing and model filtering.
- **First-Class Provider Control Planes:**
  - **OpenCode (`opencode2api`):** Zen / Zen Go / Anonymous lanes, Go/Zen Device OAuth, proxy pool & WARP tunnel with bulk proxy copy (supporting password-verified raw credential reveal & healthy-only filtering), per-model reasoning effort & protocol overrides, `sota` / `sweet` rotation groups, request ledger, live SSE logs, and route diagnostics.
  - **Claude (`claude2api`):** batch `sessionKey` import, bulk account selection & copy (instant email list or password-verified `sessionKey` / `email|sessionKey` export), subscription plan & quota tracking (`5h` / `7d` windows), token estimation, detailed request logs, API Playground with image & thinking inspection, and a consolidated **Web Mirror & Pool** split workbench.
  - **Command Code (`cmdcode2api`):** multi-account rotation & cooldown (`429` cooldown, `pause_below_credits` auto-pause, auth-failure lockout), OAuth (loopback `127.0.0.1:5959-5968` & redirect callback URL completion), quota tracking (`5h` / `weekly` / `monthly`) & **Boosted USD Allowance** table, model catalog with ETag/`304` refresh & plan intersection, multi-protocol `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, web tools `/v1/web-search` & `/v1/web-fetch`, ZDR & sticky session affinity (`disable_session_identity`), live logs (`?after=SEQ`), Hub key account/plan sub-scoping (`provider_scopes.cmdcode`), and `-import-cmdcode` migration.
  - **CodeBuddy (`codebuddy2api`):** native Go dual-region provider supporting International (`www.codebuddy.ai` / `www.workbuddy.ai`) and China (`copilot.tencent.com` / `www.codebuddy.cn` / `www.workbuddy.cn`), CLI OAuth + `ck_` API keys + `.info`/JSON import, `/v1/models` + `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, thinking ladder, auto ephemeral `cache_control`, `11133` & coding-agent sanitization, quota & daily auto check-in, and server-side `web_search`/`web_fetch` loop backed by Hub web tools.
  - **ChatGPT (`chatgpt2api`, text/chat-only):** embedded ChatGPT Web engine (`/backend-api/f/conversation` + `/prepare`) with Sentinel PoW/Turnstile solving, `tls-client` (`Chrome_146`), SQLite account & CPA/Sub2API import-source store (`<data_dir>/chatgpt/chatgpt.db`), PKCE OAuth (`auth.openai.com`), proxy / FlareSolverr / manual `cf_clearance`, background token auto-refresh, `/v1/models` + `/v1/chat/completions` + `/v1/responses` + `/v1/messages`, XML tool simulation, and `O200kBase` token estimation (images and audio are intentionally omitted).
- **Fork-Aware Upstream Update Checker (`GET /api/hub/updates`, `POST /api/hub/updates/check`):**
  - Tracks all 6 upstream repositories (`jasonxu114514/opencode2api`, `basketikun/claude2api`, `peach0x33a/cmdcode2api`, `zexadev/gemini-web2api-go`, `orangeboyChen/codebuddy2api`, `basketikun/chatgpt2api`) and configured fork baselines (`EmbeddedForkCommit` on `Thanhh2615/opencode2api`) cleanly without false positives.
- **Isolated Claude Mirror Sandbox (`:8789`):**
  - Dedicated origin for the `claude.ai` mirror and `uc.localhost` sandbox embedded via iframe using 60-second single-use launch tickets (`/__hub_launch?ticket=...`), HTTP-only `unified2api_mirror_session` cookies, strict `frame-ancestors` CSP rules, `mergeProxyCookies` cookie stripping, and scope-checked `/pool` and optional legacy `/v1/*` endpoints.

---

## Architecture & Package DAG

`unified2api` enforces a strict acyclic dependency graph so additional providers can be added without modifying Hub core routing or UI shell code:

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

`internal/hub` never imports `internal/providers/*`. See [docs/adding-a-provider.md](docs/adding-a-provider.md) for the complete Go and React extension contract.

---

## Quickstart

### 1. Run Pre-Built Release (No `git clone`, Go, or Node.js Required)

Download the latest official Windows binary from GitHub Releases:

1. Download `unified2api-windows-amd64.exe` and `SHA256SUMS.txt` from [Releases](https://github.com/Thanhh2615/unified2api/releases/latest).
2. Verify the SHA-256 checksum before running (PowerShell 5.1):

```powershell
$expected = (Get-Content .\SHA256SUMS.txt).Trim().Split()[0].ToLowerInvariant()
$actual = (Get-FileHash .\unified2api-windows-amd64.exe -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actual -ne $expected) { throw "Checksum mismatch: $actual != $expected" }
"SHA-256 OK: $actual"
```

3. Create a minimal `config.json` next to the executable (no repo clone required):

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
      "password": "CHANGE_ME_STRONG_PASSWORD",
      "session_ttl_minutes": 720
    }
  },
  "providers": {}
}
```

4. Start `unified2api-windows-amd64.exe -config .\config.json` and open `http://127.0.0.1:8081`. Configure providers, API keys, and proxies directly in the WebUI.

5. **Updates & CLI flags:**
   - **WebUI:** open the Updates button in the top utility bar (production builds check GitHub Releases and support SHA-256 verified one-click Windows self-update via `POST /api/hub/updates/apply`).
   - **CLI check:** `.\unified2api-windows-amd64.exe -config .\config.json -check-update`
   - **CLI update (Windows):** `.\unified2api-windows-amd64.exe -config .\config.json -update` (downloads, verifies SHA-256, atomically swaps the executable, and exits; restart your process or let PM2/systemd restart it). Other platforms report manual update instructions.
   - The two CLI flags are mutually exclusive and use the `production` channel. If the resolved channel is `dev`, pass `-release-channel production` to opt in. The config may be absent; if present it is read for release settings without applying imports or migrating credentials. `-check-update` does not create a data directory or swap the executable.

### 2. Build from Source

#### Prerequisites

- **Go 1.25+** (or Docker with `golang:1.25-alpine`)
- **Node.js 24+** (only required at build time to compile `web/dist`; not required at runtime)

<details open>
<summary><strong>Linux / macOS (Bash)</strong></summary>

```bash
git clone https://github.com/Thanhh2615/unified2api.git
cd unified2api

# 1. Build embedded React dashboard
cd web
npm ci
npm run build
cd ..

# 2. Build static Go binary (CGO_ENABLED=0)
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X unified2api/internal/buildinfo.Version=v1.1.0 -X unified2api/internal/buildinfo.Channel=production" -o unified2api ./cmd/unified2api

# 3. Configure and start
cp config.example.json config.json
# Edit config.json: set hub.auth.password, set webui_enabled: true, and configure providers
./unified2api -config config.json
```

</details>

<details>
<summary><strong>Windows (PowerShell 5.1)</strong></summary>

```powershell
git clone https://github.com/Thanhh2615/unified2api.git
Set-Location unified2api

# Build frontend + static Windows binary (falls back to Docker golang:1.25-alpine if local go is absent)
Push-Location .\web; npm ci; Pop-Location
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1 -Version v1.1.0 -Channel production

Copy-Item .\config.example.json .\config.json
# Edit config.json: replace hub.auth.password, enable WebUI if desired, and configure providers
.\unified2api.exe -config .\config.json
```

</details>

### 3. Run Automated Tests

```powershell
# Frontend typecheck + Vitest suite + Vite production build
Set-Location .\web
npm run typecheck; if ($LASTEXITCODE -eq 0) { npm test }; if ($LASTEXITCODE -eq 0) { npm run build }
Set-Location ..

# Go vet & package test suite (uses local Go 1.25 or Docker golang:1.25-alpine)
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

### 4. Docker & Compose

Build and start using [`Dockerfile`](Dockerfile) and [`compose.yaml`](compose.yaml):

```bash
mkdir -p data
cp config.example.json data/config.json
# Edit data/config.json: set a strong hub.auth.password, hub.webui_enabled: true, and provider configs
# Linux hosts: ./data must be writable by the container's non-root Alpine user (UID 100 / GID 101 in Dockerfile)
sudo chown -R 100:101 data
# Portable alternative (no host sudo required when Docker is available):
# docker run --rm -v "$PWD/data:/data" alpine:3.21 chown -R 100:101 /data
docker compose up -d --build
docker compose logs -f
```

`compose.yaml` binds host ports strictly to loopback (`127.0.0.1:8080`, `127.0.0.1:8081`, `127.0.0.1:8789`), passes `-gateway-listen 0.0.0.0:8080`, `-web-listen 0.0.0.0:8081`, `-mirror-listen 0.0.0.0:8789`, runs as the non-root `unified2api` Alpine user (UID `100` / GID `101`), mounts `./data:/data`, sets `stop_grace_period: 30s` to let the 15s HTTP drain finish cleanly, and monitors `http://127.0.0.1:8080/healthz`.

To expose only the gateway over HTTPS — from a local machine through the built-in tunnel panel (Cloudflare Named/Quick, Tailscale Funnel, ngrok) or from a VPS through the Caddy Docker override — follow [`docs/PUBLISHING.md`](docs/PUBLISHING.md). It also lists which listeners must stay loopback-only and how to verify SSE streaming end to end.

---

## Configuration & Ports

Start from [`config.example.json`](config.example.json). Config files allow `//` and `/* ... */` JSONC comments; saving through the WebUI writes atomic formatted JSON back to disk and preserves Argon2id password hashes (`hub.auth.password_hash`).

| Surface | Production Default | Side-by-Side Test Port | Notes |
| --- | --- | --- | --- |
| Unified Gateway | `127.0.0.1:8080` | `127.0.0.1:18080` | `/v1/*`, `/<id>/v1/*`, `GET /healthz` |
| WebUI & Control Plane | `127.0.0.1:8081` | `127.0.0.1:18081` | Dashboard, `/api/hub/*`, `/api/providers/<id>/*` |
| Claude Mirror Sandbox | `127.0.0.1:8789` | `127.0.0.1:18789` | Isolated iframe origin when mirror is enabled |

### CLI Flags

| Flag | Default | Purpose |
| --- | --- | --- |
| `-config` | `./config.json` | Path to unified configuration file |
| `-gateway-listen` | `hub.gateway_listen` | Override gateway bind address (`host:port`) |
| `-web-listen` | `hub.webui_listen` | Override WebUI bind address (`host:port`) |
| `-mirror-listen` | provider setting | Override Claude mirror bind address (`host:port`) |
| `-import-opencode` | — | Import configuration & state from an `opencode2api` data directory |
| `-import-claude` | — | Import configuration & SQLite state from a `claude2api` directory |
| `-import-cmdcode` | — | Import configuration & `usage.json` state from a `cmdcode2api` directory |
| `-import` | — | Repeatable `<provider_id>=<path>` import specification (for example `-import cmdcode=<path>`) |
| `-import-force` | `false` | Overwrite existing provider entries during import |
| `-import-only` | `false` | Execute migration into `config.json` / `hub.data_dir` and exit |
| `-release-channel` | `auto` | Override update channel (`auto`, `dev`, `production`; env `UNIFIED2API_CHANNEL`) |
| `-release-repo` | `Thanhh2615/unified2api` | Override GitHub release repository `owner/repo` (env `UNIFIED2API_RELEASE_REPO`) |
| `-check-update` | `false` | Check latest production GitHub release without changing local state, print result, and exit |
| `-update [version]` | `false` | Verify SHA-256 and apply the latest production release on Windows, optionally requiring the given version |
| `-version` | `false` | Print embedded version string and exit |

### Local Run & Operations

The bundled [`unified2api.cmd`](unified2api.cmd) wrapper runs the binary with the right config automatically: it uses `data\config.json` when present (as in `ecosystem.config.js`), otherwise falls back to `config.json`, and forwards any extra flags.

```powershell
.\unified2api.cmd                 # start with the resolved config
.\unified2api.cmd -version        # print version and exit
.\unified2api.cmd -gateway-listen 127.0.0.1:18080
```

Add the repository folder to `PATH` if you want to run it as just `unified2api`.

PM2 (uses `ecosystem.config.js`, app name `Unified2API`):

```powershell
pm2 start .\ecosystem.config.js
pm2 restart Unified2API
pm2 stop Unified2API
pm2 logs Unified2API --lines 100
pm2 save
```

Direct foreground run (stop the PM2 app first, otherwise the ports are already bound):

```powershell
pm2 stop Unified2API
.\unified2api.exe -config .\data\config.json
```

Health check, WebUI, and port check:

```powershell
Invoke-WebRequest http://127.0.0.1:8080/healthz -UseBasicParsing
Start-Process http://127.0.0.1:8081        # WebUI & control plane
netstat -ano | findstr ":8080 :8081 :8789" # expected listeners
```

> [!NOTE]
> The default ports are `8080` (gateway `/v1/*`), `8081` (WebUI), and `8789` (Claude mirror). Keep both listeners bound to `127.0.0.1` for local use.

---

## Gateway API Reference & Client Integration

All `/v1/*`, `/<provider>/v1/*`, and provider web-tool routes require an enabled Hub API key (`sk-u2a-...`) supplied via `Authorization: Bearer ...` or `x-api-key`. Prefixing any model as `<provider>/<model>` (for example `claude/claude-sonnet-4-6`, `opencode/gpt-5`, or `cmdcode/deepseek/deepseek-v4-flash`) forces routing to that provider when `expose_prefixed_models` is enabled (stripping only the leading `<provider>/` prefix once).

| Method | Path | Behavior |
| --- | --- | --- |
| `GET` | `/v1/models` | Merged routable models across enabled providers allowed by the API key's scope |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions (JSON & SSE) |
| `POST` | `/v1/responses` | OpenAI Responses API (JSON & SSE) |
| `POST` | `/v1/messages` | Anthropic Messages API (JSON & SSE) |
| `POST` | `/v1/systemone` | OpenCode native System One pass-through |
| `POST` | `/v1/messages/count_tokens` | Local token estimate for Anthropic clients (`{"input_tokens": N}`, `cl100k_base` approximation) |
| `POST` | `/v1/embeddings` | OpenAI-compatible embeddings on FreeKit providers (NVIDIA NIM, Cloudflare Workers AI); other providers return `501 embeddings_not_supported` |
| `POST` | `/v1/rerank` | Cohere-style rerank (`query`, `documents`, `top_n`) on NVIDIA NIM and Cloudflare Workers AI; other providers return `501 rerank_not_supported` |
| `GET` | `/v1/search` | Hosted web search (`q`, `max_results`, `allow_domain`, `block_domain`, `freshness`) over `hub.search.order` (`gemini`, `brave`, `exa`, `tavily`); `503 search_disabled` / `search_unavailable` |
| `POST` | `/v1/fetch` | SSRF-guarded page fetch (`{"url":"..."}`; loopback, private, link-local, CGNAT and ULA targets blocked, 2 MiB body cap) |
| `POST` | `/v1/mcp` | MCP JSON-RPC endpoint (`initialize`, `tools/list`, `tools/call`) exposing `web_search` and `web_fetch` |
| `GET` | `/v1/dashboard/billing/subscription`, `/v1/dashboard/billing/usage` | Dashboard shims so OpenAI-compatible clients render an unlimited local plan |
| `POST` | `/v1/web-search` | Command Code web search bridge (`ExtraGatewayRoutes`, requires `cmdcode` scope) |
| `POST` | `/v1/web-fetch` | Command Code web page fetch bridge (`ExtraGatewayRoutes`, requires `cmdcode` scope) |
| `*` | `/<provider>/v1/*` | Explicit provider-targeted routes (`/opencode/v1/...`, `/claude/v1/...`, `/cmdcode/v1/...`, `/gemini/v1/...`, `/codebuddy/v1/...`, `/chatgpt/v1/...`) |
| `GET` | `/healthz` | Unauthenticated readiness probe returning provider & gateway health |

Hosted web tools are optional and share one config block (`hub.search`): `enabled`, `order` (array of `gemini`, `brave`, `exa`, `tavily`), `brave_key`, `exa_key`, `tavily_key`, and `timeout_sec` (clamped to `3`-`120`, default `20`). The `gemini` backend reuses the Gemini cookie pool and is skipped while that pool is empty; `brave`, `exa`, and `tavily` each require their own API key. Keys are treated as secrets: `security.Redactor` scrubs them from logs, and `GET /api/hub/settings` only reports `enabled`, `order`, `timeout_sec`, and `has_brave_key` / `has_exa_key` / `has_tavily_key`.

<details>
<summary><code>GET /v1/models</code> and <code>POST /v1/chat/completions</code> examples</summary>

```bash
curl http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer YOUR_HUB_API_KEY"

curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer YOUR_HUB_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "claude-sonnet-4-6",
    "messages": [{"role": "user", "content": "Reply with OK."}],
    "stream": false
  }'
```

</details>

<details>
<summary><code>POST /v1/responses</code> and <code>POST /v1/messages</code> examples</summary>

```bash
# OpenAI Responses API
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer YOUR_HUB_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude/claude-sonnet-4-6","input":"Reply with OK."}'

# Anthropic Messages API
curl http://127.0.0.1:8080/v1/messages \
  -H "x-api-key: YOUR_HUB_API_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude-sonnet-4-6","max_tokens":512,"messages":[{"role":"user","content":"Reply with OK."}]}'
```

</details>

### Client Configuration (Claude Code / Codex CLI / SDKs)

- **OpenAI SDK / Codex CLI:** `OPENAI_BASE_URL=http://127.0.0.1:8080/v1` and `OPENAI_API_KEY=YOUR_HUB_API_KEY`
- **Anthropic SDK / Claude Code:** `ANTHROPIC_BASE_URL=http://127.0.0.1:8080` and `ANTHROPIC_API_KEY=YOUR_HUB_API_KEY`
- Append `-thinking` to compatible Claude models (for example `claude-sonnet-4-6-thinking`) to enable extended thinking.

---

## Safe Live Migration & Side-by-Side Verification

You can import configuration and state from running `opencode2api`, `claude2api`, and `cmdcode2api` directories into an isolated directory (`.\data-test\`) without stopping or mutating live production processes:

- **Online WAL SQLite Safety:** Importing Claude's `app.db` executes SQLite `VACUUM INTO` followed by `PRAGMA integrity_check`, cleanly snapshotting active WAL transactions without locking live writers.
- **Command Code YAML & Usage Migration:** Importing `cmdcode2api` (`-import-cmdcode <path>` or `-import cmdcode=<path>`) reads `config.yaml` without mutating the source directory and atomically copies `usage.json` to `<data_dir>\cmdcode\usage.json`.
- **Port Collision Guard:** `scripts\run-test-instance.ps1` refuses to bind production ports (`8080`, `8081`, `8789`) and starts an isolated instance on `127.0.0.1:18080`, `127.0.0.1:18081`, and `127.0.0.1:18789`.

```powershell
# 1. Import legacy directories into isolated .\data-test\
.\unified2api.exe -config .\data-test\config.json `
  -import-opencode C:\path\to\opencode2api-data `
  -import-claude C:\path\to\claude2api-data `
  -import-cmdcode C:\path\to\cmdcode2api-data `
  -import-only

# 2. Smoke-test side by side without affecting running services
powershell -ExecutionPolicy Bypass -File .\scripts\run-test-instance.ps1 -ConfigPath .\data-test\config.json
```

For production PM2 cutover after side-by-side verification and stopping legacy services, see [`ecosystem.config.example.js`](ecosystem.config.example.js).

---

## Update Channels & Release Workflow

`unified2api` separates maintainer development updates from end-user production releases:

- **Channel resolution precedence:** `-release-channel` / `UNIFIED2API_CHANNEL` > `hub.updates.channel` > link-time build stamp (`buildinfo.Channel`) > `dev`. For a production build with no override, the app switches to `dev` if the active GitHub CLI login matches the `release_repo` owner. It reads `hosts.yml` offline first, then falls back to `gh api user --jq .login` when no local login is available or a token overrides it.
- **Dev channel (`channel=dev`):** keeps the 6-provider upstream repository comparison (`GET /api/hub/updates`, `POST /api/hub/updates/check`). Self-update apply is disabled (`403`).
- **Production channel (`channel=production`):** queries the latest official GitHub Release of `Thanhh2615/unified2api`, renders a dedicated release modal in the WebUI, and supports SHA-256 verified Windows self-update via `POST /api/hub/updates/apply` (HTTPS + `https://github.com/<repo>/releases/download/` initial URL prefix + `objects.githubusercontent.com` / `release-assets.githubusercontent.com` redirect allowlist, 200 MiB cap, atomic binary swap with `.old` rollback, automatic graceful shutdown + same-origin `GET /api/hub/healthz` polling under PM2/systemd/`UNIFIED2API_SUPERVISED=1`, or a manual-restart notice on standalone Windows runs). Docker and non-Windows runtimes receive manual update guidance.
- **Stamped release builds:**
  - Local Windows build: `powershell -File .\scripts\build.ps1 -Version v1.1.0 -Channel production`
  - Docker image: `docker build --build-arg VERSION=v1.1.0 --build-arg CHANNEL=production .`
  - Automated GitHub Releases: pushing a semver `vX.Y.Z` tag (or prerelease `vX.Y.Z-alpha.N` / `-beta.N` / `-rc.N`, automatically marked as a GitHub prerelease and excluded from `latest`) triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which verifies frontend/Go tests in a read-only build job, builds `unified2api-windows-amd64.exe` + `SHA256SUMS.txt`, and publishes the GitHub Release in an isolated publish job. **Pre-release blocker:** do not push public release tags / distribute public binaries until `internal/providers/cmdcode` (`cmdcode2api`) upstream licensing is resolved — see [`docs/PUBLISHING.md`](docs/PUBLISHING.md#8-publishing-a-new-release) and [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).

---

## Security Model

- **Authentication & Sessions:** WebUI passwords are hashed with Argon2id on first boot; sessions use `HttpOnly; SameSite=Strict` cookies (`unified2api_session`), CSRF protection (`X-CSRF-Token`), `Origin` checks, and login rate limiting.
- **Strict Content-Security-Policy:** Embedded frontend serves zero external scripts/styles/CDNs with `default-src 'self'`, `script-src 'self'`, `style-src 'self'`, `frame-ancestors 'none'`, and controlled `frame-src` origins for the local mirror sandbox.
- **Secret Redaction & Key Isolation:** Hub API keys use constant-time comparison, scoped provider/account/plan filtering (fail-closed on invalid scope modes), and `security.Redactor` scrubbing across stdout and provider logs. Keep API and WebUI listeners bound to `127.0.0.1` for local use, or front with an authenticated HTTPS reverse proxy when exposing remotely.

---

## Licensing & Attributions

- `unified2api` (as a combined work incorporating adapted `opencode2api`) is licensed under the **GNU General Public License v3.0 (GPL-3.0)** — see [`LICENSE`](LICENSE). Separable original components and MIT-licensed upstream subcomponents (`claude2api`, `ai-route`, `gemini-web2api-go`, `codebuddy2api`, `chatgpt2api`) retain their compatible MIT notices where separable; combined distributions are governed by GPL-3.0.
- **Exclusion & Pre-Release Blocker (`cmdcode2api`):** `internal/providers/cmdcode` is adapted from [`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api) (`v0.4.5`, commit `5477f94066b5d7c6acfa74d69a0b97f296bb9d27`; `allowances.json` synced from `origin/chore/catalog` @ `88f3eaa`, `2026-12-28`), which has **no `LICENSE` file or declared SPDX license** (all rights reserved upstream). `internal/providers/cmdcode` is **explicitly excluded from the root GPL-3.0 license grant** and remains functional in source for private study only; **public binary redistribution is blocked** until explicit upstream permission is obtained or `internal/providers/cmdcode` is removed/reimplemented.
- Full third-party notices and upstream provenance — including **`opencode2api` (GPL-3.0, modified & adapted 2026-12-08)**, **`claude2api` (MIT)**, **`ai-route` (MIT)**, **`cmdcode2api` (unlicensed / all rights reserved upstream, excluded from root GPL-3.0 grant)**, **`gemini-web2api-go` (MIT)**, **`codebuddy2api` ([`orangeboyChen/codebuddy2api`](https://github.com/orangeboyChen/codebuddy2api) & [`maiphucgiang/codebuddy2api`](https://github.com/maiphucgiang/codebuddy2api), MIT)**, and **`chatgpt2api` ([`basketikun/chatgpt2api`](https://github.com/basketikun/chatgpt2api), `v2.2.1`, commit `b35f9180e3802ff53d818fb5c861da0775462d4b`, MIT, text-only port)** — are documented transparently in [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).
