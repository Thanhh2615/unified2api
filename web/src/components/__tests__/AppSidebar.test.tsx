import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Activity, Boxes, Settings, Terminal } from "lucide-react";
import { I18nProvider } from "../../i18n";
import { AppSidebar, FREE_MIRROR_TABS, HUB_TABS } from "../TopNav";
import type { ProviderModule } from "../../providers/registry";

const MOCK_MODULES: ProviderModule[] = [
  {
    id: "claude",
    name: "Claude",
    group: "free_mirror",
    icon: Activity,
    defaultTab: "overview",
    tabs: [],
    OverviewCard: () => null,
    i18n: { en: {}, vi: {} },
  },
  {
    id: "opencode",
    name: "OpenCode",
    icon: Terminal,
    defaultTab: "overview",
    tabs: [
      { id: "overview", labelKey: "oc.tab.overview", icon: Activity, component: () => null },
      { id: "settings", labelKey: "oc.tab.settings", icon: Settings, component: () => null },
    ],
    OverviewCard: () => null,
    i18n: { en: {}, vi: {} },
  },
  {
    id: "cmdcode",
    name: "CmdCode",
    icon: Boxes,
    defaultTab: "accounts",
    tabs: [
      { id: "accounts", labelKey: "cc.tab.accounts", icon: Activity, component: () => null },
      { id: "logs", labelKey: "cc.tab.logs", icon: Terminal, component: () => null },
    ],
    OverviewCard: () => null,
    i18n: { en: {}, vi: {} },
  },
];

describe("AppSidebar collapsed sub-navigation", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("shows sub-items ONLY for the active group when sidebar is collapsed", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <AppSidebar
          activeSection="free"
          activeTab="logs"
          modules={MOCK_MODULES}
          version="1.0.0"
          collapsed={true}
          mobileOpen={false}
          onToggleCollapse={() => {}}
          onCloseMobile={() => {}}
          onNavigate={() => {}}
        />
      </I18nProvider>,
    );

    // Every Free Mirror sub-tab should have a collapsed sub-item button
    for (const tab of FREE_MIRROR_TABS) {
      expect(html).toContain(`data-collapsed-subtab="free:${tab.id}"`);
    }

    // Other groups' sub-tabs must NOT be rendered
    for (const tab of HUB_TABS) {
      expect(html).not.toContain(`data-collapsed-subtab="hub:${tab.id}"`);
    }
    expect(html).not.toContain(`data-collapsed-subtab="opencode:overview"`);
    expect(html).not.toContain(`data-collapsed-subtab="cmdcode:accounts"`);
  });

  it("shows sub-items ONLY for the active hub group when hub is active and sidebar is collapsed", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <AppSidebar
          activeSection="hub"
          activeTab="settings"
          modules={MOCK_MODULES}
          version="1.0.0"
          collapsed={true}
          mobileOpen={false}
          onToggleCollapse={() => {}}
          onCloseMobile={() => {}}
          onNavigate={() => {}}
        />
      </I18nProvider>,
    );

    for (const tab of HUB_TABS) {
      expect(html).toContain(`data-collapsed-subtab="hub:${tab.id}"`);
    }
    for (const tab of FREE_MIRROR_TABS) {
      expect(html).not.toContain(`data-collapsed-subtab="free:${tab.id}"`);
    }
  });
});
