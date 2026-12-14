import { lazy } from "react";
import { BarChart3, Boxes, Globe, ScrollText, Settings, Users } from "lucide-react";
import type { ProviderModule } from "../registry";
import { ChatGPTMark } from "../../components/BrandMark";
import { ChatGPTOverviewCard } from "./components/ChatGPTOverviewCard";
import { chatgptEn, chatgptVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).ChatGPTOverviewPage,
}));
const AccountsLazy = lazy(async () => ({
  default: (await import("./pages/AccountsPage")).ChatGPTAccountsPage,
}));
const ModelsLazy = lazy(async () => ({
  default: (await import("./pages/ModelsPage")).ChatGPTModelsPage,
}));
const MirrorLazy = lazy(async () => ({
  default: (await import("./pages/MirrorPage")).ChatGPTMirrorPage,
}));
const LogsLazy = lazy(async () => {
  const { UnifiedLogsPage } = await import("../_shared/freekit/UnifiedLogsPage");
  return { default: () => <UnifiedLogsPage initialProvider="chatgpt" /> };
});
const ConfigLogsLazy = lazy(async () => {
  const { ChatGPTConfigLogsPage } = await import("./pages/ConfigLogsPage");
  return { default: () => <ChatGPTConfigLogsPage embedded /> };
});

export const chatgptModule: ProviderModule = {
  id: "chatgpt",
  group: "free_mirror",
  name: "ChatGPT",
  icon: ChatGPTMark,
  defaultTab: "overview",
  OverviewCard: ChatGPTOverviewCard,
  tabs: [
    { id: "overview", labelKey: "chatgpt.nav.overview", icon: BarChart3, component: OverviewLazy },
    { id: "accounts", labelKey: "chatgpt.nav.accounts", icon: Users, component: AccountsLazy },
    { id: "mirror", labelKey: "chatgpt.nav.mirror", icon: Globe, component: MirrorLazy },
    { id: "models", labelKey: "chatgpt.nav.models", icon: Boxes, component: ModelsLazy },
    { id: "logs", labelKey: "chatgpt.nav.logs", icon: ScrollText, component: LogsLazy },
    { id: "config", labelKey: "chatgpt.nav.config", icon: Settings, component: ConfigLogsLazy },
  ],
  i18n: {
    vi: chatgptVi,
    en: chatgptEn,
  },
};

export { chatgptEn, chatgptVi };
