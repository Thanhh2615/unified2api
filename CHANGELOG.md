# Changelog

All notable changes to `unified2api` are documented in this file.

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
