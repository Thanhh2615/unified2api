import type { ReactNode } from "react";
import { SegmentedMeter, type SegmentedTone } from "./SegmentedMeter";

export type MetricCardTint = "default" | "slate" | "sage" | "rose";

const TINT_CLASS: Record<MetricCardTint, string> = {
  default: "panel-surface",
  slate: "panel-tint-slate",
  sage: "panel-tint-sage",
  rose: "panel-tint-rose",
};

export function MetricCard({
  label,
  value,
  sub,
  tone = "default",
  tint = "default",
  callout,
  onCalloutClick,
  meter,
  icon,
  title,
  compact = false,
}: {
  label: string;
  value: string | number;
  sub?: string;
  tone?: "default" | "ok" | "warn" | "bad" | "accent";
  tint?: MetricCardTint;
  callout?: string;
  onCalloutClick?: () => void;
  meter?: {
    value: number;
    max: number;
    segments?: number;
    tone?: SegmentedTone;
    ariaLabel?: string;
  };
  icon?: ReactNode;
  title?: string;
  compact?: boolean;
}) {
  const valueToneClass =
    tone === "ok"
      ? "text-[var(--ok)]"
      : tone === "warn"
        ? "text-[var(--warn)]"
        : tone === "bad"
          ? "text-[var(--bad)]"
          : "text-[var(--text-1)]";

  return (
    <div
      className={`${TINT_CLASS[tint]} flex flex-col justify-between ${compact ? "gap-1.5 p-2.5" : "gap-2.5 p-4"}`}
      title={title}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          {icon && (
            <span
              className={`inline-flex shrink-0 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] ${
                compact ? "h-6 w-6" : "h-7 w-7"
              }`}
            >
              {icon}
            </span>
          )}
          <span className="truncate text-xs font-medium text-[var(--text-2)]">{label}</span>
        </div>
        {callout &&
          (onCalloutClick ? (
            <button
              type="button"
              onClick={onCalloutClick}
              className="shrink-0 rounded-[var(--r-sm)] bg-[var(--ink)] px-2 py-0.5 font-mono text-[11px] font-medium text-[var(--ink-inv)] tabular-nums hover:opacity-90 transition-opacity"
            >
              {callout}
            </button>
          ) : (
            <span className="shrink-0 rounded-[var(--r-sm)] bg-[var(--ink)] px-2 py-0.5 font-mono text-[11px] font-medium text-[var(--ink-inv)] tabular-nums">
              {callout}
            </span>
          ))}
      </div>

      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
        <div
          className={`${compact ? "text-xl" : "text-2xl"} font-semibold tracking-[-0.02em] leading-none tabular-nums ${valueToneClass}`}
        >
          {value}
        </div>
        {sub && (
          <div className="truncate text-xs text-[var(--text-3)] tabular-nums">{sub}</div>
        )}
      </div>

      {meter && (
        <SegmentedMeter
          value={meter.value}
          max={meter.max}
          segments={meter.segments ?? 10}
          tone={meter.tone ?? "primary"}
          size={compact ? "sm" : "md"}
          ariaLabel={meter.ariaLabel ?? label}
        />
      )}
    </div>
  );
}
