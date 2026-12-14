import { lazy } from "react";
import { Activity, Boxes, KeyRound, Layers, ScrollText, Settings } from "lucide-react";
import type { ProviderSummary } from "../../../types/hub";
import type { ProviderModule } from "../../registry";
import { FreeKitOverviewCard } from "./FreeKitOverviewCard";
import { freekitEn, freekitVi } from "./i18n";
import type { FreeKitProviderSpec } from "./types";

export function createFreeKitModule(spec: FreeKitProviderSpec): ProviderModule {
  const OverviewTab = lazy(async () => {
    const { UnifiedOverviewPage } = await import("./UnifiedOverviewPage");
    return { default: () => <UnifiedOverviewPage /> };
  });
  const KeysTab = lazy(async () => {
    const { UnifiedKeysPage } = await import("./UnifiedKeysPage");
    return { default: () => <UnifiedKeysPage initialProvider={spec.id} /> };
  });
  const ModelsTab = lazy(async () => {
    const { UnifiedModelsPage } = await import("./UnifiedModelsPage");
    return { default: () => <UnifiedModelsPage initialProvider={spec.id} /> };
  });
  const PoolTab = lazy(async () => {
    const { FreePoolPage } = await import("./FreePoolPage");
    return { default: FreePoolPage };
  });
  const LogsTab = lazy(async () => {
    const { UnifiedLogsPage } = await import("./UnifiedLogsPage");
    return { default: () => <UnifiedLogsPage initialProvider={spec.id} /> };
  });
  const ConfigTab = lazy(async () => {
    const { UnifiedConfigPage } = await import("./UnifiedConfigPage");
    return { default: () => <UnifiedConfigPage initialProvider={spec.id} /> };
  });

  function OverviewCardWrapper({
    status,
    onNavigate,
  }: {
    status: ProviderSummary;
    onNavigate: (tab: string) => void;
  }) {
    return <FreeKitOverviewCard spec={spec} status={status} onNavigate={onNavigate} />;
  }

  return {
    id: spec.id,
    name: spec.name,
    shortCode: spec.shortCode,
    icon: spec.icon,
    group: "free_mirror",
    defaultCollapsed: true,
    getKeyUrl: spec.getKeyUrl,
    docsUrl: spec.docsUrl,
    rateLimitSummary: spec.rateLimitSummary,
    defaultTab: "overview",
    OverviewCard: OverviewCardWrapper,
    tabs: [
      { id: "overview", labelKey: "nav.freeMirror.overview", icon: Activity, component: OverviewTab },
      { id: "keys", labelKey: "nav.freeMirror.keys", icon: KeyRound, component: KeysTab },
      { id: "models", labelKey: "nav.freeMirror.models", icon: Boxes, component: ModelsTab },
      { id: "pool", labelKey: "nav.freeMirror.pool", icon: Layers, component: PoolTab },
      { id: "logs", labelKey: "nav.freeMirror.logs", icon: ScrollText, component: LogsTab },
      { id: "config", labelKey: "nav.freeMirror.config", icon: Settings, component: ConfigTab },
    ],
    i18n: {
      vi: { ...freekitVi, ...spec.i18nVi },
      en: { ...freekitEn, ...spec.i18nEn },
    },
  };
}
