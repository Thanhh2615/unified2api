import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "../../../i18n";
import { ToastProvider } from "../../../components/Toast";
import { HubApiKeysPage } from "../ApiKeysPage";

describe("HubApiKeysPage quick endpoints", () => {
  it("renders the quick endpoints bar in the API Keys header", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <ToastProvider>
          <HubApiKeysPage />
        </ToastProvider>
      </I18nProvider>,
    );

    expect(html).toContain("Endpoint nhanh");
    expect(html).toContain("Unified /v1");
    expect(html).toContain("Anthropic");
    expect(html).toContain("/healthz");
  });
});
