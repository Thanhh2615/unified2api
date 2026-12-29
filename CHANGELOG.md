# Changelog

All notable changes to `unified2api` are documented in this file.

## v1.1.5 · 2026-12-29

### Added

- **Command Code `v0.4.5` & MOAT Controls (`peach0x33a/cmdcode2api` @ `5477f94`, catalog @ `88f3eaa`):**
  - Synced `internal/providers/cmdcode/app/allowances.json` from `origin/chore/catalog` (`captured: "2026-12-28"`).
  - Added global `moat_credits` mode (`off` | `on` | `passthrough`, defaulting to `"passthrough"` on both backend and frontend) on `ConfigPage`, per-account `MOAT` override badges and `quota.moat` summary, `MoatCredits` preservation in `importer.go`, billing-cycle `AccountUsageSection` (excluding cache tokens from all-time total), persistent `cycleSourceById`/`historyOpenById` state, and mobile Overview → Accounts deep-link.
- **ChatGPT `v2.2.1` Cooldowns, Explicit Memory & Batch Actions (`basketikun/chatgpt2api` @ `b35f918`):**
  - Added persistent SQLite `cooldown_until`/`cooldown_reason` columns with startup `RecoverLegacyRateLimitedAccounts`, `POST /accounts/{id}/cooldown/clear`, `Retry-After` / JSON reset / inline SSE rate-limit classification, `403` vs `429 + Retry-After` vs `400` gateway semantics, and deferred SSE headers until the first token.
  - Added explicit `Query memory` (removing automatic `GET /memory` on mount/selection), independent `Clear conversations`, cooldown clear UI, trailing reload queueing via `reloadQueuedRef`, `memoryRequestSeq` staleness guard on `PUT /memory`, `visibilitychange` refresh (guarded when `document` is undefined), and multi-select batch enable/disable memory & clear conversations with progress and retry-failed controls.
  - Added lowercase-deduplicated `plans` scope normalization in `internal/hub/keys.go` and `self_serve_business_prolite` (`Business Pro Lite`) preset/label in Hub key scopes.
- **Browser Bridge Health Check & MV3 Extension Localization:**
  - Added `POST /api/hub/bridge/health` and bearer-only health verification with strict loopback/Origin checks (`internal/hub/admin.go`, `internal/hub/bridge.go`), MV3 extension `i18n.js`, and popup UI restyle (`extension/`).
- **Collapsed Sidebar Group Toggle (`web/src/components/TopNav.tsx`, `web/src/lib/sidebarGroups.ts`):**
  - Supported opening and toggling active provider groups directly inside the collapsed sidebar rail with unit tests.

### Fixed

- **CodeBuddy `v1.4.3` Metadata & Selective `maiphucgiang/codebuddy2api` (`v1.5.8–v1.5.12`) Reliability Ports:**
  - Updated `orangeboyChen/codebuddy2api` embedded commit to `ef64ce874bfbf9df7746c41d7a87a6cf2d709c18` and refreshed stale `gemini` (`v4.37.0`) documentation references.
  - Ported assistant `reasoning_content` → `reasoning` backfill, `kimi-k3.2-flash` empty-history cleanup (rejecting all-empty post-cleanup history with HTTP `400`), empty text-block omission beside images in Responses/Anthropic adapters, and finite/malformed billing number validation in `quota.go`.
- **Command Code Pool & Routing Eligibility:**
  - Switched `AccountAvailableModels` to `AccountEligibleForModelRouting`, kept `ModelAllowedForQuota` compatible with standalone inactive-status checks, and made `PoolUnionModels` fail closed (`map[string]bool{}`) when all synced accounts are inactive zero-credit non-MOAT (returning `nil` only before quota info is synced).
- **ChatGPT Engine Hardening:**
  - Narrowed `isRateLimitMarker` to reject non-rate-limit substrings such as `context_length_exceeded` and `14290` (matching `429` only as a standalone numeric token), serialized DB-first cooldown writes without clobbering longer active `cooldown_reason`, counted RAM-only cooling accounts in `Stats()`, guarded empty-email 401 refresh in `withAccountBackend`, skipped cooling accounts in round-robin `planSync`, surfaced `min(retryWait, d)` in `effectiveRateLimitWait`, logged `ClearCooldownCtx` errors on re-enable PATCH, and moved `await load()` into `finally` across account actions.
- **Shared SSRF Hardening (`internal/webtools/fetch.go`):**
  - Replaced `isBlockedIP` with `net/netip` checks covering all 17 upstream `a01bb3e` IANA non-public ranges (NAT64, SIIT, TEST-NET, etc.) plus Teredo (`2001::/32`) and 6to4 (`2002::/16`).
- **Log Stream Cursor Reset & Bounded Replay (`opencode`, `freekit`):**
  - Added `LatestSequence()` and `normalizeLogAfter()` emitting an SSE `reset` event when a reconnecting cursor exceeds the restarted broker sequence, bounded initial `after=0` replay to 500 events, and updated `UnifiedLogsPage`/`diagnosticLogs`/`logStore` tests.

## v1.1.4 · 2026-12-18

### Added

- **CodeBuddy Quick Appeal Shortcut & Resilience Hardening (`d5b7c51`):**
  - Added `POST /accounts/{id}/appeal` supporting multipart `/v2/feedback` submission (with `/portal/feedback` fallback), best-effort Tencent Cloud SSO jump URL generation, and localized support email / portal fallbacks (`internal/providers/codebuddy/app/appeal.go`).
  - Added shared `CodeBuddyAppealModal` and `restricted` status UI across both CodeBuddy Accounts and unified Pools Account views (`web/src/providers/codebuddy/`, `web/src/providers/_shared/freekit/`), with safe URL scheme sanitization and dynamic `mailto:` drafts.
  - Added bounded TTL sticky session routing across chat and responses endpoints (`ExtractClientSessionKey`, `PickCandidatesForSession`, `BindSession`) plus inter-account batch jitter for quota refresh and scheduled/manual check-in flows.

### Fixed

- **CodeBuddy `403/11140` Quarantine & `429/6004` Backoff (`d5b7c51`):**
  - Detects and quarantines HTTP `403/11140` restricted accounts with automatic failover while preserving restriction status across catalog probes and non-401 probe errors.
  - Honors upstream `resetAt` timestamps on `429/6004` rate limits instead of retrying on a fixed 60-second schedule.

### Changed

- **Admin Re-Auth Lockout Removal (`d856400`):**
  - Removed the shared 5-failure/5-minute `429` lockout across Hub and provider password re-verification endpoints while preserving Argon2id verification and `400`/`401`/`403` validation errors.
  - Added `VerifyAdminPasswordContext` with a dedicated `verifySlots` semaphore so concurrent re-auth requests honor cancellation and cannot starve login.
  - Updated hub and integration tests to assert no `429` lockout after repeated or concurrent wrong admin password attempts.

## v1.1.3 · 2026-12-17

### Added

- **Gemini Upstream `v4.36.0` Sync (`zexadev/gemini-web2api-go` @ `5403f8a`):**
  - **Client Thinking-Effort Routing (`#131`) & Anthropic Bridge Support:** reads `reasoning_effort` (OpenAI Chat), `reasoning.effort` (OpenAI Responses), `generationConfig.thinkingConfig.{thinkingLevel,thinkingBudget}` (Google Gemini native), and Anthropic `thinking` (`disabled` → `none`, `enabled` with `budget_tokens > 0` → `high`) in `anthropic_bridge.go` to switch between plain and `-thinking` model variants automatically without changing model names.
  - **Animated GIF Model (`gemini-gif`) & Async GIF Polling:** adds the `gemini-gif` model (`capability: "gif"`, classified under Media in `ModelsPage.tsx`), polls `hNvQHb` history for `GIF89a`/`GIF87a` artifacts, excludes `gemini-gif` from `temporary_chat`, fails fast when `gemini-image` turns into an async GIF under active `temporary_chat`, and prevents `mediaReply` from swallowing `MediaErr` when preamble text accompanies a failed GIF job.
  - **Image Fallback Text Models (`image_fallback_models`, `#134`, default off):** adds optional comma-separated text-model fallback for paid accounts when `gemini-image` hits upstream failure replies, with fail-closed `resolveTierProxyURL` / `accountIsPaid` proxy checks, intra-request `account_pacing` waiting (`waitForAccountPacing`), and full React WebUI exposure across `ConfigPage.tsx`, `types.ts` (32 runtime config keys), and VI/EN `i18n.ts`.
  - **Sync Script Protection:** updates `scripts/sync-gemini-upstream.ps1` to commit `5403f8a` and expands `$ProtectedFiles` to 23 locally adapted engine files so future upstream syncs preserve fail-closed proxy routing, anti-ban pacing, and English-only logs.

### Fixed

- **Command Code Upstream `v0.4.2` Alignment (`peach0x33a/cmdcode2api` @ `3a81ae3`):**
  - Bumps reported `x-command-code-version` from `1.95.0` to `1.96.2` to satisfy Command Code's upstream minimum CLI version requirement (`>= 1.96.0`).
  - Parses `upgrade_required` / `minVersion` (top-level, nested `error.minVersion`, and bare HTTP `426`), prevents pointless cross-account failover and false account failure increments on `426`/`403`/`400` `upgrade_required`, short-circuits `fetchQuotaSnapshot` at `/v1/whoami` without marking keys as rejected, and routes sanitized `[CmdCode] [WARN]` logs cleanly through `LogRing` (eliminating CR/LF log injection and duplicate 426 log lines across Chat, Responses, and Anthropic handlers).
- **Gemini Multi-Turn Tool-Call JSON Repair Retry (`#149`):** when `multi_turn` returns only an unparseable `tool_call` block, retries once on the same conversation with the post-repair JSON error detail (preserving `Reasoning`/`EmittedReasoning` and accumulating `TotalMs`) while respecting `PerAccountMinIntervalSec` via bounded `waitForAccountPacing` sleep.

## v1.1.2 · 2026-12-16

### Fixed

- **Complete VI / EN Localization Across Context Compression WebUI (`web/src/pages/compression/`, `web/src/i18n/`):**
  - Localized all 8 compression engine names & descriptions, 6 Output Style labels & descriptions, 3 built-in combo names & descriptions, 9 RTK filter categories, status/fidelity badges (`ĐANG BẬT`/`ĐANG TẮT`, `Nguyên vẹn`/`Rút gọn`), role labels, intensity levels, preserved-block kinds, and pipeline mode/source labels across both Vietnamese (`VI`) and English (`EN`), removing mixed-language parenthetical suffixes.
  - Added dedicated catalog localization (`web/src/pages/compression/catalogI18n.ts`) translating all **79/79 embedded Caveman rules** (49 EN + 30 VI), all **56/56 embedded RTK filters**, language-pack names (`Tiếng Anh`/`Tiếng Việt`), and rejection/skip/bypass reasons, with Vietnamese search support in `CavemanPanel` and `RtkPanel`.
  - Added automated Vitest catalog coverage test (`compressionDesignAndHelpers.test.ts`) verifying 100% Vietnamese translation coverage across every JSON file in `internal/compression/rules/*/*.json` and `internal/compression/rtk_filters/*.json`.

## v1.1.1 · 2026-12-16

### Added

- **Context Compression Pipeline (`internal/compression`, Hub & WebUI `#hub/compression`):** ported and hardened multi-engine context compression across OpenAI Chat, OpenAI Responses, and Anthropic Messages (disabled by default via `hub.compression.enabled = false`):
  - **8 Pure-Go RE2 Engines & 3 Built-In Presets:** `session-dedup`, `read-lifecycle`, `lite`, `rtk` (56 embedded RE2 filters, 12 structural renderers, redacted raw-output store, RTK TOML v1 validate/install, Discover & Learn), `headroom` (lossless JSON-array-to-TSV compaction), `tool-desc`, `caveman` (49 EN + 30 native VI rules + 6 bilingual Output Styles & `autoClarity`), and `aggressive`; seeded with `Safe Lossless`, `Coding Agent (RTK + Caveman)`, and `Maximum Savings` presets stored in SQLite WAL (`compression/telemetry.db` with in-memory combo cache).
  - **Safety Guardrails & Adaptive Context Budget:** `Preservation` (code fences, tables, URLs, paths, LaTeX, JSON/IDs, bounded/cached `regexp2` custom patterns), `RiskGate` (random-nonce secret masking with guaranteed restore), `FidelityGate` (lossy-step verification & rollback), `InflationGuard`, per-engine circuit breaker (single half-open probe), `LiveZone` prefix-freezing (automatically forced for Gemini multi-turn matching), and Adaptive Context Budget (`absolute`, `reserve-output`, `percentage` with automatic model context-window inference).
  - **Gateway, API Keys, Playground, Backup & 19 Admin APIs:** scoped exclusively to `/v1/chat/completions`, `/v1/responses`, `/v1/messages` (plus `/<provider>/v1/...`, inline `<provider>/<model>`, and per-candidate cross-failover); per-API-key compression overrides (`inherit`/`off`/`safe`/`combo`); Playground `compression_mode` & response metadata; portable backup whitelist for `compression/rtk/filters.{toml,json}` (excluding telemetry DB & raw outputs); and a single `Nén ngữ cảnh` tab inside `Hub tổng hợp` with 5 sub-tabs (`Cài đặt nén`, `Tổ hợp công cụ`, `Caveman`, `RTK`, `Studio & Thống kê`).
- **Configurable Admin Password Policy for Copying & Revealing Secrets:** added `hub.auth.require_reauth_for_reveal` (`*bool`, default `true` for backward compatibility) and `PUT /api/hub/auth/reveal-policy` (always requiring admin password verification with `403` on wrong credentials and zero session invalidation). Governs all 11 reveal/export endpoints (Hub API keys, Shared Pool Proxies, OpenRouter, Cloudflare, NVIDIA NIM, ChatGPT, Claude, Command Code, CodeBuddy, OpenCode) and all 10 WebUI secret-copy flows via fail-closed `SecurityPolicyProvider` with stale-tab recovery and a password-gated toggle in `Hub Settings -> Account`. Login, account password changes, policy toggles, and full server data export/import remain unconditionally password-protected.
- **Proxy Intelligence & Pool Diagnostics (`internal/proxyintel`):** added proxy egress IP/ASN/geo/cleanliness intelligence, CONNECT error diagnostics, shared pool & provider trash/restore workflows, and rich `ProxyIntelCells` tables across FreeKit, Gemini, and OpenCode.
- **All-9-Provider End-to-End Integration Suite (`internal/hub/all_providers_integration_test.go`):** verifies live Gateway compression, header hygiene, Adaptive Context Budget, non-inference route bypass, and secret reveal/export re-auth enforcement across all 9 providers (`opencode`, `claude`, `cmdcode`, `codebuddy`, `chatgpt`, `gemini`, `openrouter`, `cloudflare`, `nvidia-nim`).

### Fixed

- **Concurrent Re-Auth Rate-Limit TOCTOU (`internal/hub/auth.go`):** tracked `reauthInFlight` under lock in `AuthManager.VerifyAdminPasswordChecked` so concurrent brute-force bursts cannot exceed the 5-attempt window across `argonSlots`; replaced struct equality with `Username`/`PasswordHash` comparison when cloning `*bool` auth fields.
- **Gateway DoS, Header & Combo Safety (`internal/hub/router.go`, `internal/compression/`):** gated pre-compression body read headroom when compression is disabled by key/header, bounded concurrent compression executions with a fail-open semaphore, cleared `Transfer-Encoding` and internal `X-Unified2API-*` request headers before forwarding upstream, prevented deleting combos pinned to API keys (and failed closed Layer 3 lookups to `SafeLosslessPipeline`), and blocked exponential string-expansion bombs and oversized rule files in RTK custom `replace` filters.
- **Proxy Intel SSRF, Redaction & Probe Concurrency:** blocked link-local/cloud-metadata/unspecified/multicast targets in `proxyintel` dialers (preserving local loopback/LAN proxies), skipped non-public IPs during external IP enrichment, switched Gemini proxy masking to `security.ScrubURLCredentials` (fixing passwords containing `@`) with `Cache-Control: no-store` and `http.MaxBytesReader`, capped concurrent batch probes (`429`), enforced symlink containment and expanded URL/JWT/cookie/RiskGate-sentinel redaction on RTK raw outputs, and ignored `*.update.lock` runtime files.
- **Compression WebUI Polish:** toggling Caveman or RTK in their sub-tabs now clears `active_combo_id` cleanly (with inline notice when an active combo omits the engine), Studio Preview displays `preserved_blocks` with stale-drawer race protection, and `ProxyIntelCells`/pool badges suppress circular status dots per `DESIGN.md`.

## v1.1.0 · 2026-12-16

### Added

- **Dev / Production Update Channels & CLI Update Commands:** `internal/hub/channel.go` resolves `dev` vs `production` using flag/env, config, build stamp, then `dev`. For an unoverridden production build, owner detection reads GitHub CLI `hosts.yml` offline first and falls back to `gh api user --jq .login` if needed or when overridden by an environment token. `session` and `overview` report `channel`. The mutually exclusive `-check-update` and `-update` commands manage production GitHub Releases without booting providers or applying pending imports; checking needs no existing config and writes no local data.
- **GitHub Releases Update Checker & Windows Self-Update:** `UpdateService` abstracts dev upstream checking (`*UpdateChecker`) and production release checking (`*ReleaseUpdateChecker` against `Thanhh2615/unified2api`). `POST /api/hub/updates/apply` (CSRF + production-only) enforces `https://github.com/<repo>/releases/download/` on initial asset/checksum URLs and restricts redirects to `github.com`, `api.github.com`, `objects.githubusercontent.com`, and `release-assets.githubusercontent.com` (200 MiB cap), verifies SHA-256 fail-closed (`asset.digest` or `SHA256SUMS.txt`), guards against stale-process overwrites with an OS file lock plus immutable per-digest `<exe>.version-<sha256>` provenance markers, atomically swaps the Windows executable with `.old` rollback and startup cleanup, triggers graceful shutdown automatically when supervised (PM2/systemd/`UNIFIED2API_SUPERVISED=1`), and returns `restarting: false` (`reason: "manual_restart_required"`) for standalone Windows runs. Non-Windows/read-only runtimes return manual instructions.
- **Shared Re-Authentication Rate Limiting:** `AuthManager` enforces a unified 5-failure / 5-minute lockout (`429 rate_limited` + `Retry-After`) before Argon2id verification across Hub password-verification routes (`/api/hub/account`, `/api/hub/api-keys/{id}/reveal`, `/api/hub/pool/proxies/reveal`, `/api/hub/data/export`, `/api/hub/data/import`) and provider `/reveal` & `/export` endpoints.
- **Gemini Upstream `v4.35.0` Sync (`zexadev/gemini-web2api-go` @ `325faba`):** ported stream rewrite resynchronization (`stream_resync.go`), Google Workspace tier (`1007` → `inner[49]=0`, non-retry `BardErrorInfo 1061`), multi-turn `fail_count` reset, tool-budget prompt clarification, sentinel-alive `/app` redirect exemption & SIDCC dedup, `<Timeline>` / `<Image>` / `component_library` / `action_card_content` rendering, concurrent multi-attachment uploads & singleflight XSRF fetches, Responses tool-output image uploads & oldest-attachment trimming, plus `/quota`, `/cookies/check-all`, and `/cookies/dead` admin endpoints. Also aligned upstream version/commit metadata for CodeBuddy (`v1.4.3` @ `2e15ef2`) and ChatGPT (`v2.1.0` @ `4b99d64`).
- **Admin Health Probe & Production Update Modal:** `GET /api/hub/healthz` provides same-origin version/channel liveness for post-restart polling; `ReleaseUpdateModal` replaces `UpstreamUpdatesModal` on `production` builds (handling both supervised auto-restart polling and standalone manual-restart confirmation), alongside channel-aware Overview strip, Command Palette label, and Sidebar version badge tooltip.
- **Automated Release Workflow & Stamped Builds:** added `.github/workflows/release.yml` (triggered on `v*` tags) to build `unified2api-windows-amd64.exe` with `Version` + `Channel=production` ldflags and publish `SHA256SUMS.txt`; updated `scripts/build.ps1` (preserving positional `$Version`, `$Output`, `$Channel` order) and `Dockerfile` with `Channel` build stamping.
- **Unified Hub API Key Reveal with Admin Password:** added `POST /api/hub/api-keys/{id}/reveal` (`withCSRF`, admin password verification, `Cache-Control: no-store`) and a Copy API Key action in `ApiKeysPage` that prompts for the admin password before copying the raw key. Successful reveals are audited by key ID without logging credentials.
- **Two-Way Proxy Pool Sync with OpenCode:** added `POST /api/hub/pool/proxies/sync/from-opencode` and `POST /api/hub/pool/proxies/sync/to-opencode`, plus sync controls in both Shared Proxy Pool (`FreePoolPage`) and OpenCode Proxies panel (`ProxiesPanel`), along with pagination, search/filter tabs, and bulk utility actions on the shared proxy pool.
- **Unified Quick Endpoints Bar & Hub Logs Tab:** shared `HubQuickEndpointsBar` across Hub Overview and API Keys pages, and added a dedicated unified Logs tab (`nav.hub.logs`) aggregating logs across all providers.
- **OLED Theme Polish & Provider Branding:** refined OLED dark/light contrast tokens, crisp pixel-aligned provider marks/logos, idle dimming for inactive provider cards, drag-and-drop provider card reordering, and unified provider pool/mirror UI across Claude, Gemini, CodeBuddy, ChatGPT, OpenCode, Command Code, and FreeKit providers.

### Fixed

- **Cross-Provider Proxy Fail-Closed & Credential Scrubbing:** disabled `ForceAttemptHTTP2` on proxied transports across CodeBuddy, FreeKit, and Claude image downloads; replaced fail-open proxy parsing in Gemini (`failClosedProxyTransport`), ChatGPT (fail-closed `HTTPClient` + context-aware SOCKS5 dialer), and Claude (`NormalizeProxyURL` + scheme/host validation); wired `Runtime.ProxyClientFor` into OpenRouter OAuth exchange and Cloudflare account detection; moved `ScrubURLCredentials` into `internal/security` so transport errors preserve diagnostics without leaking embedded proxy credentials; canonicalized `socks5://` ≡ `socks5h://` matching and OpenCode sync deduplication without altering UI display schemes.
- **Shared Pool Concurrency & Reload Warnings:** serialized `sync/to-opencode`, `assign`, and OpenCode config/proxy writes under `poolUpdateMu`, and surfaced sanitized `pool_sync_warning` in `POST /api/hub/config/reload` responses and Hub Settings notifications.
- **Claude Quota >100% & Live Time-Based Reset Windows:** `formatClaudeQuotaWindow` caps active utilization display at `100%` with raw overage tooltip and resets expired windows (`nowMs >= resets_at`) to `0%` pending across `KeyDetailPane`, `UnifiedOverviewPage`, `AccountsPage`, `MirrorPage`, and `AccountDetailModal`, backed by live `useNowMs` deadline wakeups.
- **CodeBuddy SSE Passthrough Normalization:** `openai_chat_stream` now strips empty `delta.role`, normalizes `delta.tool_calls` (`index`, `type: "function"`), rewrites `finish_reason: "stop"` to `"tool_calls"` when tool calls were emitted, and emits a synthetic finish chunk before `[DONE]` if upstream closes without a finish reason.
- **Proxy Dropdown Formatting & Pool UI Layout:** proxy selectors in `KeyDetailPane` and `AccountsPage` now display formatted `masked_url`/protocol instead of raw URLs; shared pool layout keeps proxies full-height with cooldowns moved to the bottom-right.
- **README Pre-Built Binary Quickstart:** both `README.md` and `README.vi.md` now lead with pre-built release download, SHA-256 verification, minimal `config.json`, and CLI/WebUI update instructions without requiring `git clone`.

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
