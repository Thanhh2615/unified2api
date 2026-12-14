import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import {
  Copy,
  Cpu,
  Globe,
  Play,
  RefreshCw,
  RotateCw,
  Search,
  SunMoon,
  X,
} from "lucide-react";
import {
  apiRequest,
  fetchGatewayPublishContext,
  resolveGatewayOrigin,
  type GatewayPublishContext,
} from "../lib/api";
import { copyText } from "../lib/format";
import { isFreeMirrorProviderId, isWebMirrorProviderId } from "../lib/routing";
import { useI18n } from "../i18n";
import { useToast } from "./Toast";
import { HUB_TABS } from "./TopNav";
import type { ProviderModule } from "../providers/registry";
import type { UnifiedModelEntry } from "../types/hub";

type PaletteItemKind = "navigate" | "model" | "action";

interface PaletteItem {
  id: string;
  kind: PaletteItemKind;
  label: string;
  subtitle?: string;
  badge?: string;
  keywords: string;
  icon: ComponentType<{ className?: string }>;
  onPrimary: () => void;
  onSecondary?: () => void;
  secondaryLabel?: string;
}

function matchesQuery(item: PaletteItem, tokens: readonly string[]): boolean {
  if (tokens.length === 0) return true;
  const haystack = `${item.label} ${item.subtitle ?? ""} ${item.badge ?? ""} ${item.keywords}`.toLowerCase();
  return tokens.every((tok) => haystack.includes(tok));
}

export function CommandPalette({
  open,
  onClose,
  modules,
  gatewayListen,
  channel = "dev",
  onNavigate,
  onCycleTheme,
  onOpenUpdates,
  onRequestRestart,
}: {
  open: boolean;
  onClose: () => void;
  modules: readonly ProviderModule[];
  gatewayListen: string;
  channel?: "dev" | "production";
  onNavigate: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
  onCycleTheme: () => void;
  onOpenUpdates: () => void;
  onRequestRestart?: () => void;
}) {
  const { t, lang, setLang } = useI18n();
  const { pushToast } = useToast();
  const inputId = useId();
  const listboxId = useId();
  const [query, setQuery] = useState("");
  const [models, setModels] = useState<UnifiedModelEntry[]>([]);
  const [publishContext, setPublishContext] = useState<GatewayPublishContext | null>(null);
  const [loadingModels, setLoadingModels] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const itemRefs = useRef<Array<HTMLDivElement | null>>([]);
  const hasLoadedModelsRef = useRef(false);

  useEffect(() => {
    if (!open) return;
    previousFocusRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setQuery("");
    setActiveIndex(0);

    if (!hasLoadedModelsRef.current) {
      setLoadingModels(true);
      void apiRequest<{ models: UnifiedModelEntry[] }>("/api/hub/models")
        .then((res) => {
          setModels(res.models ?? []);
          hasLoadedModelsRef.current = true;
        })
        .catch(() => {
          // keep empty list on error
        })
        .finally(() => setLoadingModels(false));
    }

    void fetchGatewayPublishContext().then(setPublishContext);

    return () => {
      const prev = previousFocusRef.current;
      previousFocusRef.current = null;
      if (prev && prev.isConnected) {
        prev.focus();
      }
    };
  }, [open]);

  const items = useMemo<PaletteItem[]>(() => {
    const activeTunnelUrl = publishContext?.activeTunnelUrl?.trim() ?? "";
    const publicGatewayUrl = publishContext?.publicGatewayUrl?.trim() ?? "";
    const isPublicOrigin = activeTunnelUrl !== "" || publicGatewayUrl !== "";
    const unifiedBase = `${resolveGatewayOrigin(
      publishContext?.gatewayListen ?? gatewayListen,
      publicGatewayUrl,
      activeTunnelUrl,
    )}/v1`;
    const list: PaletteItem[] = [];

    for (const tab of HUB_TABS) {
      const label = t(tab.labelKey);
      list.push({
        id: `nav-hub-${tab.id}`,
        kind: "navigate",
        label,
        subtitle: `${t("nav.hub")} · #hub/${tab.id}`,
        badge: t("nav.hub"),
        keywords: `hub ${tab.id} ${label}`,
        icon: tab.icon,
        onPrimary: () => {
          onNavigate("hub", tab.id);
          onClose();
        },
      });
    }

    for (const mod of modules) {
      if (isFreeMirrorProviderId(mod.id) && !isWebMirrorProviderId(mod.id)) {
        list.push({
          id: `nav-${mod.id}-playground`,
          kind: "navigate",
          label: t("nav.hub.playground"),
          subtitle: `${mod.name} · #hub/playground`,
          badge: mod.name,
          keywords: `${mod.id} ${mod.name} playground api`,
          icon: Play,
          onPrimary: () => {
            onNavigate("hub", "playground", { provider: mod.id });
            onClose();
          },
        });
      }
      for (const tab of mod.tabs) {
        const label = t(tab.labelKey);
        const extra = mod.id === "claude" && tab.id === "mirror" ? " pool account" : "";
        list.push({
          id: `nav-${mod.id}-${tab.id}`,
          kind: "navigate",
          label,
          subtitle: `${mod.name} · #${mod.id}/${tab.id}`,
          badge: mod.name,
          keywords: `${mod.id} ${mod.name} ${tab.id} ${label}${extra}`,
          icon: tab.icon,
          onPrimary: () => {
            onNavigate(mod.id, tab.id);
            onClose();
          },
        });
      }
    }

    list.push({
      id: "act-copy-base",
      kind: "action",
      label: t("cmd.copyBaseUrl"),
      subtitle: unifiedBase,
      badge: isPublicOrigin
        ? activeTunnelUrl !== ""
          ? t("hub.publish.tunnelBadge")
          : t("hub.publish.publicBadge")
        : undefined,
      keywords: "copy url endpoint base gateway v1 public tunnel https",
      icon: Copy,
      onPrimary: () => {
        void copyText(unifiedBase).then((ok) => {
          pushToast(ok ? t("common.copied") : t("common.copyFailed"), ok ? "ok" : "bad");
        });
        onClose();
      },
    });

    list.push({
      id: "act-theme",
      kind: "action",
      label: t("cmd.toggleTheme"),
      keywords: "theme dark light auto appearance",
      icon: SunMoon,
      onPrimary: () => {
        onCycleTheme();
        onClose();
      },
    });

    list.push({
      id: "act-lang",
      kind: "action",
      label: t("cmd.toggleLang"),
      subtitle: lang === "vi" ? "VI → EN" : "EN → VI",
      keywords: "language vietnamese english vi en i18n",
      icon: Globe,
      onPrimary: () => {
        setLang(lang === "vi" ? "en" : "vi");
        onClose();
      },
    });

    list.push({
      id: "act-updates",
      kind: "action",
      label: channel === "production" ? t("updates.release.title") : t("cmd.checkUpdates"),
      keywords: "update upstream github version release",
      icon: RefreshCw,
      onPrimary: () => {
        onClose();
        onOpenUpdates();
      },
    });

    if (onRequestRestart) {
      list.push({
        id: "act-restart",
        kind: "action",
        label: t("cmd.restartServer"),
        keywords: "restart reboot reload process server pm2 mirror listener",
        icon: RotateCw,
        onPrimary: () => {
          onClose();
          onRequestRestart();
        },
      });
    }

    for (const m of models) {
      const targetProvider = m.provider || m.providers[0] || "auto";
      list.push({
        id: `model-${m.id}`,
        kind: "model",
        label: m.id,
        subtitle: m.providers.length > 1 ? m.providers.join(" · ") : targetProvider,
        badge: targetProvider,
        keywords: `model ${m.id} ${m.owned_by ?? ""} ${m.providers.join(" ")}`,
        icon: Cpu,
        onPrimary: () => {
          void copyText(m.id).then((ok) => {
            pushToast(ok ? `${t("common.copied")}: ${m.id}` : t("common.copyFailed"), ok ? "ok" : "bad");
          });
          onClose();
        },
        onSecondary: () => {
          onNavigate("hub", "playground", { model: m.id, provider: targetProvider });
          onClose();
        },
        secondaryLabel: t("hub.overview.testModel"),
      });
    }

    return list;
  }, [channel, gatewayListen, lang, models, modules, onClose, onCycleTheme, onNavigate, onOpenUpdates, onRequestRestart, publishContext, pushToast, setLang, t]);

  const grouped = useMemo(() => {
    const tokens = query
      .trim()
      .toLowerCase()
      .split(/\s+/)
      .filter(Boolean);

    const navMatches = items.filter((i) => i.kind === "navigate" && matchesQuery(i, tokens));
    const modelMatches = items
      .filter((i) => i.kind === "model" && matchesQuery(i, tokens))
      .slice(0, tokens.length === 0 ? 6 : 16);
    const actionMatches = items.filter((i) => i.kind === "action" && matchesQuery(i, tokens));

    const sections: Array<{ kind: PaletteItemKind; title: string; rows: PaletteItem[] }> = [];
    if (navMatches.length > 0) {
      sections.push({ kind: "navigate", title: t("cmd.group.navigate"), rows: navMatches });
    }
    if (modelMatches.length > 0) {
      sections.push({ kind: "model", title: t("cmd.group.models"), rows: modelMatches });
    }
    if (actionMatches.length > 0) {
      sections.push({ kind: "action", title: t("cmd.group.actions"), rows: actionMatches });
    }

    const flat: PaletteItem[] = [];
    for (const sec of sections) {
      flat.push(...sec.rows);
    }
    return { sections, flat };
  }, [items, query, t]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  useEffect(() => {
    if (!open || grouped.flat.length === 0) return;
    const clamped = Math.max(0, Math.min(activeIndex, grouped.flat.length - 1));
    itemRefs.current[clamped]?.scrollIntoView({ block: "nearest" });
  }, [open, activeIndex, grouped.flat.length]);

  const handleKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      onClose();
      return;
    }
    const count = grouped.flat.length;
    if (count === 0) return;

    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActiveIndex((prev) => (prev + 1) % count);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveIndex((prev) => (prev - 1 + count) % count);
    } else if (e.key === "Home") {
      e.preventDefault();
      setActiveIndex(0);
    } else if (e.key === "End") {
      e.preventDefault();
      setActiveIndex(count - 1);
    } else if (e.key === "Enter") {
      e.preventDefault();
      const target = grouped.flat[Math.max(0, Math.min(activeIndex, count - 1))];
      if (!target) return;
      if (e.shiftKey && target.onSecondary) {
        target.onSecondary();
      } else {
        target.onPrimary();
      }
    }
  };

  if (!open) return null;

  const clampedIndex =
    grouped.flat.length > 0 ? Math.max(0, Math.min(activeIndex, grouped.flat.length - 1)) : -1;
  const activeOptionId = clampedIndex >= 0 ? `${listboxId}-item-${clampedIndex}` : undefined;

  let runningIndex = 0;

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-[var(--overlay)] px-4 pt-[10vh]"
      role="dialog"
      aria-modal="true"
      aria-label={t("nav.commandPalette")}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="panel-surface w-full max-w-xl overflow-hidden shadow-[var(--shadow-md)] flex flex-col max-h-[72vh]">
        <div className="flex items-center gap-2.5 border-b border-[var(--border-1)] px-3.5 py-2.5">
          <Search className="h-4 w-4 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
          <input
            id={inputId}
            type="text"
            autoFocus
            role="combobox"
            aria-expanded={true}
            aria-controls={listboxId}
            aria-activedescendant={activeOptionId}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder={t("cmd.placeholder")}
            className="w-full bg-transparent text-[13px] text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)]"
          />
          {query && (
            <button
              type="button"
              onClick={() => setQuery("")}
              className="rounded-[var(--r-sm)] p-1 text-[var(--text-3)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
              aria-label={t("common.clear")}
            >
              <X className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          )}
          <kbd className="kbd-keycap shrink-0">Esc</kbd>
        </div>

        <div id={listboxId} role="listbox" className="flex-1 min-h-0 overflow-y-auto py-1.5">
          {grouped.sections.length === 0 ? (
            <div className="px-4 py-8 text-center text-xs text-[var(--text-3)]">
              {loadingModels ? t("common.loading") : t("cmd.noResults")}
            </div>
          ) : (
            grouped.sections.map((section) => (
              <div key={section.kind} className="mb-1.5 last:mb-0">
                <div className="px-3.5 py-1 text-[11px] font-medium text-[var(--text-3)]">
                  {section.title}
                </div>
                <div className="px-1.5 space-y-0.5">
                  {section.rows.map((item) => {
                    const idx = runningIndex;
                    runningIndex += 1;
                    const isActive = idx === clampedIndex;
                    const Icon = item.icon;
                    return (
                      <div
                        key={item.id}
                        id={`${listboxId}-item-${idx}`}
                        ref={(el) => {
                          itemRefs.current[idx] = el;
                        }}
                        role="option"
                        aria-selected={isActive}
                        onMouseEnter={() => setActiveIndex(idx)}
                        className={`flex items-center justify-between gap-2 rounded-[var(--r-md)] px-2.5 py-1.5 text-xs transition-colors ${
                          isActive
                            ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                            : "text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                        }`}
                      >
                        <button
                          type="button"
                          onClick={item.onPrimary}
                          className="flex flex-1 min-w-0 items-center gap-2 text-left"
                        >
                          <Icon className="h-3.5 w-3.5 shrink-0 opacity-80" />
                          <span
                            className={`truncate font-medium ${
                              item.kind === "model" ? "font-mono text-xs" : "text-[12.5px]"
                            }`}
                          >
                            {item.label}
                          </span>
                          {item.subtitle && (
                            <span className="truncate text-[11px] text-[var(--text-3)] font-mono">
                              {item.subtitle}
                            </span>
                          )}
                        </button>

                        <div className="flex items-center gap-1.5 shrink-0">
                          {item.badge && item.kind !== "model" && (
                            <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--text-2)]">
                              {item.badge}
                            </span>
                          )}
                          {item.onSecondary && item.secondaryLabel && (
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                item.onSecondary?.();
                              }}
                              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-1)] hover:border-[var(--accent-border)] hover:text-[var(--accent-text)]"
                              title={t("cmd.testInPlayground")}
                            >
                              <Play className="h-2.5 w-2.5" strokeWidth={1.75} />
                              <span>{item.secondaryLabel}</span>
                            </button>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            ))
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-3.5 py-2 text-[11px] text-[var(--text-3)]">
          <div className="flex items-center gap-3">
            <span className="inline-flex items-center gap-1">
              <kbd className="kbd-keycap">↑</kbd>
              <kbd className="kbd-keycap">↓</kbd>
              <span>{t("cmd.hintNavigate")}</span>
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="kbd-keycap">↵</kbd>
              <span>{t("cmd.hintSelect")}</span>
            </span>
            <span className="hidden sm:inline-flex items-center gap-1">
              <kbd className="kbd-keycap">⇧↵</kbd>
              <span>{t("cmd.testInPlayground")}</span>
            </span>
          </div>
          <span className="inline-flex items-center gap-1">
            <kbd className="kbd-keycap">Esc</kbd>
            <span>{t("cmd.hintClose")}</span>
          </span>
        </div>
      </div>
    </div>
  );
}
