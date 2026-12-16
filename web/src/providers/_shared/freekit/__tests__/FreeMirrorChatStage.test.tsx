import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "../../../../components/Toast";
import { I18nProvider, type Lang } from "../../../../i18n";
import { FreeMirrorChatStage } from "../FreeMirrorChatStage";
import { getFreeProviderMeta } from "../helpers";
import { MIRROR_CHAT_STORAGE_KEY, type ApiChatMirrorProviderId } from "../mirrorChat";

function renderMirrorHistory(providerId: ApiChatMirrorProviderId, lang: Lang) {
  const model = providerId === "chatgpt" ? "gpt-6-2-thinking" : "test-model";
  const history = { [providerId]: [{ id: "a1", role: "assistant", text: "I am Instant.", meta: { model } }] };
  vi.stubGlobal("localStorage", { getItem: () => lang });
  vi.stubGlobal("window", {
    sessionStorage: { getItem: (key: string) => key === MIRROR_CHAT_STORAGE_KEY ? JSON.stringify(history) : null },
  });
  const noop = () => {};
  return renderToStaticMarkup(
    <I18nProvider>
      <ToastProvider>
        <FreeMirrorChatStage
          providerId={providerId}
          meta={getFreeProviderMeta(providerId)}
          mark={() => null}
          readyCount={1}
          models={[{ id: model, provider_id: providerId }]}
          modelsLoading={false}
          providerEnabled
          enablingProvider={false}
          railOpen={false}
          fullscreen={false}
          onToggleRail={noop}
          onToggleFullscreen={noop}
          onOpenPortal={noop}
          onEnableProvider={async () => {}}
          onOpenPlayground={noop}
        />
      </ToastProvider>
    </I18nProvider>,
  );
}

afterEach(() => vi.unstubAllGlobals());

describe("FreeMirrorChatStage model provenance", () => {
  it.each([
    ["vi", "Đã yêu cầu: gpt-6-2-thinking", "Chưa xác minh model thực tế"],
    ["en", "Requested: gpt-6-2-thinking", "Actual model unverified"],
  ] as const)("distinguishes the requested ChatGPT model from reply text (%s)", (lang, requested, unverified) => {
    const html = renderMirrorHistory("chatgpt", lang);
    expect(html).toContain("I am Instant.");
    expect(html).toContain(requested);
    expect(html).toContain(unverified);
  });

  it("keeps existing labels for other providers", () => {
    const html = renderMirrorHistory("openrouter", "en");
    expect(html).toContain(">test-model</span>");
    expect(html).not.toContain("Actual model unverified");
  });
});
