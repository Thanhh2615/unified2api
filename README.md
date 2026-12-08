# unified2api

[English](README.md) | [Tiếng Việt](README.vi.md)

[![CI](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml/badge.svg)](https://github.com/Thanhh2615/unified2api/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)
![Build](https://img.shields.io/badge/Binary-Single%20Static%20CGO__ENABLED%3D0-10B981)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

`unified2api` is a single static Go binary (`CGO_ENABLED=0`) that unifies **OpenCode** ([`opencode2api`](https://github.com/jasonxu114514/opencode2api)) and **Claude** ([`claude2api`](https://github.com/basketikun/claude2api)) behind one extensible API gateway, one embedded React 19 control plane, one configuration file (`config.json`), and an isolated web mirror sandbox.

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
  - OpenAI-compatible `POST /v1/chat/completions`, `POST /v1/responses`, `GET /v1/models`, Anthropic-compatible `POST /v1/messages`, OpenCode native `POST /v1/systemone`, and open readiness probe `GET /healthz`.
  - Deterministic routing precedence: explicit provider prefix (`/<id>/v1/*` or `<id>/<model>`) -> ordered `rules` globs -> `priority` order (`HandlesModel`) -> `default_provider`, with optional pre-first-byte `cross_failover` and per-provider `MaxBodyBytes` limits.
- **Scoped Hub API Keys (`sk-u2a-...`):**
  - Provider-level scopes (`*`, `opencode`, `claude`) with constant-time comparison and per-provider request counters.
  - Claude v1.2.0 account and subscription-plan scoping (`provider_scopes.claude.mode`: `all` | `accounts` | `plans`) with independent per-key round-robin scheduling, non-eviction of active out-of-scope accounts, and SQLite pool/mirror filtering.
- **OpenCode & Claude Control Planes:**
  - **OpenCode (`opencode2api`):** Zen / Zen Go / Anonymous lanes, Go/Zen Device OAuth, proxy pool & WARP tunnel with bulk proxy copy (supporting password-verified raw credential reveal & healthy-only filtering), per-model reasoning effort & protocol overrides, `sota` / `sweet` rotation groups, request ledger, live SSE logs, and route diagnostics.
  - **Claude (`claude2api`):** batch `sessionKey` import, bulk account selection & copy (instant email list or password-verified `sessionKey` / `email|sessionKey` export), subscription plan & quota tracking (`5h` / `7d` windows), token estimation, detailed request logs, API Playground with image & thinking inspection, and a consolidated **Web Mirror & Pool** split workbench.
- **Fork-Aware Upstream Update Checker (`GET /api/hub/updates`, `POST /api/hub/updates/check`):**
  - Tracks both upstream repositories (`jasonxu114514/opencode2api`, `basketikun/claude2api`) and configured fork baselines (`EmbeddedForkCommit` on `Thanhh2615/opencode2api`) cleanly without false positives.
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
    Main --> Web["web (go:embed all:dist)"]
    Hub --> BuildInfo["internal/buildinfo"]
    Hub --> FSUtil["internal/fsutil"]
    Hub --> Security["internal/security"]
    OpenCode --> FSUtil
    OpenCode --> Security
    Claude --> FSUtil
    Claude --> Security
```

`internal/hub` never imports `internal/providers/*`. See [docs/adding-a-provider.md](docs/adding-a-provider.md) for the complete Go and React extension contract.

---

## Quickstart

### Prerequisites

- **Go 1.25+** (or Docker with `golang:1.25-alpine`)
- **Node.js 24+** (only required at build time to compile `web/dist`; not required at runtime)

### 1. Build from Source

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
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X unified2api/internal/buildinfo.Version=v1.0.0" -o unified2api ./cmd/unified2api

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
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1 -Version v1.0.0

Copy-Item .\config.example.json .\config.json
# Edit config.json: replace hub.auth.password, enable WebUI if desired, and configure providers
.\unified2api.exe -config .\config.json
```

</details>

### 2. Run Automated Tests

```powershell
# Frontend typecheck + Vitest suite + Vite production build
Set-Location .\web
npm run typecheck; if ($LASTEXITCODE -eq 0) { npm test }; if ($LASTEXITCODE -eq 0) { npm run build }
Set-Location ..

# Go vet & package test suite (uses local Go 1.25 or Docker golang:1.25-alpine)
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

### 3. Docker & Compose

Build and start using [`Dockerfile`](Dockerfile) and [`compose.yaml`](compose.yaml):

```bash
mkdir -p data
cp config.example.json data/config.json
# Edit data/config.json: set a strong hub.auth.password, hub.webui_enabled: true, and provider configs
docker compose up -d --build
docker compose logs -f
```

`compose.yaml` binds host ports strictly to loopback (`127.0.0.1:8080`, `127.0.0.1:8081`, `127.0.0.1:8789`), passes `-gateway-listen 0.0.0.0:8080`, `-web-listen 0.0.0.0:8081`, `-mirror-listen 0.0.0.0:8789`, runs as a non-root Alpine user, mounts `./data:/data`, and monitors `http://127.0.0.1:8080/healthz`.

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
| `-import` | — | Repeatable `<provider_id>=<path>` import specification |
| `-import-force` | `false` | Overwrite existing provider entries during import |
| `-import-only` | `false` | Execute migration into `config.json` / `hub.data_dir` and exit |
| `-version` | `false` | Print embedded version string and exit |

---

## Gateway API Reference & Client Integration

All `/v1/*` and `/<provider>/v1/*` inference routes require an enabled Hub API key (`sk-u2a-...`) supplied via `Authorization: Bearer ...` or `x-api-key`. Prefixing any model as `<provider>/<model>` (for example `claude/claude-sonnet-4-6` or `opencode/gpt-5`) forces routing to that provider when `expose_prefixed_models` is enabled.

| Method | Path | Behavior |
| --- | --- | --- |
| `GET` | `/v1/models` | Merged routable models across enabled providers allowed by the API key's scope |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions (JSON & SSE) |
| `POST` | `/v1/responses` | OpenAI Responses API (JSON & SSE) |
| `POST` | `/v1/messages` | Anthropic Messages API (JSON & SSE) |
| `POST` | `/v1/systemone` | OpenCode native System One pass-through |
| `*` | `/<provider>/v1/*` | Explicit provider-targeted routes (`/opencode/v1/...`, `/claude/v1/...`) |
| `GET` | `/healthz` | Unauthenticated readiness probe returning provider & gateway health |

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

You can import configuration and database state from running `opencode2api` and `claude2api` directories into an isolated directory (`.\data-test\`) without stopping or mutating live production processes:

- **Online WAL SQLite Safety:** Importing Claude's `app.db` executes SQLite `VACUUM INTO` followed by `PRAGMA integrity_check`, cleanly snapshotting active WAL transactions without locking live writers.
- **Port Collision Guard:** `scripts\run-test-instance.ps1` refuses to bind production ports (`8080`, `8081`, `8789`) and starts an isolated instance on `127.0.0.1:18080`, `127.0.0.1:18081`, and `127.0.0.1:18789`.

```powershell
# 1. Import legacy directories into isolated .\data-test\
.\unified2api.exe -config .\data-test\config.json `
  -import-opencode C:\path\to\opencode2api-data `
  -import-claude C:\path\to\claude2api-data `
  -import-only

# 2. Smoke-test side by side without affecting running services
powershell -ExecutionPolicy Bypass -File .\scripts\run-test-instance.ps1 -ConfigPath .\data-test\config.json
```

For production PM2 cutover after side-by-side verification and stopping legacy services, see [`ecosystem.config.example.js`](ecosystem.config.example.js).

---

## Security Model

- **Authentication & Sessions:** WebUI passwords are hashed with Argon2id on first boot; sessions use `HttpOnly; SameSite=Strict` cookies (`unified2api_session`), CSRF protection (`X-CSRF-Token`), `Origin` checks, and login rate limiting.
- **Strict Content-Security-Policy:** Embedded frontend serves zero external scripts/styles/CDNs with `default-src 'self'`, `script-src 'self'`, `style-src 'self'`, `frame-ancestors 'none'`, and controlled `frame-src` origins for the local mirror sandbox.
- **Secret Redaction & Key Isolation:** Hub API keys use constant-time comparison, scoped provider/account/plan filtering (fail-closed on invalid scope modes), and `security.Redactor` scrubbing across stdout and provider logs. Keep API and WebUI listeners bound to `127.0.0.1` for local use, or front with an authenticated HTTPS reverse proxy when exposing remotely.

---

## Licensing & Attributions

- `unified2api` is published under the **MIT License** — see [`LICENSE`](LICENSE).
- Third-party components and full upstream provenance — including **`opencode2api` (upstream GPL-3.0, modified & adapted 2026-12-08)**, **`claude2api` (MIT)**, and **`ai-route` (MIT)** — are documented transparently in [`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).
