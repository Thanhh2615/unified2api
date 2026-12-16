import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { I18nProvider } from "../../i18n";
import { ToastProvider } from "../../components/Toast";
import {
  hasHubSettingsUnsavedChanges,
  HubSettingsPage,
  validateHubSettingsDraft,
} from "../../pages/hub/SettingsPage";
import type { HubSettingsView } from "../../types/hub";
import {
  ApiError,
  apiDownloadPost,
  apiRequest,
  parseContentDispositionFilename,
  setCsrfToken,
} from "../api";

describe("data transfer API helpers", () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
    setCsrfToken("");
    vi.restoreAllMocks();
  });

  it("parses Content-Disposition filenames safely and falls back cleanly", () => {
    expect(
      parseContentDispositionFilename(
        'attachment; filename="unified2api-backup-20261214-140000.zip"',
        "fallback.zip",
      ),
    ).toBe("unified2api-backup-20261214-140000.zip");
    expect(parseContentDispositionFilename("attachment; filename=../evil.zip", "fallback.zip")).toBe("evil.zip");
    expect(parseContentDispositionFilename(null, "fallback.zip")).toBe("fallback.zip");
  });

  it("does not force application/json Content-Type when sending FormData", async () => {
    setCsrfToken("csrf-test-123");
    const capturedHeaders = new Headers();
    globalThis.fetch = vi.fn(async (_url, init) => {
      new Headers(init?.headers).forEach((v, k) => capturedHeaders.set(k, v));
      return new Response(JSON.stringify({ staged: true, files_count: 3, included_paths: ["config.json"] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const form = new FormData();
    form.append("password", "secret-pass");
    const res = await apiRequest<{ staged: boolean; files_count: number }>("/api/hub/data/import", {
      method: "POST",
      body: form,
    });

    expect(res.staged).toBe(true);
    expect(res.files_count).toBe(3);
    expect(capturedHeaders.get("X-CSRF-Token")).toBe("csrf-test-123");
    expect(capturedHeaders.has("Content-Type")).toBe(false);
  });

  it("downloads ZIP blob via apiDownloadPost and propagates API error payloads", async () => {
    setCsrfToken("csrf-dl-1");
    globalThis.fetch = vi.fn(async () => {
      return new Response(new Blob(["PK\x03\x04test"]), {
        status: 200,
        headers: {
          "Content-Type": "application/zip",
          "Content-Disposition": 'attachment; filename="u2a.zip"',
        },
      });
    }) as typeof fetch;

    const downloaded = await apiDownloadPost("/api/hub/data/export", { password: "secret" }, "backup.zip");
    expect(downloaded.filename).toBe("u2a.zip");
    expect(downloaded.blob.size).toBeGreaterThan(0);

    globalThis.fetch = vi.fn(async () => {
      return new Response(
        JSON.stringify({ error: { code: "invalid_credentials", message: "Current password is incorrect." } }),
        { status: 401, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    await expect(
      apiDownloadPost("/api/hub/data/export", { password: "wrong" }, "backup.zip"),
    ).rejects.toMatchObject({
      status: 401,
      code: "invalid_credentials",
    } satisfies Partial<ApiError>);
  });

  it("renders Export Data and Import Data buttons on HubSettingsPage", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <ToastProvider>
          <HubSettingsPage
            session={{
              authenticated: true,
              username: "admin",
              csrf_token: "csrf",
              version: "v1.0.0",
              listeners: { gateway_listen: "127.0.0.1:8080", webui_listen: "127.0.0.1:8081", webui_enabled: true },
            }}
            onAccountUpdated={() => {}}
          />
        </ToastProvider>
      </I18nProvider>,
    );
    expect(html).toContain("Export dữ liệu");
    expect(html).toContain("Import dữ liệu");
    expect(html).toContain("Chung &amp; Cổng");
    expect(html).toContain("Định tuyến &amp; Tìm kiếm");
    expect(html).toContain("Xuất bản &amp; Tunnel");
    expect(html).toContain("Tài khoản &amp; Phiên");
  });

  it("tracks Web Search fields in hasHubSettingsUnsavedChanges and validates search timeout across tabs", () => {
    const baseline: HubSettingsView = {
      gateway_listen: "127.0.0.1:8080",
      webui_listen: "127.0.0.1:8081",
      webui_enabled: true,
      routing: {
        default_provider: "opencode",
        priority: ["opencode", "claude"],
        rules: [],
        cross_failover: true,
        expose_prefixed_models: false,
      },
      search: {
        enabled: false,
        order: ["gemini", "brave", "exa", "tavily"],
        timeout_sec: 20,
        has_brave_key: false,
        has_exa_key: false,
        has_tavily_key: false,
      },
      effective: {
        gateway_listen: "127.0.0.1:8080",
        webui_listen: "127.0.0.1:8081",
        webui_enabled: true,
      },
      restart_required: false,
      restart_fields: [],
      providers: [],
    };
    const draft = {
      gatewayListen: "127.0.0.1:8080",
      webuiListen: "127.0.0.1:8081",
      webuiEnabled: true,
      defaultProvider: "opencode",
      priorityText: "opencode, claude",
      crossFailover: true,
      exposePrefixed: false,
      rules: [],
      searchEnabled: false,
      searchOrderText: "gemini, brave, exa, tavily",
      searchTimeout: 20,
      braveKey: "",
      exaKey: "",
      tavilyKey: "",
    };

    expect(hasHubSettingsUnsavedChanges(baseline, draft)).toBe(false);
    expect(hasHubSettingsUnsavedChanges(baseline, { ...draft, searchEnabled: true })).toBe(true);
    expect(hasHubSettingsUnsavedChanges(baseline, { ...draft, searchTimeout: 30 })).toBe(true);
    expect(hasHubSettingsUnsavedChanges(baseline, { ...draft, braveKey: "sk-brave" })).toBe(true);

    expect(validateHubSettingsDraft({ searchTimeout: 20 })).toBeNull();
    expect(validateHubSettingsDraft({ searchTimeout: 2 })).toEqual({
      tab: "routing",
      fieldId: "hub-search-timeout",
      messageKey: "hub.settings.searchTimeoutRange",
    });
    expect(validateHubSettingsDraft({ searchTimeout: 121 })).toEqual({
      tab: "routing",
      fieldId: "hub-search-timeout",
      messageKey: "hub.settings.searchTimeoutRange",
    });
  });
});
