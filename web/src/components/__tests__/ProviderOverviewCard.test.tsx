import { renderToStaticMarkup } from "react-dom/server";
import { beforeAll, describe, expect, it } from "vitest";
import { I18nProvider } from "../../i18n";
import { claudeModule } from "../../providers/claude";
import { ClaudeOverviewCard } from "../../providers/claude/components/ClaudeOverviewCard";
import { geminiModule } from "../../providers/gemini";
import { GeminiOverviewCard } from "../../providers/gemini/components/GeminiOverviewCard";
import { getProviderModules, registerProviderModules } from "../../providers/registry";
import type { ProviderSummary } from "../../types/hub";
import { getOverviewCardSurfaceClass } from "../ProviderOverviewCard";

const provider: ProviderSummary = {
  id: "gemini",
  name: "Gemini",
  enabled: true,
  status: "ok",
  models_count: 1,
  max_body_bytes: 1024,
  has_mirror: true,
  mirror_enabled: true,
  mirror_listen: "127.0.0.1:8789",
};

function renderCard(
  id: "gemini" | "claude",
  overrides: Partial<ProviderSummary> = {},
): string {
  const status: ProviderSummary = {
    ...provider,
    id,
    name: id === "gemini" ? "Gemini" : "Claude",
    ...overrides,
  };
  const Card = id === "gemini" ? GeminiOverviewCard : ClaudeOverviewCard;
  return renderToStaticMarkup(
    <I18nProvider>
      <Card status={status} onNavigate={() => {}} />
    </I18nProvider>,
  );
}

function mirrorBadgeClass(html: string, label: string): string {
  return html.match(new RegExp(`<span class="([^"]+)">${label}</span>`))?.[1] ?? "";
}

describe("provider overview presentation", () => {
  beforeAll(() => {
    const previousModules = getProviderModules().slice();
    registerProviderModules([geminiModule, claudeModule]);
    return () => registerProviderModules(previousModules);
  });

  it("uses the same non-interactive badge for enabled Gemini and Claude mirrors", () => {
    const gemini = mirrorBadgeClass(renderCard("gemini"), "Mirror bật");
    const claude = mirrorBadgeClass(renderCard("claude"), "Mirror bật");

    expect(claude).toContain("bg-[var(--accent-soft)]");
    expect(gemini).toBe(claude);
  });

  it("preserves existing disabled mirror presentation", () => {
    expect(renderCard("gemini", { mirror_enabled: false })).not.toContain("Mirror bật");
    expect(mirrorBadgeClass(renderCard("claude", { mirror_enabled: false }), "Mirror tắt")).toContain(
      "bg-[var(--surface-2)]",
    );
  });

  it.each(["gemini", "claude"] as const)(
    "centers a compact 14px %s vector cleanly inside an even 26px tile",
    (id) => {
      const html = renderCard(id);
      expect(html).toMatch(
        /class="flex h-\[26px\] w-\[26px\] shrink-0 items-center justify-center [^"]*"><svg class="block h-\[14px\] w-\[14px\] shrink-0"/,
      );
    },
  );

  it("uses a darker idle surface for disabled or inactive provider cards", () => {
    const activeHtml = renderCard("gemini", { enabled: true, status: "ok" });
    const idleHtml = renderCard("gemini", { enabled: false, status: "disabled" });

    expect(activeHtml).toMatch(/^<article class="panel-surface /);
    expect(activeHtml).not.toContain("opacity-75");
    expect(idleHtml).toMatch(/^<article class="panel-idle opacity-75 /);
    expect(getOverviewCardSurfaceClass(false, false)).toContain("panel-idle");
    expect(getOverviewCardSurfaceClass(true, true)).toContain("border-[var(--accent)]");
  });
});
