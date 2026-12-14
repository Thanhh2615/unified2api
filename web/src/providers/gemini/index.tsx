import { lazy } from "react";
import {
  Activity,
  Cpu,
  Globe,
  MessageSquare,
  ScrollText,
  Settings2,
  Users,
} from "lucide-react";
import { GeminiMark } from "../../components/BrandMark";
import type { ProviderModule, ProviderTabDef } from "../registry";
import { GeminiOverviewCard } from "./components/GeminiOverviewCard";
import { geminiEn, geminiVi } from "./i18n";
const OverviewPage = lazy(async () => ({ default: (await import("./pages/OverviewPage")).OverviewPage }));
const AccountsPage = lazy(async () => ({ default: (await import("./pages/AccountsPage")).AccountsPage }));
const ChatPage = lazy(async () => ({ default: (await import("./pages/ChatPage")).ChatPage }));
const ModelsPage = lazy(async () => ({ default: (await import("./pages/ModelsPage")).ModelsPage }));
const ProxiesPage = lazy(async () => ({ default: (await import("./pages/ProxiesPage")).ProxiesPage }));
const ConfigPage = lazy(async () => ({ default: (await import("./pages/ConfigPage")).ConfigPage }));
const LogsPage = lazy(async () => ({ default: (await import("./pages/LogsPage")).LogsPage }));

export { geminiVi, geminiEn };

const GEMINI_TABS: readonly ProviderTabDef[] = [
  { id: "overview", labelKey: "gemini.nav.overview", icon: Activity, component: OverviewPage },
  { id: "accounts", labelKey: "gemini.nav.accounts", icon: Users, component: AccountsPage },
  { id: "chat", labelKey: "gemini.nav.chat", icon: MessageSquare, component: ChatPage },
  { id: "models", labelKey: "gemini.nav.models", icon: Cpu, component: ModelsPage },
  { id: "proxies", labelKey: "gemini.nav.proxies", icon: Globe, component: ProxiesPage },
  { id: "config", labelKey: "gemini.nav.config", icon: Settings2, component: ConfigPage },
  { id: "logs", labelKey: "gemini.nav.logs", icon: ScrollText, component: LogsPage },
];

export const geminiModule: ProviderModule = {
  id: "gemini",
  name: "Gemini",
  icon: GeminiMark,
  shortCode: "GEM",
  defaultTab: "overview",
  tabs: GEMINI_TABS,
  i18n: {
    vi: geminiVi,
    en: geminiEn,
  },
  OverviewCard: GeminiOverviewCard,
};
