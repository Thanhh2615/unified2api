# Third-Party Licenses and Attributions

This project (`unified2api`) as a combined work is licensed under the **GNU General Public License v3.0 (GPL-3.0)** ([`LICENSE`](LICENSE)), aligning the distributed repository and combined binary with the embedded GPL-3.0 `opencode2api` component. Separable original `unified2api` components and the MIT-licensed upstream components listed below remain under their respective compatible MIT terms where clearly separable, while combined distributions are governed by GPL-3.0.

> [!CAUTION]
> **Pre-Release Redistribution Blocker (`internal/providers/cmdcode`):**
> `internal/providers/cmdcode` is adapted from [`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api), whose upstream repository declares **no `LICENSE` file or SPDX identifier** (all rights reserved by the upstream author by default). Accordingly, **`internal/providers/cmdcode` is explicitly excluded from the root GPL-3.0 license grant**. It remains functional in source for local/private study, but **public binary distribution is blocked** until either explicit upstream license permission is obtained from `peach0x33a` or `internal/providers/cmdcode` is removed or cleanly reimplemented.

`unified2api` incorporates or adapts components from the following upstream projects:

---

## opencode2api

- Source: [`jasonxu114514/opencode2api`](https://github.com/jasonxu114514/opencode2api) and [`Thanhh2615/opencode2api`](https://github.com/Thanhh2615/opencode2api)
- Adapted location: `internal/providers/opencode`
- Upstream License: **GNU General Public License v3.0 (GPL-3.0)** — full text included in root [`LICENSE`](LICENSE) and available at <https://www.gnu.org/licenses/gpl-3.0.txt>
- Modification Notice (GPL-3.0 Section 5a): Modified and adapted for embedded multi-provider hub operation in `unified2api` (2026-12-08), including `Embedded` runtime hooks, `hub.ConfigStore` persistence, Hub redactor integration, and fork-aware update tracking.

---

## claude2api

- Source: [`basketikun/claude2api`](https://github.com/basketikun/claude2api)
- Adapted location: `internal/providers/claude`
- License: MIT

```text
MIT License

Copyright (c) 2026 basketikun

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

---

## ai-route (`internal/warp`)

- Source: [`github.com/sudogeeker/ai-route`](https://github.com/sudogeeker/ai-route) (`internal/warp`)
- Adapted location: `internal/providers/opencode/warp`
- License: MIT

---

## cmdcode2api

- Source: [`peach0x33a/cmdcode2api`](https://github.com/peach0x33a/cmdcode2api) (version `v0.4.5`, commit `5477f94066b5d7c6acfa74d69a0b97f296bb9d27`; `allowances.json` additionally synced from `origin/chore/catalog`, commit `88f3eaab4b2fb51c2e19411063c77b0f5c46b1eb`, captured `2026-12-28`)
- Adapted location: `internal/providers/cmdcode` (including `internal/providers/cmdcode/app/allowances.json`, vendored by upstream from `peach0x33a/commandcode-catalog`)
- Upstream License Status: **No license file or SPDX identifier declared (all rights reserved upstream; excluded from the root GPL-3.0 license grant).** At baseline commit `3a81ae3adf278b44df9bc321970615249ccfd916` (`v0.4.2`), the upstream repository contains no `LICENSE`, `COPYING`, or `NOTICE` file in its source tree, neither the `v0.4.4`→`v0.4.5` comparison nor `origin/chore/catalog` (`88f3eaa`) adds a license file, and the GitHub API does not report an SPDX license. `internal/providers/cmdcode` is **not** covered by `unified2api`'s root GPL-3.0 grant; it is kept functional in source for private/local reference only and acts as a **hard pre-release blocker** against public binary distribution until explicit written/SPDX license permission is granted by `peach0x33a` or the provider is removed/reimplemented cleanly.
- Modification Notice: Modified and adapted for embedded multi-provider hub operation in `unified2api` (2026-12-11, updated 2026-12-29), including:
  - Refactoring package-global state and working-directory files (`.oauth_state`, `.oauth_url`, `config.yaml`, `usage.json`, `log.SetOutput`, `os.Exit` / `signal.NotifyContext`) into an instance-isolated `Runtime` with atomic `<DataDir>/cmdcode/usage.json` persistence via `internal/fsutil`.
  - Integrating `hub.ConfigStore` persistence, `hub.SecretContributor` / `security.Redactor` global secret scrubbing, `hub.AdminDeps` (`VerifyPassword` for secret reveal and `RefreshSecrets`), `ExtraGatewayRoutes` (`/v1/web-search`, `/v1/web-fetch`), `UpstreamSourceProvider`, `UpstreamRepoProvider`, and CLI migration (`-import-cmdcode` / `-import cmdcode=<path>`, preserving `moat_credits`).
  - Adding multi-protocol bridges for OpenAI `POST /v1/responses` and Anthropic `POST /v1/messages` alongside `POST /v1/chat/completions`, plus fail-closed Hub API key `AccountScope` (`all` | `accounts` | `plans`, using `ActivePlanID()`) enforcement across models, inference, and web tools.
  - Fixing `PoolUnionModels` and routing eligibility so inactive subscriptions without spendable credits/MOAT do not leak premium models, fixing upstream streaming double usage recording, `TestAccount` model-count handling (`len(list.Items())`), and billing-cycle token usage tracking (all-time total excludes cache tokens), and replacing the standalone single-file WebUI with an integrated React 19 control plane (`web/src/providers/cmdcode/`) including global/per-account MOAT controls and mobile deep-links.

---

## gemini-web2api-go

- Source: [`zexadev/gemini-web2api-go`](https://github.com/zexadev/gemini-web2api-go) (version `v4.37.0`, commit `56db53eac3fb45d290db4ece3e99b3c0c4c86b1a`)
- Adapted location: `internal/providers/gemini/engine`
- License: MIT
- Modification Notice: Modified and adapted for embedded multi-provider hub operation in `unified2api` (2026-12-12), including:
  - Renaming `package app` to `package engine`, dropping the standalone `app.go` entrypoint and the embedded `admin_ui*` asset handlers.
  - SQLite-only persistence through `github.com/glebarez/go-sqlite` at `<DataDir>/gemini/gemini.db`, replacing the MySQL/PostgreSQL dialects and `os.Exit` calls with returned errors.
  - Adapting token counting to `github.com/tiktoken-go/tokenizer`, and adding a stop channel plus `sync.WaitGroup` so `Engine.Shutdown(ctx)` stops background goroutines and closes SQLite cleanly.
  - Adding `embedded.go`, which exposes `StartEmbedded`, `Shutdown`, `GatewayHandler`, `AdminHandler`, model/account/proxy/secret accessors, and rewrites stripped hub paths back to the upstream `/admin/api/*` handlers.

```text
MIT License

Copyright (c) 2026 gemini-web2api-go contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

---

## codebuddy2api

- Sources:
  - [`orangeboyChen/codebuddy2api`](https://github.com/orangeboyChen/codebuddy2api) (`v1.4.3`, commit `ef64ce874bfbf9df7746c41d7a87a6cf2d709c18`, MIT)
  - [`maiphucgiang/codebuddy2api`](https://github.com/maiphucgiang/codebuddy2api) (MIT; selective Go ports from `v1.5.8–v1.5.12`: `d123cf9`, `33cf6e5`, `ae69163`, `1fef0c7`, `aa5ba87`, `776a1b6`, `aa5250e`, `6fb08c8`, `2c07a81` — assistant reasoning backfill, `kimi-k3.2-flash` empty-history cleanup, empty image text-block omission, and finite/malformed billing number checks)
  - Protocol and prompt-sanitization patterns referenced from [`OmniRoute`](https://github.com/diegosouzapw/OmniRoute) (MIT)
- Adapted location: `internal/providers/codebuddy`
- License: MIT
- Modification Notice: Native Go port and adaptation for embedded multi-provider hub operation in `unified2api` (2026-12-13), including:
  - Full Go implementation supporting both International (`www.codebuddy.ai` / `www.workbuddy.ai`) and China (`copilot.tencent.com` / `www.codebuddy.cn` / `www.workbuddy.cn`) endpoints with CLI OAuth, `ck_` API keys, and `.info`/JSON credential import.
  - Multi-protocol translation for `/v1/models`, `/v1/chat/completions`, `/v1/responses`, and `/v1/messages`, thinking ladder normalization, automatic ephemeral `cache_control`, `11133` & coding-agent sanitization, quota and auto check-in, and server-side `web_search`/`web_fetch` loop wired to `hub.SearchService` and `internal/webtools.Fetcher`.
  - Fail-closed Hub API key `AccountScope` (`all` | `accounts` | `plans`), `security.Redactor` integration, `UpstreamSourceProvider`/`UpstreamRepoProvider`, and integrated React 19 control plane (`web/src/providers/codebuddy/`).

```text
MIT License

Copyright (c) 2026 orangeboyChen and codebuddy2api contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

---

## chatgpt2api

- Source: [`basketikun/chatgpt2api`](https://github.com/basketikun/chatgpt2api) (version `v2.2.1`, commit `b35f9180e3802ff53d818fb5c861da0775462d4b`)
- Adapted location: `internal/providers/chatgpt`
- License: MIT
- Modification Notice: Modified and adapted for embedded text/chat-only multi-provider hub operation in `unified2api` (2026-12-13, updated 2026-12-29), including:
  - Strictly text/chat-only scope (no image generation, gallery, WebDAV, audio/TTS, MySQL/PostgreSQL, or standalone HTML/iOS Safari popover fallback), supporting `/v1/models`, `/v1/chat/completions`, `/v1/responses`, and `/v1/messages` with XML tool-call simulation and `O200kBase` tiktoken usage estimation.
  - Embedded ChatGPT Web `/backend-api/f/conversation` & `/backend-api/f/conversation/prepare` engine with Sentinel PoW/Turnstile solving, `bogdanfinn/tls-client` (`Chrome_146`), proxy / FlareSolverr / manual `cf_clearance` support, PKCE OAuth (`auth.openai.com`), CPA & Sub2API batch import sources, serialized per-email OAuth refresh (with transient 5xx/429 cooldown and explicit `free` downgrade support), and low-noise background refresh with round-robin plan sync.
  - Persistent SQLite cooldowns (`cooldown_until`/`cooldown_reason` with legacy `rate_limited` recovery migration and `POST /accounts/{id}/cooldown/clear`), `Retry-After` / JSON reset / inline SSE rate-limit classification, `403` vs `429 + Retry-After` vs `400` gateway semantics with deferred SSE headers, explicit account memory query + independent clear conversations + batch UI operations, dynamic subscription plan scopes (including `self_serve_business_prolite`), and upstream `a01bb3e` IANA non-public IP SSRF hardening applied to shared `internal/webtools/fetch.go`.
  - SQLite-only persistence via `github.com/glebarez/go-sqlite` at `<DataDir>/chatgpt/chatgpt.db`, fail-closed Hub API key `AccountScope` (`all` | `accounts` | `plans`), `security.Redactor` integration, `UpstreamSourceProvider`/`UpstreamRepoProvider`, and integrated React 19 control plane (`web/src/providers/chatgpt/`).

```text
MIT License

Copyright (c) 2026 basketikun

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
