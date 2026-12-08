import { lazy } from "react";
import { Activity, Cpu, Gauge, Repeat, Settings, Terminal } from "lucide-react";
import type { ProviderModule } from "../registry";
import { OpenCodeOverviewCard } from "./components/OpenCodeOverviewCard";
import { opencodeEn, opencodeVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).OpenCodeOverviewPage,
}));
const QuotasLazy = lazy(async () => ({
  default: (await import("./pages/QuotasPage")).OpenCodeQuotasPage,
}));
const RotationLazy = lazy(async () => ({
  default: (await import("./pages/RotationPage")).OpenCodeRotationPage,
}));
const DiagnosticsLazy = lazy(async () => ({
  default: (await import("./pages/DiagnosticsPage")).OpenCodeDiagnosticsPage,
}));
const ConfigLazy = lazy(async () => ({
  default: (await import("./pages/ConfigPage")).OpenCodeConfigPage,
}));

export const opencodeModule: ProviderModule = {
  id: "opencode",
  name: "OpenCode",
  icon: Cpu,
  defaultTab: "overview",
  tabs: [
    { id: "overview", labelKey: "oc.nav.overview", icon: Activity, component: OverviewLazy },
    { id: "quotas", labelKey: "oc.nav.quotas", icon: Gauge, component: QuotasLazy },
    { id: "rotation", labelKey: "oc.nav.rotation", icon: Repeat, component: RotationLazy },
    { id: "diagnostics", labelKey: "oc.nav.diagnostics", icon: Terminal, component: DiagnosticsLazy },
    { id: "config", labelKey: "oc.nav.config", icon: Settings, component: ConfigLazy },
  ],
  i18n: {
    vi: opencodeVi,
    en: opencodeEn,
  },
  OverviewCard: OpenCodeOverviewCard,
};
