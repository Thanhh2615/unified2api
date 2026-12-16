import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ToastProvider } from "../../../../components/Toast";
import { I18nProvider } from "../../../../i18n";
import {
  isMirrorSurfaceTab,
  resolveMirrorSurfaceTab,
  UnifiedMirrorPage,
} from "../UnifiedMirrorPage";

describe("UnifiedMirrorPage tabs", () => {
  it("exposes only Gemini and Claude as Web Mirror tabs and falls back from chatgpt/codex", () => {
    expect(isMirrorSurfaceTab("gemini")).toBe(true);
    expect(isMirrorSurfaceTab("claude")).toBe(true);
    expect(isMirrorSurfaceTab("chatgpt")).toBe(false);
    expect(isMirrorSurfaceTab("codex")).toBe(false);

    expect(resolveMirrorSurfaceTab("chatgpt", null)).toBe("gemini");
    expect(resolveMirrorSurfaceTab("codex", null)).toBe("gemini");
    expect(resolveMirrorSurfaceTab(undefined, "chatgpt")).toBe("gemini");
    expect(resolveMirrorSurfaceTab("claude", null)).toBe("claude");
  });

  it("renders Gemini and Claude tabs without ChatGPT in Web Mirror", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <ToastProvider>
          <UnifiedMirrorPage initialProvider="chatgpt" />
        </ToastProvider>
      </I18nProvider>,
    );
    expect(html).toContain(">Gemini</span>");
    expect(html).toContain(">Claude</span>");
    expect(html).not.toContain(">ChatGPT</span>");
  });
});
