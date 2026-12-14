# Adding a Third Provider to `unified2api`

`unified2api` is structured around an acyclic hub-and-provider architecture:

```text
cmd/unified2api  --->  internal/hub           (interfaces, registry, config, auth, router)
                 --->  internal/providers/*   (self-contained provider implementations)
                 --->  web                    (embedded React 19 UI + provider modules)
```

**Core architectural invariant:** `internal/hub` MUST NEVER import `internal/providers/*`. Each provider lives in its own package (`internal/providers/<id>/`) and communicates with `internal/hub` strictly through the Go contracts in [`internal/hub/provider.go`](../internal/hub/provider.go) and the frontend module contract in [`web/src/providers/registry.ts`](../web/src/providers/registry.ts).

---

## 1. Backend Contract (`internal/hub/provider.go`)

Create your provider package under `internal/providers/<id>/` (with an adapter struct or `adapter.go` exposing `New(...)` or `NewAdapter(...)`).

### Required `hub.Provider` Interface

Every registered provider must implement `hub.Provider` (where `ProviderID` is `type ProviderID string`):

```go
type Provider interface {
	ID() ProviderID
	Name() string
	Enabled() bool
	MaxBodyBytes() int64
	Models(ctx context.Context) ([]ProviderModel, error)
	HandlesModel(ctx context.Context, modelID string) bool
	Status(ctx context.Context) ProviderStatus
	GatewayHandler() http.Handler
	AdminHandler(deps AdminDeps) http.Handler
	Shutdown(ctx context.Context) error
}
```

Key types returned or consumed by `Provider`:

- `ProviderModel`: `ID`, `Name`, `OwnedBy`, `Provider` (`ProviderID`), and `Raw` (`map[string]any`, omitted from JSON).
- `ProviderStatus`: `ID`, `Name`, `Enabled`, `Status` (`"ok" | "degraded" | "disabled" | "error"`), `ModelsCount`, `MaxBodyBytes`, `HasMirror`, `MirrorListen`, `Capabilities`, `Summary`.
- `AdminDeps`:
  - `VerifyPassword func(string) bool` — delegates sensitive unlock checks (such as secret reveals) to the Hub's Argon2id password verifier.
  - `IssueMirrorTicket func(email string) (string, error)` — issues single-use 60-second mirror launch tickets if your provider implements `MirrorProvider`.
  - `MirrorLaunchURLs func(r *http.Request, ticket string) (embeddedURL string, directURL string)` — builds embedded iframe and direct launch URLs for the mirror.
- `GatewayHandler()` receives OpenAI/Anthropic-compatible requests on `/v1/*` and `/<id>/v1/*` after Hub API-key auth, scope validation, `hub.WithGatewayAPIKey` context injection (`hub.GatewayAPIKeyFromContext(ctx)`), and body-limit enforcement (`MaxBodyBytes()`).
- `AdminHandler(deps)` is mounted by the Hub under `/api/providers/<id>/*` after Hub cookie session + CSRF + `Origin` protection.

### Optional Hub Capabilities

Implement any of the optional interfaces in `internal/hub/provider.go` when your provider needs them:

| Interface | Method(s) | Purpose |
| --- | --- | --- |
| `MirrorProvider` | `MirrorHandler(opts MirrorOptions) (http.Handler, error)`<br>`MirrorListenAddr() string` | Exposes an isolated web mirror listener using Hub `MirrorOptions` (`ValidateCredential`, `ResolveAPIKey`, `ConsumeTicket`, `WebUIOrigins`, `LegacyAPIEnabled`, `APIHandler`). |
| `SecretContributor` | `Secrets() []string` | Contributes provider API keys, OAuth tokens, or proxy passwords to the Hub's global log/config redactor (`Registry.AllSecrets()`). |
| `ExtraGatewayRoutes` | `RegisterGatewayRoutes(mux *http.ServeMux)` | Mounts provider-specific non-`/v1/*` routes on the unified gateway mux. |
| `TaskAwareProvider` | `HandlesTask(ctx context.Context, modelID, task string) bool` | Claims non-chat tasks such as `hub.GatewayTaskEmbedding` and `hub.GatewayTaskRerank`. Task routing is capability-based only: when no enabled provider claims the task, the Hub returns `503 no_provider` rather than falling back to provider #1. |
| `UpstreamSourceProvider` | `UpstreamSources(ctx context.Context) []UpstreamInfo` | Reports per-upstream health, configuration status, and active/total counts (`UpstreamInfo`). |
| `UpstreamRepoProvider` | `UpstreamRepo() UpstreamRepoMeta` | Registers upstream GitHub metadata (`ProviderID`, `ProviderName`, `Repo`, `RepoURL`, `ForkRepo`, `Branch`, `EmbeddedVersion`, `EmbeddedCommit`, `EmbeddedForkCommit`, `RawVersionURL`) for `/api/hub/updates`. |

FreeKit-based providers opt into the same endpoints without changing the base executor contract: implement the optional `freekit.EmbeddingsExecutor` and/or `freekit.RerankExecutor` interfaces on the executor (use `freekit.PostJSONAndDecode` for JSON upstreams), and `Runtime.HandlesTask` reports the capability through `HubAdapter`. Request normalisation, input caps (`256` inputs, `1000` documents), and the `501 embeddings_not_supported` / `501 rerank_not_supported` responses live in the shared handler; a provider only maps its own upstream payload shape.

### Persistence via `hub.ConfigStore`

Do not create a separate top-level config file. Read and persist your provider's `config` section through `hub.ConfigStore` (`internal/hub/config.go`):

- `store.ProviderEntry(id)` reads `ProviderEntry` (`Enabled`, `Mirror`, `Config json.RawMessage`).
- `store.SaveProviderConfig(id, raw)` atomically writes updated provider JSON back to `config.json`.
- `store.SaveProviderMirror(id, mirrorCfg)` persists `MirrorConfig` (`Enabled`, `Listen`, `LegacyAPIEnabled`).
- `store.SetProviderEnabled(id, enabled)` toggles `Enabled`.
- `store.DataDir()` resolves the unified `hub.data_dir` for SQLite DBs, logs, or state files.

---

## 2. Wire Registration & CLI Importer (`cmd/unified2api/main.go`)

1. Instantiate your provider in `cmd/unified2api/main.go` using the shared `ConfigStore` and logger.
2. Register it with `hub.Registry`:
   ```go
   if err := registry.Register(myProvider); err != nil {
       // handle startup error
   }
   ```
   `Registry.Register` validates a non-nil provider, non-empty unique `ProviderID`, and preserves deterministic registration order across `All()`, `Mirrors()`, `UpstreamSources()`, `UpstreamRepos()`, `AllSecrets()`, and `ShutdownAll()`.
3. Mount `AdminHandler(deps)` under `/api/providers/<id>/` (the Hub routes `/api/providers/<id>/*` to the registered provider).
4. Optional migration support: if legacy data can be imported from an external directory, hook your importer into the repeatable `-import <id>=<path>` flag (and use SQLite `VACUUM INTO` when copying live WAL databases).

---

## 3. `config.json` & Routing Rules

Add an entry under `"providers"` in `config.json` (see `config.example.json` for the root schema):

```json
{
  "version": 1,
  "hub": {
    "routing": {
      "default_provider": "opencode",
      "priority": ["opencode", "claude", "myprovider"],
      "rules": [
        {
          "match": "my-model-*",
          "providers": ["myprovider"]
        }
      ],
      "cross_failover": false,
      "expose_prefixed_models": true
    }
  },
  "providers": {
    "myprovider": {
      "enabled": true,
      "mirror": {
        "enabled": false,
        "listen": "127.0.0.1:8790",
        "legacy_api_enabled": false
      },
      "config": {
        "upstream_url": "https://api.example.com"
      }
    }
  }
}
```

Routing precedence on the gateway:
1. Explicit provider path `/<id>/v1/*` or inline model prefix `<id>/<model>` routes directly to `<id>` (and rewrites `<id>/<model>` before forwarding).
2. On `/v1/*`, `hub.routing.rules` evaluates `path.Match` globs in order (`"match"` -> `"providers"`).
3. If no rule matches, the router checks enabled providers matching `HandlesModel()` in `hub.routing.priority` order.
4. If still unresolved, it falls back to `hub.routing.default_provider`.
5. When `cross_failover` is `true`, eligible candidates can fail over before the first response byte is written.

Note: `hub.ConfigStore` enforces strict UTF-8 JSONC decoding (`DisallowUnknownFields` on Hub structs, duplicate folded-key rejection, and valid `path.Match` globs).

---

## 4. Frontend Module (`web/src/providers/<id>/`)

Create a self-contained directory `web/src/providers/<id>/`:

```text
web/src/providers/<id>/
  api.ts          # Typed calls to /api/providers/<id>/* via ../../lib/api
  types.ts        # Strict TS interfaces (no `any`, no `!`, no blind casts)
  i18n.ts         # Bilingual dictionaries (vi + en) with key parity and zero CJK
  index.tsx       # Exports ProviderModule with React.lazy() pages
  pages/
    OverviewPage.tsx
    ConfigPage.tsx
```

### Implement `ProviderModule` (`web/src/providers/registry.ts`)

Use the exact TypeScript interfaces from `web/src/providers/registry.ts`:

```ts
export interface ProviderTabDef {
  readonly id: string;
  readonly labelKey: string;
  readonly icon: ComponentType<{ className?: string }>;
  readonly component: LazyExoticComponent<ComponentType> | ComponentType;
}

export interface ProviderModule {
  readonly id: string;
  readonly name: string;
  readonly icon: ComponentType<{ className?: string }>;
  readonly defaultTab: string;
  readonly tabs: readonly ProviderTabDef[];
  readonly i18n: {
    readonly vi: Record<string, string>;
    readonly en: Record<string, string>;
  };
  readonly OverviewCard?: ComponentType<{ status: ProviderSummary; onNavigate: (tab: string) => void }>;
}
```

Example `web/src/providers/<id>/index.tsx`:

```tsx
import { lazy } from "react";
import { Activity, Settings } from "lucide-react";
import type { ProviderModule } from "../registry";
import { myProviderEn, myProviderVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).MyProviderOverviewPage,
}));
const ConfigLazy = lazy(async () => ({
  default: (await import("./pages/ConfigPage")).MyProviderConfigPage,
}));

export const myProviderModule: ProviderModule = {
  id: "myprovider",
  name: "MyProvider",
  icon: Activity,
  defaultTab: "overview",
  tabs: [
    { id: "overview", labelKey: "mp.nav.overview", icon: Activity, component: OverviewLazy },
    { id: "config", labelKey: "mp.nav.config", icon: Settings, component: ConfigLazy },
  ],
  i18n: {
    vi: myProviderVi,
    en: myProviderEn,
  },
};
```

### Register in `web/src/App.tsx`

Import your module and pass it to `registerProviderModules` in `web/src/App.tsx`:

```ts
registerProviderModules([opencodeModule, claudeModule, myProviderModule]);
```

Once registered:
- `I18nProvider` (`web/src/i18n/index.tsx`) merges `mod.i18n.vi` and `mod.i18n.en` automatically.
- `AppSidebar`, `TopUtilityBar` (`web/src/components/TopNav.tsx`), and `CommandPalette` (`Ctrl+K`) render the provider switcher, tab navigation, and quick actions automatically.
- `HubOverviewPage` (`web/src/pages/hub/OverviewPage.tsx`) renders `mod.OverviewCard` if supplied, or a default `ProviderSummary` card otherwise.
- Hash navigation (`#<id>/<tab>`) resolves dynamically via `findProviderModule(id)`.

---

## 5. Verification Checklist

Run the frontend and Go verification suites before building a release binary:

```powershell
Set-Location .\web
npm run typecheck; if ($LASTEXITCODE -eq 0) { npm test }; if ($LASTEXITCODE -eq 0) { npm run build }
```

Ensure `web/dist/.gitkeep` remains present after `npm run build` (as required by `web/embed.go` and `.gitignore`), then verify Go compilation and tests:

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```
