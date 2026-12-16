import {
  createContext,
  useContext,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { GripVertical } from "lucide-react";
import { Badge, statusTone, type BadgeTone } from "./Badge";
import { getProviderBrandTileClass } from "./BrandMark";
import { StatusBar, type StatusTone } from "./StatusIndicator";
import { useI18n } from "../i18n";
import { isProviderLive } from "../pages/hub/overviewHelpers";
import type { ProviderSummary } from "../types/hub";

export interface OverviewCardDragContextValue {
  readonly enabled: boolean;
  readonly isDragging: boolean;
  readonly onPointerDown: (event: ReactPointerEvent<HTMLButtonElement>) => void;
  readonly onKeyDown: (event: ReactKeyboardEvent<HTMLButtonElement>) => void;
}

export const OverviewCardDragContext = createContext<OverviewCardDragContextValue | null>(null);

export function getOverviewCardSurfaceClass(live: boolean, isDragging: boolean): string {
  if (isDragging) {
    return "rounded-[var(--r-lg)] border border-[var(--accent)] bg-[var(--surface)] shadow-[var(--shadow-md)]";
  }
  if (!live) {
    return "panel-idle opacity-75 hover:opacity-100 hover:border-[var(--border-2)]";
  }
  return "panel-surface hover:border-[var(--border-2)]";
}

export interface OverviewMetric {
  readonly id: string;
  readonly label: string;
  readonly value: ReactNode;
  readonly tone?: Exclude<BadgeTone, "accent" | "neutral" | "ink">;
}

export interface OverviewFlag {
  readonly id: string;
  readonly label: string;
  readonly tone?: BadgeTone;
  readonly detail?: string;
}

export interface OverviewLink {
  readonly id: string;
  readonly label: string;
  readonly icon: ComponentType<{ className?: string; strokeWidth?: number | string }>;
}

const METRIC_TONE_CLASS: Record<NonNullable<OverviewMetric["tone"]>, string> = {
  ok: "text-[var(--ok)]",
  warn: "text-[var(--warn)]",
  bad: "text-[var(--bad)]",
};

function toBarTone(tone: BadgeTone): StatusTone {
  if (tone === "ok" || tone === "warn" || tone === "bad") return tone;
  return "neutral";
}

/**
 * Clean Editorial provider card: vertical StatusBar, identity, monospace status tag,
 * subtle metric tiles, capability tags and unified quick-link row.
 */
export function ProviderOverviewCard({
  status,
  mark: Mark,
  metrics,
  flags = [],
  capabilities,
  links,
  onNavigate,
}: {
  status: ProviderSummary;
  mark: ComponentType<{ className?: string; strokeWidth?: number | string }>;
  metrics: readonly OverviewMetric[];
  flags?: readonly OverviewFlag[];
  capabilities: readonly string[];
  links: readonly OverviewLink[];
  onNavigate: (tab: string) => void;
}) {
  const { t } = useI18n();
  const dragCtx = useContext(OverviewCardDragContext);
  const tone = statusTone(status.status);
  const live = isProviderLive(status);

  const visibleCapabilities = capabilities.slice(0, 3);
  const hiddenCapabilitiesCount = Math.max(0, capabilities.length - visibleCapabilities.length);

  return (
    <article
      className={`${getOverviewCardSurfaceClass(live, Boolean(dragCtx?.isDragging))} flex h-full flex-col justify-between p-2.5 transition-[border-color,box-shadow,opacity,background-color]`}
    >
      <div>
        <header className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <StatusBar tone={toBarTone(tone)} size="md" />
            <div
              className={`flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[var(--r-md)] ${getProviderBrandTileClass(status.id)}`}
            >
              <Mark className="h-[14px] w-[14px] shrink-0" />
            </div>
            <div className="min-w-0">
              <h3 className="truncate text-[13px] font-semibold leading-4 text-[var(--text-1)]">
                {status.name}
              </h3>
              <p className="truncate font-mono text-[10.5px] leading-4 text-[var(--text-3)]">
                /{status.id}/v1
                {status.has_mirror && status.mirror_listen ? ` · ${status.mirror_listen.replace(/^127\.0\.0\.1/, "")}` : ""}
              </p>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <Badge tone={tone} className="font-mono shrink-0">
              {t(`status.${status.status}`)}
            </Badge>
            {dragCtx?.enabled && (
              <button
                type="button"
                data-provider-drag-handle={status.id}
                onPointerDown={dragCtx.onPointerDown}
                onKeyDown={dragCtx.onKeyDown}
                aria-label={t("hub.overview.reorderCard", status.name)}
                title={t("hub.overview.reorderCardHint")}
                className="inline-flex h-5 w-5 shrink-0 touch-none items-center justify-center rounded-[var(--r-sm)] text-[var(--text-3)] transition-colors hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] cursor-grab active:cursor-grabbing"
              >
                <GripVertical className="h-3.5 w-3.5" strokeWidth={1.75} />
              </button>
            )}
          </div>
        </header>

        {metrics.length > 0 && (
          <dl className="mt-1.5 grid grid-cols-2 gap-1">
            {metrics.map((metric) => (
              <div
                key={metric.id}
                className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 min-w-0"
              >
                <dt className="truncate text-[10.5px] text-[var(--text-3)]">{metric.label}</dt>
                <dd
                  className={`truncate font-mono text-xs font-semibold tabular-nums ${
                    metric.tone ? METRIC_TONE_CLASS[metric.tone] : "text-[var(--text-1)]"
                  }`}
                >
                  {metric.value}
                </dd>
              </div>
            ))}
          </dl>
        )}

        {(flags.length > 0 || visibleCapabilities.length > 0) && (
          <div className="mt-1.5 flex flex-wrap items-center gap-1">
            {flags.map((flag) => (
              <span key={flag.id} className="inline-flex min-w-0 items-center gap-1">
                <Badge tone={flag.tone}>{flag.label}</Badge>
                {flag.detail && (
                  <span className="truncate font-mono text-[10.5px] text-[var(--text-3)]">
                    {flag.detail}
                  </span>
                )}
              </span>
            ))}
            {visibleCapabilities.map((capability) => (
              <span
                key={capability}
                className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10px] leading-3.5 text-[var(--text-2)]"
              >
                {capability}
              </span>
            ))}
            {hiddenCapabilitiesCount > 0 && (
              <span
                title={capabilities.slice(3).join(", ")}
                className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[10px] leading-3.5 text-[var(--text-3)] tabular-nums"
              >
                +{hiddenCapabilitiesCount}
              </span>
            )}
          </div>
        )}
      </div>

      <div className="mt-2 grid grid-cols-2 gap-1.5 border-t border-[var(--border-1)] pt-2">
        {links.map((link) => {
          const Icon = link.icon;
          return (
            <button
              key={link.id}
              type="button"
              onClick={() => onNavigate(link.id)}
              className="btn-link-tile inline-flex h-7 min-w-0 items-center gap-1.5 px-2 text-left text-[11.5px] font-medium"
            >
              <Icon className="h-3 w-3 shrink-0" strokeWidth={1.65} />
              <span className="truncate">{link.label}</span>
            </button>
          );
        })}
      </div>
    </article>
  );
}
