import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "../../i18n";
import { ToastProvider } from "../Toast";
import { HubQuickEndpointsBar } from "../HubQuickEndpointsBar";

function renderBar(origin: string, activeTunnelUrl = "", isPublicOrigin?: boolean): string {
  return renderToStaticMarkup(
    <I18nProvider>
      <ToastProvider>
        <HubQuickEndpointsBar
          gatewayOrigin={origin}
          activeTunnelUrl={activeTunnelUrl}
          isPublicOrigin={isPublicOrigin}
        />
      </ToastProvider>
    </I18nProvider>,
  );
}

describe("HubQuickEndpointsBar", () => {
  it("renders the quick endpoints bar with copyable Unified /v1, Anthropic, and /healthz targets", () => {
    const html = renderBar("http://127.0.0.1:8080");

    expect(html).toContain("Endpoint nhanh");
    expect(html).toContain("Unified /v1");
    expect(html).toContain("Anthropic");
    expect(html).toContain("/healthz");
    expect(html).toContain('title="http://127.0.0.1:8080/v1"');
    expect(html).toContain('title="http://127.0.0.1:8080"');
    expect(html).toContain('title="http://127.0.0.1:8080/healthz"');
  });

  it("shows the tunnel badge when an active tunnel URL is configured", () => {
    const html = renderBar("https://tunnel.example.net", "https://tunnel.example.net");

    expect(html).toContain("Tunnel đang chạy");
    expect(html).toContain('title="https://tunnel.example.net/v1"');
  });

  it("hides the public/tunnel badge when isPublicOrigin is explicitly false", () => {
    const html = renderBar("http://127.0.0.1:8080", "https://tunnel.example.net", false);

    expect(html).not.toContain("Tunnel đang chạy");
    expect(html).not.toContain("Public");
  });
});
