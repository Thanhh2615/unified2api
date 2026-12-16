# Publishing the Gateway Publicly

`unified2api` runs three independent HTTP listeners. Only **one** of them is ever meant to face the internet: the API gateway. This guide covers the two supported ways to publish it — a **local machine with a built-in tunnel** (Path A, OmniRoute-style) and a **VPS with Docker + Caddy** (Path B) — plus the checks that prove nothing else leaked.

Both paths share one rule: the gateway always requires a valid Hub API key (`sk-u2a-...`), and the Admin WebUI and Claude mirror are never exposed.

---

## 1. Listener surface

| Listener | Config key / flag | Production default | Routes | Internet exposure |
| --- | --- | --- | --- | --- |
| Unified gateway | `hub.gateway_listen` / `-gateway-listen` | `127.0.0.1:8080` | `/v1/*`, `/<provider>/v1/*`, `GET /healthz` | **Public**, behind HTTPS + API key |
| Admin WebUI | `hub.webui_listen` / `-web-listen` | `127.0.0.1:8081` | Dashboard, `/api/hub/*`, `/api/providers/<id>/*` | **Never** — loopback or SSH tunnel only |
| Claude mirror | provider setting / `-mirror-listen` | `127.0.0.1:8789` | Isolated iframe sandbox origin | **Never** — loopback or SSH tunnel only |

Why it is shaped this way:

- The WebUI holds session cookies, provider credentials and raw request logs. A public admin surface would turn one stolen password into full provider takeover, so it stays loopback-bound by design.
- The mirror listener is a browser-facing sandbox origin; it has no business being reachable off-host.
- `GET /healthz` is the only unauthenticated gateway route and returns nothing but `{"status":"ok|degraded","version":"..."}` with `Cache-Control: no-store` — no provider names, account counts, ports or stats.

> [!IMPORTANT]
> A tunnel or reverse proxy must always target the **gateway** (`8080`), never `8081` or `8789`. The built-in tunnel supervisor derives its target server-side from the effective gateway address (normalizing `0.0.0.0`, `::` and empty hosts to `127.0.0.1`) and ignores any user-supplied target URL.

---

## 2. Before either path: create an API key

1. Start the service and open the WebUI at `http://127.0.0.1:8081`.
2. Go to **API Keys** and create a key — optionally scoped to specific providers, accounts or plans.
3. Copy the new key (`sk-u2a-...`) and store it securely. The list masks keys; to copy an existing key, use **Copy API Key** and confirm the Hub admin password.

Clients authenticate with either header:

```bash
-H "Authorization: Bearer sk-u2a-..."   # or -H "X-API-Key: sk-u2a-..."
```

The built-in tunnel refuses to start while **zero enabled keys** exist, because publishing a gateway that answers `401` to everyone is a foot-gun, not a feature. The start call then returns `400 no_enabled_api_keys`.

---

## 3. Path A — Local machine (Windows / macOS / Linux)

This is the fastest route: the service keeps running on `127.0.0.1:8080` exactly as it does today, and a supervised tunnel process gives it a public HTTPS URL with real streaming.

```
Client ──HTTPS──> Cloudflare / Tailscale / ngrok edge ──> 127.0.0.1:8080 (gateway)
                                                          127.0.0.1:8081 (WebUI, never tunneled)
                                                          127.0.0.1:8789 (mirror, never tunneled)
```

### 3.1 Open the panel

WebUI → **Settings** → **Public API**. The panel shows:

- the current **Public Gateway URL** (manual override, see §3.5);
- backend selection with an SSE badge per backend and install status of the local binary (with an official download link when it is missing);
- masked token fields with a clear button;
- Start / Stop, live public URL and a copy bar for the `/v1` base URL;
- a warning when no API key is enabled yet, linking to **API Keys**.

### 3.2 Pick a backend

| Backend | Public host | TLS | SSE `stream: true` | Stability | Notes |
| --- | --- | --- | --- | --- | --- |
| **Cloudflare Named Tunnel** *(recommended)* | your own domain | Cloudflare edge | ✅ | Stable | Free, permanent hostname, no rotating URL. Needs a Cloudflare-managed zone. |
| **Tailscale Funnel** | `<node>.<tailnet>.ts.net` | Tailscale-issued | ✅ | Stable | Free, private tailnet plus public funnel for one port. No domain purchase. |
| **ngrok** | `*.ngrok-free.app` or reserved domain | ngrok edge | ✅ | Stable | Free tier adds a browser interstitial to HTML requests and limits concurrent sessions; a reserved domain gives a stable URL. |
| **Cloudflare Quick Tunnel** | random `*.trycloudflare.com` | Cloudflare edge | ❌ | Ephemeral | **Development only.** Cloudflare's Quick Tunnel docs exclude streaming/server-sent events, so `stream: true` responses are buffered or cut off. The panel reports `sse_supported: false` and warns explicitly. |

Use Named Tunnel, Tailscale Funnel or ngrok whenever you need token-by-token streaming. Quick Tunnel is fine for a one-off `curl` of a non-streaming completion.

### 3.3 Cloudflare Named Tunnel

Once, on the machine that will host the tunnel:

```bash
cloudflared tunnel login
cloudflared tunnel create unified2api
cloudflared tunnel route dns unified2api api.example.com
```

Then, in the panel, choose **Cloudflare → Named tunnel** and provide **either**:

- the **tunnel token** (Cloudflare dashboard → your tunnel → *Install connector*), plus the **hostname** `api.example.com`; or
- the path to the generated **`config.yml`**, plus the hostname (a `hostname:` entry is used when the field is left empty).

Start the tunnel. The panel reports `running` with public URL `https://api.example.com` and `sse_supported: true`.

### 3.4 Tailscale Funnel and ngrok

```bash
# Tailscale: enable Funnel for this node once (ACL / admin console), then:
tailscale funnel --bg 8080

# ngrok: authenticate once, then:
ngrok http http://127.0.0.1:8080 --log stdout --log-format json
```

The panel drives the same binaries itself — `tailscale funnel --bg <port>` (and `funnel --bg off` on stop), `ngrok http <addr> --log stdout --log-format json`, with an optional reserved `--url` domain. You only need the manual commands to pre-authorize the machine.

### 3.5 Setting the public URL manually

If you front the gateway with something `unified2api` does not supervise (your own nginx, a corporate ingress, a Cloudflare dashboard-managed tunnel), paste the origin into **Settings → Public API → Public Gateway URL**. It is stored as `hub.public_gateway_url`, validated as a bare `scheme://host[:port]` origin (no path, no credentials, no query), and applied **without a restart**.

The WebUI prefers, in order: the active tunnel URL → `hub.public_gateway_url` → the local gateway listen address. Every copied base URL, snippet and `curl` example follows that precedence, so the dashboard never shows `localhost` once the gateway is published.

### 3.6 Operational notes

- **Secrets stay out of argv.** The Cloudflare token and ngrok authtoken reach the child process only through `TUNNEL_TOKEN` / `NGROK_AUTHTOKEN` environment variables within a whitelisted environment (no `sh -c`, no `cmd /c`), and the log redactor scrubs them from API responses and logs. `GET /api/hub/tunnel` reports only `has_cloudflare_token` / `has_ngrok_authtoken`.
- **Readiness is bounded.** If the backend does not report a URL within 20 seconds, the child is killed and the status becomes `phase: "error"` with a redacted `last_error`.
- **Shutdown is clean.** Stopping the tunnel, or exiting `unified2api` (SIGINT/SIGTERM), terminates the backend process — no orphan `cloudflared`/`ngrok` holding the port.
- **Only the gateway is tunneled.** There is no supported configuration in which a tunnel points at `8081` or `8789`.

---

## 4. Path B — VPS / self-hosted Docker with Caddy

Use this when you want your own server, your own certificate and no third-party tunnel account. Compose starts the base service plus a Caddy edge that reverse-proxies **only** `unified2api:8080`.

```
Client ──HTTPS(443)──> caddy (gateway-proxy) ──bridge net──> unified2api:8080
                              ▲                                     │
                         80/443 public                    127.0.0.1:8081 WebUI (SSH tunnel only)
                                                             127.0.0.1:8789 mirror (SSH tunnel only)
```

### 4.1 Prerequisites

- A Linux host (or Docker Desktop) with Docker Engine + Compose v2.
- A DNS `A`/`AAAA` record for `U2A_DOMAIN` pointing at the host.
- TCP `80` and `443` free and open in the firewall; Caddy issues and renews Let's Encrypt certificates automatically (HTTP-01 on `80`, TLS-ALPN on `443`).

### 4.2 Bring it up

```bash
git clone <repository-url> unified2api && cd unified2api

mkdir -p data
cp config.example.json data/config.json
# Edit data/config.json: strong hub.auth.password, hub.webui_enabled: true, provider accounts

# ./data must be writable by the container user: the image creates the
# unified2api account as uid 100 / gid 101 (Alpine system account).
sudo chown -R 100:101 data
# Confirm the mapping on your host (override both entrypoint and compose default command):
docker compose run --rm --no-deps --entrypoint sh unified2api -c id
# Or, once the image is built locally:
# docker run --rm --entrypoint id unified2api:local

export U2A_DOMAIN=api.example.com
docker compose -f compose.yaml -f deploy/compose.public.yaml up -d --build
docker compose -f compose.yaml -f deploy/compose.public.yaml logs -f gateway-proxy
```

Points worth knowing:

- `compose.yaml` publishes `127.0.0.1:8080`, `127.0.0.1:8081` and `127.0.0.1:8789` — loopback only, on the host — and sets `stop_grace_period: 30s` so Docker does not `SIGKILL` active SSE streams before the 15s graceful HTTP drain finishes. The image runs as the non-root `unified2api` account (uid `100`, gid `101`), which is why `./data` must be owned by that uid/gid rather than root.
- `deploy/compose.public.yaml` adds the `gateway-proxy` service (`caddy:2-alpine`) on the Compose **bridge** network, publishing only `80:80` and `443:443`. Bridge networking is why the same file works on both a Linux server and Docker Desktop: Caddy resolves the `unified2api` service name internally instead of relying on host networking.
- `deploy/Caddyfile` is mounted read-only and proxies to `unified2api:8080` with `flush_interval -1`, so each SSE chunk is flushed immediately. It deliberately has **no** `encode`/compression directive — compression is the classic reason a stream arrives as one lump at the end.
- `U2A_DOMAIN` is required: the override fails fast with `set U2A_DOMAIN` rather than silently serving a placeholder host.
- Certificates live in the `caddy_data` volume, so renewals and restarts survive `docker compose down`.

Lock the firewall down to the edge ports:

```bash
sudo ufw allow 22/tcp
sudo ufw allow 80,443/tcp
# Do NOT open 8080/8081/8789 to the internet.
sudo ufw enable
```

### 4.3 Reach the WebUI through SSH

The WebUI stays closed to the internet; forward it over SSH instead:

```bash
ssh -L 8081:127.0.0.1:8081 user@your-host
# then browse http://127.0.0.1:8081

# Optional, only when you use the Claude mirror:
ssh -L 8789:127.0.0.1:8789 user@your-host
```

### 4.4 Tell the WebUI its public URL

After HTTPS responds, open the tunneled WebUI → **Settings → Public API** → set **Public Gateway URL** to `https://api.example.com`. This writes `hub.public_gateway_url` (normalized, no trailing slash) and applies live — no restart. Alternatively set `"public_gateway_url": "https://api.example.com"` in the `hub` block of `data/config.json` and restart the container.

From then on, every dashboard base URL, snippet and `curl` example points at the public HTTPS origin.

### 4.5 Update, roll back, tear down

```bash
# Update
git pull
docker compose -f compose.yaml -f deploy/compose.public.yaml up -d --build

# Roll back to loopback-only (brief interruption: `down` stops both services before restarting `unified2api` alone)
docker compose -f compose.yaml -f deploy/compose.public.yaml down
docker compose up -d

# Alternatively, stop only the Caddy proxy without restarting `unified2api`:
# docker compose -f compose.yaml -f deploy/compose.public.yaml stop gateway-proxy
# docker compose -f compose.yaml -f deploy/compose.public.yaml rm -f gateway-proxy

# Full teardown, including certificates
docker compose -f compose.yaml -f deploy/compose.public.yaml down -v
```

If `80`/`443` are already taken on the host, publish different host ports in your own override (for example `"8443:443"`) and terminate TLS upstream; keep proxying to `unified2api:8080` either way.

---

## 5. Verification checklist

Run against the public origin (or the Caddy edge). Replace `$BASE`, `$KEY` and `$SCOPED_KEY`.

| # | Check | Command | Expected |
| --- | --- | --- | --- |
| 1 | Minimal health probe | `curl -sS -D- $BASE/healthz` | `200`, body `{"status":"ok","version":"..."}` only, `Cache-Control: no-store` |
| 2 | No key → rejected | `curl -sS -o /dev/null -w '%{http_code}\n' $BASE/v1/models` | `401` |
| 3 | Wrong scope → forbidden | scoped key calling another provider (below) | `403` |
| 4 | Real streaming | `curl -N` with `"stream": true` | `data:` chunks arrive incrementally, `X-Accel-Buffering: no` |
| 5 | WebUI not public | `curl -sS -o /dev/null -w '%{http_code}\n' $BASE/api/hub/overview` | `404` |
| 6 | Admin/mirror loopback-only | `ss -lntp` on the server (see below) | rows for `8081` and `8789` bound to `127.0.0.1` only |
| 7 | Clean shutdown | stop the tunnel, or SIGINT/SIGTERM | no orphan `cloudflared`/`ngrok`; status `stopped` |

Concrete commands:

```bash
BASE=https://api.example.com
KEY=sk-u2a-...
SCOPED_KEY=sk-u2a-...      # key scoped to a provider other than `claude`

# 1. Health: only status + version, never cached
curl -sS -D- -o /dev/null "$BASE/healthz"
curl -sS "$BASE/healthz"

# 2. Fail-closed auth
curl -sS -o /dev/null -w '%{http_code}\n' "$BASE/v1/models"        # 401

# 3. Out-of-scope provider access
curl -sS -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $SCOPED_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}' \
  "$BASE/claude/v1/chat/completions"                                # 403

# 4. Streaming: the first data: line must appear before the stream ends
curl -sS -N -D /tmp/u2a-headers.txt \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"<model-id>","stream":true,"messages":[{"role":"user","content":"count to 20"}]}' \
  "$BASE/v1/chat/completions" | head -n 5
grep -i 'x-accel-buffering' /tmp/u2a-headers.txt                    # X-Accel-Buffering: no

# 5. Admin API must not exist on the public origin
curl -sS -o /dev/null -w '%{http_code}\n' "$BASE/api/hub/overview"  # 404

# 6. Host bindings (on the server)
ss -lntp | grep -E ':(8080|8081|8789)\b'
```

If a stream still arrives in one burst, the buffering is in front of the gateway: confirm `flush_interval -1` on the proxy, remove any compression/`encode` layer, and rule out Cloudflare Quick Tunnel (which does not support SSE at all).

---

## 6. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| Every request is `401` | Missing/invalid key, or key disabled | Send `Authorization: Bearer sk-u2a-...` (or `X-API-Key`); enable the key in **API Keys** |
| `403` with a valid key | Key scope excludes that provider/account/plan | Widen the key scope or use a key for that provider |
| Start fails `400 no_enabled_api_keys` | No enabled keys exist | Create/enable at least one key first |
| Start fails `409 tunnel_already_running` | A tunnel is already active | Stop it, then start the new backend |
| `phase: "error"` after start | Backend binary missing, bad token, or no URL within 20s | Read `last_error`, verify the binary is installed and the token/hostname is correct |
| Dashboard still shows `localhost` | No active tunnel and no public URL configured | Start a tunnel, or set `hub.public_gateway_url` |
| ACME / certificate errors in Caddy | `80`/`443` blocked, DNS not propagated, or ports taken | Open the ports, confirm the DNS record, free the ports |
| `permission denied` writing `data/config.json` | Container runs as uid `100` / gid `101` | `sudo chown -R 100:101 data` (or run your own image with a matching `--user`) |
| WebUI unreachable from the internet | Expected | Use `ssh -L 8081:127.0.0.1:8081 user@host` |

---

## 7. Hardening notes

- Keep `hub.webui_listen` on loopback permanently. There is no supported reason to publish `8081` or `8789`.
- Prefer TLS everywhere; never expose plaintext `8080` directly. A tunnel or Caddy terminates HTTPS and forwards to the loopback gateway.
- Issue one scoped key per client and rotate them; the gateway fails closed on unknown scope modes.
- Keep runtime state out of images and version control: `data/` is excluded by both `.gitignore` and [`.dockerignore`](../.dockerignore), so `data/config.json` never enters a build context.
- Disable the Claude mirror if you do not use it, so the extra origin never exists.
- **Base image tag vs. digest pinning tradeoff:** [`Dockerfile`](../Dockerfile) (`node:24-alpine`, `golang:1.25-alpine`, `alpine:3.21`) and [`deploy/compose.public.yaml`](../deploy/compose.public.yaml) (`caddy:2-alpine`) currently track major/minor Alpine tags so rebuilds receive upstream security patches automatically without manual digest churn. Operators requiring strictly reproducible container builds should pin `@sha256:...` digests and automate updates with Renovate or Dependabot.
- Publishing an image to a public registry is a separate decision from publishing a URL: confirm GPL-3.0 obligations and the `cmdcode2api` licensing blocker in [`THIRD_PARTY_LICENSES.md`](../THIRD_PARTY_LICENSES.md) before distributing builds.

---

## 8. Publishing a new release

> [!CAUTION]
> **Pre-Release License Blocker (`internal/providers/cmdcode`):**
> `unified2api` as a combined work is licensed under **GNU GPL v3.0** ([`LICENSE`](../LICENSE), aligned with embedded `opencode2api`), while `internal/providers/cmdcode` (adapted from `peach0x33a/cmdcode2api`) has **no upstream `LICENSE` or SPDX identifier** (all rights reserved upstream) and is **explicitly excluded from the root GPL-3.0 grant**.
> **Do NOT push public `v*` release tags or publish public binaries** until explicit upstream license permission is secured from `peach0x33a` or `internal/providers/cmdcode` is removed or cleanly reimplemented. See [`THIRD_PARTY_LICENSES.md`](../THIRD_PARTY_LICENSES.md).

Once licensing prerequisites are resolved, official Windows release binaries (`unified2api-windows-amd64.exe` + `SHA256SUMS.txt`) are built and published by [`.github/workflows/release.yml`](../.github/workflows/release.yml) when a `v`-prefixed semver tag is pushed to `Thanhh2615/unified2api`:

- **Tag convention (`v`-prefixed semver):**
  - Stable production release: `vX.Y.Z` (for example `v1.1.0`) — published as a full GitHub Release and marked `latest` (`make_latest: true`), so production-channel installations pick it up.
  - Prerelease (`-alpha`, `-beta`, `-rc`, or any `-<prerelease>` suffix, for example `v1.2.0-rc.1`) — automatically flagged `prerelease: true` and `make_latest: false`, preventing production installs from upgrading to test builds.
  - Non-semver `v*` tags (for example `vtest` or `v1.2`) fail fast during tag validation before build or publish.

```bash
# Stable release (only after resolving the cmdcode2api license blocker above)
git tag -a v1.1.0 -m "Release v1.1.0"
git push origin v1.1.0

# Prerelease example (will NOT be marked latest)
git tag -a v1.2.0-rc.1 -m "Release candidate v1.2.0-rc.1"
git push origin v1.2.0-rc.1
```

The workflow splits into two jobs: a read-only `build-and-verify` job (`permissions: contents: read`, `persist-credentials: false`) that validates the tag, runs frontend typecheck/tests/build and Go `vet`/`test`, stamps `buildinfo.Version=${TAG}` and `buildinfo.Channel=production`, and computes `SHA256SUMS.txt`; followed by a minimal `publish` job (`permissions: contents: write`) that downloads the artifacts, verifies `SHA256SUMS.txt`, and publishes the GitHub Release.

### Verifying downloaded release checksums

Before running a downloaded binary, verify its SHA-256 digest against `SHA256SUMS.txt`:

```bash
# Linux / macOS
sha256sum -c SHA256SUMS.txt
```

```powershell
# Windows (PowerShell 5.1)
$expected = (Get-Content .\SHA256SUMS.txt).Trim().Split()[0].ToLowerInvariant()
$actual = (Get-FileHash .\unified2api-windows-amd64.exe -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actual -ne $expected) { throw "Checksum mismatch: $actual != $expected" }
"SHA-256 OK: $actual"
```

---

## See also

- [`README.md`](../README.md) — ports, configuration, CLI flags, build and test scripts.
- [`compose.yaml`](../compose.yaml) — base service with loopback host bindings.
- [`deploy/compose.public.yaml`](../deploy/compose.public.yaml) and [`deploy/Caddyfile`](../deploy/Caddyfile) — the HTTPS edge used in Path B.
- [`config.example.json`](../config.example.json) — listener, routing, authentication and API key configuration reference. The optional publishing settings (`hub.public_gateway_url`, `hub.tunnel`) are absent from the example because they default to unset.
