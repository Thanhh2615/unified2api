import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Activity, Filter, Layers, Minimize2, Settings } from "lucide-react";
import { apiRequest } from "../../lib/api";
import { useI18n } from "../../i18n";
import type { HubTranslationKey } from "../../i18n/vi";
import { StatusTag } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import type {
  CompressionCombo,
  CompressionComboListResponse,
  CompressionSettingsView,
  CompressionSubTab,
} from "../../types/compression";
import { CavemanPanel } from "./CavemanPanel";
import { CompressionCombosPanel } from "./CompressionCombosPanel";
import { CompressionSettingsPanel } from "./CompressionSettingsPanel";
import { CompressionStudioPanel } from "./CompressionStudioPanel";
import { RtkPanel } from "./RtkPanel";
import { normalizeCompressionSubTab } from "./helpers";

export interface CompressionPanelCommonProps {
  settingsView: CompressionSettingsView | null;
  combos: readonly CompressionCombo[];
  activeComboId: string;
  loading: boolean;
  onReloadAll: () => Promise<boolean>;
  onSettingsUpdated: (next: CompressionSettingsView) => void;
  onCombosUpdated: (nextCombos: CompressionCombo[], nextActiveComboId?: string) => void;
  onNavigateTab: (tab: CompressionSubTab) => void;
}

export interface HubCompressionPageProps {
  initialTab?: string;
  onNavigate: (
    section: string,
    tab: string,
    query?: Record<string, string | undefined>,
  ) => void;
  renderCavemanPanel?: (props: CompressionPanelCommonProps) => ReactNode;
  renderRtkPanel?: (props: CompressionPanelCommonProps) => ReactNode;
  renderStudioPanel?: (props: CompressionPanelCommonProps) => ReactNode;
}

interface SubTabDef {
  readonly id: CompressionSubTab;
  readonly labelKey: HubTranslationKey;
  readonly hintKey: HubTranslationKey;
  readonly icon: typeof Settings;
}

const COMPRESSION_TABS: readonly SubTabDef[] = [
  {
    id: "settings",
    labelKey: "hub.compression.tab.settings",
    hintKey: "hub.compression.tab.settingsHint",
    icon: Settings,
  },
  {
    id: "combos",
    labelKey: "hub.compression.tab.combos",
    hintKey: "hub.compression.tab.combosHint",
    icon: Layers,
  },
  {
    id: "caveman",
    labelKey: "hub.compression.tab.caveman",
    hintKey: "hub.compression.tab.cavemanHint",
    icon: Minimize2,
  },
  {
    id: "rtk",
    labelKey: "hub.compression.tab.rtk",
    hintKey: "hub.compression.tab.rtkHint",
    icon: Filter,
  },
  {
    id: "studio",
    labelKey: "hub.compression.tab.studio",
    hintKey: "hub.compression.tab.studioHint",
    icon: Activity,
  },
] as const;

export function HubCompressionPage({
  initialTab,
  onNavigate,
  renderCavemanPanel,
  renderRtkPanel,
  renderStudioPanel,
}: HubCompressionPageProps) {
  const { t } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const { pushToast } = useToast();

  const [activeTab, setActiveTab] = useState<CompressionSubTab>(() =>
    normalizeCompressionSubTab(initialTab),
  );
  const [settingsView, setSettingsView] = useState<CompressionSettingsView | null>(null);
  const [combos, setCombos] = useState<CompressionCombo[]>([]);
  const [activeComboId, setActiveComboId] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setActiveTab(normalizeCompressionSubTab(initialTab));
  }, [initialTab]);

  const loadAll = useCallback(async (): Promise<boolean> => {
    setLoading(true);
    try {
      const [settingsRes, combosRes] = await Promise.all([
        apiRequest<CompressionSettingsView>("/api/hub/compression/settings"),
        apiRequest<CompressionComboListResponse>("/api/hub/compression/combos"),
      ]);
      setSettingsView(settingsRes);
      setCombos(combosRes.combos ?? []);
      setActiveComboId(
        combosRes.active_combo_id ?? settingsRes.config.active_combo_id ?? "",
      );
      return true;
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return false;
      pushToast(err instanceof Error ? err.message : tRef.current("status.error"), "bad");
      return false;
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleSelectTab = useCallback(
    (nextTab: CompressionSubTab) => {
      setActiveTab(nextTab);
      onNavigate("hub", "compression", { tab: nextTab });
    },
    [onNavigate],
  );

  const handleSettingsUpdated = useCallback((next: CompressionSettingsView) => {
    setSettingsView(next);
    const nextActive = next.config.active_combo_id ?? "";
    setActiveComboId(nextActive);
    if (nextActive !== "") {
      setCombos((prev) =>
        prev.map((combo) => ({
          ...combo,
          is_default: combo.id === nextActive,
        })),
      );
    }
  }, []);

  const handleCombosUpdated = useCallback(
    (nextCombos: CompressionCombo[], nextActiveComboId?: string) => {
      setCombos(nextCombos);
      if (nextActiveComboId !== undefined) {
        setActiveComboId(nextActiveComboId);
      }
    },
    [],
  );

  const sharedPanelProps: CompressionPanelCommonProps = {
    settingsView,
    combos,
    activeComboId,
    loading,
    onReloadAll: loadAll,
    onSettingsUpdated: handleSettingsUpdated,
    onCombosUpdated: handleCombosUpdated,
    onNavigateTab: handleSelectTab,
  };

  const isEnabled = Boolean(settingsView?.config.enabled);

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-baseline justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <div className="flex items-center gap-2">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("hub.compression.title")}
            </h1>
            <StatusTag tone={isEnabled ? "ok" : "neutral"}>
              {isEnabled
                ? t("hub.compression.status.active")
                : t("hub.compression.status.off")}
            </StatusTag>
          </div>
          <p className="text-xs text-[var(--text-2)]">{t("hub.compression.subtitle")}</p>
        </div>
      </div>

      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div
          role="tablist"
          aria-label={t("hub.compression.title")}
          className="seg-track inline-flex flex-wrap gap-0.5 rounded-[var(--r-md)] p-0.5"
        >
          {COMPRESSION_TABS.map((item) => {
            const Icon = item.icon;
            const selected = activeTab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={selected}
                onClick={() => handleSelectTab(item.id)}
                className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
                  selected ? "seg-tab-active font-semibold" : "seg-tab"
                }`}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t(item.labelKey)}</span>
                <span className="hidden xl:inline text-[10.5px] font-normal text-[var(--text-3)]">
                  · {t(item.hintKey)}
                </span>
              </button>
            );
          })}
        </div>
      </div>

      <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
        {activeTab === "settings" && (
          <CompressionSettingsPanel {...sharedPanelProps} />
        )}
        {activeTab === "combos" && (
          <CompressionCombosPanel {...sharedPanelProps} />
        )}
        {activeTab === "caveman" &&
          (renderCavemanPanel ? (
            renderCavemanPanel(sharedPanelProps)
          ) : (
            <CavemanPanel {...sharedPanelProps} />
          ))}
        {activeTab === "rtk" &&
          (renderRtkPanel ? (
            renderRtkPanel(sharedPanelProps)
          ) : (
            <RtkPanel {...sharedPanelProps} />
          ))}
        {activeTab === "studio" &&
          (renderStudioPanel ? (
            renderStudioPanel(sharedPanelProps)
          ) : (
            <CompressionStudioPanel {...sharedPanelProps} />
          ))}
      </div>
    </div>
  );
}
