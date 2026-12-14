import { lazy } from "react";
import { BarChart3, Boxes, Globe, ScrollText, Settings, Users } from "lucide-react";
import type { ProviderModule } from "../registry";
import { CodeBuddyMark } from "../../components/BrandMark";
import { CodeBuddyOverviewCard } from "./components/CodeBuddyOverviewCard";
import { codebuddyEn, codebuddyVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).CodeBuddyOverviewPage,
}));
const AccountsLazy = lazy(async () => ({
  default: (await import("./pages/AccountsPage")).CodeBuddyAccountsPage,
}));
const ModelsLazy = lazy(async () => ({
  default: (await import("./pages/ModelsPage")).CodeBuddyModelsPage,
}));
const MirrorLazy = lazy(async () => ({
  default: (await import("./pages/MirrorPage")).CodeBuddyMirrorPage,
}));
const LogsLazy = lazy(async () => {
  const { UnifiedLogsPage } = await import("../_shared/freekit/UnifiedLogsPage");
  return { default: () => <UnifiedLogsPage initialProvider="codebuddy" /> };
});
const ConfigLogsLazy = lazy(async () => {
  const { CodeBuddyConfigLogsPage } = await import("./pages/ConfigLogsPage");
  return { default: () => <CodeBuddyConfigLogsPage embedded /> };
});

export const codebuddyModule: ProviderModule = {
  id: "codebuddy",
  group: "free_mirror",
  name: "CodeBuddy",
  icon: CodeBuddyMark,
  defaultTab: "overview",
  OverviewCard: CodeBuddyOverviewCard,
  tabs: [
    { id: "overview", labelKey: "codebuddy.nav.overview", icon: BarChart3, component: OverviewLazy },
    { id: "accounts", labelKey: "codebuddy.nav.accounts", icon: Users, component: AccountsLazy },
    { id: "mirror", labelKey: "codebuddy.nav.mirror", icon: Globe, component: MirrorLazy },
    { id: "models", labelKey: "codebuddy.nav.models", icon: Boxes, component: ModelsLazy },
    { id: "logs", labelKey: "codebuddy.nav.logs", icon: ScrollText, component: LogsLazy },
    { id: "config", labelKey: "codebuddy.nav.config", icon: Settings, component: ConfigLogsLazy },
  ],
  i18n: {
    vi: codebuddyVi,
    en: codebuddyEn,
  },
};

export { codebuddyEn, codebuddyVi };
