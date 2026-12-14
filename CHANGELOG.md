# Changelog

All notable changes to `unified2api` are documented in this file.

## Unreleased

### Added

- **Dev / Production Update Channels:** `internal/hub/channel.go` resolves `dev` vs `production` using precedence `-release-channel` / `UNIFIED2API_CHANNEL` > `hub.updates.channel` > `buildinfo.Channel` (with owner-workstation downgrade via authenticated `gh api user` login only) > `dev`. `session` and `overview` responses now report `channel`.
- **GitHub Releases Update Checker & Windows Self-Update:** `UpdateService` abstracts dev upstream checking (`*UpdateChecker`) and production release checking (`*ReleaseUpdateChecker` against `Thanhh2615/unified2api`). `POST /api/hub/updates/apply` (CSRF + production-only) enforces `https://github.com/<repo>/releases/download/` on initial asset/checksum URLs and restricts redirects to `github.com`, `api.github.com`, `objects.githubusercontent.com`, and `release-assets.githubusercontent.com` (200 MiB cap), verifies SHA-256 fail-closed (`asset.digest` or `SHA256SUMS.txt`), atomically swaps the Windows executable with `.old` rollback and startup cleanup, triggers graceful shutdown automatically when supervised (PM2/systemd/`UNIFIED2API_SUPERVISED=1`), and returns `restarting: false` (`reason: "manual_restart_required"`) for standalone Windows runs. Non-Windows/read-only runtimes return manual instructions.
- **Admin Health Probe & Production Update Modal:** `GET /api/hub/healthz` provides same-origin version/channel liveness for post-restart polling; `ReleaseUpdateModal` replaces `UpstreamUpdatesModal` on `production` builds (handling both supervised auto-restart polling and standalone manual-restart confirmation), alongside channel-aware Overview strip, Command Palette label, and Sidebar version badge tooltip.
- **Automated Release Workflow & Stamped Builds:** added `.github/workflows/release.yml` (triggered on `v*` tags) to build `unified2api-windows-amd64.exe` with `Version` + `Channel=production` ldflags and publish `SHA256SUMS.txt`; updated `scripts/build.ps1` (preserving positional `$Version`, `$Output`, `$Channel` order) and `Dockerfile` with `Channel` build stamping.

## v1.0.5 · 2026-12-12

### Fixed

- **Gemini Bridge Failure Is Now Actionable:** when the extension pushes a Gemini cookie that is stored but fails the `/app` probe, the bridge reported the engine's raw Chinese verdict (for example `cookie 无效：被重定向到登录页`) and the popup looked like nothing was saved. The response now says the cookie was saved and translates the probe verdict into a Vietnamese instruction: re-sign-in and push again, or bind a residential proxy to the account for login-redirect and `/sorry` rate-limit verdicts. Unknown verdicts keep the engine detail after the Vietnamese prefix.

### Notes

- The Gemini engine keeps its upstream wording internally; the translation happens at the bridge boundary where the browser extension reads it.
- No API shape change: `BridgeSyncResult` keeps `ok=false` + `status=failed` + `verified=false` for stored-but-unverified cookies, so auto-enable rules are unchanged.


## v1.0.4 · 2026-12-12

### Added

- **Gemini Joins Free & Mirror:** Gemini is no longer a standalone sidebar group. It now sits beside Claude, Groq, OpenRouter, Cloudflare, and NVIDIA NIM as a `FreeMirrorProviderId` peer, so its cookie pool participates in the shared Web Mirror tabs: Overview shows enabled/healthy cookie counts, Models lists the Gemini model surface, Keys lists cookie accounts as read-only rows (mutations stay in the Gemini Accounts page, one click away), Mirror embeds the Gemini chat, Config embeds the Gemini config, and Logs merge Gemini system logs into the shared stream.
- **Gemini Group Membership Contract:** `FREE_MIRROR_PROVIDER_IDS` gains `gemini` while `isFreeProviderId` still covers only the four freekit key providers, so key import, model sync, visibility toggles, bulk test, and delete-invalid never target Gemini. ImportKeysModal excludes Gemini by construction.

### Changed

- Gemini's own seven pages remain served at `#gemini/...` for cookie creation, proxy binding, and diagnostics.
- Unified Keys page hides the freekit-only actions on the Gemini tab (test-all, delete-invalid, export) and links to the Gemini Accounts page instead.
- Gemini cookie status (`enabled`/`disabled`) plus health (`ok`/`dead`/`unknown`) now drive the shared status tones instead of a nonexistent `active` literal, which also fixed a silent status roll-up bug on the unified Overview.


## v1.0.3 · 2026-12-12

### Fixed

- **OpenRouter Catalog Filter Wiring:** `FetchModels` passed the chat predicate as the free/pricing predicate, so non-text output models (music, speech, video, images) stayed in the catalog with `Free=false` instead of being removed. The free predicate now only sets `ModelEntry.Free`; the chat predicate governs membership.
- **NVIDIA NIM Classifiers:** Safety-guard, content-safety, and PII extraction models are excluded from the NIM chat catalog, matching the Groq and Cloudflare classifier rules.

## v1.0.2 · 2026-12-12

### Fixed

- **Keyless Model Catalog Sync:** `ProviderSpec.KeylessModels` marks providers whose `GET /models` endpoint is public (NVIDIA NIM, OpenRouter). Those catalogs now refresh with an empty `KeyConfig` even when the provider has no key and no `providers` entry in `config.json`, so the Web Mirror no longer shows only the 7 seeded NVIDIA defaults. The runtime starts background maintenance for a keyless spec unless the config entry is corrupt, and inference remains key-gated.
- **Chat-Only Catalogs:** Groq drops Prompt Guard and GPT-OSS Safeguard classifiers, Cloudflare Workers AI drops `guard` classifiers.

## v1.0.1 · 2026-12-12

### Added

- **Embeddings & Rerank:** Capability-routed `POST /v1/embeddings` (OpenAI shape) and `POST /v1/rerank` (Cohere shape) through the optional `hub.TaskAwareProvider` contract. NVIDIA NIM (`/embeddings`, `/reranking`) and Cloudflare Workers AI (`/ai/run/{model}`) implement both; every other provider returns `501 embeddings_not_supported` / `rerank_not_supported` instead of silently hitting an unrelated provider.
- **Model Task Metadata:** FreeKit catalog entries carry a `Task` (`chat`, `embedding`, `rerank`), `GET /v1/models` emits it, and Cloudflare Workers AI sync classifies models by task name instead of dropping every non-text entry.
- **Hosted Web Tools:** `GET /v1/search` with ordered failover across `gemini`, `brave`, `exa`, and `tavily` (`hub.search.*`), `POST /v1/fetch` with an SSRF-guarded dialer (public-IP-only, redirect re-validation, 2 MiB cap, HTML-to-text extraction), and `POST /v1/mcp` JSON-RPC (`initialize`, `tools/list`, `tools/call`) exposing `web_search` and `web_fetch`.
- **Client Compatibility:** `POST /v1/messages/count_tokens` local `cl100k_base` estimate, `/v1/dashboard/billing/subscription` and `/v1/dashboard/billing/usage` shims, Anthropic tool-schema normalization, tool-output truncation with head/tail preservation, and a Responses tool-item projection window.
- **Telemetry:** Cached prompt tokens are tracked per traffic bucket and surfaced as `cached_tokens` in the final SSE usage frame and as `OverviewSnapshot.CachedTokensLastHour`.
- **Admin UI:** Hub Settings gains a Hosted Web Search panel (enable switch, backend order, timeout, Brave/Exa/Tavily keys with delete actions). Keys are write-only; `GET /api/hub/settings` only returns `has_*_key` flags.

### Fixed

- 403 entitlement failures no longer count as authentication failures: `ErrClassForbidden` keeps accounts out of the auth-failure lockout while still applying cooldown, and sanitized 403s map to `permission_error`.
- Cloudflare Workers AI model sync no longer mixes image, ASR, or translation models into the chat catalog while keeping embedding and rerank entries.
- OpenAI SSE final usage now includes `prompt_tokens_details.cached_tokens`.

## v1.0.0 · 2026-12-08

### Added

- **Unified Single-Binary Architecture:** Merged `opencode2api` (`v1.5.2` + fork enhancements) and `claude2api` (`v1.2.0`) behind an acyclic `internal/hub` core and embedded React 19 dashboard (`//go:embed all:dist`).
- **Extensible Gateway (`:8080`):** OpenAI Chat Completions (`/v1/chat/completions`), OpenAI Responses (`/v1/responses`), Anthropic Messages (`/v1/messages`), System One pass-through (`/v1/systemone`), explicit provider paths (`/<id>/v1/*`), `<provider>/<model>` inline prefix routing, ordered glob routing rules, `priority` ordering, optional pre-first-byte `cross_failover`, and open `/healthz`.
- **Scoped Hub API Keys & Claude v1.2.0 Pool Isolation:** Hub `sk-u2a-...` keys with constant-time validation, per-provider usage counters, and Claude account/subscription-plan scoping (`all`, `accounts`, `plans`) with independent per-key round-robin scheduling and fail-closed validation.
- **Full-Viewport React 19 Dashboard (`:8081`):** Collapsible left sidebar, `44px` top utility bar, `Ctrl+K` Command Palette, Light/Dark/System themes, bilingual `vi` / `en` localization, Hub Overview/Keys/Playground/Access/Settings, bulk copy for OpenCode proxies (with password-verified raw credential reveal & healthy-only filtering) and Claude accounts (emails, `sessionKey`, or `email|sessionKey` via password-verified `POST /api/providers/claude/accounts/export`), consolidated Claude **Web Mirror & Pool** workbench, and full OpenCode operational suites.
- **Fork-Aware Upstream Update Checker:** Tracks both upstream releases/commits (`opencode2api`, `claude2api`) and configured fork baselines (`EmbeddedForkCommit`).
- **Isolated Claude Mirror Sandbox (`:8789`):** Dedicated iframe origin using 60-second single-use launch tickets, `frame-ancestors` CSP headers, `uc.localhost` sandbox handling, `mergeProxyCookies` cookie stripping, and scope-aware `/pool` and legacy `/v1/*` auth.
- **Safe Migration & Tooling:** CLI flags (`-import-opencode`, `-import-claude`, `-import`, `-import-only`) with online SQLite WAL `VACUUM INTO`, Docker + Compose support, Windows side-by-side test script (`scripts/run-test-instance.ps1`), and GitHub Actions CI.

### Security & Quality

- Argon2id admin password hashing, `HttpOnly; SameSite=Strict` session cookies, `X-CSRF-Token`, `Origin` verification, login rate limiting, strict JSONC config validation, and global `security.Redactor` log/config scrubbing.
- Hardened Claude mirror legacy API header conflict detection, Anthropic-formatted `401` errors on `/v1/messages`, and non-destructive Hub `provider_scopes` updates.
