import { lazy } from "react";
import { BarChart3, Boxes, Settings, Users } from "lucide-react";
import type { ProviderModule } from "../registry";
import { CommandCodeMark } from "../../components/BrandMark";
import { CmdCodeOverviewCard } from "./components/CmdCodeOverviewCard";
import { cmdcodeEn, cmdcodeVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).CmdCodeOverviewPage,
}));
const AccountsLazy = lazy(async () => ({
  default: (await import("./pages/AccountsPage")).CmdCodeAccountsPage,
}));
const ModelsLazy = lazy(async () => ({
  default: (await import("./pages/ModelsPage")).CmdCodeModelsPage,
}));
const ConfigLogsLazy = lazy(async () => ({
  default: (await import("./pages/ConfigLogsPage")).CmdCodeConfigLogsPage,
}));

export const cmdcodeModule: ProviderModule = {
  id: "cmdcode",
  name: "Command Code",
  icon: CommandCodeMark,
  defaultTab: "overview",
  OverviewCard: CmdCodeOverviewCard,
  tabs: [
    { id: "overview", labelKey: "cc.nav.overview", icon: BarChart3, component: OverviewLazy },
    { id: "accounts", labelKey: "cc.nav.accounts", icon: Users, component: AccountsLazy },
    { id: "models", labelKey: "cc.nav.models", icon: Boxes, component: ModelsLazy },
    { id: "config", labelKey: "cc.nav.config", icon: Settings, component: ConfigLogsLazy },
  ],
  i18n: {
    vi: cmdcodeVi,
    en: cmdcodeEn,
  },
};
