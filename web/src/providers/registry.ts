import type { ComponentType, LazyExoticComponent } from "react";
import type { ProviderSummary } from "../types/hub";

export interface ProviderTabProps {
  onRequestRestart?: (reason?: string) => void;
  embedded?: boolean;
}

export interface ProviderTabDef {
  readonly id: string;
  readonly labelKey: string;
  readonly icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
  readonly component: LazyExoticComponent<ComponentType<ProviderTabProps>> | ComponentType<ProviderTabProps>;
}

export interface ProviderModule {
  readonly id: string;
  readonly name: string;
  readonly icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
  readonly defaultTab: string;
  readonly tabs: readonly ProviderTabDef[];
  readonly i18n: {
    readonly vi: Record<string, string>;
    readonly en: Record<string, string>;
  };
  readonly OverviewCard?: ComponentType<{ status: ProviderSummary; onNavigate: (tab: string) => void }>;
  readonly group?: "free_mirror";
  readonly defaultCollapsed?: boolean;
  readonly shortCode?: string;
  readonly getKeyUrl?: string;
  readonly docsUrl?: string;
  readonly rateLimitSummary?: string;
}

const modules: ProviderModule[] = [];

export function registerProviderModules(list: readonly ProviderModule[]): void {
  modules.length = 0;
  modules.push(...list);
}

export function getProviderModules(): readonly ProviderModule[] {
  return modules;
}

export function findProviderModule(id: string): ProviderModule | undefined {
  return modules.find((m) => m.id === id);
}
